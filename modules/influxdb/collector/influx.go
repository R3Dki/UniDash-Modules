package main

// InfluxDB: Flux (2.x, through /api/v2/query), InfluxQL (1.x, or 2.x and 3.x through /query) and SQL (3.x, through
// /api/v3/query_sql).

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	module   = "influxdb"
	table    = "queries"
	movedKey = "queries"
	prefix   = "q"
	what     = "a query"
	thing    = "query"
	things   = "queries"
)

func setting(key string) string {
	return strings.TrimSpace(os.Getenv("SETTING_" + strings.ToUpper(key)))
}

// rowQuery is the query of a row.
func rowQuery(r map[string]any) (string, string) {
	s, _ := r["query"].(string)
	return strings.TrimSpace(s), ""
}

// importRow is an old setting's line as a row.
func importRow(name, rest string) map[string]any { return map[string]any{"name": name, "query": rest} }

var urlRe = regexp.MustCompile(`^https?://[^/]`)

func language() string { return cmpOr(setting("language"), "flux") }

// check says what stops every query: a URL that isn't one, or a language it doesn't speak.
func check() error {
	if !urlRe.MatchString(setting("url")) {
		return errors.New("set the URL, like http://localhost:8086")
	}
	if !slices.Contains([]string{"flux", "influxql", "sql"}, language()) {
		return errors.New("the language is flux, influxql or sql")
	}
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func base() string { return strings.TrimRight(setting("url"), "/") }

// auth is the token in the Authorization header (InfluxDB 1.x takes user:password there).
func auth(scheme string, h map[string]string) map[string]string {
	if t := setting("token"); t != "" {
		h["Authorization"] = scheme + " " + t
	}
	return h
}

func need(key, what string) (string, error) {
	if v := setting(key); v != "" {
		return v, nil
	}
	return "", errors.New("set the " + what)
}

func isNum(v any) bool { _, ok := v.(float64); return ok }

// text is a value as a label: text as it is, numbers as Go writes them shortest.
func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return seconds(x)
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// macros fills in Grafana's time macros: v.timeRangeStart, v.timeRangeStop and v.windowPeriod (Flux); $timeFilter or
// $__timeFilter (InfluxQL and SQL: the range as a condition on time); $__interval (the step, like 60s); $__from and
// $__to (unix seconds).
func macros(q string, from, to, step float64) string {
	iso := func(t float64) string { return time.Unix(int64(t), 0).UTC().Format("2006-01-02T15:04:05Z") }
	n := func(f float64) string { return strconv.FormatFloat(f, 'f', 0, 64) }
	cond := "time >= " + n(from) + "s AND time <= " + n(to) + "s"
	if language() == "sql" {
		cond = "time >= to_timestamp(" + n(from) + ") AND time <= to_timestamp(" + n(to) + ")"
	}
	return strings.NewReplacer("v.timeRangeStart", iso(from), "v.timeRangeStop", iso(to), "v.windowPeriod", n(step)+"s",
		"$__timeFilter", cond, "$timeFilter", cond, "$__interval", n(step)+"s", "$__from", n(from), "$__to", n(to)).Replace(q)
}

// ---- Flux

var notData = []string{"result", "table", "_start", "_stop"} // columns that aren't data

// fluxTable is one table of a Flux answer: its columns, which of them are its group key, and its rows.
type fluxTable struct {
	cols []string
	key  []bool
	rows [][]any
}

// flux runs Flux, returning its tables.
func flux(ctx context.Context, q string) ([]*fluxTable, error) {
	org, err := need("org", "organization (org), which Flux needs")
	if err != nil {
		return nil, err
	}
	param := "org"
	if regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(org) {
		param = "orgID"
	}
	body, _ := json.Marshal(map[string]any{"query": q, "type": "flux", "dialect": map[string]any{"header": true, "annotations": []string{"datatype", "group"}}})
	b, err := ask(ctx, "POST", base()+"/api/v2/query?"+url.Values{param: {org}}.Encode(), body,
		auth("Token", map[string]string{"Content-Type": "application/json", "Accept": "application/csv"}))
	if err != nil {
		return nil, err
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord, r.ReuseRecord = -1, false
	var tables []*fluxTable
	index := map[string]*fluxTable{}
	var types []string
	var key []bool
	var cols []string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("the answer is not Flux's CSV: " + err.Error())
		}
		switch {
		case len(rec) == 0:
		case rec[0] == "#datatype": // a new block, with annotations and a header of its own
			types, key, cols = rec[1:], nil, nil
		case rec[0] == "#group":
			key = key[:0]
			for _, g := range rec[1:] {
				key = append(key, g == "true")
			}
		case strings.HasPrefix(rec[0], "#"):
		case cols == nil:
			cols = rec[1:]
		default:
			row := rec[1:]
			at := func(c string) string {
				if i := slices.Index(cols, c); i >= 0 && i < len(row) {
					return row[i]
				}
				return ""
			}
			if slices.Contains(cols, "error") && !slices.Contains(cols, "table") { // the query failed after the answer began
				return nil, errors.New(cmpOr(at("error"), "the query failed"))
			}
			vals := make([]any, len(row))
			for i, v := range row {
				typ := ""
				if i < len(types) {
					typ = types[i]
				}
				vals[i] = convert(v, typ)
			}
			id := at("result") + "\x00" + at("table") + "\x00" + strings.Join(cols, ",")
			t := index[id]
			if t == nil {
				k := make([]bool, len(cols))
				copy(k, key)
				t = &fluxTable{cols: cols, key: k}
				index[id] = t
				tables = append(tables, t)
			}
			t.rows = append(t.rows, vals)
		}
	}
	return tables, nil
}

func convert(v, typ string) any {
	switch {
	case v == "":
		return nil
	case typ == "double" || typ == "long" || typ == "unsignedLong":
		if n, ok := number(v); ok {
			return n
		}
		return nil
	case typ == "boolean":
		return v == "true"
	}
	return v // times stay RFC 3339 text: tables show them as they are
}

// fluxPoint is a point of a Flux series: hasT is false when the table has no _time, like after mean().
type fluxPoint struct {
	t    int64
	hasT bool
	v    float64
}

type fluxSeries struct {
	labels map[string]string
	points []fluxPoint
}

// series is a Flux table as series: labels from its group key, one series per number column outside it (labeled
// _field when it isn't _value).
func (t *fluxTable) series() []fluxSeries {
	ti := slices.Index(t.cols, "_time")
	labels := map[string]string{}
	for i, c := range t.cols {
		if t.key[i] && !slices.Contains(notData, c) && len(t.rows) > 0 && t.rows[0][i] != nil {
			labels[c] = text(t.rows[0][i])
		}
	}
	var out []fluxSeries
	for i, c := range t.cols {
		if i == ti || t.key[i] || slices.Contains(notData, c) || !slices.ContainsFunc(t.rows, func(r []any) bool { return isNum(r[i]) }) {
			continue
		}
		s := fluxSeries{labels: labels}
		if c != "_value" {
			s.labels = map[string]string{"_field": c}
			for k, v := range labels {
				s.labels[k] = v
			}
		}
		for _, r := range t.rows {
			if v, ok := r[i].(float64); ok {
				p := fluxPoint{v: v}
				if ti >= 0 {
					p.t, p.hasT = nanos(r[ti])
				}
				s.points = append(s.points, p)
			}
		}
		out = append(out, s)
	}
	return out
}

// fluxTableOf is Flux tables as one table, with every column but result and table.
func fluxTableOf(tables []*fluxTable) map[string]any {
	cols := []string{}
	for _, t := range tables {
		for _, c := range t.cols {
			if c != "result" && c != "table" && !slices.Contains(cols, c) {
				cols = append(cols, c)
			}
		}
	}
	rows := [][]any{}
	for _, t := range tables {
		for _, r := range t.rows {
			row := make([]any, len(cols))
			for i, c := range cols {
				if j := slices.Index(t.cols, c); j >= 0 && j < len(r) {
					row[i] = r[j]
				}
			}
			rows = append(rows, row)
		}
	}
	return map[string]any{"kind": "table", "columns": cols, "rows": rows}
}

// ---- InfluxQL

type qlSeries struct {
	Name    string            `json:"name"`
	Tags    map[string]string `json:"tags"`
	Columns []string          `json:"columns"`
	Values  [][]any           `json:"values"`
}

// influxql runs InfluxQL, returning its series, times in milliseconds. It's a GET, which InfluxDB 1.x answers only for
// reads.
func influxql(ctx context.Context, q string) ([]qlSeries, error) {
	db, err := need("bucket", "bucket (the database, for InfluxQL)")
	if err != nil {
		return nil, err
	}
	b, err := ask(ctx, "GET", base()+"/query?"+url.Values{"db": {db}, "q": {q}, "epoch": {"ms"}}.Encode(), nil, auth("Token", map[string]string{}))
	if err != nil {
		return nil, err
	}
	var d struct {
		Error   string `json:"error"`
		Results []struct {
			Error  string     `json:"error"`
			Series []qlSeries `json:"series"`
		} `json:"results"`
	}
	if json.Unmarshal(b, &d) != nil {
		return nil, errors.New("the answer is not JSON: is the URL an InfluxDB API?")
	}
	if d.Error != "" {
		return nil, errors.New(d.Error)
	}
	var out []qlSeries
	for _, r := range d.Results {
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		out = append(out, r.Series...)
	}
	return out, nil
}

// series is an InfluxQL series as UniDash's, one per number column; ok is false when it has no time column (SHOW …).
func (s qlSeries) series() (out []any, ok bool) {
	if len(s.Columns) == 0 || s.Columns[0] != "time" {
		return nil, false
	}
	for i, c := range s.Columns[1:] {
		i++
		labels := map[string]string{"measurement": s.Name, "field": c}
		for k, v := range s.Tags {
			labels[k] = v
		}
		points := []any{}
		for _, r := range s.Values {
			if len(r) > i && isNum(r[i]) {
				ms, _ := number(r[0])
				points = append(points, map[string]any{"t": int64(ms) * 1e6, "v": r[i]})
			}
		}
		if len(points) > 0 {
			out = append(out, map[string]any{"labels": labels, "points": points})
		}
	}
	return out, true
}

func qlTable(ss []qlSeries) map[string]any {
	many := len(ss) > 1 // like SHOW TAG KEYS: a series per measurement
	cols := []string{}
	if many {
		cols = append(cols, "name")
	}
	if len(ss) > 0 {
		cols = append(cols, ss[0].Columns...)
	}
	rows := [][]any{}
	for _, s := range ss {
		for _, r := range s.Values {
			if many {
				r = append([]any{s.Name}, r...)
			}
			rows = append(rows, r)
		}
	}
	return map[string]any{"kind": "table", "columns": cols, "rows": rows}
}

// ---- SQL (InfluxDB 3)

// influxSQL runs SQL, returning its columns (in the order the rows first have them) and rows.
func influxSQL(ctx context.Context, q string) ([]string, [][]any, error) {
	db, err := need("bucket", "bucket (the database)")
	if err != nil {
		return nil, nil, err
	}
	body, _ := json.Marshal(map[string]any{"db": db, "q": q, "format": "json"})
	b, err := ask(ctx, "POST", base()+"/api/v3/query_sql", body, auth("Bearer", map[string]string{"Content-Type": "application/json"}))
	if err != nil {
		return nil, nil, err
	}
	objs, err := orderedRows(b)
	if err != nil {
		return nil, nil, err
	}
	cols := []string{}
	for _, o := range objs {
		for _, kv := range o {
			if !slices.Contains(cols, kv.k) {
				cols = append(cols, kv.k)
			}
		}
	}
	rows := [][]any{}
	for _, o := range objs {
		row := make([]any, len(cols))
		for _, kv := range o {
			row[slices.Index(cols, kv.k)] = kv.v
		}
		rows = append(rows, row)
	}
	return cols, rows, nil
}

type keyVal struct {
	k string
	v any
}

// orderedRows reads a JSON list of objects keeping each object's keys in order, as a table's columns.
func orderedRows(b []byte) ([][]keyVal, error) {
	notJSON := errors.New("the answer is not JSON: is the URL an InfluxDB 3 API?")
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil {
		return nil, notJSON
	} else if tok != json.Delim('[') {
		return nil, errors.New("unexpected answer")
	}
	var out [][]keyVal
	for dec.More() {
		if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
			return nil, errors.New("unexpected answer")
		}
		var row []keyVal
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return nil, notJSON
			}
			var v any
			if err := dec.Decode(&v); err != nil {
				return nil, notJSON
			}
			row = append(row, keyVal{tok.(string), v})
		}
		dec.Token() // }
		out = append(out, row)
	}
	return out, nil
}

// tabulate is rows as series when there's a time column (time or t) and number columns: one series per number column
// and set of the text columns' values (as labels, with field naming the column); else as a table.
func tabulate(cols []string, rows [][]any) map[string]any {
	ti := slices.IndexFunc(cols, func(c string) bool { return strings.EqualFold(c, "time") || strings.EqualFold(c, "t") })
	if ti >= 0 && len(rows) > 0 && !slices.ContainsFunc(rows, func(r []any) bool { _, ok := nanos(r[ti]); return !ok }) {
		var nums []int
		for i := range cols {
			if i != ti && !slices.ContainsFunc(rows, func(r []any) bool { return !isNum(r[i]) && r[i] != nil }) &&
				slices.ContainsFunc(rows, func(r []any) bool { return isNum(r[i]) }) {
				nums = append(nums, i)
			}
		}
		type ser struct {
			labels map[string]string
			points []map[string]any
		}
		var order []string
		byKey := map[string]*ser{}
		for _, r := range rows {
			labels := map[string]string{}
			for i, c := range cols {
				if i != ti && !slices.Contains(nums, i) && r[i] != nil {
					labels[c] = text(r[i])
				}
			}
			t, _ := nanos(r[ti])
			for _, i := range nums {
				if r[i] == nil {
					continue
				}
				l := map[string]string{"field": cols[i]}
				for k, v := range labels {
					l[k] = v
				}
				k, _ := json.Marshal(l)
				s := byKey[string(k)]
				if s == nil {
					s = &ser{labels: l}
					byKey[string(k)] = s
					order = append(order, string(k))
				}
				s.points = append(s.points, map[string]any{"t": t, "v": r[i]})
			}
		}
		if len(order) > 0 {
			series := []any{}
			for _, k := range order {
				s := byKey[k]
				sort.SliceStable(s.points, func(a, b int) bool { return s.points[a]["t"].(int64) < s.points[b]["t"].(int64) })
				series = append(series, map[string]any{"labels": s.labels, "points": s.points})
			}
			return map[string]any{"kind": "series", "series": series}
		}
	}
	return map[string]any{"kind": "table", "columns": cols, "rows": rows}
}

// ---- polling and the query action

// pollAll asks each query for its latest values, its time macros covering the last poll interval.
func pollAll(ctx context.Context, qs []query, every int) []result {
	out := make([]result, len(qs))
	for i, q := range qs {
		start := time.Now()
		now := float64(start.UnixMilli()) / 1000
		out[i].samples, out[i].err = latest(ctx, macros(q.Text, now-float64(every), now, float64(every)))
		out[i].took = time.Since(start)
	}
	return out
}

// latest is a query's latest values: Flux's each table's last value, labeled by its group key; InfluxQL's each
// series' last row, its first number, labeled by its tags; SQL's first number in the first row.
func latest(ctx context.Context, q string) ([]sample, error) {
	var out []sample
	switch language() {
	case "flux":
		tables, err := flux(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, t := range tables {
			for _, s := range t.series() {
				out = append(out, sample{sorted(s.labels), s.points[len(s.points)-1].v})
			}
		}
	case "influxql":
		ss, err := influxql(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, s := range ss {
			if len(s.Values) == 0 {
				continue
			}
			last := s.Values[len(s.Values)-1]
			for _, v := range last[min(1, len(last)):] {
				if f, ok := v.(float64); ok {
					out = append(out, sample{sorted(s.Tags), f})
					break
				}
			}
		}
	default:
		_, rows, err := influxSQL(ctx, q)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			for _, v := range rows[0] {
				if f, ok := v.(float64); ok {
					out = append(out, sample{nil, f})
					break
				}
			}
		}
	}
	return out, nil
}

func sorted(m map[string]string) [][2]string {
	out := make([][2]string, 0, len(m))
	for k, v := range m {
		out = append(out, [2]string{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// answer runs ARG_Q in the source's language over a time range, as UniDash's /api/query answers: times in nanoseconds.
func answer(ctx context.Context) (any, error) {
	from, to, step, err := window(time.Now())
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(os.Getenv("ARG_Q"))
	if q == "" {
		return nil, errors.New("give a query in q")
	}
	if err := check(); err != nil {
		return nil, err
	}
	q = macros(q, from, to, step)
	switch language() {
	case "flux":
		tables, err := flux(ctx, q)
		if err != nil {
			return nil, err
		}
		series := []any{}
		timed := true
		for _, t := range tables {
			timed = timed && slices.Contains(t.cols, "_time")
			for _, s := range t.series() {
				points := []any{}
				for _, p := range s.points {
					points = append(points, map[string]any{"t": p.t, "v": p.v})
				}
				series = append(series, map[string]any{"labels": s.labels, "points": points})
			}
		}
		if len(series) > 0 && timed {
			return map[string]any{"kind": "series", "series": series}, nil
		}
		return fluxTableOf(tables), nil
	case "influxql":
		ss, err := influxql(ctx, q)
		if err != nil {
			return nil, err
		}
		series := []any{}
		for _, s := range ss {
			conv, ok := s.series()
			if !ok {
				return qlTable(ss), nil
			}
			series = append(series, conv...)
		}
		if len(ss) == 0 {
			return qlTable(ss), nil
		}
		return map[string]any{"kind": "series", "series": series}, nil
	}
	cols, rows, err := influxSQL(ctx, q)
	if err != nil {
		return nil, err
	}
	return tabulate(cols, rows), nil
}
