package main

// Any JSON API: GETs a URL and picks values out of the answer with paths. A path is keys and indexes: status.temp,
// items[0].value, items[-1] (the last), ["key with.dots"], load.0, and [*] for every item. A time path beside it,
// items[*].time for items[*].value, pairs each item's value with its time, so the query action gives a series.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	module   = "jsonapi"
	table    = "paths"
	movedKey = "paths"
	prefix   = "p"
	what     = "a path"
	thing    = "path"
	things   = "paths"
)

func setting(key string) string {
	return strings.TrimSpace(os.Getenv("SETTING_" + strings.ToUpper(key)))
}

// rowQuery is the path of a row, and of each value's time.
func rowQuery(r map[string]any) (string, string) {
	p, _ := r["path"].(string)
	t, _ := r["time"].(string)
	return strings.TrimSpace(p), strings.TrimSpace(t)
}

var atRe = regexp.MustCompile(`\s+@\s+`)

// importRow is an old setting's line as a row: "values-path @ times-path" is two columns now.
func importRow(name, rest string) map[string]any {
	parts := atRe.Split(rest, 2)
	row := map[string]any{"name": name, "path": parts[0]}
	if len(parts) == 2 {
		row["time"] = parts[1]
	}
	return row
}

var (
	urlRe    = regexp.MustCompile(`^https?://[^/]`)
	headerRe = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
)

// check says what stops every path: a URL that isn't one, or headers that don't read.
func check() error {
	if !urlRe.MatchString(setting("url")) {
		return errors.New("set the URL, like https://api.example.com/status")
	}
	_, err := headers()
	return err
}

// headers are the Headers setting's, one per line, and Accept.
func headers() (map[string]string, error) {
	out := map[string]string{"Accept": "application/json"}
	for n, line := range strings.Split(setting("headers"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || !headerRe.MatchString(strings.TrimSpace(k)) {
			return nil, fmt.Errorf("headers, line %d: write it as Name: value", n+1) // never the value: it's secret
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

// fetch GETs the URL for a time range ($__from and $__to in it are unix seconds) and reads the answer.
func fetch(ctx context.Context, from, to float64) (any, error) {
	h, err := headers()
	if err != nil {
		return nil, err
	}
	n := func(f float64) string { return strconv.FormatFloat(f, 'f', 0, 64) }
	b, err := ask(ctx, "GET", strings.NewReplacer("$__from", n(from), "$__to", n(to)).Replace(setting("url")), nil, h)
	if err != nil {
		return nil, err
	}
	var data any
	if json.Unmarshal(b, &data) != nil {
		return nil, errors.New("the answer is not JSON")
	}
	return data, nil
}

// all is [*] in a parsed path.
type all struct{}

var partRe = regexp.MustCompile(`^(?:\.?([^.\[\]\s"]+)|\[(\*|-?\d+|"(?:[^"\\]|\\.)*")\])`)

// parsePath reads a path into its parts: keys (text), indexes (int) and all{}.
func parsePath(p string) ([]any, error) {
	p = strings.TrimPrefix(strings.TrimSpace(p), "$") // JSONPath's root
	var parts []any
	for i := 0; i < len(p); {
		m := partRe.FindStringSubmatchIndex(p[i:])
		if m == nil {
			return nil, fmt.Errorf("can't read the path at %q", p[i:])
		}
		switch key, index := sub(p[i:], m, 1), sub(p[i:], m, 2); {
		case m[2] >= 0:
			parts = append(parts, key)
		case index == "*":
			parts = append(parts, all{})
		case strings.HasPrefix(index, `"`):
			var s string
			if json.Unmarshal([]byte(index), &s) != nil {
				return nil, fmt.Errorf("can't read the path at %q", p[i:])
			}
			parts = append(parts, s)
		default:
			n, _ := strconv.Atoi(index)
			parts = append(parts, n)
		}
		i += m[1]
	}
	return parts, nil
}

func sub(s string, m []int, g int) string {
	if m[2*g] < 0 {
		return ""
	}
	return s[m[2*g]:m[2*g+1]]
}

var intRe = regexp.MustCompile(`^-?\d+$`)

// walk is every value at the path ([*] can give several). [*] over an object takes its values in key order.
func walk(data any, parts []any) []any {
	vals := []any{data}
	for _, k := range parts {
		var next []any
		for _, v := range vals {
			switch x := v.(type) {
			case []any:
				i, isInt := k.(int)
				if s, ok := k.(string); ok && intRe.MatchString(s) {
					i, _ = strconv.Atoi(s)
					isInt = true
				}
				switch {
				case k == any(all{}):
					next = append(next, x...)
				case isInt && i < 0 && -i <= len(x):
					next = append(next, x[len(x)+i])
				case isInt && i >= 0 && i < len(x):
					next = append(next, x[i])
				}
			case map[string]any:
				if k == any(all{}) {
					keys := make([]string, 0, len(x))
					for key := range x {
						keys = append(keys, key)
					}
					sort.Strings(keys)
					for _, key := range keys {
						next = append(next, x[key])
					}
				} else if s, ok := k.(string); ok {
					if e, has := x[s]; has {
						next = append(next, e)
					}
				}
			}
		}
		vals = next
	}
	return vals
}

// timed are (time in ns, value) for each item the paths' last shared [*] goes through.
type timedValue struct {
	t int64
	v any
}

func pairs(data any, vp, tp []any) ([]timedValue, error) {
	cut := 0
	for i, k := range vp {
		if k == any(all{}) {
			cut = i + 1
		}
	}
	if len(tp) < cut || !slices.Equal(tp[:cut], vp[:cut]) {
		return nil, errors.New("the time path must start like the value path, up to its last [*]")
	}
	var out []timedValue
	for _, item := range walk(data, vp[:cut]) {
		v, t := walk(item, vp[cut:]), walk(item, tp[cut:])
		if len(v) > 0 && len(t) > 0 {
			if tn, ok := nanos(t[0]); ok {
				out = append(out, timedValue{tn, v[0]})
			}
		}
	}
	return out, nil
}

// pick is a path's latest value: the newest by time, else the last one found. Numbers (and text that is plainly
// one) are numbers, true and false 1 and 0, other text is kept as text, up to 200 characters.
func pick(data any, vp, tp []any) (any, error) {
	var v any
	if tp != nil {
		found, err := pairs(data, vp, tp)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, errors.New("not found in the answer")
		}
		v = slices.MaxFunc(found, func(a, b timedValue) int { return cmp.Compare(a.t, b.t) }).v
	} else {
		found := walk(data, vp)
		if len(found) == 0 {
			return nil, errors.New("not found in the answer")
		}
		v = found[len(found)-1]
	}
	if n, ok := number(v); ok {
		return n, nil
	}
	if s, ok := v.(string); ok {
		return clipRunes(s, 200), nil
	}
	b, _ := json.Marshal(v)
	return nil, errors.New("not a number or text: " + clipRunes(string(b), 60))
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// spec is a path and its time path, parsed.
func spec(path, timePath string) (vp, tp []any, err error) {
	if vp, err = parsePath(path); err != nil {
		return nil, nil, err
	}
	if timePath != "" {
		if tp, err = parsePath(timePath); err != nil {
			return nil, nil, err
		}
	}
	return vp, tp, nil
}

// pollAll fetches the URL once, its macros covering the last poll interval, and picks each path's value out of it.
func pollAll(ctx context.Context, qs []query, every int) []result {
	out := make([]result, len(qs))
	start := time.Now()
	now := float64(start.UnixMilli()) / 1000
	data, err := fetch(ctx, now-float64(every), now)
	took := time.Since(start)
	for i, q := range qs {
		out[i].took = took
		if err != nil {
			out[i].err = err
			continue
		}
		vp, tp, err := spec(q.Text, q.Time)
		if err == nil {
			var v any
			if v, err = pick(data, vp, tp); err == nil {
				out[i].samples = []sample{{nil, v}}
			}
		}
		out[i].err = err
	}
	return out
}

var namedRe = regexp.MustCompile(`^([A-Za-z_][\w.-]{0,63})\s*:\s*(.*)$`)

// answer fetches the URL for ARG_FROM to ARG_TO and returns the paths as series, as UniDash's /api/query answers: a
// path with a time path gives a point per item, in time order; one without gives one point at now. ARG_Q is one
// "name: path [@ time path]", or a bare path (named value); without it, every path of the source that's on.
func answer(ctx context.Context) (any, error) {
	from, to, _, err := window(time.Now())
	if err != nil {
		return nil, err
	}
	var qs []query
	switch q := strings.TrimSpace(os.Getenv("ARG_Q")); {
	case q == "":
		var rows []map[string]any
		if api := newAPI(); api != nil {
			if rows, err = api.rows(ctx, table); err != nil {
				return nil, err
			}
		} else {
			rows = imported(os.Getenv("SETTING_PATHS"))
		}
		for _, r := range rows {
			if q := asQuery(r); !q.Off && q.Name != "" {
				qs = append(qs, q)
			}
		}
	case namedRe.MatchString(q):
		m := namedRe.FindStringSubmatch(q)
		qs = []query{asQuery(importRow(m[1], m[2]))}
	default:
		qs = []query{asQuery(importRow("value", q))}
	}
	if len(qs) == 0 {
		return nil, errors.New("give a path in q, or add paths")
	}
	if err := check(); err != nil {
		return nil, err
	}
	specs := make([][2][]any, len(qs))
	for i, q := range qs {
		vp, tp, err := spec(q.Text, q.Time)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", q.Name, err)
		}
		specs[i] = [2][]any{vp, tp}
	}
	data, err := fetch(ctx, from, to)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixNano()
	series := []any{}
	for i, q := range qs {
		points := []map[string]any{}
		if vp, tp := specs[i][0], specs[i][1]; tp != nil {
			found, err := pairs(data, vp, tp)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", q.Name, err)
			}
			for _, p := range found {
				if n, ok := number(p.v); ok {
					points = append(points, map[string]any{"t": p.t, "v": n})
				}
			}
			sort.SliceStable(points, func(a, b int) bool { return points[a]["t"].(int64) < points[b]["t"].(int64) })
		} else if found := walk(data, vp); len(found) > 0 {
			if n, ok := number(found[len(found)-1]); ok {
				points = append(points, map[string]any{"t": now, "v": n})
			}
		}
		series = append(series, map[string]any{"labels": map[string]string{"name": q.Name}, "points": points})
	}
	return map[string]any{"kind": "series", "series": series}, nil
}
