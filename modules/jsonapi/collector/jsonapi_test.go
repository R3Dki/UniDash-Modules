package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var jsonData = map[string]any{
	"status": map[string]any{"temp": 21.5, "state": "ok", "up": true, "count": "17", "zip": "007", "nested": map[string]any{"a.b": []any{1, 2, 3}}},
	"items": []any{map[string]any{"time": 1700000000, "value": 1.5}, map[string]any{"time": "2023-11-14T22:14:20Z", "value": 2},
		map[string]any{"time": 1700000030000, "note": "no value"}, map[string]any{"value": 9}, map[string]any{"time": 1699999990, "value": "n/a"}},
	"list": []any{10, 20, 30},
}

type fakeJSON struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (f *fakeJSON) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, r)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/text":
			w.Write([]byte("<html>hello</html>"))
		case "/fail":
			w.WriteHeader(500)
			w.Write([]byte(`{"message": "database is down"}`))
		default:
			json.NewEncoder(w).Encode(jsonData)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func rowsOf(lines ...string) []query {
	var out []query
	for _, r := range imported(strings.Join(lines, "\n")) {
		out = append(out, asQuery(r))
	}
	return out
}

func outcome(msgs []map[string]any) (vals map[string]any, fails map[string]string) {
	vals, fails = map[string]any{}, map[string]string{}
	for _, r := range msgs[len(msgs)-1]["results"].([]map[string]any) {
		switch {
		case r["note"] != nil:
			fails[r["name"].(string)] = r["note"].(string)
		case r["text"] != nil:
			vals[r["name"].(string)] = r["text"]
		default:
			vals[r["name"].(string)] = r["value"]
		}
	}
	return
}

var allPaths = []string{"temp: status.temp", "state: $.status.state", "up: status.up", `count: status["count"]`, "zip: status.zip",
	`deep: status.nested["a.b"][-1]`, "latest: items[*].value @ items[*].time", "last: list[*]", "second: list.1", "missing: status.nope",
	"object: status.nested"}

func TestPoll(t *testing.T) {
	f := &fakeJSON{}
	t.Setenv("SETTING_URL", f.serve(t)+"/data?from=$__from&to=$__to")
	t.Setenv("SETTING_HEADERS", "Authorization: Bearer xyz\n# a comment\nX-Api-Key:  k3y ")
	msgs := poll(context.Background(), rowsOf(allPaths...), 60, "")
	vals, fails := outcome(msgs)
	eq(t, "each path's value, from one request", vals, map[string]any{"temp": 21.5, "state": "ok", "up": 1.0, "count": 17.0, "zip": "007",
		"deep": 3.0, "latest": 2.0, "last": 30.0, "second": 20.0})
	eq(t, "paths it can't use", fails, map[string]string{"missing": "not found in the answer", "object": `not a number or text: {"a.b":[1,2,3]}`})
	eq(t, "one request", len(f.reqs), 1)
	r := f.reqs[0]
	eq(t, "the headers", []string{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("Accept")}, []string{"Bearer xyz", "k3y", "application/json"})
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	to, _ := strconv.Atoi(r.URL.Query().Get("to"))
	if to-from != 60 || time.Since(time.Unix(int64(to), 0)).Abs() > 10*time.Second {
		t.Errorf("$__from and $__to: %s", r.URL.RawQuery)
	}
	m := msgs[len(msgs)-1]
	state := m["q"].(map[string]any)["state"].(map[string]any)
	eq(t, "text is shown, not a value", []any{state["shown"], state["value"], state["state"]}, []any{"ok", nil, "plain"})
	eq(t, "text is kept as text", m["results"].([]map[string]any)[1]["text"], "ok")
}

func TestPollFailures(t *testing.T) {
	f := &fakeJSON{}
	srv := f.serve(t)
	t.Setenv("SETTING_HEADERS", "")
	t.Setenv("SETTING_URL", srv+"/text")
	_, fails := outcome(poll(context.Background(), rowsOf(allPaths...), 60, ""))
	eq(t, "an answer that isn't JSON fails every path", []any{len(fails), fails["temp"]}, []any{11, "the answer is not JSON"})
	t.Setenv("SETTING_URL", srv+"/fail")
	_, fails = outcome(poll(context.Background(), rowsOf("a: b"), 60, ""))
	eq(t, "an HTTP error says why", fails, map[string]string{"a": "HTTP 500: database is down"})
	t.Setenv("SETTING_URL", srv)
	_, fails = outcome(poll(context.Background(), rowsOf("bad: items[", "t: items[*].value @ other[*].time", "ok: list.0"), 60, ""))
	eq(t, "a bad path fails only itself", fails, map[string]string{"bad": `can't read the path at "["`, "t": "the time path must start like the value path, up to its last [*]"})
	t.Setenv("SETTING_HEADERS", "Bad Header: secret-value")
	m := poll(context.Background(), rowsOf("a: b"), 60, "")[0]
	eq(t, "a bad header line stops it, without showing the value", m["error"], "headers, line 1: write it as Name: value")
	t.Setenv("SETTING_HEADERS", "")
	t.Setenv("SETTING_URL", "ftp://x")
	_, fails = outcome(poll(context.Background(), rowsOf("a: b"), 60, ""))
	eq(t, "a URL that isn't http", fails["a"], "set the URL, like https://api.example.com/status")
}

func TestImportedTimes(t *testing.T) {
	q := rowsOf("h: data.points[*].watts @ data.points[*].ts")[0]
	eq(t, "the time path is a column of its own", []string{q.Text, q.Time}, []string{"data.points[*].watts", "data.points[*].ts"})
}

func answerWith(t *testing.T, env map[string]string) (int, string) {
	for k, v := range env {
		t.Setenv(k, v)
	}
	var b bytes.Buffer
	rc := action("query", &b)
	return rc, strings.TrimSpace(b.String())
}

func TestQueryAction(t *testing.T) {
	f := &fakeJSON{}
	srv := f.serve(t)
	t.Setenv("SETTING_URL", srv+"/data?from=$__from&to=$__to")
	t.Setenv("UNIDASH_URL", "")
	rc, out := answerWith(t, map[string]string{"ARG_Q": "latest: items[*].value @ items[*].time", "ARG_FROM": "1700000000", "ARG_TO": "1700003600"})
	eq(t, "a path with times is a series", []any{rc, out}, []any{0,
		`{"kind":"series","series":[{"labels":{"name":"latest"},"points":[{"t":1700000000000000000,"v":1.5},{"t":1700000060000000000,"v":2}]}]}`})
	eq(t, "the range in the URL", f.reqs[0].URL.RawQuery, "from=1700000000&to=1700003600")

	rc, out = answerWith(t, map[string]string{"ARG_Q": "status.temp", "ARG_FROM": "", "ARG_TO": ""})
	var d struct {
		Series []struct {
			Labels map[string]string
			Points []struct {
				T int64
				V float64
			}
		}
	}
	json.Unmarshal([]byte(out), &d)
	if rc != 0 || d.Series[0].Labels["name"] != "value" || d.Series[0].Points[0].V != 21.5 || time.Since(time.Unix(0, d.Series[0].Points[0].T)).Abs() > 10*time.Second {
		t.Errorf("a bare path is one point at now: %d %s", rc, out)
	}

	t.Setenv("SETTING_PATHS", "temp: status.temp\nstate: status.state\n# off: list.0")
	rc, out = answerWith(t, map[string]string{"ARG_Q": ""})
	json.Unmarshal([]byte(out), &d)
	if rc != 0 || len(d.Series) != 2 || d.Series[1].Labels["name"] != "state" || len(d.Series[1].Points) != 0 {
		t.Errorf("no q is every path that's on; text has no points: %d %s", rc, out)
	}

	t.Setenv("SETTING_URL", srv+"/fail")
	rc, out = answerWith(t, map[string]string{"ARG_Q": "status.temp"})
	eq(t, "a failure", []any{rc, out}, []any{1, `{"error":"HTTP 500: database is down"}`})
	rc, out = answerWith(t, map[string]string{"ARG_Q": "x: items["})
	eq(t, "a bad path", []any{rc, out}, []any{1, `{"error":"x: can't read the path at \"[\""}`})
}

// TestQueryActionRecords: without q, the query action reads the source's paths from its records.
func TestQueryActionRecords(t *testing.T) {
	f := &fakeJSON{}
	t.Setenv("SETTING_URL", f.serve(t))
	fake := &fakeUniDash{rows: map[string]map[string]any{
		"p1": {"id": "p1", "name": "temp", "path": "status.temp"},
		"p2": {"id": "p2", "name": "off", "path": "list.0", "enabled": false},
		"p3": {"id": "p3", "name": "latest", "path": "items[*].value", "time": "items[*].time"}}}
	api := fake.serve(t)
	t.Setenv("UNIDASH_URL", api.URL)
	t.Setenv("UNIDASH_TOKEN", "tok")
	rc, out := answerWith(t, map[string]string{"ARG_Q": "", "ARG_FROM": "1700000000", "ARG_TO": "1700003600"})
	var d struct {
		Series []struct {
			Labels map[string]string
			Points []any
		}
	}
	json.Unmarshal([]byte(out), &d)
	if rc != 0 || len(d.Series) != 2 || d.Series[0].Labels["name"] != "temp" || len(d.Series[1].Points) != 2 {
		t.Errorf("from its records: %d %s", rc, out)
	}
}
