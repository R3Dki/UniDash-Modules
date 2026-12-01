package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const sendTimeout = 50 * time.Second // a send's whole run, within the minute UniDash gives an action

var (
	fileKeyRe  = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	fileNameRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
)

// failure is a send that can't start: what's wrong, and the exit code (2 for bad arguments).
type failure struct {
	code int
	msg  string
}

func (f failure) Error() string { return f.msg }

func refuse(format string, a ...any) failure { return failure{2, fmt.Sprintf(format, a...)} }

// target is a channel a send goes to, or why it can't.
type target struct {
	name string
	ch   *channel
	err  error
}

// send is the send action (test: the test action): it delivers the message to the channels picked, side by side,
// and writes a line for each, "phone: sent" or "mail: failed: …". It fails when none took it.
func send(out io.Writer, test bool) error {
	env := os.Getenv
	m := &message{Title: env("ARG_TITLE"), Text: env("ARG_TEXT"), Severity: env("ARG_SEVERITY"), Link: env("ARG_LINK"),
		Ack: env("ARG_ACK"), Resolve: env("ARG_RESOLVE"), time: time.Now()}
	to, names := env("ARG_TO"), env("ARG_CHANNELS")
	if test {
		m = &message{Title: "UniDash test notification", Text: "If you can read this, this channel works.", Severity: "info", time: m.time}
		to, names = "", env("ARG_CHANNEL")
	}
	if err := m.check(to); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	dir := os.Getenv("UNIDASH_STATE")
	want := strings.FieldsFunc(names, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	var targets []target
	if strings.Contains(to, "://") { // a channel of the person's own: only that one, if this source allows it
		if env("SETTING_OWN") != "yes" {
			return refuse("this source doesn't send to people's own channels: its Own channels setting is off")
		}
		kind, f, err := fromURL(to)
		var c *channel
		if err == nil {
			c, err = build("own", kind, f, func(string) (string, bool) { return "", false })
		}
		targets, want, to = []target{{"own", c, err}}, nil, ""
	} else {
		entries, _, _, _, err := current(ctx, newAPI(), dir)
		if err != nil {
			return failure{1, err.Error()}
		}
		if len(entries) == 0 && len(want) == 0 {
			return failure{1, "no channels yet: add them in this source's widget"}
		}
		for _, e := range entries {
			if len(want) > 0 && slices.Contains(want, e.Name) || len(want) == 0 && (test || e.Default) {
				targets = append(targets, target{e.Name, e.ch, e.err})
			}
		}
		if len(targets) == 0 && len(want) == 0 {
			return failure{1, "none of the channels takes messages that name no channel: name some, or switch that on for one"}
		}
	}
	if list := env("ARG_FILES"); list != "" && !test {
		tmp, err := os.MkdirTemp("", "notify-files-")
		if err != nil {
			return failure{1, err.Error()}
		}
		defer os.RemoveAll(tmp)
		if m.Files, err = fetch(ctx, list, tmp); err != nil {
			return err
		}
	}

	results := make([]result, len(targets))
	s := newSender()
	var wg sync.WaitGroup
	for i, t := range targets {
		results[i] = result{Channel: t.name}
		wg.Go(func() {
			detail, err := "", t.err
			if err == nil && to != "" {
				err = t.ch.address(to)
			}
			if err == nil {
				detail, err = s.deliver(ctx, t.ch, m)
			}
			if err != nil {
				msg := err.Error()
				if t.ch != nil {
					msg = redact(msg, t.ch.secrets)
				}
				detail = "failed: " + msg
			}
			results[i].OK, results[i].Detail = err == nil, detail
		})
	}
	wg.Wait()
	for _, w := range want {
		if !slices.ContainsFunc(targets, func(t target) bool { return t.name == w }) {
			results = append(results, result{Channel: w, Detail: "failed: no such channel"})
		}
	}
	ok := 0
	for i, r := range results {
		fmt.Fprintf(out, "%s: %s\n", r.Channel, r.Detail)
		if r.OK {
			ok++
		}
		results[i].Detail = strings.TrimPrefix(r.Detail, "failed: ")
	}
	if err := record(dir, sentItem{Time: m.time.UTC().Format(time.RFC3339), Title: m.Title, Severity: m.Severity, Test: test, Results: results}); err != nil {
		fmt.Fprintf(os.Stderr, "couldn't keep the results: %v\n", err)
	}
	if ok == 0 {
		return failure{1, ""}
	}
	return nil
}

// check refuses what can't be sent, and anything that could add headers or buttons of its own.
func (m *message) check(to string) error {
	if m.Title == "" && m.Text == "" {
		return refuse("nothing to send: give a title or a text")
	}
	m.Title = cmpOr(m.Title, "UniDash")
	switch m.Severity {
	case "":
		m.Severity = "info"
	case "info", "warning", "critical":
	default:
		return refuse("severity must be info, warning or critical")
	}
	if m.Link != "" {
		if !strings.HasPrefix(m.Link, "http://") && !strings.HasPrefix(m.Link, "https://") {
			return refuse("the link must start with http:// or https://")
		}
		if strings.ContainsFunc(m.Link, func(r rune) bool { return r <= ' ' || r == 127 }) {
			return refuse("the link can't have spaces")
		}
	}
	m.Resolve = cmpOr(m.Resolve, m.Ack)
	for _, u := range []string{m.Ack, m.Resolve} {
		if u == "" {
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return refuse("the acknowledge and resolve links must start with http:// or https://")
		}
		if strings.ContainsFunc(u, func(r rune) bool { return r <= ' ' || r == 127 || strings.ContainsRune(`,;"'\`, r) }) {
			return refuse("the acknowledge and resolve links can't have spaces, commas or quotes")
		}
	}
	if strings.ContainsFunc(to, func(r rune) bool { return r <= ' ' || r == 127 }) {
		return refuse("the address can't have spaces")
	}
	return nil
}

// current reads the channels: the table's rows, with secrets pasted into them kept out of sight first, or the old
// Channels setting's lines until they've moved. problem says why a pasted secret couldn't be kept apart.
func current(ctx context.Context, a *api, dir string) (entries []*entry, sec *secrets, rows []map[string]any, problem string, err error) {
	if rows, err = a.channels(ctx); err != nil {
		return nil, nil, nil, "", fmt.Errorf("couldn't read the channels: %v", err)
	}
	if err := stash(ctx, a, dir, rows); err != nil {
		problem = "Couldn't keep a secret pasted into a channel out of its record: " + err.Error() + "."
	}
	kept := readKept(dir)
	if old := os.Getenv("SETTING_CHANNELS"); len(rows) == 0 && old != "" {
		var more map[string]string
		rows, more = moveLines(old, os.Getenv("SETTING_DEFAULT"))
		for k, v := range more {
			kept[k] = v
		}
	}
	sec = readSecrets(os.Getenv("SETTING_SECRETS"), kept)
	return load(rows, sec), sec, rows, problem, nil
}

// fetch gets the files to attach (one path per line) from UniDash: its reports' files, up to 25 MB each.
func fetch(ctx context.Context, list, dir string) ([]string, error) {
	var out []string
	client := &http.Client{Timeout: 20 * time.Second} // UniDash itself: not an outbound address
	for _, f := range strings.Split(list, "\n") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		key, name, _ := strings.Cut(strings.TrimPrefix(f, "/api/reports/files/"), "/")
		if !strings.HasPrefix(f, "/api/reports/files/") || !fileKeyRe.MatchString(key) {
			return nil, refuse("files are UniDash's report files, like /api/reports/files/<key>/report.pdf")
		}
		if !fileNameRe.MatchString(name) {
			return nil, refuse("a file's name is letters, digits, ., - and _")
		}
		if err := get(ctx, client, os.Getenv("UNIDASH_URL")+f, filepath.Join(dir, name)); err != nil {
			return nil, failure{1, fmt.Sprintf("couldn't get %s from UniDash: %v", name, err)}
		}
		out = append(out, filepath.Join(dir, name))
	}
	return out, nil
}

func get(ctx context.Context, client *http.Client, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return plainErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const max = 25 << 20
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, max+1))
	if err == nil && n > max {
		err = fmt.Errorf("it's over 25 MB")
	}
	return cmpErr(err, f.Close())
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// redact replaces the channel's secrets in a text with ***.
func redact(s string, secrets []string) string {
	secrets = slices.Clone(secrets)
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) }) // a URL before the token in it
	for _, x := range secrets {
		if len(x) > 3 {
			s = strings.ReplaceAll(s, x, "***")
		}
	}
	return s
}
