package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMedium(t *testing.T) {
	for _, c := range []struct {
		mac, vendor string
		want        bool
	}{
		{"da:a1:19:00:00:01", "", true},               // a phone's private address
		{"52:54:00:12:34:56", "", false},              // QEMU
		{"02:42:ac:11:00:02", "", false},              // Docker
		{"24:0a:c4:00:00:01", "Espressif Inc.", true}, // a smart plug
		{"f0:9f:c2:00:00:01", "Ubiquiti Networks Inc.", false},
		{"", "", false},
	} {
		if got := wireless(c.mac, c.vendor); got != c.want {
			t.Errorf("wireless(%q, %q) = %v", c.mac, c.vendor, got)
		}
	}
	if medium(&element{Kind: "router", MAC: "da:a1:19:00:00:01"}) != "cable" || medium(&element{Kind: "host", Vendor: "Apple, Inc."}) != "wifi" {
		t.Error("medium")
	}
	for v, want := range map[string]string{"Synology Incorporated": "nas", "Seiko Epson Corporation": "printer", "Hangzhou Hikvision": "camera",
		"Tuya Smart Inc.": "iot", "TP-LINK TECHNOLOGIES CO.,LTD.": ""} {
		if got := vendorKind(v); got != want {
			t.Errorf("vendorKind(%q) = %q", v, got)
		}
	}
}

// An access point with SNMP: the clients its radio learned are on Wi-Fi, for sure; its wired port, toward the
// router, isn't a switch guessed in between.
func TestRadioPort(t *testing.T) {
	gw := "4c:5e:0c:00:00:01"
	ap := &device{Addr: "ap:161", Host: "192.168.1.3", Name: "ap", Chassis: "00:00:00:00:00:a0", Ifs: map[int]*snmpIf{
		1: {Index: 1, Name: "eth0", Type: 6}, 2: {Index: 2, Name: "wlan0", Type: 71}}}
	c1, c2, b := "da:a1:19:00:00:01", "aa:00:00:00:00:02", "aa:00:00:00:00:03"
	ap.FDB = []fdbRow{{gw, 1, 1}, {b, 1, 1}, {c1, 2, 1}, {c2, 2, 1}}
	m := build(inputs{devices: []*device{ap}, self: &machine{Host: "srv", Gateway: "192.168.1.1", GatewayMAC: gw, Iface: "eth0",
		Ifaces: []iface{{Name: "eth0", MAC: "aa:00:00:00:00:09", IPs: []string{"192.168.1.9/24"}, Type: "ethernet"}}}, scope: nil})
	for _, c := range []string{c1, c2} {
		l := m.links["00:00:00:00:00:a0:wlan0|"+c+":"]
		if l == nil || l.Kind != "wifi" || l.Guess || l.Via != "fdb" {
			t.Errorf("client %s: %+v (links %v)", c, l, linkIDs(m))
		}
	}
	for id := range m.els {
		if strings.HasPrefix(id, "hub:") {
			t.Errorf("a switch guessed on the port toward the router: %v", linkIDs(m))
		}
	}
}

// A node linked by hand loses the scan's guess of its gateway, at once and in the rounds after; a node linked to
// it isn't touched.
func TestByHand(t *testing.T) {
	gw := &element{ID: "gw", Kind: "router", IP: "192.168.1.1"}
	h := &element{ID: "h", Kind: "host", IP: "192.168.1.20", Found: "scan"}
	o := &element{ID: "o", Kind: "host", IP: "192.168.1.21", Found: "scan"}
	m := &model{els: map[string]*element{"gw": gw, "h": h, "o": o}, links: map[string]*link{}, ends: map[string][]*link{},
		ports: map[string]*port{}, portsRead: map[string]bool{}}
	m.link(h, "", gw, "", link{Kind: "cable", Guess: true, Via: "gateway", Found: "scan", rank: 1, leaf: "h"})
	m.link(o, "", gw, "", link{Kind: "cable", Guess: true, Via: "gateway", Found: "scan", rank: 1, leaf: "o"})
	have := [3]map[string]row{{}, {}, {
		"gw:|h:": {"id": "gw:|h:", "a": "gw", "b": "h", "found": "scan", "last": int64(1)},
		"gw:|o:": {"id": "gw:|o:", "a": "gw", "b": "o", "found": "scan", "last": int64(1)},
		"m-1":    {"id": "m-1", "a": "sw", "b": "h", "found": "manual"},
		"m-2":    {"id": "m-2", "a": "gw", "b": "sw", "found": "manual"},
	}}
	p := makePlan(m, have, 100, 0, 1000)
	if !slices.Equal(p.links.dels, []string{"gw:|h:"}) {
		t.Errorf("deleted %v", p.links.dels)
	}
	for _, u := range p.links.ups {
		if u["id"] == "gw:|h:" {
			t.Error("the guess is written again")
		}
	}
	if !slices.ContainsFunc(p.links.ups, func(r row) bool { return r["id"] == "gw:|o:" }) {
		t.Errorf("the other host's link isn't kept: %v", p.links.ups)
	}
}

func TestIdentify(t *testing.T) {
	asked := map[string]int{}
	now := time.Unix(1000, 0)
	d := &identifier{seen: map[string]idSeen{}, now: func() time.Time { return now }, skip: func(ip string) bool { return ip == "192.168.1.1" },
		get: func(_ context.Context, ip string) (string, string) { asked[ip]++; return "switch", "TL-SG108E " + ip }}
	hs := []host{{IP: "192.168.1.2", MAC: "50:c7:bf:00:00:01", Vendor: "TP-LINK TECHNOLOGIES CO.,LTD."},
		{IP: "192.168.1.3", MAC: "da:a1:19:00:00:01", Vendor: ""},
		{IP: "192.168.1.1", MAC: "50:c7:bf:00:00:02", Vendor: "TP-LINK TECHNOLOGIES CO.,LTD."}}
	d.identify(context.Background(), hs)
	if hs[0].Kind != "switch" || hs[0].Web != "TL-SG108E 192.168.1.2" || hs[1].Kind != "" || hs[2].Kind != "" || len(asked) != 1 {
		t.Errorf("hosts %+v, asked %v", hs, asked)
	}
	hs[0].Kind = ""
	now = now.Add(time.Hour)
	d.identify(context.Background(), hs[:1])
	if asked["192.168.1.2"] != 1 || hs[0].Kind != "switch" {
		t.Errorf("asked again within a day: %v", asked)
	}
	now = now.Add(24 * time.Hour)
	d.identify(context.Background(), hs[:1])
	if asked["192.168.1.2"] != 2 {
		t.Errorf("not asked again after a day: %v", asked)
	}
}

func TestWebPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/start.htm", http.StatusFound)
		case "/start.htm":
			fmt.Fprint(w, `<html><head><meta http-equiv="refresh" content="0; url=/login.htm"></head></html>`)
		case "/login.htm":
			fmt.Fprint(w, `<html><head><title>  TL-SG108E &amp; more </title></head></html>`)
		}
	}))
	defer ts.Close()
	host := strings.TrimPrefix(ts.URL, "http://")
	// two hops at most: / sends on to start.htm, which refreshes to login.htm, a hop too far
	if k, title := webPage(context.Background(), host); k != "" || title != "" {
		t.Errorf("past two pages: %q %q", k, title)
	}
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="NETGEAR GS308E"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer auth.Close()
	if k, title := webPage(context.Background(), strings.TrimPrefix(auth.URL, "http://")); k != "switch" || title != "NETGEAR GS308E" {
		t.Errorf("a login's realm: %q %q", k, title)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<script>window.location.href="/main.html";</script>`)
			return
		}
		fmt.Fprint(w, `<title>Archer AX55</title>`)
	}))
	defer page.Close()
	if k, title := webPage(context.Background(), strings.TrimPrefix(page.URL, "http://")); k != "router" || title != "Archer AX55" {
		t.Errorf("a script's location: %q %q", k, title)
	}
	easy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<script>var logonInfo = new Array(0,0,0);</script><form action="logon.cgi" method="post">`)
	}))
	defer easy.Close()
	if k, title := webPage(context.Background(), strings.TrimPrefix(easy.URL, "http://")); k != "switch" || title != "" {
		t.Errorf("an Easy Smart switch's login: %q %q", k, title)
	}
	for s, want := range map[string]string{"TL-SG108E": "switch", "GS308E": "switch", "EAP225": "ap", "FRITZ!Box 7590": "router",
		"OPNsense": "firewall", "DiskStation": "nas", "HP LaserJet": "printer", "Tapo C200": ""} {
		if got := pageKind(s); got != want {
			t.Errorf("pageKind(%q) = %q, not %q", s, got, want)
		}
	}
}

// Changes to the records by others have the map merged again, once for a burst; its own writes' changes don't.
func TestFollowRecords(t *testing.T) {
	frames := make(chan string, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("feeds") != "self/netmap" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case f := <-frames:
				fmt.Fprintln(w, f)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer ts.Close()
	s := &srv{api: &api{base: ts.URL, token: "tok"}}
	merges := make(chan bool, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.followRecords(ctx, func() { merges <- true })
	s.mu.Lock()
	s.wrote = time.Now() // its own write just ended
	s.mu.Unlock()
	frames <- `{"f":"server/home","m":"netmap","records":"links"}`
	frames <- `{"f":"server/home","m":"netmap","d":{"nodeCount":3}}`
	select {
	case <-merges:
		t.Fatal("merged for its own write")
	case <-time.After(3500 * time.Millisecond):
	}
	frames <- `{"f":"server/home","m":"netmap","records":"links"}`
	frames <- `{"f":"server/home","m":"netmap","records":"elements"}`
	frames <- `{"f":"server/home","m":"netmap","records":"views"}`
	select {
	case <-merges:
	case <-time.After(5 * time.Second):
		t.Fatal("no merge after the editor's change")
	}
	select {
	case <-merges:
		t.Error("two merges for one burst")
	case <-time.After(2500 * time.Millisecond):
	}
	refused := &srv{api: &api{base: ts.URL, token: "bad"}}
	done := make(chan bool)
	go func() { refused.followRecords(ctx, func() {}); done <- true }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("kept asking a stream that refuses it")
	}
}

// A hand link between a switch and a device puts the device behind the switch, whichever end the link writes first:
// the device loses its guessed gateway link, the switch keeps its own.
func TestByHandSwitch(t *testing.T) {
	gw := &element{ID: "gw", Kind: "router"}
	sw := &element{ID: "sw", Kind: "switch", Found: "scan"}
	h := &element{ID: "h", Kind: "host", Found: "scan"}
	m := &model{els: map[string]*element{"gw": gw, "sw": sw, "h": h}, links: map[string]*link{}, ends: map[string][]*link{},
		ports: map[string]*port{}, portsRead: map[string]bool{}}
	m.link(sw, "", gw, "", link{Kind: "cable", Guess: true, Via: "gateway", Found: "scan", rank: 1, leaf: "sw"})
	m.link(h, "", gw, "", link{Kind: "cable", Guess: true, Via: "gateway", Found: "scan", rank: 1, leaf: "h"})
	for _, ends := range [][2]string{{"sw", "h"}, {"h", "sw"}} {
		have := [3]map[string]row{{}, {}, {
			"gw:|sw:": {"id": "gw:|sw:", "a": "gw", "b": "sw", "found": "scan", "last": int64(1)},
			"gw:|h:":  {"id": "gw:|h:", "a": "gw", "b": "h", "found": "scan", "last": int64(1)},
			"m-1":     {"id": "m-1", "a": ends[0], "b": ends[1], "found": "manual"},
		}}
		p := makePlan(m, have, 100, 0, 1000)
		if !slices.Equal(p.links.dels, []string{"gw:|h:"}) || !slices.ContainsFunc(p.links.ups, func(r row) bool { return r["id"] == "gw:|sw:" }) {
			t.Errorf("%v: deleted %v, written %v", ends, p.links.dels, p.links.ups)
		}
	}
}
