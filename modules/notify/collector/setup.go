package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// entry is one of the source's channels: a row of its channels table (or, until they've moved, a line of the old
// Channels setting), ready to send to or with what's wrong with it.
type entry struct {
	ID, Name, Kind, Note string
	Default              bool // it takes the messages that name no channel
	fields               map[string]any
	ch                   *channel
	err                  error
}

// where says what the channel sends to: a webhook by its service, or by its URL's host, which isn't secret; the
// others from their fields as written.
func (e *entry) where() string {
	switch {
	case e.ch != nil && e.ch.viaURL:
		return kindNames[e.ch.Kind] + ", from a webhook URL"
	case e.ch != nil && e.Kind == "webhook":
		if u, err := url.Parse(e.ch.URL); err == nil {
			return "Webhook · " + u.Host
		}
	}
	return where(e.Kind, e.fields)
}

// secrets are the Secrets setting's name=value lines, over those kept from the old Channels setting.
type secrets struct {
	set, kept map[string]string
	bad       []string // what's wrong with the setting's lines
}

func readSecrets(setting string, kept map[string]string) *secrets {
	s := &secrets{set: map[string]string{}, kept: kept}
	for i, line := range strings.Split(setting, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if k = strings.TrimSpace(k); !ok || !nameRe.MatchString(k) {
			s.bad = append(s.bad, fmt.Sprintf("line %d of Secrets isn't name=value, with a name of letters, digits, -, _ and .", i+1))
			continue
		}
		s.set[k] = strings.TrimSpace(v)
	}
	return s
}

func (s *secrets) look(name string) (string, bool) {
	if v, ok := s.set[name]; ok {
		return v, true
	}
	v, ok := s.kept[name]
	return v, ok
}

// load makes the rows into channels, by name: a name that's taken goes to the row whose key comes first.
func load(rows []map[string]any, sec *secrets) []*entry {
	var out []*entry
	for _, r := range rows {
		e := &entry{ID: field(r, "id"), Name: field(r, "name"), Note: field(r, "note"), Default: r["default"] != false}
		for _, k := range kinds {
			if f, ok := r[k].(map[string]any); ok {
				e.Kind, e.fields = k, f
				break
			}
		}
		e.Name = cmpOr(e.Name, e.ID)
		if !nameRe.MatchString(e.Name) {
			e.err = errors.New("a name is letters, digits, -, _ and .")
		} else {
			e.ch, e.err = build(e.Name, e.Kind, e.fields, sec.look)
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b *entry) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	for i := 1; i < len(out); i++ {
		if out[i].Name == out[i-1].Name {
			out[i].ch, out[i].err = nil, fmt.Errorf("another channel is named %s already", out[i].Name)
		}
	}
	return out
}

// moveLines turns the old Channels setting into rows of the channels table, with the secrets in its URLs (and the
// whole of a line it can't read) kept apart and the rows naming them as ${<channel>_<field>}. Names stay as they
// were, so senders and on-call's routes still find them: a line's name, else its type, with the line's number
// after it when that's taken. defaults is the old Default channels setting: empty, every channel takes messages
// that name none.
func moveLines(lines, defaults string) (rows []map[string]any, kept map[string]string) {
	kept = map[string]string{}
	takes := strings.FieldsFunc(defaults, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	seen := map[string]bool{}
	for n, line := range strings.Split(strings.ReplaceAll(lines, "\r", ""), "\n") {
		n++
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, raw := "", line
		if scheme, _, ok := strings.Cut(line, "://"); ok && strings.Contains(scheme, ":") {
			name, raw = strings.TrimSpace(line[:strings.Index(line, ":")]), strings.TrimSpace(line[strings.Index(line, ":")+1:])
		}
		var err error
		if name != "" && !nameRe.MatchString(name) {
			name, err = "", errors.New("a name can only have letters, digits, -, _ and .")
		}
		kind, f, e := fromURL(raw)
		err = cmp.Or(err, e)
		scheme, _, _ := strings.Cut(raw, "://")
		switch {
		case name == "" && err == nil:
			name, _, _ = strings.Cut(scheme, "+")
		case name == "":
			name = fmt.Sprint("line-", n)
		}
		if seen[name] {
			name = fmt.Sprint(name, "-", n)
		}
		seen[name] = true
		row := map[string]any{"id": name, "name": name, "default": len(takes) == 0 || slices.Contains(takes, name)}
		ref := func(what string) string { return stashName(name, what) }
		if err != nil {
			kept[ref("line")] = line
			row["note"] = fmt.Sprintf("Line %d of the old Channels setting couldn't be read (%v). Its text is kept as the secret %s: pick what it sends through.", n, err, ref("line"))
		} else {
			for _, k := range secretFields(kind, f) {
				if v, ok := f[k].(string); ok && v != "" {
					kept[ref(k)] = v
					f[k] = "${" + ref(k) + "}"
				}
			}
			row[kind] = f
		}
		rows = append(rows, row)
	}
	return rows, kept
}

// stashName is what a secret kept from a row is called: the row's key (made a name) and the field's,
// like channelmil3x9ab_token.
func stashName(id, field string) string {
	b := []byte(id)
	for i, c := range b {
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_' || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	return string(b[:min(len(b), 50)]) + "_" + field
}

// stash keeps the secrets pasted into rows out of the records: each goes to the source's folder, and the row is
// written again (by the module itself) with ${<row>_<field>} in its place, so the value sat in the records only for
// that moment. rows change in place once the value is kept, so the channel works at once, even if the write fails.
func stash(ctx context.Context, a *api, dir string, rows []map[string]any) error {
	add := map[string]string{}
	fixed := map[string]map[string]any{} // row key → its kind's column, with references
	for _, r := range rows {
		id := field(r, "id")
		for _, k := range kinds {
			f, ok := r[k].(map[string]any)
			if !ok {
				continue
			}
			obj := maps.Clone(f)
			for _, sf := range secretFields(k, f) {
				if v := field(f, sf); v != "" && !refRe.MatchString(v) && id != "" {
					add[stashName(id, sf)] = v
					obj[sf] = "${" + stashName(id, sf) + "}"
					fixed[id] = map[string]any{k: obj}
				}
			}
			break
		}
	}
	if len(add) == 0 {
		return nil
	}
	if err := keep(dir, add); err != nil {
		return err
	}
	for _, r := range rows {
		maps.Copy(r, fixed[field(r, "id")])
	}
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(fixed)) {
		errs = append(errs, a.put(ctx, id, fixed[id]))
	}
	return errors.Join(errs...)
}

// prune forgets kept secrets no row names any more, once their row is gone too: a secret just kept for a row this
// read predates stays.
func prune(dir string, rows []map[string]any) {
	if dir == "" {
		return
	}
	defer lock(dir)()
	kept := readKept(dir)
	all, _ := json.Marshal(rows)
	n := len(kept)
	for k := range kept {
		used := strings.Contains(string(all), "${"+k+"}")
		for _, r := range rows {
			used = used || strings.HasPrefix(k, stashName(field(r, "id"), ""))
		}
		if !used {
			delete(kept, k)
		}
	}
	if len(kept) != n {
		writeJSON(filepath.Join(dir, "secrets.json"), kept)
	}
}
