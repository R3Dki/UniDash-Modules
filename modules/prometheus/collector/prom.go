package main

// Prometheus, and anything with its HTTP API: VictoriaMetrics, Mimir, Thanos, Cortex.

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	module   = "prometheus"
	table    = "queries"
	movedKey = "queries"
	prefix   = "q"
	what     = "a PromQL query"
	thing    = "query"
	things   = "queries"
)

func setting(key string) string {
	return strings.TrimSpace(os.Getenv("SETTING_" + strings.ToUpper(key)))
}

// rowQuery is the PromQL of a row.
func rowQuery(r map[string]any) (string, string) {
	s, _ := r["query"].(string)
	return strings.TrimSpace(s), ""
}

// importRow is an old setting's line as a row.
func importRow(name, rest string) map[string]any { return map[string]any{"name": name, "query": rest} }

var urlRe = regexp.MustCompile(`^https?://[^/]`)

// check says what stops every query: a URL that isn't one.
func check() error {
	if !urlRe.MatchString(setting("url")) {
		return errors.New("set the URL, like http://localhost:9090")
	}
	return nil
}

// api asks one of the API's paths, POSTing its form, so long queries fit and stay out of proxies' logs.
func api(ctx context.Context, path string, form url.Values) (map[string]any, error) {
	if err := check(); err != nil {
		return nil, err
	}
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	switch auth := setting("auth"); {
	case strings.Contains(auth, " "):
		h["Authorization"] = auth // "Bearer …" or "Basic …" as it is
	case strings.Contains(auth, ":"):
		h["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
	case auth != "":
		h["Authorization"] = "Bearer " + auth
	}
	if t := setting("tenant"); t != "" {
		h["X-Scope-OrgID"] = t
	}
	b, err := ask(ctx, "POST", strings.TrimRight(setting("url"), "/")+path, []byte(form.Encode()), h)
	if err != nil {
		return nil, err
	}
	var d struct {
		Status string         `json:"status"`
		Error  string         `json:"error"`
		Data   map[string]any `json:"data"`
	}
	if json.Unmarshal(b, &d) != nil {
		return nil, errors.New("the answer is not JSON: is the URL a Prometheus API?")
	}
	if d.Status != "success" {
		return nil, errors.New(cmp.Or(d.Error, "unexpected answer"))
	}
	return d.Data, nil
}

// pollAll asks each query for its current value; $__interval becomes the poll interval, as in Grafana.
func pollAll(ctx context.Context, qs []query, every int) []result {
	out := make([]result, len(qs))
	for i, q := range qs {
		start := time.Now()
		out[i].samples, out[i].err = instant(ctx, strings.ReplaceAll(q.Text, "$__interval", seconds(float64(every))+"s"))
		out[i].took = time.Since(start)
	}
	return out
}

// instant is a query's values now, a sample per series: NaN and infinite values are left out.
func instant(ctx context.Context, q string) ([]sample, error) {
	d, err := api(ctx, "/api/v1/query", url.Values{"query": {q}})
	if err != nil {
		return nil, err
	}
	var out []sample
	add := func(metric any, v any) {
		if n, ok := number(v); ok {
			m, _ := metric.(map[string]any)
			out = append(out, sample{sortedLabels(m), n})
		}
	}
	pair := func(p any) any { // [time, "value"]
		if a, ok := p.([]any); ok && len(a) == 2 {
			return a[1]
		}
		return nil
	}
	result, _ := d["result"].([]any)
	switch d["resultType"] {
	case "scalar", "string":
		add(nil, pair(d["result"]))
	case "matrix": // a range selector, like up[5m]: its newest value
		for _, s := range result {
			m, _ := s.(map[string]any)
			if vs, _ := m["values"].([]any); len(vs) > 0 {
				add(m["metric"], pair(vs[len(vs)-1]))
			}
		}
	default:
		for _, s := range result {
			m, _ := s.(map[string]any)
			add(m["metric"], pair(m["value"]))
		}
	}
	return out, nil
}

// answer runs ARG_Q over a time range with /api/v1/query_range, as UniDash's /api/query answers: times in nanoseconds.
func answer(ctx context.Context) (any, error) {
	from, to, step, err := window(time.Now())
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(os.Getenv("ARG_Q"))
	if q == "" {
		return nil, errors.New("give a PromQL query in q")
	}
	q = strings.ReplaceAll(q, "$__interval", seconds(step)+"s")
	d, err := api(ctx, "/api/v1/query_range", url.Values{"query": {q}, "start": {fixed3(from)}, "end": {fixed3(to)}, "step": {seconds(step)}})
	if err != nil {
		return nil, err
	}
	series := []any{}
	result, _ := d["result"].([]any)
	for _, s := range result {
		m, _ := s.(map[string]any)
		labels, _ := m["metric"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
		}
		points := []any{}
		vs, _ := m["values"].([]any)
		for _, p := range vs {
			a, _ := p.([]any)
			if len(a) != 2 {
				continue
			}
			t, okT := nanos(a[0])
			if v, ok := number(a[1]); ok && okT {
				points = append(points, map[string]any{"t": t, "v": v})
			}
		}
		series = append(series, map[string]any{"labels": labels, "points": points})
	}
	return map[string]any{"kind": "series", "series": series}, nil
}

func fixed3(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }
