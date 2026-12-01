package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// The services' fixed addresses; tests point them at fake servers.
var (
	telegramAPI = "https://api.telegram.org"
	slackAPI    = "https://slack.com/api"
	pushoverAPI = "https://api.pushover.net"
	roots       *x509.CertPool                             // the authorities trusted; nil is the system's (tests set their own)
	txns        atomic.Int64                               // Matrix's transactions in this run
	dialAddr    = func(addr string) string { return addr } // where to connect for host:port; tests send services to fakes
)

const (
	callTimeout = 20 * time.Second // one request, from connecting to its answer
	retryAfter  = 2 * time.Second  // before trying a request once more, when it may help
)

// message is what to send, as the send action's arguments give it.
type message struct {
	Title, Text, Severity, Link string
	Ack, Resolve                string // on-call's links, made buttons on ntfy and Telegram
	Files                       []string
	time                        time.Time
}

// prio is the severity as each service counts it, with an emoji tag for ntfy and a mark in front of titles.
func (m *message) prio() (ntfy, gotify, pushover int, tag, mark string) {
	switch m.Severity {
	case "warning":
		return 4, 7, 0, "warning", "⚠️ "
	case "critical":
		return 5, 10, 1, "rotating_light", "🚨 "
	}
	return 3, 4, -1, "information_source", ""
}

// plain is the whole message as one text: the title with its mark, the text and the link, a line each.
func (m *message) plain() string {
	_, _, _, _, mark := m.prio()
	s := mark + m.Title
	for _, x := range []string{m.Text, m.Link} {
		if x != "" {
			s += "\n" + x
		}
	}
	return s
}

func (m *message) body() string { return cmpOr(m.Text, m.Title) }

// sender delivers messages: an HTTP client that checks where it connects for restricted sources.
type sender struct {
	client *http.Client
}

func newSender() *sender {
	d := outboundDialer()
	d.Timeout = 10 * time.Second
	t := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return d.DialContext(ctx, network, dialAddr(addr))
		},
		TLSClientConfig:       &tls.Config{RootCAs: roots},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: callTimeout,
		MaxIdleConnsPerHost:   2,
	}
	// No redirects: a webhook that moved says so rather than taking the message, and its secrets, elsewhere.
	return &sender{client: &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// request is one HTTP request, made again for a retry.
type request struct {
	method, url string
	header      map[string]string
	body        func() (io.Reader, string, error) // the body and its Content-Type
	user, pass  string
	basic       bool
}

func jsonBody(v any) func() (io.Reader, string, error) {
	b, err := json.Marshal(v)
	return func() (io.Reader, string, error) { return bytes.NewReader(b), "application/json", err }
}

// call sends a request and returns its answer, failing unless it's a 2xx. A connection that couldn't be made, or an
// answer saying the service is busy (429, 502, 503, 504), is tried once more after a moment, while there's time.
func (s *sender) call(ctx context.Context, r request) ([]byte, error) {
	for try := 0; ; try++ {
		out, again, err := s.once(ctx, r)
		if err == nil || !again || try > 0 {
			return out, err
		}
		if d, ok := ctx.Deadline(); ok && time.Until(d) < retryAfter+5*time.Second {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(retryAfter):
		}
	}
}

func (s *sender) once(ctx context.Context, r request) (out []byte, again bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var body io.Reader
	typ := ""
	if r.body != nil {
		if body, typ, err = r.body(); err != nil {
			return nil, false, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
	if err != nil {
		return nil, false, errors.New("the address isn't valid") // the error would quote it
	}
	if typ != "" {
		req.Header.Set("Content-Type", typ)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	if r.basic {
		req.SetBasicAuth(r.user, r.pass)
	}
	req.Header.Set("User-Agent", "UniDash-notify")
	resp, err := s.client.Do(req)
	if err != nil {
		var op *net.OpError
		return nil, errors.As(err, &op) && op.Op == "dial" && !op.Timeout(), plainErr(err) // a refused connection, not one that never answered
	}
	defer resp.Body.Close()
	out, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		c := resp.StatusCode
		return out, c == 429 || c >= 502 && c <= 504, fmt.Errorf("HTTP %d: %s", c, clip(strings.Join(strings.Fields(string(out)), " "), 200))
	}
	return out, false, nil
}

// plainErr is a request's error without its URL, which can hold a token.
func plainErr(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("no answer in time")
	}
	return err
}

// deliver sends a message to one channel, and its files after it where the channel takes them. It says how it went:
// "sent", or with the files, "sent with 2 files", or "sent, with the link instead of 2 files".
func (s *sender) deliver(ctx context.Context, c *channel, m *message) (string, error) {
	ntfyPrio, gotifyPrio, pushoverPrio, tag, mark := m.prio()
	var err error
	takesFiles := true
	switch c.Kind {
	case "ntfy":
		h := map[string]string{"Title": oneline(m.Title), "Priority": fmt.Sprint(ntfyPrio), "Tags": tag}
		if m.Link != "" {
			h["Click"] = m.Link
		}
		if m.Ack != "" {
			h["Actions"] = "http, Acknowledge, " + m.Ack + ", method=POST, clear=true; http, Resolve, " + m.Resolve + ", method=POST, clear=true"
		}
		text := m.body()
		_, err = s.call(ctx, request{method: "POST", url: c.Server + "/" + c.Topic, header: h, basic: c.User != "" || c.Password != "", user: c.User, pass: c.Password,
			body: func() (io.Reader, string, error) { return strings.NewReader(text), "text/plain; charset=utf-8", nil }})
	case "telegram":
		body := map[string]any{"chat_id": c.Chat, "text": m.plain()}
		var keys []map[string]string
		switch {
		case m.Ack == "":
		case c.Callbacks: // they answer UniDash through the bot's webhook
			keys = []map[string]string{{"text": "Acknowledge", "callback_data": "ack:" + last(m.Ack)}, {"text": "Resolve", "callback_data": "resolve:" + last(m.Resolve)}}
		case strings.HasPrefix(m.Link, "https://"): // Telegram refuses some other links, and the whole message with them
			keys = []map[string]string{{"text": "Acknowledge or resolve", "url": m.Link}}
		}
		if keys != nil {
			body["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{keys}}
		}
		_, err = s.call(ctx, request{method: "POST", url: telegramAPI + "/bot" + c.Token + "/sendMessage", body: jsonBody(body)})
	case "discord":
		// Messages often quote logs: no @everyone or other mentions from them. Discord takes 2000 characters at most.
		_, err = s.call(ctx, request{method: "POST", url: c.URL, body: jsonBody(map[string]any{"content": shorten(m.plain(), 2000), "allowed_mentions": map[string]any{"parse": []string{}}})})
	case "slack":
		text := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(m.plain())
		if c.Token != "" { // a bot token: Slack's Web API, which also takes files
			err = s.slack(ctx, c, "chat.postMessage", jsonBody(map[string]string{"channel": c.Chat, "text": text}), nil)
		} else {
			_, err = s.call(ctx, request{method: "POST", url: c.URL, body: jsonBody(map[string]string{"text": text})})
			takesFiles = false
		}
	case "gotify":
		msg := m.body()
		if m.Link != "" {
			msg += "\n" + m.Link
		}
		_, err = s.call(ctx, request{method: "POST", url: c.Server + "/message", header: map[string]string{"X-Gotify-Key": c.Token},
			body: jsonBody(map[string]any{"title": m.Title, "message": msg, "priority": gotifyPrio})})
		takesFiles = false
	case "matrix":
		err = s.matrix(ctx, c, m, mark)
		takesFiles = false
	case "pushover":
		body := map[string]any{"token": c.Token, "user": c.User, "title": m.Title, "message": m.body(), "priority": pushoverPrio}
		if m.Link != "" {
			body["url"] = m.Link
		}
		_, err = s.call(ctx, request{method: "POST", url: pushoverAPI + "/1/messages.json", body: jsonBody(body)})
		takesFiles = false
	case "webhook":
		_, err = s.call(ctx, request{method: "POST", url: c.URL, basic: c.User != "" || c.Password != "", user: c.User, pass: c.Password,
			body: jsonBody(map[string]string{"title": m.Title, "text": m.body(), "severity": m.Severity, "link": m.Link, "source": "UniDash",
				"time": m.time.UTC().Format(time.RFC3339)})})
		takesFiles = false
	case "email":
		return s.mail(ctx, c, m)
	default:
		return "", fmt.Errorf("unknown channel type: %s", c.Kind)
	}
	if err != nil || len(m.Files) == 0 {
		return "sent", err
	}
	n := files(len(m.Files))
	if !takesFiles {
		return "sent, with the link instead of " + n, nil
	}
	for _, f := range m.Files {
		if err := s.file(ctx, c, m, f); err != nil {
			return "", err
		}
	}
	return "sent with " + n, nil
}

// file sends one file after the message, as a message of its own.
func (s *sender) file(ctx context.Context, c *channel, m *message, path string) error {
	name := filepath.Base(path)
	switch c.Kind {
	case "ntfy":
		h := map[string]string{"Title": oneline(m.Title), "Filename": name, "Tags": "paperclip"}
		_, err := s.call(ctx, request{method: "PUT", url: c.Server + "/" + c.Topic, header: h, basic: c.User != "" || c.Password != "", user: c.User, pass: c.Password,
			body: func() (io.Reader, string, error) { f, err := os.Open(path); return f, "", err }})
		return err
	case "telegram":
		_, err := s.call(ctx, request{method: "POST", url: telegramAPI + "/bot" + c.Token + "/sendDocument", body: form(map[string]string{"chat_id": c.Chat}, "document", path)})
		return err
	case "discord":
		_, err := s.call(ctx, request{method: "POST", url: c.URL, body: form(map[string]string{"payload_json": `{"allowed_mentions":{"parse":[]}}`}, "files[0]", path)})
		return err
	case "slack": // Slack's upload: ask where, upload there, then share it in the channel
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		var where struct {
			UploadURL string `json:"upload_url"`
			FileID    string `json:"file_id"`
		}
		vals := url.Values{"filename": {name}, "length": {fmt.Sprint(st.Size())}}
		if err := s.slack(ctx, c, "files.getUploadURLExternal", func() (io.Reader, string, error) {
			return strings.NewReader(vals.Encode()), "application/x-www-form-urlencoded", nil
		}, &where); err != nil {
			return err
		}
		if !strings.HasPrefix(where.UploadURL, "https://") {
			return errors.New("Slack didn't say where to upload the file")
		}
		if _, err := s.call(ctx, request{method: "POST", url: where.UploadURL, body: form(nil, "file", path)}); err != nil {
			return err
		}
		return s.slack(ctx, c, "files.completeUploadExternal", jsonBody(map[string]any{"files": []map[string]string{{"id": where.FileID, "title": name}}, "channel_id": c.Chat}), nil)
	}
	return nil
}

// slack calls a method of Slack's Web API, which answers {"ok": false, "error": "…"} with HTTP 200 when it fails.
func (s *sender) slack(ctx context.Context, c *channel, method string, body func() (io.Reader, string, error), into any) error {
	out, err := s.call(ctx, request{method: "POST", url: slackAPI + "/" + method, header: map[string]string{"Authorization": "Bearer " + c.Token}, body: body})
	if err != nil {
		return err
	}
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &r) != nil || !r.OK {
		return fmt.Errorf("Slack: %s", cmpOr(r.Error, "not an answer it gives"))
	}
	if into != nil {
		json.Unmarshal(out, into)
	}
	return nil
}

// matrix sends to a room, looking up an alias first; each message has a transaction id of its own.
func (s *sender) matrix(ctx context.Context, c *channel, m *message, mark string) error {
	api := c.Server + "/_matrix/client/v3"
	auth := map[string]string{"Authorization": "Bearer " + c.Token}
	room := c.Chat
	if strings.HasPrefix(room, "#") {
		out, err := s.call(ctx, request{method: "GET", url: api + "/directory/room/" + escape(room), header: auth})
		if err != nil {
			return err
		}
		var r struct {
			RoomID string `json:"room_id"`
		}
		if json.Unmarshal(out, &r); !strings.HasPrefix(r.RoomID, "!") {
			return errors.New("the server didn't say which room the alias is")
		}
		room = r.RoomID
	}
	html := "<b>" + htmlEscape(mark+m.Title) + "</b>"
	for _, x := range []string{m.Text, m.Link} {
		if x != "" {
			html += "<br>" + htmlEscape(x)
		}
	}
	txn := fmt.Sprintf("unidash-%d-%d-%d", time.Now().UnixNano(), os.Getpid(), txns.Add(1))
	_, err := s.call(ctx, request{method: "PUT", url: api + "/rooms/" + escape(room) + "/send/m.room.message/" + txn, header: auth,
		body: jsonBody(map[string]string{"msgtype": "m.text", "body": m.plain(), "format": "org.matrix.custom.html", "formatted_body": html})})
	return err
}

// form is a multipart body of fields and one file.
func form(fields map[string]string, key, path string) func() (io.Reader, string, error) {
	return func() (io.Reader, string, error) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		for k, v := range fields {
			w.WriteField(k, v)
		}
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, key, filepath.Base(path)))
		h.Set("Content-Type", mimeType(path))
		part, _ := w.CreatePart(h)
		f, err := os.Open(path)
		if err != nil {
			return nil, "", err
		}
		defer f.Close()
		if _, err := io.Copy(part, f); err != nil {
			return nil, "", err
		}
		w.Close()
		return &b, w.FormDataContentType(), nil
	}
}

func mimeType(path string) string {
	switch filepath.Ext(path) {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	}
	return "application/octet-stream"
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprint(n, " files")
}

// last is a link's last part: on-call's token.
func last(link string) string { return link[strings.LastIndex(link, "/")+1:] }

// oneline puts a text on one line, so it can't add headers of its own.
func oneline(s string) string { return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s) }

// escape percent-encodes all but unreserved characters, for one part of a path.
func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "<br>").Replace(s)
}

// shorten cuts s to at most max characters, the last one an …, counting as JavaScript does (an emoji can be two).
func shorten(s string, max int) string {
	units, cut := 0, -1
	for i, r := range s {
		units++
		if r >= 0x10000 {
			units++
		}
		if units > max-1 && cut < 0 {
			cut = i
		}
		if units > max {
			return s[:cut] + "…"
		}
	}
	return s
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
