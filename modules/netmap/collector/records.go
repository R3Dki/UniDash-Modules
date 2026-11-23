package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// api talks to UniDash with the source's token, as `unidash api` does: from the environment, never a command line.
type api struct {
	base, token string
	client      *http.Client
}

type httpError struct {
	status int
	body   string
}

func (e *httpError) Error() string { return fmt.Sprintf("%d %s", e.status, e.body) }

func notFound(err error) bool {
	he, ok := err.(*httpError)
	return ok && he.status == http.StatusNotFound
}

func (a *api) do(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.base, "/")+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &httpError{resp.StatusCode, clean(string(b))}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// records are the source's tables in UniDash's database. A module names its own feed self/<module>.
type records struct {
	api  *api
	feed string // self/netmap, or another feed in tests
}

func (rs *records) path(table string) string { return "/api/feeds/" + rs.feed + "/records/" + table }

// all reads a whole table, a page at a time.
func (rs *records) all(ctx context.Context, table string) (map[string]row, error) {
	out := map[string]row{}
	after := ""
	for page := 0; page < 1000; page++ {
		q := url.Values{"limit": {"1000"}}
		if after != "" {
			q.Set("after", after)
		}
		var res struct {
			Rows []row `json:"rows"`
			Next any   `json:"next"`
		}
		if err := rs.api.do(ctx, "GET", rs.path(table)+"?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		for _, r := range res.Rows {
			if id := str(r["id"]); id != "" {
				out[id] = r
			}
		}
		if res.Next == nil || len(res.Rows) == 0 {
			return out, nil
		}
		after = fmt.Sprint(res.Next)
	}
	return out, nil
}

// apply writes upserts and deletes in batches of at most 1000, each atomic.
func (rs *records) apply(ctx context.Context, table string, ups []row, dels []string) error {
	for len(ups)+len(dels) > 0 {
		nu := min(len(ups), 1000)
		nd := min(len(dels), 1000-nu)
		body := map[string]any{}
		if nu > 0 {
			body["upsert"] = ups[:nu]
		}
		if nd > 0 {
			body["delete"] = dels[:nd]
		}
		if err := rs.api.do(ctx, "POST", rs.path(table), body, nil); err != nil {
			return fmt.Errorf("%s: %v", table, err)
		}
		ups, dels = ups[nu:], dels[nd:]
	}
	return nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func hidden(r row) bool {
	switch v := r["hidden"].(type) {
	case bool:
		return v
	case float64:
		return v != 0
	}
	return false
}

// edited is the columns the editor marked as set by hand: a list of names, or an object with them as keys.
func edited(r row) map[string]bool {
	out := map[string]bool{}
	switch v := r["edited"].(type) {
	case []any:
		for _, c := range v {
			if s, ok := c.(string); ok {
				out[s] = true
			}
		}
	case map[string]any:
		for k, x := range v {
			if x != false && x != nil {
				out[k] = true
			}
		}
	case string:
		for _, c := range strings.Split(v, ",") {
			out[strings.TrimSpace(c)] = true
		}
	}
	return out
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// merge is what a found row changes in the row kept: the columns that differ, never one edited by hand, never
// a hidden row (a node or link the user deleted stays deleted), the found method unless it's manual, first only
// once, and last when it's seen. nil when nothing changes.
func merge(have, want row, now int64, seen bool) row {
	if have != nil && hidden(have) {
		return nil
	}
	if s, ok := want[standIn]; ok { // a stand-in name, for a device that has no name yet: never over one it has
		want = maps.Clone(want)
		delete(want, standIn)
		if have == nil || have["name"] == nil {
			want["name"] = s
		}
	}
	if have == nil {
		r := row{}
		for k, v := range want {
			r[k] = v
		}
		if seen {
			r["first"], r["last"] = now, now
		}
		return r
	}
	ed := edited(have)
	r := row{}
	for k, v := range want {
		if k == "id" || ed[k] || k == "found" && str(have["found"]) == "manual" || same(have[k], v) {
			continue
		}
		r[k] = v
	}
	if seen {
		if have["first"] == nil && !ed["first"] {
			r["first"] = now
		}
		if num(have["last"]) != now {
			r["last"] = now
		}
	}
	if len(r) == 0 {
		return nil
	}
	r["id"] = want["id"]
	return r
}

// auto says a row was made by a scan and never touched by hand: only those are ever removed.
func auto(r row) bool {
	f := str(r["found"])
	return f != "" && f != "manual" && !hidden(r) && len(edited(r)) == 0
}

// plan is the writes that bring the tables from what's kept to what this round found.
type plan struct {
	els, ports, links struct {
		ups  []row
		dels []string
	}
}

// makePlan compares. Elements: found ones upserted; hosts a scan found and no longer sees removed after forget
// seconds, and so are rows keyed by an address once the host is known by its MAC; switches guessed behind a port
// after stale seconds. Ports: those of elements whose ports were read this round, exactly. Links: found ones
// upserted; ones a scan made and no longer finds, after stale seconds, or at once for a guess of where a node is (its
// gateway, a switch) when both ends are still there; a guess of a node's gateway at once when the node was put
// behind another by hand. Nothing of a node the user deleted (hidden) is written.
func makePlan(m *model, have [3]map[string]row, now, forget, stale int64) *plan {
	p := &plan{}
	els, ports, links := m.rows()
	byIP := map[string]bool{}
	for _, r := range els {
		if ip := str(r["ip"]); ip != "" && ip != str(r["id"]) {
			byIP[ip] = true
		}
	}
	for _, id := range sortedKeys(els) {
		if have[0][id] == nil && els[id]["kind"] == "isp" && els[id]["name"] == nil {
			els[id]["name"] = "Internet" // a new ISP's name until its AS is known; a lookup failing later doesn't rename it
		}
		if r := merge(have[0][id], els[id], now, true); r != nil {
			p.els.ups = append(p.els.ups, r)
		}
	}
	for _, id := range sortedKeys(have[0]) {
		r := have[0][id]
		if _, found := els[id]; found || !auto(r) || str(r["found"]) != "scan" && str(r["found"]) != "snmp" {
			continue
		}
		if strings.HasPrefix(id, "hub:") { // a switch guessed behind a port goes when the guess does
			if num(r["last"]) < now-stale {
				p.els.dels = append(p.els.dels, id)
			}
			continue
		}
		if cmpOr(str(r["kind"]), "host") != "host" {
			continue // only hosts go by themselves: routers, switches and the rest stay until removed by hand
		}
		_, errIP := netip.ParseAddr(id)
		if forget > 0 && num(r["last"]) < now-forget || errIP == nil && byIP[id] {
			p.els.dels = append(p.els.dels, id)
		}
	}
	tomb := func(el string) bool { return have[0][el] != nil && hidden(have[0][el]) } // a node the user deleted
	for _, id := range sortedKeys(ports) {
		if tomb(str(ports[id]["element"])) {
			continue
		}
		if r := merge(have[1][id], ports[id], now, false); r != nil {
			p.ports.ups = append(p.ports.ups, r)
		}
	}
	gone := map[string]bool{}
	for _, id := range p.els.dels {
		gone[id] = true
	}
	for _, id := range sortedKeys(have[1]) {
		el := str(have[1][id]["element"])
		if _, found := ports[id]; !found && (m.portsRead[el] && strings.HasPrefix(id, el+"/") || gone[el]) {
			p.ports.dels = append(p.ports.dels, id)
		}
	}
	// nodes put behind another by hand: a link made by hand replaces the scan's guess of where its second end is (the
	// editor writes the node behind second), or its first, when only that one isn't network gear
	kindOf := func(id string) string { return cmpOr(str(els[id]["kind"]), str(have[0][id]["kind"])) }
	gear := func(id string) bool {
		return slices.Contains([]string{"router", "switch", "ap", "firewall", "isp"}, kindOf(id))
	}
	byHand := map[string]bool{}
	for _, r := range have[2] {
		if str(r["found"]) != "manual" || hidden(r) {
			continue
		}
		a, b := str(r["a"]), str(r["b"])
		if gear(b) && !gear(a) {
			a, b = b, a
		}
		byHand[b] = true
	}
	for _, id := range sortedKeys(links) {
		if tomb(str(links[id]["a"])) || tomb(str(links[id]["b"])) {
			continue
		}
		if l := m.links[id]; l != nil && l.leaf != "" && byHand[l.leaf] {
			if r := have[2][id]; r != nil && auto(r) {
				p.links.dels = append(p.links.dels, id)
			}
			continue
		}
		if r := merge(have[2][id], links[id], now, true); r != nil {
			p.links.ups = append(p.links.ups, r)
		}
	}
	for _, id := range sortedKeys(have[2]) {
		r := have[2][id]
		_, found := links[id]
		_, seenA := els[str(r["a"])]
		_, seenB := els[str(r["b"])]
		// a guess of where a node is, worked out again every round, goes at once when both ends are still there:
		// the node is elsewhere now (behind a switch, say)
		moved := (str(r["via"]) == "gateway" || str(r["via"]) == "guess") && seenA && seenB
		if !found && auto(r) && (moved || num(r["last"]) < now-stale || gone[str(r["a"])] || gone[str(r["b"])]) {
			p.links.dels = append(p.links.dels, id)
		}
	}
	return p
}

func sortedKeys(m map[string]row) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// applied is the tables as they'll be once the plan is written: for counting and for what to watch.
func (p *plan) applied(have [3]map[string]row) [3]map[string]row {
	var out [3]map[string]row
	for i, w := range []struct {
		ups  []row
		dels []string
	}{p.els, p.ports, p.links} {
		t := map[string]row{}
		for k, v := range have[i] {
			t[k] = v
		}
		for _, u := range w.ups {
			id := str(u["id"])
			r := row{}
			for k, v := range t[id] {
				r[k] = v
			}
			for k, v := range u {
				r[k] = v
			}
			t[id] = r
		}
		for _, d := range w.dels {
			delete(t, d)
		}
		out[i] = t
	}
	return out
}

// write sends the plan: the deletes first, so a table at its row limit (Server settings → Rules) still gets
// cleaned up, then elements before the ports and links that point at them. A table that fails doesn't stop the rest.
func (p *plan) write(ctx context.Context, rs *records) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return errors.Join(rs.apply(ctx, "links", nil, p.links.dels), rs.apply(ctx, "ports", nil, p.ports.dels),
		rs.apply(ctx, "elements", nil, p.els.dels), rs.apply(ctx, "elements", p.els.ups, nil),
		rs.apply(ctx, "ports", p.ports.ups, nil), rs.apply(ctx, "links", p.links.ups, nil))
}
