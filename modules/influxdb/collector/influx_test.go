package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func crlf(s string) string {
	return strings.ReplaceAll(strings.Trim(s, "\n"), "\n", "\r\n") + "\r\n\r\n"
}

var (
	fluxLast = crlf(`
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string
#group,false,false,true,true,false,false,true,true,true
,result,table,_start,_stop,_time,_value,_field,_measurement,host
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:12:20Z,21.5,temp,room,a
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20.5Z,22,temp,room,a
,_result,1,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20Z,19.25,temp,room,"b,c"

#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,long,string,string
#group,false,false,true,true,false,false,true,true
,result,table,_start,_stop,_time,_value,_field,_measurement
,_result,2,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20Z,512,used,mem
`)
	fluxMean = crlf(`
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,double,string
#group,false,false,true,true,false,true
,result,table,_start,_stop,_value,_field
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,20.75,temp
`)
	fluxBuckets = crlf(`
#datatype,string,long,string,string
#group,false,false,false,false
,result,table,name,id
,_result,0,home,0123456789abcdef
,_result,0,_monitoring,fedcba9876543210
`)
	fluxMidway = crlf(`
#datatype,string,string
#group,true,true
#default,,
,error,reference
,panic: runtime error: index out of range,
`)
)

type influxReq struct {
	method, path, auth string
	args               map[string]string
	body               string
}

type fakeInflux struct {
	mu   sync.Mutex
	reqs []influxReq
}

func (f *fakeInflux) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		args := map[string]string{}
		for k := range r.URL.Query() {
			args[k] = r.URL.Query().Get(k)
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, influxReq{r.Method, r.URL.Path, r.Header.Get("Authorization"), args, string(b)})
		f.mu.Unlock()
		var in struct{ Query, Q string }
		json.Unmarshal(b, &in)
		switch r.URL.Path {
		case "/api/v2/query":
			var out string
			switch {
			case strings.Contains(in.Query, "last()"):
				out = fluxLast
			case strings.Contains(in.Query, "mean()"):
				out = fluxMean
			case strings.Contains(in.Query, "buckets()"):
				out = fluxBuckets
			case strings.Contains(in.Query, "midway"):
				out = fluxMidway
			default:
				w.WriteHeader(400)
				io.WriteString(w, `{"code":"invalid","message":"compilation failed: error @1:1-1:4: undefined identifier bad"}`)
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			io.WriteString(w, out)
		case "/query":
			q := args["q"]
			var series any
			switch {
			case q == "SELECT last(usage) FROM cpu GROUP BY host":
				series = []any{map[string]any{"name": "cpu", "tags": map[string]any{"host": "a"}, "columns": []any{"time", "last"}, "values": []any{[]any{1700000000000, "x"}, []any{1700000060000, 42}}}}
			case q == "SHOW MEASUREMENTS":
				series = []any{map[string]any{"name": "measurements", "columns": []any{"name"}, "values": []any{[]any{"cpu"}, []any{"mem"}}}}
			case strings.Contains(q, "GROUP BY time"):
				var ss []any
				for _, h := range []string{"a", "b"} {
					ss = append(ss, map[string]any{"name": "cpu", "tags": map[string]any{"host": h}, "columns": []any{"time", "mean", "max"},
						"values": []any{[]any{1700000000000, 1.5, 3}, []any{1700000060000, nil, 4}}})
				}
				series = ss
			}
			res := map[string]any{"statement_id": 0, "series": series}
			if series == nil {
				res = map[string]any{"statement_id": 0, "error": "error parsing query: found " + q}
			}
			json.NewEncoder(w).Encode(map[string]any{"results": []any{res}})
		case "/api/v3/query_sql":
			switch {
			case strings.HasPrefix(in.Q, "SELECT time"):
				io.WriteString(w, `[{"time":"2023-11-14T22:13:20","host":"a","usage":1.5},{"time":"2023-11-14T22:14:20","host":"a","usage":2},{"time":"2023-11-14T22:13:20","host":"b","usage":0.5}]`)
			case in.Q == "SELECT count(*) FROM cpu":
				io.WriteString(w, `[{"count(*)":7}]`)
			case in.Q == "SELECT name FROM tables":
				io.WriteString(w, `[{"name":"cpu"},{"name":"mem","extra":true}]`)
			default:
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"SQL error: Schema error: No field named nope"}`)
			}
		default:
			w.WriteHeader(404)
			io.WriteString(w, "404 page not found")
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeInflux) last() influxReq { f.mu.Lock(); defer f.mu.Unlock(); return f.reqs[len(f.reqs)-1] }
func (f *fakeInflux) reset()          { f.mu.Lock(); f.reqs = nil; f.mu.Unlock() }

func rowsOf(lines ...string) []query {
	var out []query
	for _, r := range imported(strings.Join(lines, "\n")) {
		out = append(out, asQuery(r))
	}
	return out
}

// split is a poll's values as (series, value), and its failures by query as their note.
func split(msgs []map[string]any) (vals [][2]any, fails map[string]string) {
	fails = map[string]string{}
	for _, r := range msgs[len(msgs)-1]["results"].([]map[string]any) {
		if note, ok := r["note"].(string); ok {
			fails[r["name"].(string)] = note
		} else {
			vals = append(vals, [2]any{r["series"], r["value"]})
		}
	}
	return
}

func setup(t *testing.T, env map[string]string) *fakeInflux {
	f := &fakeInflux{}
	t.Setenv("SETTING_URL", f.serve(t))
	t.Setenv("SETTING_TOKEN", "s3cret")
	t.Setenv("SETTING_ORG", "home")
	t.Setenv("SETTING_BUCKET", "telegraf")
	t.Setenv("SETTING_LANGUAGE", "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	return f
}

func answerWith(t *testing.T, env map[string]string) (int, string) {
	for k, v := range env {
		t.Setenv(k, v)
	}
	var b bytes.Buffer
	rc := action("query", &b)
	return rc, strings.TrimSpace(b.String())
}

func TestFlux(t *testing.T) {
	f := setup(t, nil)
	vals, fails := split(poll(context.Background(), rowsOf(
		`temp: from(bucket: "home") |> range(start: -v.windowPeriod) |> last()`,
		`avg: from(bucket: "home") |> range(start: v.timeRangeStart) |> mean()`,
		"broken: bad", "midway: midway"), 60, ""))
	eq(t, "each table's last value, labeled by its group key", vals, [][2]any{
		{`temp{_field="temp",_measurement="room",host="a"}`, 22.0},
		{`temp{_field="temp",_measurement="room",host="b,c"}`, 19.25},
		{`temp{_field="used",_measurement="mem"}`, 512.0},
		{`avg{_field="temp"}`, 20.75}})
	if !strings.HasPrefix(fails["broken"], "HTTP 400: compilation failed") || fails["midway"] != "panic: runtime error: index out of range" {
		t.Errorf("failures: %v", fails)
	}
	f.mu.Lock()
	r := f.reqs[0]
	var b struct {
		Query, Type string
		Dialect     struct{ Annotations []string }
	}
	json.Unmarshal([]byte(r.body), &b)
	eq(t, "the request", []any{r.method, r.path, r.args, r.auth, b.Type, b.Dialect.Annotations}, []any{"POST", "/api/v2/query", map[string]string{"org": "home"}, "Token s3cret", "flux", []string{"datatype", "group"}})
	if !strings.Contains(b.Query, "range(start: -60s)") || !strings.Contains(f.reqs[1].body, "range(start: 20") {
		t.Errorf("macros: %s / %s", b.Query, f.reqs[1].body)
	}
	f.mu.Unlock()

	rc, out := answerWith(t, map[string]string{"ARG_Q": `from(bucket: "home") |> range(start: v.timeRangeStart, stop: v.timeRangeStop) |> aggregateWindow(every: v.windowPeriod, fn: last) |> last()`,
		"ARG_FROM": "1700000000", "ARG_TO": "1700003600", "ARG_STEP": "60"})
	eq(t, "query: tables with _time are series", []any{rc, out}, []any{0, `{"kind":"series","series":[` +
		`{"labels":{"_field":"temp","_measurement":"room","host":"a"},"points":[{"t":1699999940000000000,"v":21.5},{"t":1700000000500000000,"v":22}]},` +
		`{"labels":{"_field":"temp","_measurement":"room","host":"b,c"},"points":[{"t":1700000000000000000,"v":19.25}]},` +
		`{"labels":{"_field":"used","_measurement":"mem"},"points":[{"t":1700000000000000000,"v":512}]}]}`})
	if q := f.last().body; !strings.Contains(q, "range(start: 2023-11-14T22:13:20Z, stop: 2023-11-14T23:13:20Z)") || !strings.Contains(q, "every: 60s") {
		t.Errorf("query macros: %s", q)
	}
	rc, out = answerWith(t, map[string]string{"ARG_Q": "buckets()"})
	eq(t, "query: other tables are tables", []any{rc, out}, []any{0, `{"columns":["name","id"],"kind":"table","rows":[["home","0123456789abcdef"],["_monitoring","fedcba9876543210"]]}`})
	rc, out = answerWith(t, map[string]string{"ARG_Q": "bad"})
	if rc != 1 || !strings.HasPrefix(out, `{"error":"HTTP 400: compilation failed`) {
		t.Errorf("query error: %d %s", rc, out)
	}
	t.Setenv("SETTING_ORG", "")
	rc, out = answerWith(t, map[string]string{"ARG_Q": "buckets()"})
	eq(t, "Flux needs the org", []any{rc, out}, []any{1, `{"error":"set the organization (org), which Flux needs"}`})
	t.Setenv("SETTING_ORG", "0123456789abcdef")
	answerWith(t, map[string]string{"ARG_Q": "buckets()"})
	eq(t, "an org ID goes as orgID", f.last().args, map[string]string{"orgID": "0123456789abcdef"})
}

func TestInfluxQL(t *testing.T) {
	f := setup(t, map[string]string{"SETTING_LANGUAGE": "influxql"})
	vals, fails := split(poll(context.Background(), rowsOf("usage: SELECT last(usage) FROM cpu GROUP BY host", "broken: SELEKT"), 60, ""))
	eq(t, "each series' last row", vals, [][2]any{{`usage{host="a"}`, 42.0}})
	eq(t, "an error", fails, map[string]string{"broken": "error parsing query: found SELEKT"})
	r := f.reqs[0]
	eq(t, "a GET", []any{r.method, r.path, r.args, r.auth}, []any{"GET", "/query", map[string]string{"db": "telegraf", "q": "SELECT last(usage) FROM cpu GROUP BY host", "epoch": "ms"}, "Token s3cret"})

	rc, out := answerWith(t, map[string]string{"ARG_Q": "SELECT mean(usage), max(usage) FROM cpu WHERE $timeFilter GROUP BY time($__interval), host",
		"ARG_FROM": "1700000000", "ARG_TO": "1700003600", "ARG_STEP": "60"})
	eq(t, "query: a series per tag set and column, nulls left out", []any{rc, out}, []any{0, `{"kind":"series","series":[` +
		`{"labels":{"field":"mean","host":"a","measurement":"cpu"},"points":[{"t":1700000000000000000,"v":1.5}]},` +
		`{"labels":{"field":"max","host":"a","measurement":"cpu"},"points":[{"t":1700000000000000000,"v":3},{"t":1700000060000000000,"v":4}]},` +
		`{"labels":{"field":"mean","host":"b","measurement":"cpu"},"points":[{"t":1700000000000000000,"v":1.5}]},` +
		`{"labels":{"field":"max","host":"b","measurement":"cpu"},"points":[{"t":1700000000000000000,"v":3},{"t":1700000060000000000,"v":4}]}]}`})
	eq(t, "the macros", f.last().args["q"], "SELECT mean(usage), max(usage) FROM cpu WHERE time >= 1700000000s AND time <= 1700003600s GROUP BY time(60s), host")
	rc, out = answerWith(t, map[string]string{"ARG_Q": "SHOW MEASUREMENTS", "ARG_FROM": "", "ARG_TO": "", "ARG_STEP": ""})
	eq(t, "query: SHOW is a table", []any{rc, out}, []any{0, `{"columns":["name"],"kind":"table","rows":[["cpu"],["mem"]]}`})
	t.Setenv("SETTING_BUCKET", "")
	rc, out = answerWith(t, map[string]string{"ARG_Q": "SHOW MEASUREMENTS"})
	eq(t, "InfluxQL needs the database", []any{rc, out}, []any{1, `{"error":"set the bucket (the database, for InfluxQL)"}`})
}

func TestSQL(t *testing.T) {
	f := setup(t, map[string]string{"SETTING_LANGUAGE": "sql"})
	vals, fails := split(poll(context.Background(), rowsOf("rows: SELECT count(*) FROM cpu", "broken: SELECT nope FROM cpu"), 60, ""))
	eq(t, "the first number of the first row", vals, [][2]any{{"rows", 7.0}})
	if !strings.Contains(fails["broken"], "No field named nope") {
		t.Errorf("failures: %v", fails)
	}
	r := f.reqs[0]
	eq(t, "the request", []any{r.path, r.body, r.auth}, []any{"/api/v3/query_sql", `{"db":"telegraf","format":"json","q":"SELECT count(*) FROM cpu"}`, "Bearer s3cret"})

	rc, out := answerWith(t, map[string]string{"ARG_Q": "SELECT time, host, usage FROM cpu WHERE $__timeFilter", "ARG_FROM": "1700000000", "ARG_TO": "1700003600"})
	eq(t, "query: a time column makes series, text columns labels", []any{rc, out}, []any{0, `{"kind":"series","series":[` +
		`{"labels":{"field":"usage","host":"a"},"points":[{"t":1700000000000000000,"v":1.5},{"t":1700000060000000000,"v":2}]},` +
		`{"labels":{"field":"usage","host":"b"},"points":[{"t":1700000000000000000,"v":0.5}]}]}`})
	var sent struct{ Q string }
	json.Unmarshal([]byte(f.last().body), &sent)
	eq(t, "sql macros", sent.Q, "SELECT time, host, usage FROM cpu WHERE time >= to_timestamp(1700000000) AND time <= to_timestamp(1700003600)")
	rc, out = answerWith(t, map[string]string{"ARG_Q": "SELECT name FROM tables", "ARG_FROM": "", "ARG_TO": ""})
	eq(t, "query: no time column is a table, columns in order", []any{rc, out}, []any{0, `{"columns":["name","extra"],"kind":"table","rows":[["cpu",null],["mem",true]]}`})
}

func TestSettings(t *testing.T) {
	setup(t, map[string]string{"SETTING_LANGUAGE": "pig"})
	msgs := poll(context.Background(), rowsOf("a: b"), 60, "")
	eq(t, "a bad language", msgs[0]["error"], "the language is flux, influxql or sql")
	t.Setenv("SETTING_LANGUAGE", "influxql")
	t.Setenv("SETTING_URL", "localhost:8086")
	_, fails := split(poll(context.Background(), rowsOf("a: b"), 60, ""))
	eq(t, "a URL without http://", fails["a"], "set the URL, like http://localhost:8086")
	f := setup(t, map[string]string{"SETTING_LANGUAGE": "influxql"})
	t.Setenv("SETTING_URL", f.serve(t)+"/nothing")
	msgs = poll(context.Background(), rowsOf("a: SHOW MEASUREMENTS"), 60, "")
	_, fails = split(msgs)
	eq(t, "a wrong URL says so, but it's reached", []any{fails["a"], msgs[0]["connected"]}, []any{"HTTP 404: 404 page not found", true})
	rc, out := answerWith(t, map[string]string{"ARG_Q": ""})
	eq(t, "no query", []any{rc, out}, []any{1, `{"error":"give a query in q"}`})
}
