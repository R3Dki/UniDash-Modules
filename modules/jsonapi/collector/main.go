// Command collector polls a data source's queries for UniDash and answers its query action. The queries are rows of
// the source's records, read again as they change.
//
//	collector          polls the queries every SETTING_INTERVAL seconds, printing a message each time: how the poll
//	                   went, and every value, which UniDash keeps in the module's history tables
//	collector query    runs ARG_Q over ARG_FROM to ARG_TO (step ARG_STEP) and prints it as UniDash's /api/query does
package main

// main.go is the same in the prometheus, influxdb and jsonapi modules; what each does with its data source is in its
// own file.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 {
		os.Exit(action(os.Args[1], os.Stdout))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// action runs one of the module's actions: query, for the query panel and widgets. The one that says who may edit
// the table has nothing to do.
func action(name string, w io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	var out any
	err := fmt.Errorf("no action %q", name)
	switch name {
	case "query":
		out, err = answer(ctx)
	case "edit-" + table:
		fmt.Fprintf(w, "Edit them in the widget: this action only says who may.\n")
		return 0
	}
	if err != nil {
		out = map[string]any{"error": err.Error()}
	}
	b, _ := json.Marshal(out)
	w.Write(append(b, '\n'))
	if err != nil {
		return 1
	}
	return 0
}

// query is one row of the source's table: what to ask and how to show its values.
type query struct {
	ID, Name   string
	Text, Time string // the query (or path), and for a JSON API the path of each value's time
	Unit       string
	Warn, Bad  *float64
	Off        bool
}

// sample is one series' value: its labels (sorted), and a number or, from a JSON API, text.
type sample struct {
	labels [][2]string
	value  any
}

// result is what one query gave.
type result struct {
	samples []sample
	err     error
	took    time.Duration
}

var nameRe = regexp.MustCompile(`^[A-Za-z_][\w-]{0,63}$`)

// asQuery reads a row of the table.
func asQuery(r map[string]any) query {
	s := func(k string) string { v, _ := r[k].(string); return strings.TrimSpace(v) }
	f := func(k string) *float64 {
		if n, ok := number(r[k]); ok {
			return &n
		}
		return nil
	}
	q := query{ID: s("id"), Name: s("name"), Unit: s("unit"), Warn: f("warn"), Bad: f("bad"), Off: r["enabled"] == false}
	q.Text, q.Time = rowQuery(r)
	return q
}

// imported are an old setting's lines as rows, a query a line, with stable keys in its order, so moving it again
// writes the same rows. A dot in a name becomes _, as names are letters, digits, _ and - now. A line put aside with #
// that reads as one becomes a query that's off; other comments are dropped. A line that doesn't read as name: query
// keeps all of it as its query, named query3 and so on, to fix in its form.
func imported(text string) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		off := strings.HasPrefix(line, "#")
		if off {
			line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		}
		if line == "" {
			continue
		}
		name, rest, ok := strings.Cut(line, ":")
		name, rest = strings.ReplaceAll(strings.TrimSpace(name), ".", "_"), strings.TrimSpace(rest)
		if !ok || rest == "" || !nameRe.MatchString(name) {
			if off {
				continue
			}
			name, rest = fmt.Sprintf("%s%d", thing, len(out)+1), line
		}
		row := importRow(name, rest)
		row["id"], row["enabled"] = fmt.Sprintf("%s%03d", prefix, len(out)+1), !off
		out = append(out, row)
	}
	return out
}

// run polls the queries until ctx ends, reading them again whenever the table changes.
func run(ctx context.Context, w io.Writer) error {
	every, err := interval(os.Getenv("SETTING_INTERVAL"))
	if err != nil {
		return err
	}
	api := newAPI()
	old := imported(os.Getenv("SETTING_" + strings.ToUpper(movedKey)))
	changed := make(chan struct{}, 1)
	if api != nil {
		go api.follow(ctx, table, func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		})
	}
	var rows []query
	have := false
	trouble := ""         // why it can't read its queries, or move the old setting into them
	load := func() bool { // whether the queries changed
		var got []map[string]any
		var err error
		if api == nil {
			got = old // run by hand: the setting, as before
		} else if got, err = api.rows(ctx, table); err == nil && len(old) > 0 {
			err = move(ctx, api, old, got)
			if err == nil {
				old = nil
				got, err = api.rows(ctx, table)
			}
		}
		if err != nil {
			trouble = err.Error()
			if have {
				return false
			}
			got = old // until it can read them: what the old setting has
		} else {
			trouble = ""
		}
		qs := make([]query, 0, len(got))
		for _, r := range got {
			qs = append(qs, asQuery(r))
		}
		same := have && slices.EqualFunc(qs, rows, func(a, b query) bool { return fmt.Sprint(a) == fmt.Sprint(b) })
		rows, have = qs, true
		return !same
	}
	load()
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
			// a few changes in a row (a batch, the first connect) make one poll, and only if the queries changed
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(500 * time.Millisecond):
			}
			if !load() {
				continue
			}
		case <-tick.C:
			load() // also when the stream is down, changes are read by the next poll
		}
		start := time.Now()
		msgs := poll(ctx, rows, every, trouble)
		if ctx.Err() != nil {
			return nil
		}
		if err := write(w, msgs); err != nil {
			return nil // UniDash went away
		}
		tick.Reset(time.Duration(every)*time.Second - time.Since(start))
	}
}

// move copies the old setting's rows into the table, those whose keys aren't there yet, then takes the setting away.
func move(ctx context.Context, api *ownAPI, old, have []map[string]any) error {
	there := map[string]bool{}
	for _, r := range have {
		if id, ok := r["id"].(string); ok {
			there[id] = true
		}
	}
	var add []map[string]any
	for _, r := range old {
		if !there[r["id"].(string)] {
			add = append(add, r)
		}
	}
	if len(add) > 0 {
		if err := api.upsert(ctx, table, add); err != nil {
			return fmt.Errorf("moving the %s setting into its records: %v", movedKey, err)
		}
	}
	if err := api.dropSetting(ctx, movedKey); err != nil {
		return fmt.Errorf("taking away the %s setting, now in its records: %v", movedKey, err)
	}
	return nil
}

// write prints the messages, a line each.
func write(w io.Writer, msgs []map[string]any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, m := range msgs {
		if err := enc.Encode(m); err != nil {
			return err
		}
	}
	return nil
}

const (
	perMessage = 256 // the most values one message saves (UniDash's limit for a table from an array)
	rowsMax    = 10  // the most series the status gives each query, for the widget of one
)

// poll asks every query that's on and returns its messages. The last is how the poll went: connected, ms (the whole
// poll), failing and the rest of the main table's columns; results, a row per value (and per query that failed),
// which UniDash keeps in the module's table of values, keyed by name and series; and queries and q, every query's
// state and latest values, for the widgets. Past 256 values, those after the first 256 go first, in messages of
// their own, so every one is kept and the last message lists the first.
func poll(ctx context.Context, rows []query, every int, trouble string) []map[string]any {
	start := time.Now()
	problem := check()
	res := make([]result, len(rows))
	var ask []query
	var at []int
	seen := map[string]bool{}
	for i, q := range rows {
		switch {
		case q.Off:
		case !nameRe.MatchString(q.Name):
			res[i].err = fmt.Errorf("give it a name: letters, digits, _ and -, starting with a letter")
		case seen[q.Name]:
			res[i].err = fmt.Errorf("another %s is called %s: give it a name of its own", thing, q.Name)
		case q.Text == "":
			res[i].err = fmt.Errorf("give it %s", what)
		case problem != nil:
			res[i].err = problem
		default:
			ask, at = append(ask, q), append(at, i)
		}
		seen[q.Name] = seen[q.Name] || !q.Off
	}
	if len(ask) > 0 {
		for j, r := range pollAll(ctx, ask, every) {
			res[at[j]] = r
		}
	}
	took := time.Since(start)

	results, queries, q := []map[string]any{}, []map[string]any{}, map[string]any{}
	values, failing, off, unreached := 0, 0, 0, 0
	for i, row := range rows {
		r := res[i]
		name := cmp.Or(row.Name, row.ID)
		qr := map[string]any{"id": row.ID, "name": name, "state": "off", "n": len(r.samples), "ms": r.took.Milliseconds()}
		var mine []map[string]any
		switch {
		case row.Off:
			off++
		case r.err != nil || len(r.samples) == 0:
			qr["state"], qr["error"] = "empty", "no data"
			if r.err != nil {
				qr["state"], qr["error"] = "failed", r.err.Error()
			}
			failing++
			if _, ok := r.err.(netError); ok {
				unreached++
			}
			el := map[string]any{"id": row.ID, "name": name, "series": name, "state": qr["state"], "note": qr["error"]}
			if r.took > 0 { // asked, and so timed
				el["ms"] = qr["ms"]
			}
			results = append(results, el)
		default:
			worst := map[string]int{"plain": 0, "good": 1, "warn": 2, "bad": 3}
			state := ""
			for n, sm := range r.samples {
				values++
				st, shown, label := level(sm.value, row.Warn, row.Bad), show(sm.value, row.Unit), seriesName(row.Name, sm.labels)
				if state == "" || worst[st] > worst[state] {
					state = st
				}
				el := map[string]any{"id": row.ID, "name": row.Name, "series": label, "shown": shown, "state": st}
				if f, isNum := sm.value.(float64); isNum {
					el["value"] = f
				} else {
					el["text"] = sm.value // a JSON API's text
				}
				if len(sm.labels) > 0 {
					el["labels"] = labelText(sm.labels)
				}
				if n == 0 {
					el["ms"] = qr["ms"] // once a query, so its time's history isn't one point per series
					qr["shown"] = shown
					if v, ok := el["value"]; ok {
						qr["value"] = v
					}
				}
				results = append(results, el)
				if len(r.samples) > 1 && len(mine) < rowsMax {
					mine = append(mine, map[string]any{"series": label, "labels": labelText(sm.labels), "shown": shown, "state": st})
				}
			}
			qr["state"] = state
		}
		queries = append(queries, qr)
		if row.Off && seen[name] || q[name] != nil {
			continue
		}
		one := map[string]any{"id": row.ID, "name": name, "title": name, "state": qr["state"], "is": map[string]bool{qr["state"].(string): true},
			"n": qr["n"], "ms": qr["ms"]}
		for _, k := range []string{"value", "shown", "error"} {
			if v, ok := qr[k]; ok {
				one[k] = v
			}
		}
		if row.Unit != "" {
			one["unit"], one["title"] = row.Unit, fmt.Sprintf("%s (%s)", name, row.Unit)
		}
		if mine != nil {
			one["rows"] = mine
		}
		q[name] = one
	}

	last := map[string]any{"time": start.Unix(), "connected": problem == nil && (len(ask) == 0 || unreached < len(ask)),
		"ms": took.Milliseconds(), "failing": failing, "count": len(rows) - off, "values": values, "off": off, "every": every,
		"queries": queries, "q": q}
	if problem != nil {
		last["error"] = problem.Error()
	}
	if trouble != "" {
		last["problem"] = trouble
	}
	var msgs []map[string]any
	for i := perMessage; i < len(results); i += perMessage {
		msgs = append(msgs, map[string]any{"results": results[i:min(i+perMessage, len(results))]})
	}
	last["results"] = results[:min(perMessage, len(results))]
	return append(msgs, last)
}

// seriesName is a series as Prometheus writes one: name{instance="a:9100",job="node"}; the name alone without labels.
func seriesName(name string, labels [][2]string) string {
	if len(labels) == 0 {
		return name
	}
	return name + "{" + strings.ReplaceAll(labelText(labels), ", ", ",") + "}"
}

// labelText is a series' labels for a table's column: instance="a:9100", job="node".
func labelText(labels [][2]string) string {
	parts := make([]string, len(labels))
	for i, l := range labels {
		b, _ := json.Marshal(l[1])
		parts[i] = l[0] + "=" + string(b)
	}
	return strings.Join(parts, ", ")
}

// sortedLabels are a series' labels in key order, without Prometheus's __name__.
func sortedLabels(m map[string]any) [][2]string {
	out := make([][2]string, 0, len(m))
	for k, v := range m {
		if k == "__name__" || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			s = fmt.Sprint(v)
		}
		out = append(out, [2]string{k, s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}
