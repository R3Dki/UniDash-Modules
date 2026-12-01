package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fake servers on 127.0.0.1 for every channel type: HTTP and HTTPS (with the services' fixed addresses pointed at
// them), SMTP with and without TLS, and UniDash's API with the channels' rows. They record what they get.

type got struct {
	Method, Path string // the path as sent, with its query
	TLS          bool
	Header       http.Header
	Body         string
}

type gotMail struct {
	Auth, From, Data string
	Rcpt             []string
	TLS              bool
	MaxLine          int
	CRLF             bool
}

type fakes struct {
	http, https *httptest.Server
	smtp        string // host:port, plain with AUTH and no STARTTLS
	starttls    string // with STARTTLS
	smtps       string // TLS from the start
	rows        []map[string]any
	mu          sync.Mutex
	reqs        []got
	puts        []got // the module's writes of its rows
	mails       []gotMail
}

func newFakes(t *testing.T) *fakes {
	f := &fakes{}
	h := http.HandlerFunc(f.serve)
	f.http, f.https = httptest.NewServer(h), httptest.NewUnstartedServer(h)
	f.https.Config.ErrorLog = log.New(io.Discard, "", 0) // handshakes cut short as the test ends
	f.https.TLS = &tls.Config{Certificates: []tls.Certificate{serviceCert(t)}}
	f.https.StartTLS()
	https := f.https.Listener.Addr().String()
	dialAddr = func(addr string) string { // the services' own hosts reach the fake too
		if strings.HasSuffix(addr, ":443") {
			return https
		}
		return addr
	}
	t.Cleanup(func() { dialAddr = func(addr string) string { return addr } })
	t.Cleanup(f.http.Close)
	t.Cleanup(f.https.Close)
	pool := x509.NewCertPool()
	pool.AddCert(f.https.Certificate())
	roots = pool
	telegramAPI, slackAPI, pushoverAPI = f.https.URL, f.https.URL+"/api", f.https.URL
	t.Cleanup(func() {
		roots, telegramAPI, slackAPI, pushoverAPI = nil, "https://api.telegram.org", "https://slack.com/api", "https://api.pushover.net"
	})
	conf := &tls.Config{Certificates: f.https.TLS.Certificates}
	f.smtp = f.listen(t, nil, false)
	f.starttls = f.listen(t, conf, false)
	f.smtps = f.listen(t, conf, true)
	return f
}

func (f *fakes) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	if !strings.HasPrefix(r.URL.Path, "/api/feeds/self/notify/records/channels") {
		f.reqs = append(f.reqs, got{r.Method, r.RequestURI, r.TLS != nil, r.Header.Clone(), string(body)})
	}
	rows := f.rows
	f.mu.Unlock()
	p := r.URL.Path
	if key, ok := strings.CutPrefix(p, "/api/feeds/self/notify/records/channels/"); ok && r.Method == "PUT" {
		var cols map[string]any
		json.Unmarshal(body, &cols)
		f.mu.Lock()
		f.puts = append(f.puts, got{r.Method, r.RequestURI, false, r.Header.Clone(), string(body)})
		for _, row := range f.rows {
			if row["id"] == key {
				for k, v := range cols {
					row[k] = v
				}
			}
		}
		f.mu.Unlock()
		io.WriteString(w, "{}")
		return
	}
	switch {
	case p == "/api/feeds/self/notify/records/channels":
		if rows == nil {
			rows = []map[string]any{}
		}
		b, _ := json.Marshal(map[string]any{"rows": rows, "next": nil})
		var back any // as numbers come from JSON
		json.Unmarshal(b, &back)
		json.NewEncoder(w).Encode(back)
	case strings.Contains(p, "/fail401/"):
		w.WriteHeader(401)
		io.WriteString(w, "no access to "+r.RequestURI)
	case strings.Contains(p, "/fail503/"):
		w.WriteHeader(503)
	case strings.Contains(r.RequestURI, "/directory/room/"):
		io.WriteString(w, `{"room_id": "!resolved:example.org", "servers": ["example.org"]}`)
	case strings.HasPrefix(p, "/api/webhooks/"):
		w.WriteHeader(204)
	case strings.HasPrefix(p, "/api/reports/files/"):
		io.WriteString(w, "%PDF-1.7 fake "+p[strings.LastIndex(p, "/")+1:])
	case strings.HasSuffix(p, "files.getUploadURLExternal"):
		io.WriteString(w, `{"ok":true,"upload_url":"`+f.https.URL+`/upload/v1/abc","file_id":"F123"}`)
	case strings.HasSuffix(p, "/badslack/chat.postMessage"):
		io.WriteString(w, `{"ok":false,"error":"not_in_channel"}`)
	default:
		io.WriteString(w, `{"ok":true}`)
	}
}

func (f *fakes) find(t *testing.T, pred func(g got) bool) got {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var m []got
	for _, g := range f.reqs {
		if pred(g) {
			m = append(m, g)
		}
	}
	if len(m) != 1 {
		t.Fatalf("%d requests match, not 1: %+v", len(m), m)
	}
	return m[0]
}

func (f *fakes) all(pred func(g got) bool) (out []got) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.reqs {
		if pred(g) {
			out = append(out, g)
		}
	}
	return out
}

func (f *fakes) reset() {
	f.mu.Lock()
	f.reqs, f.mails, f.puts = nil, nil, nil
	f.mu.Unlock()
}

// listen starts an SMTP server: with conf and not implicit, one offering STARTTLS; implicit, TLS from the start.
func (f *fakes) listen(t *testing.T, conf *tls.Config, implicit bool) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if implicit {
		ln = tls.NewListener(ln, conf)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.smtpSession(c, conf, implicit)
		}
	}()
	return ln.Addr().String()
}

func (f *fakes) smtpSession(c net.Conn, conf *tls.Config, secure bool) {
	defer c.Close()
	m := gotMail{TLS: secure}
	rd := bufio.NewReader(c)
	say := func(s string) { io.WriteString(c, s+"\r\n") }
	line := func() (string, bool) {
		l, err := rd.ReadString('\n')
		return strings.TrimRight(l, "\r\n"), err == nil
	}
	say("220 fake ESMTP")
	for {
		cmd, ok := line()
		if !ok {
			return
		}
		u := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(u, "EHLO"):
			if conf != nil && !m.TLS {
				say("250-fake\r\n250-STARTTLS\r\n250-AUTH PLAIN LOGIN\r\n250 8BITMIME")
			} else {
				say("250-fake\r\n250-AUTH PLAIN LOGIN\r\n250 8BITMIME")
			}
		case u == "STARTTLS" && conf != nil:
			say("220 go ahead")
			tc := tls.Server(c, conf)
			if tc.Handshake() != nil {
				return
			}
			c, rd, m.TLS = tc, bufio.NewReader(tc), true
		case strings.HasPrefix(u, "AUTH PLAIN"):
			parts := strings.Fields(cmd)
			if len(parts) < 3 {
				say("334 ")
				l, _ := line()
				parts = append(parts, l)
			}
			b, _ := base64.StdEncoding.DecodeString(parts[2])
			m.Auth = string(b)
			say("235 ok")
		case strings.HasPrefix(u, "MAIL FROM:"):
			m.From = cmd[10:]
			say("250 ok")
		case strings.HasPrefix(u, "RCPT TO:"):
			m.Rcpt = append(m.Rcpt, cmd[8:])
			say("250 ok")
		case u == "DATA":
			say("354 go")
			var data strings.Builder
			m.CRLF = true
			for {
				l, err := rd.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				m.CRLF = m.CRLF && strings.HasSuffix(l, "\r\n") && !strings.ContainsAny(l[:len(l)-2], "\r\n")
				m.MaxLine = max(m.MaxLine, len(l)-2)
				if strings.HasPrefix(l, "..") {
					l = l[1:]
				}
				data.WriteString(l)
			}
			m.Data = data.String()
			say("250 queued")
		case u == "QUIT":
			say("221 bye")
			f.mu.Lock()
			f.mails = append(f.mails, m)
			f.mu.Unlock()
			return
		default:
			say("502 no")
		}
	}
}

func (f *fakes) oneMail(t *testing.T) gotMail {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.mails) != 1 {
		t.Fatalf("%d emails, not 1", len(f.mails))
	}
	return f.mails[0]
}

// serviceCert is a certificate for the services' own hosts and 127.0.0.1, so a Discord URL can reach the fake.
func serviceCert(t *testing.T) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"discord.com", "discordapp.com", "hooks.slack.com", "ntfy.sh", "api.telegram.org", "example.com"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
