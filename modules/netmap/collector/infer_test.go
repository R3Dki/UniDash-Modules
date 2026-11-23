package main

import (
	"maps"
	"net/netip"
	"slices"
	"testing"
)

func linkIDs(m *model) []string { return slices.Sorted(maps.Keys(m.links)) }

func TestBuildFromSNMP(t *testing.T) {
	r, s := readDevices(t)
	m := build(inputs{devices: []*device{r, s}, scope: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")},
		isp:     &ispInfo{IP: "203.0.113.7", Via: "snmp", ASN: 64500, AS: "EXAMPLE-AS - Example Networks Ltd, GB", Country: "GB"},
		vendors: func(macs []string) map[string]string { return map[string]string{hA: "CIMSYS Inc"} }})
	want := []string{
		"00:11:22:33:44:55:|00:1b:21:aa:bb:00:gi2",         // alone on gi2: plugged in there
		"00:11:22:33:44:66:|hub:00:1b:21:aa:bb:00/gi3:",    // B and C share gi3: something without an address joins them
		"00:11:22:33:44:77:|hub:00:1b:21:aa:bb:00/gi3:",    //
		"00:1b:21:aa:bb:00:gi1|4c:5e:0c:11:22:01:ether2",   // LLDP, told by both sides: one link
		"00:1b:21:aa:bb:00:gi3|hub:00:1b:21:aa:bb:00/gi3:", // the guessed switch on gi3
		"4c:5e:0c:11:22:01:ether1-wan|isp:",                // the ISP beyond the WAN port
	}
	if got := linkIDs(m); !slices.Equal(got, want) {
		t.Fatalf("links:\n got %q\nwant %q", got, want)
	}
	for id, want := range map[string]string{"00:1b:21:aa:bb:00:gi1|4c:5e:0c:11:22:01:ether2": "lldp cable sure",
		"00:11:22:33:44:55:|00:1b:21:aa:bb:00:gi2": "fdb cable sure", "00:11:22:33:44:66:|hub:00:1b:21:aa:bb:00/gi3:": "fdb cable guess",
		"00:1b:21:aa:bb:00:gi3|hub:00:1b:21:aa:bb:00/gi3:": "fdb cable sure", "4c:5e:0c:11:22:01:ether1-wan|isp:": "wan  sure"} {
		l := m.links[id]
		if got := l.Via + " " + l.Kind + " " + map[bool]string{true: "guess", false: "sure"}[l.Guess]; got != want {
			t.Errorf("%s is %s, not %s", id, got, want)
		}
	}
	if hub := m.els["hub:00:1b:21:aa:bb:00/gi3"]; hub == nil || hub.Kind != "switch" || hub.Icon != "switch" || hub.Name != "Unmanaged switch" {
		t.Errorf("guessed switch: %+v", hub)
	}
	if l := m.links["00:1b:21:aa:bb:00:gi1|4c:5e:0c:11:22:01:ether2"]; l.Speed != 1000 || l.Found != "snmp" || l.A != sCh || l.BPort != "ether2" {
		t.Errorf("LLDP link: %+v", l)
	}
	if len(m.els) != 7 {
		t.Errorf("elements: %v", slices.Sorted(maps.Keys(m.els)))
	}
	router, sw, a, isp := m.els[rCh], m.els[sCh], m.els[hA], m.els["isp"]
	if router.Kind != "router" || router.Icon != "router" || router.Name != "gw" || router.IP != "192.168.1.1" || router.Vendor != "MikroTik" {
		t.Errorf("router: %+v", router)
	}
	if sw.Kind != "switch" || sw.IP != "192.168.1.2" || !sw.pingable {
		t.Errorf("switch: %+v", sw)
	}
	if a.IP != "192.168.1.10" || a.Vendor != "CIMSYS Inc" || a.Found != "snmp" || a.Kind != "host" { // its address from the router's ARP table
		t.Errorf("host A: %+v", a)
	}
	if isp.Name != "Example Networks Ltd" || isp.IP != "203.0.113.7" || isp.Icon != "globe" || isp.Info["asn"] != 64500 || isp.Found != "snmp" {
		t.Errorf("ISP: %+v", isp)
	}
	if m.edge != router || m.wan != "ether1-wan" {
		t.Errorf("edge %v, wan %q", m.edge, m.wan)
	}
	if p := m.ports[sCh+"/gi2"]; p == nil || !slices.Equal(p.VLANs, []int{10}) || p.Index != 2 || p.State != "up" {
		t.Errorf("switch gi2: %+v", p)
	}
	if m.ports[rCh+"/lo"] != nil {
		t.Error("loopback as a port")
	}
	els, ports, links := m.rows()
	if els[rCh]["info"].(map[string]any)["location"] != "Hall cupboard" || ports[sCh+"/gi4"]["state"] != "down" || links["4c:5e:0c:11:22:01:ether1-wan|isp:"]["speed"] != int64(1000) {
		t.Errorf("rows: %v %v", els[rCh], ports[sCh+"/gi4"])
	}
	if _, ok := els[hB]["name"]; ok {
		t.Error("an empty name is written: it would clear one found before")
	}
}

func TestBuildAgentsAndSweeps(t *testing.T) {
	scope := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	desk := &agentData{Name: "desk", Online: true, System: true,
		M: &machine{Host: "desk", Iface: "wlan0", Gateway: "192.168.1.1", GatewayMAC: rLAN, Ifaces: []iface{
			{Name: "wlan0", MAC: "f0:9e:4a:00:00:01", IPs: []string{"192.168.1.50/24"}, Type: "wifi", State: "up", Freq: 5180, Speed: 433},
			{Name: "docker0", MAC: "02:42:ac:11:00:01", IPs: []string{"172.17.0.1/16"}}}},
		Info:    map[string]any{"chassis": map[string]any{"type": "Laptop"}, "product": map[string]any{"vendor": "LENOVO", "name": "20XW"}, "os": map[string]any{"name": "Fedora Linux 45"}},
		Hosts:   []host{{ID: "b8:27:eb:01:02:03", IP: "192.168.1.40", MAC: "b8:27:eb:01:02:03", Name: "pi"}, {ID: "f0:9e:4a:00:00:01", IP: "192.168.1.50", MAC: "f0:9e:4a:00:00:01"}},
		Subnets: []string{"192.168.1.0/24"}}
	self := &machine{Host: "unidash", Iface: "eth0", Gateway: "192.168.1.1", GatewayMAC: rLAN, Ifaces: []iface{{Name: "eth0", MAC: "52:54:00:00:00:05", IPs: []string{"192.168.1.5/24"}, Speed: 1000}}}
	up := true
	m := build(inputs{self: self, agents: []*agentData{desk}, scope: scope,
		hosts: []host{{ID: rLAN, IP: "192.168.1.1", MAC: rLAN, Up: &up, RTT: 0.4}, {ID: "192.168.1.70", IP: "192.168.1.70", Up: &up}}})
	d := m.els["desk"]
	if d == nil || d.Icon != "laptop" || d.Vendor != "LENOVO" || d.Model != "20XW" || d.Tied != "desk/system" || d.IP != "192.168.1.50" || d.Found != "agent" || d.Info["os"] != "Fedora Linux 45" {
		t.Fatalf("agent: %+v", d)
	}
	if m.els["f0:9e:4a:00:00:01"] != nil {
		t.Error("the agent's own sweep entry for itself made a second node")
	}
	if m.ports["desk/wlan0"] == nil || m.ports["desk/docker0"] != nil {
		t.Errorf("agent ports: %v", slices.Sorted(maps.Keys(m.ports)))
	}
	srv := m.els["52:54:00:00:00:05"]
	if srv == nil || srv.Icon != "server" || srv.Name != "unidash" || srv.Info["unidash"] != true {
		t.Errorf("the server: %+v", srv)
	}
	gw := m.els[rLAN]
	if gw == nil || gw.Kind != "router" || !gw.pingable {
		t.Fatalf("gateway: %+v", gw)
	}
	pi := m.els["b8:27:eb:01:02:03"]
	if pi == nil || pi.pingable || pi.status == nil || pi.Name != "pi" { // found by the agent: the server doesn't ping it, it has the agent's view
		t.Errorf("agent's host: %+v", pi)
	}
	want := []string{
		"192.168.1.70:|4c:5e:0c:11:22:03:",
		"4c:5e:0c:11:22:03:|52:54:00:00:00:05:",
		"4c:5e:0c:11:22:03:|b8:27:eb:01:02:03:",
		"4c:5e:0c:11:22:03:|desk:wlan0",
		"4c:5e:0c:11:22:03:|isp:",
	}
	if got := linkIDs(m); !slices.Equal(got, want) {
		t.Fatalf("links:\n got %q\nwant %q", got, want)
	}
	if l := m.links["4c:5e:0c:11:22:03:|desk:wlan0"]; l.Band != "5 GHz" || l.Speed != 433 { // its sending rate, as its system feed gives it
		t.Errorf("the agent's Wi-Fi link: %+v", l)
	}
	if l := m.links["4c:5e:0c:11:22:03:|52:54:00:00:00:05:"]; l.Speed != 1000 || l.Band != "" {
		t.Errorf("the server's own end, with no port named: %+v", l)
	}
	for mhz, want := range map[int64]string{2412: "2.4 GHz", 5180: "5 GHz", 5955: "6 GHz", 60480: "60 GHz", 0: "", 900: ""} {
		if band(mhz) != want {
			t.Errorf("band(%d) = %q, want %q", mhz, band(mhz), want)
		}
	}
	if l := m.links["4c:5e:0c:11:22:03:|desk:wlan0"]; l.Kind != "wifi" || l.Guess || l.Found != "agent" || l.leaf != "desk" {
		t.Errorf("agent's link: %+v", l) // its own interface says Wi-Fi: no guess
	}
	if l := m.links["4c:5e:0c:11:22:03:|52:54:00:00:00:05:"]; l.Kind != "cable" || !l.Guess {
		t.Errorf("a virtual machine's link: %+v", l) // a locally administered MAC, but QEMU's
	}
	if isp := m.els["isp"]; isp.Name != "" || isp.Found != "scan" || isp.IP != "" {
		t.Errorf("ISP without lookups: %+v", isp)
	}
}

// Three switches in a row without LLDP: each learns the others on its ports. The ends must not be linked to each
// other, since the middle one is learned between them, and a host alone on a port plugs in there only.
func TestForwardingTables(t *testing.T) {
	sw := func(n string, ports ...int) *device {
		d := &device{Addr: n + ":161", Host: n, Name: n, Chassis: "00:00:00:00:00:0" + n[1:], Ifs: map[int]*snmpIf{}}
		for _, p := range ports {
			d.Ifs[p] = &snmpIf{Index: p, Name: "p" + string(rune('0'+p)), Speed: 1000}
		}
		return d
	}
	s1, s2, s3 := sw("s1", 1, 2), sw("s2", 1, 2), sw("s3", 1, 5)
	h, h2 := "aa:00:00:00:00:01", "aa:00:00:00:00:02"
	s1.FDB = []fdbRow{{s2.Chassis, 1, 1}, {s3.Chassis, 1, 1}, {h, 1, 1}, {h2, 2, 1}}
	s2.FDB = []fdbRow{{s1.Chassis, 1, 1}, {s3.Chassis, 2, 1}, {h, 2, 1}, {h2, 1, 1}}
	s3.FDB = []fdbRow{{s1.Chassis, 1, 1}, {s2.Chassis, 1, 1}, {h, 5, 1}, {h2, 1, 1}}
	m := build(inputs{devices: []*device{s1, s2, s3}})
	want := []string{
		"00:00:00:00:00:01:p1|00:00:00:00:00:02:p1",
		"00:00:00:00:00:01:p2|aa:00:00:00:00:02:", // alone on s1's p2
		"00:00:00:00:00:02:p2|00:00:00:00:00:03:p1",
		"00:00:00:00:00:03:p5|aa:00:00:00:00:01:", // alone on s3's p5, though s1 and s2 learn it too, on uplinks
	}
	if got := linkIDs(m); !slices.Equal(got, want) {
		t.Fatalf("links:\n got %q\nwant %q", got, want)
	}
	for _, d := range []*device{s1, s2, s3} {
		if k := m.els[d.Chassis].Kind; k != "switch" {
			t.Errorf("%s is %s", d.Name, k)
		}
	}
}

func TestAgentIcon(t *testing.T) {
	for want, info := range map[string]map[string]any{
		"laptop":  {"chassis": map[string]any{"type": "Notebook"}},
		"desktop": {"chassis": map[string]any{"type": "Mini PC"}},
		"sbc":     {"arch": "aarch64"},
		"server":  {"chassis": map[string]any{"type": "Rack Mount Chassis"}},
	} {
		if got := agentIcon(info); got != want {
			t.Errorf("%v: %s, not %s", info, got, want)
		}
	}
}
