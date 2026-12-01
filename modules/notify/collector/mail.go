package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const mailTimeout = 40 * time.Second // the whole conversation with the mail server, attachments included

// mail sends the message as an email. starttls refuses a server that doesn't offer STARTTLS rather than send
// anything, the password above all, in the clear; tls is TLS from the start; none is for a relay on your own network.
func (s *sender) mail(ctx context.Context, c *channel, m *message) (string, error) {
	port := c.Port
	if port == 0 {
		port = map[string]int{"starttls": 587, "tls": 465, "none": 25}[c.Security]
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	conf := &tls.Config{ServerName: c.Host, RootCAs: roots}
	conn, err := dialMail(ctx, net.JoinHostPort(c.Host, strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	}
	if c.Security == "tls" {
		tc := tls.Client(conn, conf)
		if err := tc.HandshakeContext(ctx); err != nil {
			return "", err
		}
		conn = tc
	}
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	if err := cl.Hello("localhost"); err != nil {
		return "", err
	}
	if c.Security == "starttls" {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return "", errors.New("the server doesn't offer STARTTLS, so nothing was sent: use TLS, or no encryption on your own network")
		}
		if err := cl.StartTLS(conf); err != nil {
			return "", err
		}
	}
	if c.User != "" || c.Password != "" {
		_, mechs := cl.Extension("AUTH")
		var a smtp.Auth
		switch have := strings.Fields(strings.ToUpper(mechs)); {
		case slices.Contains(have, "PLAIN"):
			a = loginAuth{c.User, c.Password, "PLAIN"}
		case slices.Contains(have, "LOGIN"):
			a = loginAuth{c.User, c.Password, "LOGIN"}
		default:
			return "", errors.New("the server doesn't take a login by PLAIN or LOGIN here")
		}
		if err := cl.Auth(a); err != nil {
			return "", err
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return "", err
	}
	for _, to := range c.To {
		if err := cl.Rcpt(to); err != nil {
			return "", err
		}
	}
	w, err := cl.Data()
	if err != nil {
		return "", err
	}
	if err := writeMail(w, c, m); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	cl.Quit()
	if len(m.Files) > 0 {
		return "sent with " + files(len(m.Files)), nil
	}
	return "sent", nil
}

// dialMail connects to the mail server, trying once more after a moment if it couldn't.
func dialMail(ctx context.Context, addr string) (net.Conn, error) {
	d := outboundDialer()
	d.Timeout = 10 * time.Second
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(retryAfter):
			conn, err = d.DialContext(ctx, "tcp", addr)
		}
	}
	return conn, err
}

// loginAuth logs in with PLAIN or LOGIN. Unlike net/smtp's PlainAuth it also does without TLS, which only "none"
// asks for: the user chose a relay on their own network.
type loginAuth struct{ user, pass, mech string }

func (a loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	if a.mech == "PLAIN" {
		return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if strings.Contains(strings.ToLower(string(from)), "user") {
		return []byte(a.user), nil
	}
	return []byte(a.pass), nil
}

// writeMail writes the email with LF line ends: net/smtp's writer makes them CRLF and doubles the dots at the start
// of lines. Text in UTF-8, the subject RFC 2047 encoded when it isn't plain ASCII, attachments in base64.
func writeMail(w io.Writer, c *channel, m *message) error {
	_, _, _, _, mark := m.prio()
	var b strings.Builder
	fmt.Fprintf(&b, "From: UniDash <%s>\nTo: %s\nSubject: %s\n", c.From, strings.Join(c.To, ", "), qencode(mark+m.Title))
	fmt.Fprintf(&b, "Date: %s\nMIME-Version: 1.0\n", m.time.UTC().Format("Mon, 02 Jan 2006 15:04:05 +0000"))
	bound := fmt.Sprintf("unidash-%d-%d", os.Getpid(), m.time.UnixNano())
	if len(m.Files) > 0 {
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"%s\"\n\n--%s\n", bound, bound)
	}
	b.WriteString("Content-Type: text/plain; charset=utf-8\nContent-Transfer-Encoding: 8bit\n\n")
	text := m.body()
	if m.Link != "" {
		text += "\n\n" + m.Link
	}
	b.WriteString(wrap(strings.ReplaceAll(text, "\r", "")))
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	for _, f := range m.Files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		name := filepath.Base(f)
		fmt.Fprintf(w, "\n--%s\nContent-Type: %s; name=\"%s\"\nContent-Disposition: attachment; filename=\"%s\"\nContent-Transfer-Encoding: base64\n\n",
			bound, mimeType(f), name, name)
		enc := base64.StdEncoding.EncodeToString(data)
		for len(enc) > 76 {
			io.WriteString(w, enc[:76]+"\n")
			enc = enc[76:]
		}
		io.WriteString(w, enc+"\n")
	}
	if len(m.Files) > 0 {
		fmt.Fprintf(w, "\n--%s--\n", bound)
	}
	return nil
}

// wrap breaks lines longer than SMTP's 998 bytes on whole characters. A line starting with a dot gets one byte
// less: it's doubled on the way.
func wrap(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(s, "\n") {
		for {
			lim := 998
			if strings.HasPrefix(l, ".") {
				lim = 997
			}
			if len(l) <= lim {
				break
			}
			p := lim
			for p > 1 && !utf8.RuneStart(l[p]) {
				p--
			}
			b.WriteString(l[:p] + "\n")
			l = l[p:]
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}

// qencode makes s a mail header's value: as it is when it's short printable ASCII, else RFC 2047 =?UTF-8?Q?…?= words
// on folded lines, each ending on a whole character.
func qencode(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	plain := len(s) <= 70 && !strings.Contains(s, "=?")
	for i := 0; i < len(s) && plain; i++ {
		plain = s[i] >= 32 && s[i] < 127
	}
	if plain {
		return s
	}
	var words []string
	var w strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if w.Len() >= 45 && utf8.RuneStart(c) {
			words = append(words, "=?UTF-8?Q?"+w.String()+"?=")
			w.Reset()
		}
		switch {
		case 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("!*+/-", c) >= 0:
			w.WriteByte(c)
		case c == ' ':
			w.WriteByte('_')
		default:
			fmt.Fprintf(&w, "=%02X", c)
		}
	}
	return strings.Join(append(words, "=?UTF-8?Q?"+w.String()+"?="), "\n ")
}
