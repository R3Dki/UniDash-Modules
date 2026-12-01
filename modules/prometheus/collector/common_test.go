package main

// The same in the prometheus, influxdb and jsonapi modules: what they share.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func TestNumber(t *testing.T) {
	for in, want := range map[any]any{"17": 17.0, " 2.5 ": 2.5, "-3e2": -300.0, true: 1.0, 4.0: 4.0, json.Number("8"): 8.0,
		"007": nil, "NaN": nil, "+Inf": nil, "1e999": nil, "x": nil, nil: nil} {
		n, ok := number(in)
		var got any
		if ok {
			got = n
		}
		eq(t, fmt.Sprintf("number(%#v)", in), got, want)
	}
}

func TestNanos(t *testing.T) {
	for in, want := range map[any]int64{1700000000.0: 1700000000e9, 1700000000.25: 1700000000250000000, "1700000030000": 1700000030e9,
		1700000030000000.0: 1700000030e9, "1700000030123456789": 1700000030123456789, "2023-11-14T22:13:20Z": 1700000000e9,
		"2023-11-14T22:13:20.5Z": 1700000000500000000, "2023-11-14 23:13:20+01:00": 1700000000e9, "2023-11-14T17:43:20-0430": 1700000000e9,
		"2023-11-14": 1699920000e9} {
		got, ok := nanos(in)
		if !ok || got != want {
			t.Errorf("nanos(%#v) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, in := range []any{"yesterday", true, nil, "2023-13"} {
		if _, ok := nanos(in); ok {
			t.Errorf("nanos(%#v) read a time", in)
		}
	}
}

func TestShow(t *testing.T) {
	for _, c := range []struct {
		v    any
		unit string
		want string
	}{{0.42, "", "0.42"}, {21.5, "°C", "21.5°C"}, {1234.5678, "", "1,235"}, {7.0, "%", "7%"}, {0.000123, "", "0.0001"},
		{-1234567.0, "req/s", "-1,234,567 req/s"}, {1.5 * (1 << 30), "B", "1.5 GB"}, {512.0, "B", "512 B"}, {"ok", "", "ok"}, {1e22, "", "10000000000000000000000"}} {
		eq(t, fmt.Sprintf("show(%v, %q)", c.v, c.unit), show(c.v, c.unit), c.want)
	}
}

func TestLevel(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		v         any
		warn, bad *float64
		want      string
	}{{50.0, nil, nil, "plain"}, {50.0, f(80), f(95), "good"}, {85.0, f(80), f(95), "warn"}, {95.0, f(80), f(95), "bad"},
		{20.0, f(30), f(15), "warn"}, {10.0, f(30), f(15), "bad"}, {90.0, nil, f(80), "bad"}, {"up", f(1), nil, "plain"}} {
		eq(t, fmt.Sprintf("level(%v)", c.v), level(c.v, c.warn, c.bad), c.want)
	}
}

func TestWindow(t *testing.T) {
	now := time.Unix(1700003600, 0)
	from, to, step, err := window(now)
	eq(t, "the last hour in 300 steps", []any{from, to, step, err}, []any{1700000000.0, 1700003600.0, 12.0, error(nil)})
	for env, want := range map[string]string{"200 100 0": "from must be before to", "0 1700000000 1": "that is over 11,000 steps: give a larger step",
		"x 1 1": "from must be a number of seconds", "1 2 -1": "step must be a number of seconds"} {
		f := strings.Fields(env)
		t.Setenv("ARG_FROM", f[0])
		t.Setenv("ARG_TO", f[1])
		t.Setenv("ARG_STEP", f[2])
		if _, _, _, err := window(now); err == nil || err.Error() != want {
			t.Errorf("window %s: %v, want %q", env, err, want)
		}
	}
}

func TestInterval(t *testing.T) {
	for in, want := range map[string]int{"": 60, "30": 30, "1": 5, "999999": 86400} {
		got, err := interval(in)
		eq(t, "interval "+in, []any{got, err}, []any{want, error(nil)})
	}
	if _, err := interval("soon"); err == nil || !strings.Contains(err.Error(), "whole number") {
		t.Errorf("interval(soon): %v", err)
	}
}

func TestImported(t *testing.T) {
	rows := imported("# a comment\ncpu: up\n\n#  off: down \nno colon here\n# no: \nb.c-d: x:y")
	eq(t, "ids", []any{rows[0]["id"], rows[1]["id"], rows[2]["id"], rows[3]["id"]}, []any{prefix + "001", prefix + "002", prefix + "003", prefix + "004"})
	eq(t, "count", len(rows), 4)
	eq(t, "on and off", []any{rows[0]["enabled"], rows[1]["enabled"], rows[2]["enabled"], rows[3]["enabled"]}, []any{true, false, true, true})
	eq(t, "names, without dots", []any{rows[0]["name"], rows[1]["name"], rows[2]["name"], rows[3]["name"]}, []any{"cpu", "off", thing + "3", "b_c-d"})
	eq(t, "a line that doesn't read is kept whole", asQuery(rows[2]).Text, "no colon here")
	if imported("  \n# only a comment\n") != nil {
		t.Error("a setting of comments gave rows")
	}
}

func TestOutbound(t *testing.T) {
	defer func(r bool) { restricted = r }(restricted)
	restricted = true
	for _, a := range []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "fd00:ec2::254", "::ffff:127.0.0.1"} {
		if outbound(netip.MustParseAddr(a)) == nil {
			t.Errorf("%s was allowed", a)
		}
	}
	if err := outbound(netip.MustParseAddr("192.0.2.10")); err != nil {
		t.Errorf("a private address was refused: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if _, err := ask(context.Background(), "GET", srv.URL, nil, nil); err == nil || !strings.Contains(err.Error(), "internal to the server") {
		t.Errorf("asked loopback: %v", err)
	}
	restricted = false
	if _, err := ask(context.Background(), "GET", srv.URL, nil, nil); err != nil {
		t.Errorf("without the restriction: %v", err)
	}
}

func TestRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stolen" {
			t.Error("followed the redirect")
		}
		http.Redirect(w, r, "/stolen", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := ask(context.Background(), "GET", srv.URL, nil, map[string]string{"Authorization": "Bearer x"}); err == nil || !strings.Contains(err.Error(), "HTTP 302: it redirects to /stolen; set that URL instead") {
		t.Errorf("redirect: %v", err)
	}
}

// fakeUniDash is the source's own feed: its table's rows, the moved setting, and a stream that says when the rows
// change.
type fakeUniDash struct {
	mu      sync.Mutex
	rows    map[string]map[string]any
	dropped []string
	notify  chan struct{}
}

func (f *fakeUniDash) serve(t *testing.T) *httptest.Server {
	f.notify = make(chan struct{}, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/feeds/self/"+module+"/records/"+table, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var keys []string
		for k := range f.rows {
			keys = append(keys, k)
		}
		var out []map[string]any
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, f.rows[k])
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": out, "next": nil})
	})
	mux.HandleFunc("POST /api/feeds/self/"+module+"/records/"+table, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Upsert []map[string]any }
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		for _, row := range in.Upsert {
			f.rows[row["id"].(string)] = row
		}
		f.mu.Unlock()
		f.notify <- struct{}{}
		fmt.Fprint(w, `{"upserted":1}`)
	})
	mux.HandleFunc("DELETE /api/feeds/self/"+module+"/settings/{key}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.dropped = append(f.dropped, r.PathValue("key"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("feeds") != "self/"+module || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("stream: %s %s", r.URL, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"f":"server/x","m":"`+module+`","d":{"line":"says \"records\" in a line"}}`)
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-f.notify:
				fmt.Fprintf(w, "{\"f\":\"server/x\",\"m\":%q,\"records\":%q}\n", module, table)
				w.(http.Flusher).Flush()
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// lockedLines collects what run prints.
type lockedLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// statuses are the last message of every poll printed so far.
func (l *lockedLines) statuses() []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(l.buf.Bytes()))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil && m["connected"] != nil {
			out = append(out, m)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited for %s", what)
}

// TestRun: the old setting moves into the table once, the queries are read from there, and a change to the table is
// polled at once, without starting again.
func TestRun(t *testing.T) {
	fake := &fakeUniDash{rows: map[string]map[string]any{prefix + "001": {"id": prefix + "001", "name": "edited", "query": "x", "path": "x"}}}
	srv := fake.serve(t)
	t.Setenv("UNIDASH_URL", srv.URL)
	t.Setenv("UNIDASH_TOKEN", "tok")
	t.Setenv("SETTING_URL", "http://127.0.0.1:1")
	t.Setenv("SETTING_"+strings.ToUpper(movedKey), "cpu: up\nmem: up")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &lockedLines{}
	done := make(chan error)
	go func() { done <- run(ctx, out) }()
	waitFor(t, "the first poll", func() bool { return len(out.statuses()) > 0 })
	fake.mu.Lock()
	eq(t, "kept the row already there", fake.rows[prefix+"001"]["name"], "edited")
	eq(t, "added the other", fake.rows[prefix+"002"]["name"], "mem")
	eq(t, "took the setting away", fake.dropped, []string{movedKey})
	fake.mu.Unlock()
	first := out.statuses()[0]
	q, _ := first["q"].(map[string]any)
	eq(t, "polled both", len(first["queries"].([]any)), 2)
	if q["mem"] == nil || first["failing"] != 2.0 {
		t.Errorf("first poll: %v", first)
	}

	fake.mu.Lock()
	fake.rows[prefix+"x"] = map[string]any{"id": prefix + "x", "name": "new", "query": "y", "path": "y", "enabled": true, "warn": 1}
	fake.rows[prefix+"002"]["enabled"] = false
	fake.mu.Unlock()
	fake.notify <- struct{}{}
	waitFor(t, "a poll of the changed table", func() bool {
		s := out.statuses()
		q, _ := s[len(s)-1]["q"].(map[string]any)
		return q["new"] != nil
	})
	s := out.statuses()
	last := s[len(s)-1]
	eq(t, "one off", last["off"], 1.0)
	eq(t, "its state", last["q"].(map[string]any)["mem"].(map[string]any)["state"], "off")
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("didn't stop")
	}
	fake.mu.Lock()
	eq(t, "took it away once", fake.dropped, []string{movedKey})
	fake.mu.Unlock()
}

// TestRunByHand: without UniDash, it polls the setting as before.
func TestRunByHand(t *testing.T) {
	t.Setenv("UNIDASH_URL", "")
	t.Setenv("SETTING_URL", "")
	t.Setenv("SETTING_"+strings.ToUpper(movedKey), "cpu: up")
	ctx, cancel := context.WithCancel(context.Background())
	out := &lockedLines{}
	go run(ctx, out)
	waitFor(t, "a poll", func() bool { return len(out.statuses()) > 0 })
	cancel()
	st := out.statuses()[0]
	if e, _ := st["error"].(string); !strings.HasPrefix(e, "set the URL") || st["count"] != 1.0 || st["connected"] != false {
		t.Errorf("no URL: %v", st)
	}
}

func TestAction(t *testing.T) {
	var b bytes.Buffer
	eq(t, "an unknown action", []any{action("nope", &b), b.String()}, []any{1, `{"error":"no action \"nope\""}` + "\n"})
	b.Reset()
	eq(t, "the one that says who may edit", []any{action("edit-"+table, &b), b.String()}, []any{0, "Edit them in the widget: this action only says who may.\n"})
}
