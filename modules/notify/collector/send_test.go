package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"
)

const (
	title = "Disk \"sda\" ✓ 99% full \\ C:\\new — üüüüüüüüüüüüüüüüüüüüüüüüüüüüüü end"
	text  = "He said \"hi\" \\ and \\n is no newline\nsecond line\ttab, ünïcødé ✓ 🚀 <b>&amp;</b> @everyone x\x01y\n.\nlast line"
	link  = "https://example.com/a?b=1&c=2"
)

var argKeys = []string{"TITLE", "TEXT", "SEVERITY", "LINK", "CHANNELS", "CHANNEL", "TO", "ACK", "RESOLVE", "FILES"}

// run presses send (or test) with these ARG_ and other variables, against the fakes' API and rows.
func run(t *testing.T, f *fakes, test bool, vars map[string]string) (string, error) {
	t.Helper()
	for _, k := range argKeys {
		t.Setenv("ARG_"+k, "")
	}
	for _, k := range []string{"SETTING_OWN", "SETTING_CHANNELS", "SETTING_DEFAULT"} {
		t.Setenv(k, "")
	}
	t.Setenv("UNIDASH_URL", f.http.URL)
	for k, v := range vars {
		t.Setenv(k, v)
	}
	var out strings.Builder
	err := send(&out, test)
	return out.String(), err
}

func lines(s string) []string { return strings.Split(strings.TrimSpace(s), "\n") }

func has(t *testing.T, out, line string) {
	t.Helper()
	for _, l := range lines(out) {
		if l == line {
			return
		}
	}
	t.Errorf("no line %q in:\n%s", line, out)
}

func setup(t *testing.T) *fakes {
	f := newFakes(t)
	t.Setenv("UNIDASH_STATE", t.TempDir())
	t.Setenv("UNIDASH_TOKEN", "tok")
	t.Setenv("SETTING_SECRETS", strings.Join([]string{
		"phone_pw=p@ss", "tg_token=123456:ABC-def_ghi", "dc=" + f.https.URL + "/api/webhooks/111/tok-en",
		"sl=" + f.https.URL + "/services/T0/B0/XYZ", "go=AppTok3n", "mail_pw=p@ss:w/rd", "hook_pw=hp",
		"mx=syt_SeCrEt", "mx2=syt_tok2", "po=azGDORePK8gMaC0QOYAMyEEuzJnyUi", "# a comment", ""}, "\n"))
	_, smtpPort, _ := strings.Cut(f.smtp, ":")
	port := 0
	fmt.Sscan(smtpPort, &port)
	f.rows = []map[string]any{
		{"id": "phone", "name": "phone", "ntfy": map[string]any{"server": f.http.URL, "topic": "alerts", "user": "u", "password": "${phone_pw}"}},
		{"id": "ntfy", "name": "ntfy", "ntfy": map[string]any{"server": f.https.URL, "topic": "topic2"}},
		{"id": "tg", "name": "tg", "telegram": map[string]any{"token": "${tg_token}", "chat": "-100123"}},
		{"id": "dc", "name": "dc", "discord": map[string]any{"webhook": "${dc}"}},
		{"id": "sl", "name": "sl", "slack": map[string]any{"webhook": "${sl}"}},
		{"id": "go", "name": "go", "gotify": map[string]any{"server": f.http.URL + "/gotify", "token": "${go}"}},
		{"id": "mail", "name": "mail", "email": map[string]any{"server": "127.0.0.1", "port": port, "security": "none", "user": "me@x.org",
			"password": "${mail_pw}", "to": "a@b.org, c@d.org"}},
		{"id": "hook", "name": "hook", "webhook": map[string]any{"url": f.http.URL + "/hook/path?k=v", "user": "hu", "password": "${hook_pw}"}},
		{"id": "mx", "name": "mx", "matrix": map[string]any{"server": f.http.URL, "token": "${mx}", "room": "#room:example.org"}},
		{"id": "mx2", "name": "mx2", "matrix": map[string]any{"server": f.https.URL, "token": "${mx2}", "room": "!abc:matrix.example"}},
		{"id": "po", "name": "po", "pushover": map[string]any{"token": "${po}", "user": "uQiRzpo4DXghDmr9QzzfQu27cmVRsG"}},
	}
	return f
}

func basic(u, p string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(u+":"+p)) }

func jsonOf(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not JSON: %q", s)
	}
	return m
}

func same(t *testing.T, what string, a, b any) {
	t.Helper()
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Errorf("%s:\n got %s\nwant %s", what, ja, jb)
	}
}

func TestSendEverywhere(t *testing.T) {
	f := setup(t)
	out, err := run(t, f, false, map[string]string{"ARG_TITLE": title, "ARG_TEXT": text, "ARG_SEVERITY": "critical", "ARG_LINK": link})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(lines(out)) != 11 {
		t.Fatalf("not 11 lines:\n%s", out)
	}
	for _, c := range []string{"dc", "go", "hook", "mail", "mx", "mx2", "ntfy", "phone", "po", "sl", "tg"} {
		has(t, out, c+": sent")
	}
	msg := "🚨 " + title + "\n" + text + "\n" + link

	r := f.find(t, func(g got) bool { return g.Path == "/alerts" })
	if r.TLS || r.Body != text || r.Header.Get("Title") != title || r.Header.Get("Priority") != "5" || r.Header.Get("Tags") != "rotating_light" ||
		r.Header.Get("Click") != link || r.Header.Get("Authorization") != basic("u", "p@ss") {
		t.Errorf("ntfy: %+v", r)
	}
	if r := f.find(t, func(g got) bool { return g.Path == "/topic2" }); !r.TLS || r.Header.Get("Authorization") != "" {
		t.Errorf("ntfy over https: %+v", r)
	}
	r = f.find(t, func(g got) bool { return g.Path == "/bot123456:ABC-def_ghi/sendMessage" })
	same(t, "telegram", jsonOf(t, r.Body), map[string]any{"chat_id": "-100123", "text": msg})
	r = f.find(t, func(g got) bool { return g.Path == "/api/webhooks/111/tok-en" })
	same(t, "discord", jsonOf(t, r.Body), map[string]any{"allowed_mentions": map[string]any{"parse": []any{}}, "content": msg})
	r = f.find(t, func(g got) bool { return g.Path == "/services/T0/B0/XYZ" })
	same(t, "slack", jsonOf(t, r.Body), map[string]any{"text": strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(msg)})
	r = f.find(t, func(g got) bool { return g.Path == "/gotify/message" })
	if r.Header.Get("X-Gotify-Key") != "AppTok3n" {
		t.Errorf("gotify key: %v", r.Header)
	}
	same(t, "gotify", jsonOf(t, r.Body), map[string]any{"message": text + "\n" + link, "priority": 10, "title": title})
	r = f.find(t, func(g got) bool { return g.Path == "/hook/path?k=v" })
	b := jsonOf(t, r.Body)
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`).MatchString(b["time"].(string)) || r.Header.Get("Authorization") != basic("hu", "hp") {
		t.Errorf("webhook: %+v", r)
	}
	delete(b, "time")
	same(t, "webhook", b, map[string]any{"link": link, "severity": "critical", "source": "UniDash", "text": text, "title": title})

	m := f.oneMail(t)
	if m.Auth != "\x00me@x.org\x00p@ss:w/rd" || m.From != "<me@x.org> BODY=8BITMIME" && m.From != "<me@x.org>" || strings.Join(m.Rcpt, " ") != "<a@b.org> <c@d.org>" || !m.CRLF {
		t.Errorf("email: %+v", m)
	}
	e, err := mail.ReadMessage(strings.NewReader(m.Data))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(e.Header.Get("Subject"))
	if subject != "🚨 "+title || e.Header.Get("From") != "UniDash <me@x.org>" || e.Header.Get("To") != "a@b.org, c@d.org" || e.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("email headers: %q %v", subject, e.Header)
	}
	if _, err := e.Header.Date(); err != nil {
		t.Error(err)
	}
	body := new(strings.Builder)
	fmt.Fprint(body, readAll(e.Body))
	if strings.ReplaceAll(body.String(), "\r\n", "\n") != text+"\n\n"+link+"\n" {
		t.Errorf("email body: %q", body)
	}
	head, _, _ := strings.Cut(m.Data, "\r\n\r\n")
	for _, l := range strings.Split(head, "\r\n") {
		if len(l) > 78 {
			t.Errorf("a header line over 78 characters: %q", l)
		}
	}

	esc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "<br>").Replace(s)
	}
	g := f.find(t, func(g got) bool { return g.Method == "GET" })
	if g.Path != "/_matrix/client/v3/directory/room/%23room%3Aexample.org" || g.Header.Get("Authorization") != "Bearer syt_SeCrEt" {
		t.Errorf("matrix alias: %+v", g)
	}
	r = f.find(t, func(g got) bool { return g.Method == "PUT" && !g.TLS })
	if !regexp.MustCompile(`^/_matrix/client/v3/rooms/%21resolved%3Aexample\.org/send/m\.room\.message/unidash-[0-9-]+$`).MatchString(r.Path) {
		t.Errorf("matrix path: %s", r.Path)
	}
	same(t, "matrix", jsonOf(t, r.Body), map[string]any{"body": msg, "format": "org.matrix.custom.html",
		"formatted_body": "<b>" + esc("🚨 "+title) + "</b><br>" + esc(text) + "<br>" + esc(link), "msgtype": "m.text"})
	r2 := f.find(t, func(g got) bool { return g.Method == "PUT" && g.TLS })
	if r2.Header.Get("Authorization") != "Bearer syt_tok2" || !strings.HasPrefix(r2.Path, "/_matrix/client/v3/rooms/%21abc%3Amatrix.example/send/m.room.message/unidash-") ||
		last(r.Path) == last(r2.Path) {
		t.Errorf("second matrix: %+v", r2)
	}
	r = f.find(t, func(g got) bool { return g.Path == "/1/messages.json" })
	same(t, "pushover", jsonOf(t, r.Body), map[string]any{"message": text, "priority": 1, "title": title, "token": "azGDORePK8gMaC0QOYAMyEEuzJnyUi",
		"url": link, "user": "uQiRzpo4DXghDmr9QzzfQu27cmVRsG"})

	sent := readSent(os.Getenv("UNIDASH_STATE"))
	if len(sent.Sent) != 1 || sent.Sent[0].Title != title || len(sent.Sent[0].Results) != 11 || !sent.Last["po"].OK {
		t.Errorf("results kept: %+v", sent)
	}
}

func readAll(r interface{ Read([]byte) (int, error) }) string {
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

func TestLimits(t *testing.T) {
	f := setup(t)
	long := strings.Repeat("a", 1001) + strings.Repeat("🚀", 600)
	txt := "short line\n" + long + "\n." + long
	out, err := run(t, f, false, map[string]string{"ARG_TITLE": title, "ARG_TEXT": txt, "ARG_SEVERITY": "critical", "ARG_LINK": link, "ARG_CHANNELS": "dc,mail"})
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	full := "🚨 " + title + "\n" + txt + "\n" + link
	d := jsonOf(t, f.find(t, func(g got) bool { return strings.HasPrefix(g.Path, "/api/webhooks/") }).Body)["content"].(string)
	units := len(utf16.Encode([]rune(d)))
	if !strings.HasSuffix(d, "…") || units < 1998 || units > 2000 || !strings.HasPrefix(full, strings.TrimSuffix(d, "…")) {
		t.Errorf("discord: %d units, ends %q", units, d[len(d)-8:])
	}
	m := f.oneMail(t)
	if m.MaxLine > 998 || !m.CRLF {
		t.Errorf("email lines: longest %d", m.MaxLine)
	}
	_, body, _ := strings.Cut(m.Data, "\r\n\r\n")
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if strings.Count(body, "\n") <= strings.Count(txt, "\n")+3 || strings.ReplaceAll(body, "\n", "") != strings.ReplaceAll(txt+link, "\n", "") {
		t.Errorf("wrapped wrong")
	}
}

func TestFailures(t *testing.T) {
	f := setup(t)
	f.rows = []map[string]any{
		{"id": "bad401", "webhook": map[string]any{"url": f.http.URL + "/fail401/SECRETTOKEN123"}},
		{"id": "busy", "webhook": map[string]any{"url": f.http.URL + "/fail503/x"}},
		{"id": "refused", "ntfy": map[string]any{"server": "http://127.0.0.1:1", "topic": "t", "user": "u", "password": "${pw}"}},
		{"id": "tls", "email": map[string]any{"server": "127.0.0.1", "port": port(f.smtp), "user": "me", "password": "${pw}", "from": "a@b.org"}},
		{"id": "nosecret", "gotify": map[string]any{"server": "x.example", "token": "${missing}"}},
		{"id": "nokind", "note": "kept from somewhere"},
		{"id": "x1", "name": "dup", "webhook": map[string]any{"url": f.http.URL + "/a"}},
		{"id": "x2", "name": "dup", "webhook": map[string]any{"url": f.http.URL + "/b"}},
	}
	t.Setenv("SETTING_SECRETS", "pw=SECRETPASS")
	out, err := run(t, f, false, map[string]string{"ARG_TITLE": "t", "ARG_CHANNELS": "bad401,busy,refused,tls,nosecret,nokind,x1"})
	if err == nil {
		t.Errorf("succeeded though all failed:\n%s", out)
	}
	has(t, out, "bad401: failed: HTTP 401: no access to /***")
	has(t, out, "busy: failed: HTTP 503: ")
	has(t, out, "tls: failed: the server doesn't offer STARTTLS, so nothing was sent: use TLS, or no encryption on your own network")
	has(t, out, "nosecret: failed: there's no secret named missing: add missing=… to Secrets")
	has(t, out, "nokind: failed: pick what it sends through")
	has(t, out, "x1: failed: no such channel")
	if !regexp.MustCompile(`(?m)^refused: failed: dial tcp 127\.0\.0\.1:1: connect: connection refused$`).MatchString(out) {
		t.Errorf("connection refused: %s", out)
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("a secret was printed:\n%s", out)
	}
	if n := len(f.all(func(g got) bool { return strings.Contains(g.Path, "/fail503/") })); n != 2 {
		t.Errorf("a busy service is tried twice, not %d times", n)
	}
	if b, _ := os.ReadFile(filepath.Join(os.Getenv("UNIDASH_STATE"), "sent.json")); strings.Contains(string(b), "SECRET") {
		t.Errorf("a secret was kept: %s", b)
	}
	if len(f.mails) != 0 {
		t.Error("an email went without STARTTLS")
	}
	for _, e := range load(f.rows, readSecrets("pw=x", nil)) {
		if e.Name == "dup" && (e.ID == "x2") != (e.err != nil && e.err.Error() == "another channel is named dup already") {
			t.Errorf("a name taken twice: %+v", e)
		}
	}
}

func port(addr string) int {
	n := 0
	fmt.Sscan(addr[strings.LastIndex(addr, ":")+1:], &n)
	return n
}

func TestPicking(t *testing.T) {
	f := setup(t)
	f.rows[0]["default"] = true
	for _, r := range f.rows[1:] {
		r["default"] = false
	}
	out, err := run(t, f, false, map[string]string{"ARG_TEXT": "hi"})
	if err != nil || strings.TrimSpace(out) != "phone: sent" {
		t.Errorf("default channels: %v %q", err, out)
	}
	if r := f.find(t, func(g got) bool { return g.Path == "/alerts" }); r.Header.Get("Title") != "UniDash" || r.Body != "hi" {
		t.Errorf("a message without a title: %+v", r)
	}
	out, err = run(t, f, false, map[string]string{"ARG_TEXT": "hi", "ARG_CHANNELS": "dc, nosuch"})
	if err != nil || len(lines(out)) != 2 {
		t.Errorf("named: %v %q", err, out)
	}
	has(t, out, "dc: sent")
	has(t, out, "nosuch: failed: no such channel")
	for _, bad := range []map[string]string{
		{"ARG_TEXT": "x", "ARG_SEVERITY": "bogus"}, {"ARG_TEXT": "x", "ARG_LINK": "javascript:alert(1)"}, {},
		{"ARG_TEXT": "x", "ARG_ACK": "https://x/a, b"}, {"ARG_TEXT": "x", "ARG_TO": "a b"},
	} {
		if _, err := run(t, f, false, bad); err == nil || err.(failure).code != 2 {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if n := len(f.all(func(g got) bool { return true })); n != 2 {
		t.Errorf("%d requests, not 2", n)
	}
	f.reset()
	out, err = run(t, f, true, nil)
	if err != nil || strings.Count(out, ": sent\n") != 11 {
		t.Errorf("test: %v\n%s", err, out)
	}
	if r := f.find(t, func(g got) bool { return g.Path == "/alerts" }); r.Header.Get("Title") != "UniDash test notification" {
		t.Errorf("test title: %v", r.Header)
	}
	out, err = run(t, f, true, map[string]string{"ARG_CHANNEL": "po"})
	if err != nil || strings.TrimSpace(out) != "po: sent" {
		t.Errorf("a test of one: %v %q", err, out)
	}
	f.rows = nil
	old := "phone: " + strings.Replace(f.http.URL, "http://", "ntfy+http://u:p%40ss@", 1) + "/old-topic"
	if out, err := run(t, f, false, map[string]string{"ARG_TEXT": "x", "SETTING_CHANNELS": old}); err != nil || strings.TrimSpace(out) != "phone: sent" {
		t.Errorf("before the old setting has moved, a send uses it: %v %q", err, out)
	}
	if r := f.find(t, func(g got) bool { return g.Path == "/old-topic" }); r.Header.Get("Authorization") != basic("u", "p@ss") {
		t.Errorf("the old setting's channel: %+v", r)
	}
	if _, err := run(t, f, false, map[string]string{"ARG_TEXT": "x"}); err == nil || !strings.Contains(err.Error(), "no channels yet") {
		t.Errorf("no channels: %v", err)
	}
}

func TestOnCall(t *testing.T) {
	f := setup(t)
	f.rows = []map[string]any{f.rows[0], f.rows[2], f.rows[3], f.rows[6], f.rows[10],
		{"id": "tgcb", "telegram": map[string]any{"token": "${tg_token}", "chat": "-100123", "callbacks": true}}}
	tok := "AbC-12_xyzAbC-12_xyzAbC-12_xyzAbC-1"
	ack, res, lk := "https://dash.example/api/oncall/ack/"+tok, "https://dash.example/api/oncall/resolve/"+tok, "https://dash.example/oncall/p/"+tok
	oc := func(ch, to string, more ...string) (string, error) {
		v := map[string]string{"ARG_TITLE": "Paged", "ARG_ACK": ack, "ARG_RESOLVE": res, "ARG_LINK": lk, "ARG_CHANNELS": ch, "ARG_TO": to}
		for i := 0; i+1 < len(more); i += 2 {
			v[more[i]] = more[i+1]
		}
		return run(t, f, false, v)
	}
	for _, c := range [][2]string{{"phone", "bob-topic"}, {"tg", "555"}, {"tgcb", "@team"}, {"mail", "z@y.org"}, {"po", "uPersonKey123"}} {
		if out, err := oc(c[0], c[1]); err != nil {
			t.Errorf("%s: %v %s", c[0], err, out)
		}
	}
	if out, _ := oc("dc", "someone"); strings.TrimSpace(out) != "dc: failed: a discord channel has no address of a person: give them a channel of their own" {
		t.Errorf("discord took an address: %s", out)
	}
	if out, err := oc("tg", `x"y`); err == nil {
		t.Errorf("a bad chat was sent: %s", out)
	}
	if _, err := oc("", "http://127.0.0.1/own"); err == nil || err.(failure).code != 2 {
		t.Errorf("own channels are off by default: %v", err)
	}
	own := strings.Replace(f.http.URL, "http://", "ntfy+http://", 1) + "/own-topic"
	if out, err := oc("", own, "SETTING_OWN", "yes"); err != nil || strings.TrimSpace(out) != "own: sent" {
		t.Errorf("own channel: %v %s", err, out)
	}
	r := f.find(t, func(g got) bool { return g.Path == "/bob-topic" })
	if r.Header.Get("Actions") != "http, Acknowledge, "+ack+", method=POST, clear=true; http, Resolve, "+res+", method=POST, clear=true" || r.Header.Get("Click") != lk {
		t.Errorf("ntfy buttons: %v", r.Header)
	}
	tg := f.all(func(g got) bool { return strings.HasSuffix(g.Path, "/sendMessage") })
	same(t, "telegram link", jsonOf(t, tg[0].Body)["reply_markup"], map[string]any{"inline_keyboard": []any{[]any{map[string]any{"text": "Acknowledge or resolve", "url": lk}}}})
	if jsonOf(t, tg[0].Body)["chat_id"] != "555" || jsonOf(t, tg[1].Body)["chat_id"] != "@team" {
		t.Errorf("telegram chats: %v", tg)
	}
	same(t, "telegram callbacks", jsonOf(t, tg[1].Body)["reply_markup"], map[string]any{"inline_keyboard": []any{[]any{
		map[string]any{"callback_data": "ack:" + tok, "text": "Acknowledge"}, map[string]any{"callback_data": "resolve:" + tok, "text": "Resolve"}}}})
	if m := f.oneMail(t); strings.Join(m.Rcpt, " ") != "<z@y.org>" {
		t.Errorf("mail to: %v", m.Rcpt)
	}
	if p := f.find(t, func(g got) bool { return g.Path == "/1/messages.json" }); jsonOf(t, p.Body)["user"] != "uPersonKey123" {
		t.Errorf("pushover user: %s", p.Body)
	}
	f.find(t, func(g got) bool { return g.Path == "/own-topic" })
	for _, sneaky := range []string{"/steal?t=${tg_token}", "/steal/${tg_token}", "/${tg_token}/x"} {
		u := strings.Replace(f.http.URL, "http://", "webhook+http://", 1) + sneaky
		if out, err := oc("", u, "SETTING_OWN", "yes"); err == nil || !strings.Contains(out, "there's no secret named tg_token") {
			t.Errorf("a channel of a person's own read a secret: %v %s", err, out)
		}
	}
	if n := len(f.all(func(g got) bool { return true })); n != 5 {
		t.Errorf("%d requests, not 5", n)
	}
}

func TestAttachments(t *testing.T) {
	f := setup(t)
	f.rows = []map[string]any{f.rows[0], f.rows[2], f.rows[3], f.rows[5], f.rows[6],
		{"id": "bot", "slack": map[string]any{"token": "${bot}", "channel": "C0123"}}}
	t.Setenv("SETTING_SECRETS", os.Getenv("SETTING_SECRETS")+"\nbot=xoxb-1-2-SeCrEt")
	files := "/api/reports/files/KEY1/power-2026-11-16.pdf\n/api/reports/files/KEY1/power-2026-11-16.png"
	out, err := run(t, f, false, map[string]string{"ARG_TITLE": "Report", "ARG_TEXT": "the week", "ARG_FILES": files})
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, c := range []string{"phone", "tg", "dc", "bot", "mail"} {
		has(t, out, c+": sent with 2 files")
	}
	has(t, out, "go: sent, with the link instead of 2 files")
	if strings.Contains(out, "SeCrEt") {
		t.Error("the bot token was printed")
	}
	if gets := f.all(func(g got) bool { return strings.HasPrefix(g.Path, "/api/reports/files/") }); len(gets) != 2 || gets[0].Header.Get("Authorization") != "" {
		t.Errorf("files fetched: %+v", gets)
	}
	puts := f.all(func(g got) bool { return g.Path == "/alerts" && g.Method == "PUT" })
	if len(puts) != 2 || puts[0].Header.Get("Filename")+puts[1].Header.Get("Filename") != "power-2026-11-16.pdfpower-2026-11-16.png" ||
		!strings.HasPrefix(puts[0].Body, "%PDF-1.7 fake power") {
		t.Errorf("ntfy files: %+v", puts)
	}
	docs := f.all(func(g got) bool { return strings.HasSuffix(g.Path, "/sendDocument") })
	if len(docs) != 2 || !strings.Contains(docs[0].Body, `name="document"; filename="power-2026-11-16.pdf"`) || !strings.Contains(docs[0].Body, "-100123") {
		t.Errorf("telegram files: %+v", docs)
	}
	dc := f.all(func(g got) bool {
		return g.Path == "/api/webhooks/111/tok-en" && strings.HasPrefix(g.Header.Get("Content-Type"), "multipart/form-data")
	})
	if len(dc) != 2 || !strings.Contains(dc[0].Body, `name="files[0]"`) || !strings.Contains(dc[0].Body, `name="payload_json"`) {
		t.Errorf("discord files: %+v", dc)
	}
	post := f.find(t, func(g got) bool { return g.Path == "/api/chat.postMessage" })
	if post.Header.Get("Authorization") != "Bearer xoxb-1-2-SeCrEt" || jsonOf(t, post.Body)["channel"] != "C0123" {
		t.Errorf("slack bot: %+v", post)
	}
	if n := len(f.all(func(g got) bool { return g.Path == "/api/files.getUploadURLExternal" })); n != 2 {
		t.Errorf("slack asked where %d times", n)
	}
	if ups := f.all(func(g got) bool { return g.Path == "/upload/v1/abc" }); len(ups) != 2 || !strings.Contains(ups[0].Body, "%PDF-1.7 fake") {
		t.Errorf("slack uploads: %+v", ups)
	}
	done := f.all(func(g got) bool { return g.Path == "/api/files.completeUploadExternal" })
	if len(done) != 2 || jsonOf(t, done[0].Body)["channel_id"] != "C0123" {
		t.Errorf("slack shares: %+v", done)
	}
	e, _ := mail.ReadMessage(strings.NewReader(f.oneMail(t).Data))
	typ, params, _ := mime.ParseMediaType(e.Header.Get("Content-Type"))
	if typ != "multipart/mixed" {
		t.Fatalf("email: %s", typ)
	}
	mr := multipart.NewReader(e.Body, params["boundary"])
	var names []string
	for p, err := mr.NextPart(); err == nil; p, err = mr.NextPart() {
		if p.FileName() != "" {
			names = append(names, p.FileName()+" "+p.Header.Get("Content-Type"))
			if b, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(readAll(p), "\r\n", "")); p.FileName() == "power-2026-11-16.pdf" && string(b) != "%PDF-1.7 fake power-2026-11-16.pdf" {
				t.Errorf("attachment: %q", b)
			}
		}
	}
	same(t, "attachments", names, []string{"power-2026-11-16.pdf application/pdf; name=\"power-2026-11-16.pdf\"", "power-2026-11-16.png image/png; name=\"power-2026-11-16.png\""})
	for _, bad := range []string{"/api/feeds/server/x", "/api/reports/files/KEY1/../x", "/api/reports/files/KEY1/.hidden"} {
		if _, err := run(t, f, false, map[string]string{"ARG_TITLE": "x", "ARG_FILES": bad}); err == nil || err.(failure).code != 2 {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestMail(t *testing.T) {
	f := setup(t)
	for _, c := range []struct{ name, addr, security string }{{"starttls", f.starttls, "starttls"}, {"tls", f.smtps, "tls"}} {
		f.reset()
		h, p, _ := strings.Cut(c.addr, ":")
		_ = h
		f.rows = []map[string]any{{"id": c.name, "email": map[string]any{"server": "127.0.0.1", "port": port(":" + p), "security": c.security,
			"user": "me@x.org", "password": "${mail_pw}"}}}
		if out, err := run(t, f, false, map[string]string{"ARG_TITLE": "plain title"}); err != nil {
			t.Errorf("%s: %v %s", c.name, err, out)
			continue
		}
		m := f.oneMail(t)
		if !m.TLS || m.Auth != "\x00me@x.org\x00p@ss:w/rd" || strings.Join(m.Rcpt, " ") != "<me@x.org>" || !strings.Contains(m.Data, "\r\nSubject: plain title\r\n") {
			t.Errorf("%s: %+v", c.name, m)
		}
	}
}

func TestMoveLines(t *testing.T) {
	old := `# a comment
phone: ntfy+http://u:p%40ss@127.0.0.1:18080/alerts
ntfy://ntfy.example/topic2
tg: telegram://123456:ABC-def_ghi@-100123?callbacks=1
dc: discord://111/tok-en
sl: slack://T0/B0/XYZ
bot: slack://xoxb-1-2@C0123
go: gotify+http://127.0.0.1:18080/gotify/AppTok3n
mail: smtp+plain://me%40x.org:p%40ss%3Aw%2Frd@127.0.0.1:18025/?to=a%40b.org,c@d.org
smtps://me%40gmail.com:abcdefghijklmnop@smtp.gmail.com
hook: webhook+http://hu:hp@127.0.0.1:18080/hook/path?k=v
mx: matrix+http://bot:syt_SeCrEt@127.0.0.1:18080/#room:example.org
po: pushover://uQiRzpo4DXghDmr9QzzfQu27cmVRsG@azGDORePK8gMaC0QOYAMyEEuzJnyUi
ntfy://ntfy.sh/second
oops: ftp://example.com
not a url`
	rows, kept := moveLines(old, "phone, mail")
	byID := map[string]map[string]any{}
	var ids []string
	for _, r := range rows {
		byID[r["id"].(string)] = r
		ids = append(ids, r["id"].(string))
	}
	same(t, "names", ids, []string{"phone", "ntfy", "tg", "dc", "sl", "bot", "go", "mail", "smtps", "hook", "mx", "po", "ntfy-14", "oops", "line-16"})
	same(t, "ntfy", byID["phone"], map[string]any{"default": true, "id": "phone", "name": "phone",
		"ntfy": map[string]any{"password": "${phone_password}", "server": "http://127.0.0.1:18080", "topic": "alerts", "user": "u"}})
	same(t, "a topic on a server of its own isn't secret", byID["ntfy"]["ntfy"], map[string]any{"server": "https://ntfy.example", "topic": "topic2"})
	same(t, "an open topic on ntfy.sh is secret", byID["ntfy-14"]["ntfy"], map[string]any{"server": "https://ntfy.sh", "topic": "${ntfy-14_topic}"})
	same(t, "telegram", byID["tg"]["telegram"], map[string]any{"callbacks": true, "chat": "-100123", "token": "${tg_token}"})
	same(t, "email", byID["mail"]["email"], map[string]any{"password": "${mail_password}", "port": 18025, "security": "none",
		"server": "127.0.0.1", "to": "a@b.org,c@d.org", "user": "me@x.org"})
	same(t, "gmail", byID["smtps"]["email"], map[string]any{"password": "${smtps_password}", "security": "tls", "server": "smtp.gmail.com", "user": "me@gmail.com"})
	same(t, "matrix", byID["mx"]["matrix"], map[string]any{"room": "#room:example.org", "server": "http://127.0.0.1:18080", "token": "${mx_token}"})
	if byID["dc"]["default"] != false || byID["mail"]["default"] != true {
		t.Error("default channels")
	}
	same(t, "kept", kept, map[string]string{"phone_password": "p@ss", "tg_token": "123456:ABC-def_ghi",
		"dc_webhook": "https://discord.com/api/webhooks/111/tok-en", "sl_webhook": "https://hooks.slack.com/services/T0/B0/XYZ", "bot_token": "xoxb-1-2",
		"go_token": "AppTok3n", "mail_password": "p@ss:w/rd", "smtps_password": "abcdefghijklmnop", "hook_url": "http://127.0.0.1:18080/hook/path?k=v",
		"hook_password": "hp", "mx_token": "syt_SeCrEt", "po_token": "azGDORePK8gMaC0QOYAMyEEuzJnyUi", "ntfy-14_topic": "second",
		"oops_line": "oops: ftp://example.com", "line-16_line": "not a url"})
	if n := byID["oops"]["note"].(string); !strings.Contains(n, "unknown channel type: ftp") || !strings.Contains(n, "oops_line") {
		t.Errorf("a line it can't read: %q", n)
	}
	// Every row it made works, with the secrets it kept.
	entries := load(rows, readSecrets("", kept))
	for _, e := range entries {
		if (e.err != nil) != (e.ID == "oops" || e.ID == "line-16") {
			t.Errorf("%s: %v", e.ID, e.err)
		}
	}
	all, _ := moveLines(old, "")
	for _, r := range all {
		if r["default"] != true {
			t.Errorf("%s: without Default channels, every channel takes messages that name none", r["id"])
		}
	}
}

func TestQencode(t *testing.T) {
	if q := qencode("plain ASCII"); q != "plain ASCII" {
		t.Error(q)
	}
	s := "🚨 " + title
	q := qencode(s)
	for _, l := range strings.Split(q, "\n ") {
		if len("Subject: "+l) > 78 {
			t.Errorf("too long: %q", l)
		}
	}
	if d, err := new(mime.WordDecoder).DecodeHeader(strings.ReplaceAll(q, "\n ", " ")); err != nil || d != s {
		t.Errorf("%q: %v", d, err)
	}
}

func TestStatusView(t *testing.T) {
	f := setup(t)
	f.rows = append(f.rows[:2], map[string]any{"id": "bad", "telegram": map[string]any{"token": "123:literal", "chat": "5"}})
	dir := os.Getenv("UNIDASH_STATE")
	os.WriteFile(filepath.Join(dir, "last.json"), []byte(`{"time":"2026-11-14T10:00:00Z","title":"Old","results":[{"channel":"phone","ok":true,"detail":"sent"}]}`), 0o600)
	t.Setenv("UNIDASH_URL", f.http.URL)
	record(dir, sentItem{Time: now(), Title: "New", Severity: "warning", Results: []result{{"phone", true, "sent"}, {"ntfy", false, "HTTP 500: x"}}})
	keep(dir, map[string]string{"old_token": "x"})
	v := buildView(t.Context(), newAPI(), dir)
	b, _ := json.Marshal(v)
	for _, want := range []string{`"name":"bad","kind":"telegram","where":"Telegram · chat 5","default":true,"state":"new","detail":"nothing sent yet"`,
		`"name":"ntfy","kind":"ntfy","where":"ntfy · 127.0.0.1:` + port0(f.https.URL) + `/topic2","default":true,"state":"failed","detail":"HTTP 500: x"`,
		`"name":"phone"`, `"state":"sent"`, `"counts":{"channels":3,"sent":1,"failed":1}`,
		`"summary":"phone: sent · ntfy: failed: HTTP 500: x"`, `"state":"partly"`, `"title":"Old"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	if len(v.Recent) != 2 || len(v.Failures) != 1 || v.Last.Title != "New" {
		t.Errorf("recent: %+v", v.Recent)
	}
	if strings.Contains(string(b), "p@ss") || strings.Contains(string(b), "AppTok3n") || strings.Contains(string(b), "123:literal") {
		t.Errorf("a secret in the view: %s", b)
	}
	if kept := readKept(dir); kept["bad_token"] != "123:literal" || kept["old_token"] != "" {
		t.Errorf("the pasted token is kept and a secret no row names is forgotten: %v", kept)
	}
}

func port0(u string) string { return u[strings.LastIndex(u, ":")+1:] }
