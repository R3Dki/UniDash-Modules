package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeProm answers PromQL it knows, and refuses the rest as Prometheus does; it keeps each request.
type fakeProm struct {
	mu   sync.Mutex
	reqs []*http.Request
	form []map[string]string
}

func vec(series ...[2]any) map[string]any {
	var out []any
	for _, s := range series {
		out = append(out, map[string]any{"metric": s[0], "value": []any{1700000000.5, s[1]}})
	}
	return map[string]any{"resultType": "vector", "result": out}
}

var promAnswers = map[string]any{
	"up": vec([2]any{map[string]any{"__name__": "up", "job": "node", "instance": "a:9100"}, "1"},
		[2]any{map[string]any{"__name__": "up", "job": "prom", "instance": "b:9090"}, "0"}),
	"2*3.5": map[string]any{"resultType": "scalar", "result": []any{1700000000.5, "7"}},
	"empty": vec(),
	"nan":   vec([2]any{map[string]any{}, "NaN"}, [2]any{map[string]any{"x": "1"}, "+Inf"}),
	"named": vec([2]any{map[string]any{"name": "theirs", "job": "j"}, "0.25"}),
	"rate(x[5m])": map[string]any{"resultType": "matrix", "result": []any{
		map[string]any{"metric": map[string]any{"job": "a"}, "values": []any{[]any{1700000000, "1.5"}, []any{1700000060, "NaN"}, []any{1700000120, "2"}}},
		map[string]any{"metric": map[string]any{"job": "b"}, "values": []any{[]any{1700000000.25, "3e2"}}}}},
	"cpu60": vec([2]any{map[string]any{}, "0.42"}),
}

func (f *fakeProm) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		f.mu.Lock()
		f.reqs, f.form = append(f.reqs, r), append(f.form, form)
		f.mu.Unlock()
		q := strings.ReplaceAll(form["query"], "[60s]", "60")
		if d, ok := promAnswers[q]; ok {
			json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": d})
			return
		}
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]any{"status": "error", "errorType": "bad_data", "error": "1:5: parse error: unexpected end of input"})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeProm) reset() { f.mu.Lock(); f.reqs, f.form = nil, nil; f.mu.Unlock() }

func rowsOf(lines ...string) []query {
	var out []query
	for _, r := range imported(strings.Join(lines, "\n")) {
		out = append(out, asQuery(r))
	}
	return out
}

// last is a poll's last message, the one the widgets read.
func last(msgs []map[string]any) map[string]any { return msgs[len(msgs)-1] }

func TestPoll(t *testing.T) {
	fake := &fakeProm{}
	t.Setenv("SETTING_URL", fake.serve(t)+"/")
	t.Setenv("SETTING_AUTH", "user:pa:ss")
	t.Setenv("SETTING_TENANT", "team1")
	rows := rowsOf("up: up", "calc: 2*3.5", "empty: empty", "nan: nan", "broken: rate(x[", "named: named", "cpu: cpu[$__interval]", "# off: up")
	warn, bad := 0.3, 0.5
	rows[6].Warn, rows[6].Bad, rows[6].Unit = &warn, &bad, "%"
	msgs := poll(context.Background(), rows, 60, "")
	eq(t, "one message", len(msgs), 1)
	m := last(msgs)

	res := m["results"].([]map[string]any)
	eq(t, "a row per value, and per query that failed", len(res), 8)
	ms := res[0]["ms"]
	eq(t, "the first value", res[0], map[string]any{"id": "q001", "name": "up", "series": `up{instance="a:9100",job="node"}`, "labels": `instance="a:9100", job="node"`,
		"value": 1.0, "shown": "1", "state": "plain", "ms": ms})
	eq(t, "the query's time is on its first series only", res[1]["ms"], nil)
	eq(t, "a scalar", []any{res[2]["series"], res[2]["value"]}, []any{"calc", 7.0})
	eq(t, "found nothing", []any{res[3]["name"], res[3]["state"], res[3]["note"], res[3]["value"]}, []any{"empty", "empty", "no data", nil})
	eq(t, "NaN and Inf are left out", []any{res[4]["state"], res[4]["note"]}, []any{"empty", "no data"})
	eq(t, "failed", []any{res[5]["state"], res[5]["note"]}, []any{"failed", "HTTP 400: 1:5: parse error: unexpected end of input"})
	eq(t, "a label called name", res[6]["series"], `named{job="j",name="theirs"}`)
	eq(t, "a value with thresholds", []any{res[7]["series"], res[7]["shown"], res[7]["state"]}, []any{"cpu", "0.42%", "warn"})

	fake.mu.Lock()
	eq(t, "asked each query that's on", len(fake.reqs), 7)
	eq(t, "POSTs the query", []any{fake.reqs[0].Method, fake.reqs[0].URL.Path, fake.form[0]}, []any{"POST", "/api/v1/query", map[string]string{"query": "up"}})
	eq(t, "basic auth and the tenant", []string{fake.reqs[0].Header.Get("Authorization"), fake.reqs[0].Header.Get("X-Scope-OrgID")},
		[]string{"Basic " + base64.StdEncoding.EncodeToString([]byte("user:pa:ss")), "team1"})
	eq(t, "$__interval is the poll interval", fake.form[6]["query"], "cpu[60s]")
	fake.mu.Unlock()

	eq(t, "the main table's columns", []any{m["connected"], m["failing"], m["count"], m["values"], m["off"], m["every"]}, []any{true, 3, 7, 5, 1, 60})
	if _, ok := m["ms"].(int64); !ok || m["error"] != nil || m["problem"] != nil {
		t.Errorf("the poll: %v", m)
	}
	q := m["q"].(map[string]any)
	cpu := q["cpu"].(map[string]any)
	eq(t, "a query with thresholds", []any{cpu["value"], cpu["shown"], cpu["state"], cpu["is"], cpu["title"], cpu["unit"]},
		[]any{0.42, "0.42%", "warn", map[string]bool{"warn": true}, "cpu (%)", "%"})
	up := q["up"].(map[string]any)
	eq(t, "a query of two series", []any{up["n"], up["value"], up["state"], len(up["rows"].([]map[string]any))}, []any{2, 1.0, "plain", 2})
	eq(t, "its series", up["rows"].([]map[string]any)[1], map[string]any{"series": `up{instance="b:9090",job="prom"}`, "labels": `instance="b:9090", job="prom"`, "shown": "0", "state": "plain"})
	eq(t, "one that failed", []any{q["broken"].(map[string]any)["state"], q["broken"].(map[string]any)["error"]}, []any{"failed", "HTTP 400: 1:5: parse error: unexpected end of input"})
	eq(t, "one that's off", q["off"].(map[string]any)["is"], map[string]bool{"off": true})
	queries := m["queries"].([]map[string]any)
	eq(t, "a row per query", len(queries), 8)
	eq(t, "a query's row", []any{queries[0]["name"], queries[0]["state"], queries[0]["n"], queries[0]["shown"]}, []any{"up", "plain", 2, "1"})
}

func TestManySeries(t *testing.T) {
	var rows []query
	for i := range 300 {
		rows = append(rows, query{ID: "q", Name: "n" + strconv.Itoa(i), Text: "x"})
	}
	t.Setenv("SETTING_URL", "")
	msgs := poll(context.Background(), rows, 60, "")
	eq(t, "past 256 values, the rest go first", []any{len(msgs), len(msgs[0]["results"].([]map[string]any)), len(last(msgs)["results"].([]map[string]any))}, []any{2, 44, 256})
	eq(t, "and the last message lists the first", last(msgs)["results"].([]map[string]any)[0]["name"], "n0")
	eq(t, "duplicate names", poll(context.Background(), rowsOf("a: x", "a: y"), 60, "")[0]["queries"].([]map[string]any)[1]["error"], "another query is called a: give it a name of its own")
}

func TestAuth(t *testing.T) {
	fake := &fakeProm{}
	t.Setenv("SETTING_URL", fake.serve(t))
	for auth, want := range map[string]string{"Bearer abc.def": "Bearer abc.def", "tok123": "Bearer tok123", "": ""} {
		fake.reset()
		t.Setenv("SETTING_AUTH", auth)
		poll(context.Background(), rowsOf("u: up"), 60, "")
		eq(t, "auth "+auth, []string{fake.reqs[0].Header.Get("Authorization"), fake.reqs[0].Header.Get("X-Scope-OrgID")}, []string{want, ""})
	}
}

func TestNoURL(t *testing.T) {
	for _, u := range []string{"", "localhost:9090", "ftp://x"} {
		t.Setenv("SETTING_URL", u)
		m := last(poll(context.Background(), rowsOf("u: up"), 60, ""))
		eq(t, "no URL: "+u, []any{m["connected"], m["error"], m["results"].([]map[string]any)[0]["note"]},
			[]any{false, "set the URL, like http://localhost:9090", "set the URL, like http://localhost:9090"})
	}
}

func TestBadRows(t *testing.T) {
	t.Setenv("SETTING_URL", "http://127.0.0.1:1")
	m := last(poll(context.Background(), []query{{ID: "a", Text: "up"}, {ID: "b", Name: "x"}, {ID: "c", Name: "1x", Text: "up"}, {ID: "d", Name: "d", Text: "up"}}, 60, "reading its queries: down"))
	var notes []any
	for _, r := range m["results"].([]map[string]any) {
		notes = append(notes, r["note"])
	}
	eq(t, "rows it can't ask", notes[:3], []any{"give it a name: letters, digits, _ and -, starting with a letter", "give it a PromQL query",
		"give it a name: letters, digits, _ and -, starting with a letter"})
	if !strings.Contains(notes[3].(string), "refused") {
		t.Errorf("a server that's down: %v", notes[3])
	}
	eq(t, "the trouble reading them, and the server unreached", []any{m["problem"], m["connected"]}, []any{"reading its queries: down", false})
}

func answerWith(t *testing.T, env map[string]string) (int, map[string]any) {
	for k, v := range env {
		t.Setenv(k, v)
	}
	var b bytes.Buffer
	rc := action("query", &b)
	var d map[string]any
	if err := json.Unmarshal(b.Bytes(), &d); err != nil {
		t.Fatalf("not JSON: %s", b.String())
	}
	return rc, d
}

func TestQueryAction(t *testing.T) {
	fake := &fakeProm{}
	t.Setenv("SETTING_URL", fake.serve(t))
	rc, d := answerWith(t, map[string]string{"ARG_Q": "rate(x[5m])", "ARG_FROM": "1700000000", "ARG_TO": "1700000120", "ARG_STEP": "60"})
	b, _ := json.Marshal(d)
	eq(t, "a range query as series, NaN left out", []any{rc, string(b)}, []any{0, `{"kind":"series","series":[` +
		`{"labels":{"job":"a"},"points":[{"t":1700000000000000000,"v":1.5},{"t":1700000120000000000,"v":2}]},` +
		`{"labels":{"job":"b"},"points":[{"t":1700000000250000000,"v":300}]}]}`})
	eq(t, "what it asked", []any{fake.reqs[0].URL.Path, fake.form[0]}, []any{"/api/v1/query_range",
		map[string]string{"query": "rate(x[5m])", "start": "1700000000.000", "end": "1700000120.000", "step": "60"}})

	fake.reset()
	answerWith(t, map[string]string{"ARG_Q": "rate(x[$__interval])", "ARG_FROM": "1700000000", "ARG_TO": "1700003600", "ARG_STEP": ""})
	eq(t, "about 300 steps, $__interval filled in", []string{fake.form[0]["step"], fake.form[0]["query"]}, []string{"12", "rate(x[12s])"})

	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"ARG_Q": "bad("}, "HTTP 400: 1:5: parse error: unexpected end of input"},
		{map[string]string{"ARG_Q": "up", "ARG_FROM": "200", "ARG_TO": "100"}, "from must be before to"},
		{map[string]string{"ARG_Q": "up", "ARG_FROM": "0", "ARG_TO": "1700000000", "ARG_STEP": "1"}, "that is over 11,000 steps: give a larger step"},
		{map[string]string{"ARG_Q": "", "ARG_FROM": "", "ARG_TO": "", "ARG_STEP": ""}, "give a PromQL query in q"},
	} {
		rc, d := answerWith(t, c.env)
		eq(t, "refused", []any{rc, d}, []any{1, map[string]any{"error": c.want}})
	}

	rc, d = answerWith(t, map[string]string{"ARG_Q": "empty"})
	eq(t, "nothing found is no series", []any{rc, d}, []any{0, map[string]any{"kind": "series", "series": []any{}}})
}
