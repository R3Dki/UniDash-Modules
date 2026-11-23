package main

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const easyPorts = `<script>
var max_port_num = 5;
var port_middle_num  = 16;
var all_info = {
state:[1,1,1,1,1,0,0],
link_status:[6,0,5,6,2,0,0],
pkts:[100,0,200,0, 0,0,0,0, 30,1,40,0, 4294967290,0,5,0, 7,0,8,0, 0,0,0,0,0,0,0,0,]
};
</script>`

func TestParseEasyPorts(t *testing.T) {
	ps, err := parseEasyPorts(easyPorts)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 5 || ps["Port 1"] != (portCount{index: 1, tx: 100, rx: 200, bits: 32, up: true, speed: 1000}) || ps["Port 2"].up ||
		ps["Port 3"].speed != 100 || ps["Port 4"].tx != 4294967290 || ps["Port 5"].speed != 10 {
		t.Errorf("ports: %+v", ps)
	}
	if _, err := parseEasyPorts(`<script>var logonInfo = new Array(0,0,0);</script>`); err == nil {
		t.Error("the login page read as ports")
	}
}

// A fake Easy Smart switch: the login form, a session by cookie, and the pages behind it.
func TestEasySmart(t *testing.T) {
	var mu sync.Mutex
	logins, logouts := 0, 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		login := `<script>var logonInfo = new Array(%d,0,0);</script><form action="/logon.cgi">`
		switch r.URL.Path {
		case "/logon.cgi":
			r.ParseForm()
			if r.Form.Get("username") != "admin" || r.Form.Get("password") != "pw" || r.Form.Get("logon") != "Login" {
				fmt.Fprintf(w, login, 1)
				return
			}
			logins++
			http.SetCookie(w, &http.Cookie{Name: "H_P_SSID", Value: fmt.Sprint(logins)})
			fmt.Fprintf(w, login, 0)
		case "/Logout.htm":
			logouts++
		default:
			if c, err := r.Cookie("H_P_SSID"); err != nil || c.Value != fmt.Sprint(logins) {
				fmt.Fprintf(w, login, 0)
				return
			}
			switch r.URL.Path {
			case "/SystemInfoRpm.htm":
				fmt.Fprint(w, `<script>var info_ds = {descriStr:["Office"], hardwareStr:["TL-SG108E 4.0"]};</script>`)
			case "/PortStatisticsRpm.htm":
				fmt.Fprint(w, easyPorts)
			}
		}
	}))
	defer ts.Close()
	host := strings.TrimPrefix(ts.URL, "http://")
	ctx := context.Background()
	e := newEasySmart(host, "admin", "pw")
	if m, err := e.model(ctx); err != nil || m != "TL-SG108E" {
		t.Fatalf("model %q: %v", m, err)
	}
	if ps, err := e.ports(ctx); err != nil || len(ps) != 5 {
		t.Fatalf("ports %v: %v", ps, err)
	}
	mu.Lock()
	logins++ // the session ends: the next page logs in again
	mu.Unlock()
	if ps, err := e.ports(ctx); err != nil || len(ps) != 5 || logins != 3 {
		t.Errorf("after the session ended: %v %v, %d logins", ps, err, logins)
	}
	e.logout(ctx)
	if logouts != 1 {
		t.Errorf("%d logouts", logouts)
	}
	if _, err := newEasySmart(host, "admin", "wrong").model(ctx); err == nil || !strings.Contains(err.Error(), "password is wrong") {
		t.Errorf("a wrong password: %v", err)
	}
}

// fakeSwitch is a switch on a network: which port leads to each address, and the server's port. Packets sent to an
// address go out by its port and in by the server's (or the uplink, the server being beyond it); other traffic
// trickles on every port.
type fakeSwitch struct {
	mu     sync.Mutex
	ports  map[string]*portCount
	at     map[string]string // address → port toward it ("" not through the switch)
	server string            // the port the server comes in by
	noise  *rand.Rand
}

func (f *fakeSwitch) read(context.Context) (map[string]portCount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]portCount{}
	for n, p := range f.ports {
		p.tx += f.noise.Uint64N(8) // background traffic
		p.rx += f.noise.Uint64N(8)
		out[n] = *p
	}
	return out, nil
}

func (f *fakeSwitch) send(_ context.Context, ip string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.at[ip]; p != "" && p != f.server {
		f.ports[p].tx += 100
		f.ports[f.server].rx += 100
	}
	return 100
}

func newFake(server string, at map[string]string) *fakeSwitch {
	f := &fakeSwitch{ports: map[string]*portCount{}, at: at, server: server, noise: rand.New(rand.NewPCG(1, 2))}
	for i := 1; i <= 8; i++ {
		f.ports[fmt.Sprint("Port ", i)] = &portCount{index: i, bits: 32, tx: 4294967000} // near a wrap
	}
	return f
}

func TestTrace(t *testing.T) {
	defer func(w [2]time.Duration) { traceWait = w }(traceWait)
	traceWait = [2]time.Duration{50 * time.Millisecond, 10 * time.Millisecond}
	ctx := context.Background()
	hosts := []target{{"10.0.0.3", "m3"}, {"10.0.0.4", "m4"}, {"10.0.0.5", "m5"}, {"10.0.0.9", "m9"}}
	// the server behind the switch on port 2, the router beyond port 1; m4 and m5 share port 4; m9 is beyond the uplink
	f := newFake("Port 2", map[string]string{"10.0.0.1": "Port 1", "10.0.0.3": "Port 3", "10.0.0.4": "Port 4", "10.0.0.5": "Port 4", "10.0.0.9": "Port 1"})
	r, err := trace(ctx, f.read, f.send, target{"10.0.0.1", "gw"}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"m3": "Port 3", "m4": "Port 4", "m5": "Port 4"}
	if !maps.Equal(r.at, want) || r.uplink != "Port 1" || r.server != "Port 2" {
		t.Errorf("server behind: %+v", r)
	}
	// the server beyond the switch, on the router's side: the router's burst doesn't cross it; the uplink is where bursts come in
	f = newFake("Port 1", map[string]string{"10.0.0.3": "Port 3", "10.0.0.4": "Port 4", "10.0.0.5": "Port 4"})
	r, err = trace(ctx, f.read, f.send, target{"10.0.0.1", "gw"}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(r.at, want) || r.uplink != "Port 1" || r.server != "" {
		t.Errorf("server beyond: %+v", r)
	}
	// nothing crosses it
	f = newFake("Port 1", map[string]string{})
	if r, _ = trace(ctx, f.read, f.send, target{"10.0.0.1", "gw"}, hosts); len(r.at) != 0 || r.uplink != "" {
		t.Errorf("nothing behind: %+v", r)
	}
}

func TestTracer(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := &tracer{now: func() time.Time { return now }, sw: map[string]*swTrace{}}
	hs := []target{{"10.0.0.3", "m3"}, {"10.0.0.4", "m4"}}
	if len(tr.due("sw", hs)) != 2 || tr.picture("sw", hs) != nil {
		t.Fatal("a new switch")
	}
	tr.keep("sw", &traceResult{at: map[string]string{"m3": "Port 3"}, uplink: "Port 1"}, hs)
	now = now.Add(time.Hour)
	hs = append(hs, target{"10.0.0.5", "m5"})
	if d := tr.due("sw", hs); len(d) != 1 || d[0].mac != "m5" {
		t.Errorf("due: %v", d)
	}
	tr.keep("sw", &traceResult{at: map[string]string{"m5": "Port 5"}}, hs[2:]) // a trace that didn't cross: the uplink stays
	if p := tr.picture("sw", hs[1:]); !maps.Equal(p.at, map[string]string{"m5": "Port 5"}) || p.uplink != "Port 1" {
		t.Errorf("picture: %+v", p) // m3 is gone from the map: not in it
	}
	now = now.Add(24 * time.Hour)
	if len(tr.due("sw", hs)) != 3 {
		t.Error("not traced again after a day")
	}
}

// The map from a traced switch: hosts on its ports, two sharing one behind a switch of their own, the server on its
// port, the switch's own link to the router on its uplink.
func TestBuildTraced(t *testing.T) {
	self := &machine{Host: "srv", Gateway: "10.0.0.1", GatewayMAC: "gg:00:00:00:00:01", Iface: "eth0",
		Ifaces: []iface{{Name: "eth0", MAC: "aa:00:00:00:00:09", IPs: []string{"10.0.0.9/24"}, Type: "ethernet"}}}
	hosts := []host{{IP: "10.0.0.1", MAC: "gg:00:00:00:00:01"}, {IP: "10.0.0.2", MAC: "50:c7:bf:00:00:02", Kind: "switch"},
		{IP: "10.0.0.3", MAC: "aa:00:00:00:00:03"}, {IP: "10.0.0.4", MAC: "aa:00:00:00:00:04"}, {IP: "10.0.0.5", MAC: "aa:00:00:00:00:05"},
		{IP: "10.0.0.6", MAC: "aa:00:00:00:00:06"}}
	sw := &switchInfo{ip: "10.0.0.2", model: "TL-SG108E", ports: map[string]portCount{"Port 1": {index: 1, up: true, speed: 1000}, "Port 2": {index: 2}},
		trace: &traceResult{uplink: "Port 1", server: "Port 2", at: map[string]string{"aa:00:00:00:00:03": "Port 3", "aa:00:00:00:00:04": "Port 4", "aa:00:00:00:00:05": "Port 4"}}}
	m := build(inputs{self: self, hosts: hosts, scope: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}, switches: []*switchInfo{sw}, guessBehind: true})
	s := "50:c7:bf:00:00:02"
	ids := linkIDs(m)
	for _, id := range []string{
		s + ":Port 3|aa:00:00:00:00:03:",           // alone on port 3
		s + ":Port 4|hub:" + s + "/Port 4:",        // two on port 4: a switch there
		"aa:00:00:00:00:04:|hub:" + s + "/Port 4:", //
		s + ":Port 2|aa:00:00:00:00:09:",           // the server on port 2
		s + ":Port 1|gg:00:00:00:00:01:",           // the switch's own link, on its uplink
		"aa:00:00:00:00:06:|gg:00:00:00:00:01:",    // not traced: its gateway (not a guess behind: the switch is traced)
	} {
		if !slices.Contains(ids, id) {
			t.Errorf("no link %s in %q", id, ids)
		}
	}
	if l := m.links[s+":Port 3|aa:00:00:00:00:03:"]; l.Via != "trace" || l.Kind != "cable" || l.Guess {
		t.Errorf("traced link: %+v", l)
	}
	if e := m.els[s]; e.Kind != "switch" || e.Model != "TL-SG108E" || m.ports[s+"/Port 1"].Speed != 1000 || m.ports[s+"/Port 2"].State != "down" {
		t.Errorf("switch %+v, ports %+v %+v", e, m.ports[s+"/Port 1"], m.ports[s+"/Port 2"])
	}
}

// A switch nothing sees into: the devices that look wired are guessed behind it, Wi-Fi ones stay on the router; with
// two such switches, nobody knows which: no guess.
func TestGuessBehind(t *testing.T) {
	self := &machine{Host: "srv", Gateway: "10.0.0.1", GatewayMAC: "gg:00:00:00:00:01", Iface: "eth0",
		Ifaces: []iface{{Name: "eth0", MAC: "00:00:00:00:00:09", IPs: []string{"10.0.0.9/24"}, Type: "ethernet"}}}
	hosts := []host{{IP: "10.0.0.1", MAC: "gg:00:00:00:00:01"}, {IP: "10.0.0.2", MAC: "50:c7:bf:00:00:02", Kind: "switch"},
		{IP: "10.0.0.3", MAC: "00:00:00:00:00:03"}, {IP: "10.0.0.4", MAC: "da:a1:19:00:00:04"}}
	in := inputs{self: self, hosts: hosts, scope: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}, guessBehind: true}
	m := build(in)
	s := "50:c7:bf:00:00:02"
	for id, want := range map[string]string{
		"00:00:00:00:00:03:|" + s + ":":         "guess cable true",
		"00:00:00:00:00:09:|" + s + ":":         "guess cable true", // the server: wired, so maybe behind it
		"da:a1:19:00:00:04:|gg:00:00:00:00:01:": "gateway wifi true",
		s + ":|gg:00:00:00:00:01:":              "gateway cable true", // the switch's own
	} {
		l := m.links[id]
		if l == nil || fmt.Sprint(l.Via, " ", l.Kind, " ", l.Guess) != want {
			t.Errorf("%s: %+v, want %s (links %q)", id, l, want, linkIDs(m))
		}
	}
	if l := m.links["00:00:00:00:00:03:|"+s+":"]; l == nil || l.leaf != "00:00:00:00:00:03" {
		t.Errorf("a guess behind isn't replaced by a hand link: %+v", l)
	}
	in.hosts = append(in.hosts, host{IP: "10.0.0.7", MAC: "50:c7:bf:00:00:07", Kind: "switch"})
	m = build(in)
	for id := range m.links {
		if strings.Contains(id, "50:c7:bf") && strings.Contains(id, "00:00:00:00:00:03:|") {
			t.Errorf("guessed behind one of two switches: %s", id)
		}
	}
	in.hosts, in.guessBehind = in.hosts[:4], false
	if m = build(in); m.links["00:00:00:00:00:03:|"+s+":"] != nil {
		t.Error("guessed with the setting off")
	}
}

// A node guessed elsewhere this round loses its old gateway link at once; one missing from this round keeps its links
// until they're stale.
func TestMovedGuess(t *testing.T) {
	gw := &element{ID: "gw", Kind: "router"}
	sw := &element{ID: "sw", Kind: "switch"}
	h := &element{ID: "h", Kind: "host", Found: "scan"}
	m := &model{els: map[string]*element{"gw": gw, "sw": sw, "h": h}, links: map[string]*link{}, ends: map[string][]*link{},
		ports: map[string]*port{}, portsRead: map[string]bool{}}
	m.link(h, "", sw, "", link{Kind: "cable", Guess: true, Via: "guess", Found: "scan", rank: 1, leaf: "h"})
	have := [3]map[string]row{{}, {}, {
		"gw:|h:": {"id": "gw:|h:", "a": "gw", "b": "h", "via": "gateway", "found": "scan", "last": int64(99)},
		"gw:|x:": {"id": "gw:|x:", "a": "gw", "b": "x", "via": "gateway", "found": "scan", "last": int64(99)},
		"h:|y:":  {"id": "h:|y:", "a": "h", "b": "y", "via": "fdb", "found": "snmp", "last": int64(99)},
	}}
	p := makePlan(m, have, 100, 0, 1000)
	if !slices.Equal(p.links.dels, []string{"gw:|h:"}) {
		t.Errorf("deleted %v", p.links.dels)
	}
}
