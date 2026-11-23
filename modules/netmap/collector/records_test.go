package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMerge(t *testing.T) {
	want := row{"id": "x", "name": "nas", "ip": "192.168.1.9", "kind": "host", "found": "scan", "info": map[string]any{"a": 1}}
	r := merge(nil, want, 100, true)
	if r["first"] != int64(100) || r["last"] != int64(100) || r["name"] != "nas" {
		t.Errorf("new row: %v", r)
	}
	// as read back from the database: numbers are float64, json columns maps
	have := row{"id": "x", "name": "My NAS", "ip": "192.168.1.8", "kind": "host", "found": "scan", "first": 50.0, "last": 90.0,
		"info": map[string]any{"a": 1.0}, "edited": []any{"name"}}
	r = merge(have, want, 100, true)
	if r["name"] != nil || r["ip"] != "192.168.1.9" || r["last"] != int64(100) || r["first"] != nil || r["info"] != nil || r["found"] != nil {
		t.Errorf("edited name overwritten, or unchanged columns written: %v", r)
	}
	have["edited"] = map[string]any{"name": true, "ip": true}
	have["ip"], have["last"] = "192.168.1.9", 100.0
	if r := merge(have, want, 100, true); r != nil {
		t.Errorf("nothing changed, yet: %v", r)
	}
	have["hidden"] = true
	if r := merge(have, want, 200, true); r != nil {
		t.Errorf("a deleted node came back: %v", r)
	}
	manual := row{"id": "x", "found": "manual", "name": "printer"}
	r = merge(manual, want, 100, true)
	if r["found"] != nil || r["name"] != "nas" || r["first"] != int64(100) {
		t.Errorf("manual row: %v", r) // found stays manual; columns not marked edited still fill
	}
	if r := merge(row{"id": "p", "speed": 1000.0}, row{"id": "p", "speed": int64(1000)}, 5, false); r != nil {
		t.Errorf("a port without first/last changed: %v", r)
	}
}

func TestPlan(t *testing.T) {
	now := int64(10_000_000)
	day := int64(86400)
	m := &model{
		els: map[string]*element{
			"aa:00:00:00:00:01": {ID: "aa:00:00:00:00:01", Kind: "host", IP: "192.168.1.10", MAC: "aa:00:00:00:00:01", Found: "scan"},
			"ghost":             {ID: "ghost", Kind: "host", Found: "scan"},
			"sw":                {ID: "sw", Kind: "switch", Found: "snmp"},
		},
		ports: map[string]*port{"sw/1": {ID: "sw/1", Element: "sw", Name: "1"}, "ghost/eth0": {ID: "ghost/eth0", Element: "ghost", Name: "eth0"}},
		links: map[string]*link{
			"aa:00:00:00:00:01:|sw:1": {ID: "aa:00:00:00:00:01:|sw:1", A: "aa:00:00:00:00:01", B: "sw", BPort: "1", Kind: "fdb", Found: "snmp"},
			"ghost:|sw:":              {ID: "ghost:|sw:", A: "ghost", B: "sw", Kind: "gateway", Found: "scan"},
		},
		portsRead: map[string]bool{"sw": true},
	}
	have := [3]map[string]row{{
		"old-host":     {"id": "old-host", "kind": "host", "found": "scan", "last": float64(now - 40*day)},
		"old-switch":   {"id": "old-switch", "kind": "switch", "found": "snmp", "last": float64(now - 400*day)},
		"fdb-host":     {"id": "fdb-host", "found": "snmp", "last": float64(now - 31*day)},
		"manual":       {"id": "manual", "found": "manual", "last": float64(now - 400*day)},
		"edited-host":  {"id": "edited-host", "kind": "host", "found": "scan", "last": float64(now - 400*day), "edited": []any{"name"}},
		"192.168.1.10": {"id": "192.168.1.10", "kind": "host", "found": "scan", "ip": "192.168.1.10", "last": float64(now)},
		"ghost":        {"id": "ghost", "found": "scan", "hidden": true},
	}, {
		"sw/1":          {"id": "sw/1", "element": "sw", "name": "old name"},
		"sw/2":          {"id": "sw/2", "element": "sw", "name": "2"},       // gone from the switch
		"other/1":       {"id": "other/1", "element": "other", "name": "1"}, // its element wasn't read
		"sw-by-hand":    {"id": "sw-by-hand", "element": "sw", "name": "x"}, // not the module's id: made by hand
		"old-host/eth0": {"id": "old-host/eth0", "element": "old-host", "name": "eth0"},
	}, {
		"stale":     {"id": "stale", "a": "x", "b": "y", "found": "snmp", "last": float64(now - 7200)},
		"recent":    {"id": "recent", "a": "x", "b": "y", "found": "snmp", "last": float64(now - 60)},
		"manual":    {"id": "manual", "a": "x", "b": "y", "found": "manual", "last": float64(now - 7200)},
		"edited":    {"id": "edited", "a": "x", "b": "y", "found": "scan", "edited": []any{"kind"}, "last": float64(now - 7200)},
		"to-gone":   {"id": "to-gone", "a": "old-host", "b": "sw", "found": "scan", "last": float64(now - 60)},
		"tombstone": {"id": "tombstone", "a": "x", "b": "y", "found": "scan", "hidden": true, "last": float64(now - 7200)},
	}}
	m.els["isp"] = &element{ID: "isp", Kind: "isp", Found: "scan"}
	have[0]["isp-known"] = row{"id": "isp-known"}
	p := makePlan(m, have, now, 30*day, 1800)
	ids := func(rs []row) []string {
		var out []string
		for _, r := range rs {
			out = append(out, str(r["id"]))
		}
		return out
	}
	if got := ids(p.els.ups); !slices.Equal(got, []string{"aa:00:00:00:00:01", "isp", "sw"}) { // never the hidden ghost
		t.Errorf("element upserts: %v", got)
	}
	if p.els.ups[1]["name"] != "Internet" {
		t.Errorf("a new ISP: %v", p.els.ups[1])
	}
	have[0]["isp"] = row{"id": "isp", "kind": "isp", "found": "scan", "name": "Example ISP", "last": float64(now)}
	for _, u := range makePlan(m, have, now, 30*day, 1800).els.ups {
		if u["id"] == "isp" && u["name"] != nil {
			t.Errorf("a known ISP renamed: %v", u)
		}
	}
	if !slices.Equal(p.els.dels, []string{"192.168.1.10", "fdb-host", "old-host"}) {
		t.Errorf("element deletes: %v", p.els.dels)
	}
	if got := ids(p.ports.ups); !slices.Equal(got, []string{"sw/1"}) { // nothing of the hidden ghost
		t.Errorf("port upserts: %v", got)
	}
	if !slices.Equal(p.ports.dels, []string{"old-host/eth0", "sw/2"}) {
		t.Errorf("port deletes: %v", p.ports.dels)
	}
	if got := ids(p.links.ups); !slices.Equal(got, []string{"aa:00:00:00:00:01:|sw:1"}) {
		t.Errorf("link upserts: %v", got)
	}
	if !slices.Equal(p.links.dels, []string{"stale", "to-gone"}) {
		t.Errorf("link deletes: %v", p.links.dels)
	}
	after := p.applied(have)
	if after[0]["old-host"] != nil || after[0]["sw"]["found"] != "snmp" || after[0]["sw"]["first"] != now || !hidden(after[0]["ghost"]) {
		t.Errorf("applied: %v", after[0])
	}
}

// fakeRecords is UniDash's records API for one source, in memory: GET pages, POST batches of at most 1000.
type fakeRecords struct {
	mu     sync.Mutex
	tables map[string]map[string]row
	posts  int
	rows   int // upserted, all told
}

func (f *fakeRecords) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no", 401)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/feeds/self/netmap/records/")
	if !ok || strings.Contains(rest, "/") {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tables[rest]
	if t == nil {
		t = map[string]row{}
		f.tables[rest] = t
	}
	switch r.Method {
	case "GET":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		after := r.URL.Query().Get("after")
		keys := slices.Sorted(maps.Keys(t))
		out := []row{}
		var next any
		for _, k := range keys {
			if k <= after && after != "" {
				continue
			}
			if len(out) == limit {
				next = out[len(out)-1]["id"]
				break
			}
			out = append(out, t[k])
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": out, "next": next})
	case "POST":
		var b struct {
			Upsert []row    `json:"upsert"`
			Delete []string `json:"delete"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil || len(b.Upsert)+len(b.Delete) > 1000 {
			http.Error(w, fmt.Sprint("bad batch ", err), 400)
			return
		}
		cols := declaredColumns(rest) // as UniDash does: a column module.json doesn't declare is refused
		for i, u := range b.Upsert {
			for k := range u {
				if !cols[k] {
					http.Error(w, fmt.Sprintf("upsert[%d]: unknown column %q", i, k), 400)
					return
				}
			}
		}
		f.posts++
		f.rows += len(b.Upsert)
		for _, u := range b.Upsert {
			id := str(u["id"])
			cur := t[id]
			if cur == nil {
				cur = row{}
			}
			for k, v := range u {
				if v == nil {
					delete(cur, k)
				} else {
					cur[k] = v
				}
			}
			t[id] = cur
		}
		for _, d := range b.Delete {
			delete(t, d)
		}
	default:
		http.Error(w, "method", 405)
	}
}

func TestRecordsAPI(t *testing.T) {
	f := &fakeRecords{tables: map[string]map[string]row{}}
	ts := httptest.NewServer(f)
	defer ts.Close()
	rs := &records{api: &api{base: ts.URL, token: "tok", client: ts.Client()}, feed: "self/netmap"}
	var ups []row
	for i := range 2500 {
		ups = append(ups, row{"id": fmt.Sprintf("n%04d", i), "name": "x"})
	}
	ctx := context.Background()
	if err := rs.apply(ctx, "elements", ups, []string{"n0000"}); err != nil {
		t.Fatal(err)
	}
	if f.posts != 3 {
		t.Errorf("%d posts for 2501 writes", f.posts)
	}
	all, err := rs.all(ctx, "elements")
	if err != nil || len(all) != 2499 {
		t.Errorf("read back %d rows: %v", len(all), err)
	}
	bad := &records{api: &api{base: ts.URL, token: "tok", client: ts.Client()}, feed: "server/other"}
	if _, err := bad.all(ctx, "elements"); !notFound(err) {
		t.Errorf("a missing source: %v", err)
	}
}

// A whole round against the fake records: the first writes the map, the next only what changed, and what the
// user edits or deletes in between stays as they left it.
func TestMergeRounds(t *testing.T) {
	f := &fakeRecords{tables: map[string]map[string]row{}}
	ts := httptest.NewServer(f)
	defer ts.Close()
	r, s := readDevices(t)
	cfg := &config{subnets: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}, interval: 10 * time.Minute, forget: 30 * 24 * time.Hour}
	sv := &srv{cfg: cfg, api: &api{base: ts.URL, token: "tok", client: ts.Client()}, errs: map[string]string{},
		agents: map[string]*agentData{}, devices: []*device{r, s}, ispInfo: &ispInfo{IP: "203.0.113.7", Via: "snmp"}}
	sv.rs = &records{api: sv.api, feed: "self/netmap"}
	sv.mon = newMonitor(nil, newLimiter(1, 1), nil)
	ctx := context.Background()
	sv.merge(ctx)
	if len(sv.errs) > 0 {
		t.Fatal(sv.errs)
	}
	els, links := f.tables["elements"], f.tables["links"]
	if len(els) != 7 || len(links) != 6 || len(f.tables["ports"]) != 6 {
		t.Fatalf("first round: %d elements, %d links, %d ports", len(els), len(links), len(f.tables["ports"]))
	}
	first := f.rows
	f.rows = 0
	time.Sleep(1100 * time.Millisecond) // a new second: only "last" moves
	sv.merge(ctx)
	if f.rows != 13 { // 7 elements and 6 links, {id, last} each
		t.Errorf("second round wrote %d rows (first %d)", f.rows, first)
	}
	for _, u := range []map[string]row{els, links} {
		for id, r := range u {
			if r["first"] != nil && r["first"] == r["last"] {
				t.Errorf("%s: last didn't move", id)
			}
		}
	}

	// the user renames the router, deletes host B, and adds a printer by hand
	f.mu.Lock()
	els[rCh]["name"], els[rCh]["edited"] = "Main router", []any{"name"}
	els[hB]["hidden"] = true
	els["printer"] = row{"id": "printer", "found": "manual", "name": "Printer", "ip": "192.168.1.99"}
	delete(links, "00:11:22:33:44:66:|hub:00:1b:21:aa:bb:00/gi3:")
	f.mu.Unlock()
	time.Sleep(1100 * time.Millisecond)
	sv.merge(ctx)
	if els[rCh]["name"] != "Main router" || !hidden(els[hB]) || els["printer"] == nil {
		t.Errorf("edits undone: %v %v %v", els[rCh], els[hB], els["printer"])
	}
	if links["00:11:22:33:44:66:|hub:00:1b:21:aa:bb:00/gi3:"] != nil {
		t.Error("the deleted host's link came back")
	}
	if sv.tables[0]["printer"] == nil || !hidden(sv.tables[0][hB]) {
		t.Error("the kept tables don't have the user's rows")
	}

	// counted and reported: the hidden host isn't a node, the manual one is
	var msg map[string]any
	sv.model.els[rCh].device = r
	b := captureReport(t, sv)
	if err := json.Unmarshal(b, &msg); err != nil {
		t.Fatal(err)
	}
	if msg["nodeCount"] != 7.0 || msg["linkCount"] != 5.0 {
		t.Errorf("counts: %v", msg)
	}
}

func TestNoRecords(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()
	r, s := readDevices(t)
	sv := &srv{cfg: &config{interval: time.Minute, subnets: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}}, api: &api{base: ts.URL, token: "tok", client: ts.Client()}, errs: map[string]string{},
		agents: map[string]*agentData{}, devices: []*device{r, s}}
	sv.rs = &records{api: sv.api, feed: "self/netmap"}
	sv.loadTables(context.Background())
	if sv.rs != nil || !strings.Contains(sv.errs["records"], "no records for modules") {
		t.Errorf("a UniDash without records: %v", sv.errs)
	}
	sv.merge(context.Background())
	if len(sv.tables[0]) != 7 { // the map in memory: router, switch, three hosts, the switch guessed behind gi3, and the ISP
		t.Errorf("in memory: %v", slices.Sorted(maps.Keys(sv.tables[0])))
	}
}

// declaredColumns are a records table's columns in module.json, the one the module ships with.
func declaredColumns(table string) map[string]bool {
	var m struct {
		Records map[string]struct{ Columns map[string]string } `json:"records"`
	}
	b, err := os.ReadFile("../module.json")
	if err != nil || json.Unmarshal(b, &m) != nil {
		panic("module.json: " + fmt.Sprint(err))
	}
	cols := map[string]bool{}
	for c := range m.Records[table].Columns {
		cols[c] = true
	}
	return cols
}

// TestMergeStandIn: a stand-in name names a device that has none, and never replaces a name it has.
func TestMergeStandIn(t *testing.T) {
	want := row{"id": "x", "ip": "10.0.0.9", standIn: "TP-LINK"}
	if r := merge(nil, want, 1, true); r["name"] != "TP-LINK" || r[standIn] != nil {
		t.Errorf("new device: %v", r)
	}
	if r := merge(row{"id": "x", "ip": "10.0.0.9"}, want, 1, false); r["name"] != "TP-LINK" {
		t.Errorf("device without a name: %v", r)
	}
	if r := merge(row{"id": "x", "ip": "10.0.0.9", "name": "nas.lan"}, want, 1, false); r != nil {
		t.Errorf("a stand-in replaced a found name: %v", r)
	}
	if want[standIn] != "TP-LINK" {
		t.Error("merge changed the row it was given")
	}
}
