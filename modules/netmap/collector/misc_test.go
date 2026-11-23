package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func captureReport(t *testing.T, s *srv) []byte {
	t.Helper()
	var b bytes.Buffer
	out = &b
	defer func() { out = os.Stdout }()
	if !s.report() {
		t.Fatal("report failed")
	}
	return bytes.TrimSpace(b.Bytes())
}

func envOf(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestSettings(t *testing.T) {
	own := func(l int) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")} }
	c, err := loadConfig(envOf(), "server", own)
	if err != nil || len(c.subnets) != 1 || c.largest != 20 || c.rate != 50 || c.interval != 10*time.Minute || !c.online ||
		c.agents != nil || !c.snmpGateways || !slices.Equal(c.snmpArgs, []string{"-v", "2c"}) || c.forget != 30*24*time.Hour {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c, err = loadConfig(envOf("SETTING_SUBNETS", "10.0.0.0/22\n192.168.5.7 # one host\n10.0.0.0/22, 10.1.0.0/24", "SETTING_SNMP", "sw1\n10.0.0.2:1161\n[fd00::1]:161",
		"SETTING_AGENTS", "desk\nlab", "SETTING_ONLINE", "off", "SETTING_STUN", "stun.example.net", "SETTING_FORGET", "0",
		"SETTING_VERSION", "3", "SETTING_USER", "nms", "SETTING_AUTH", "SHA256", "SETTING_AUTH_PASSWORD", "longenough",
		"SETTING_SNMP_GATEWAYS", "off", "SETTING_INTERVAL", "5", "UNIDASH_OUTBOUND", "restricted"), "server", own)
	if err != nil {
		t.Fatal(err)
	}
	if got := prefixes(c.subnets); !slices.Equal(got, []string{"10.0.0.0/22", "192.168.5.7/32", "10.1.0.0/24"}) {
		t.Errorf("subnets: %v", got)
	}
	if !slices.Equal(c.targets, []string{"sw1:161", "10.0.0.2:1161", "[fd00::1]:161"}) || !slices.Equal(c.agents, []string{"desk", "lab"}) ||
		c.online || c.stun != "stun.example.net:3478" || c.forget != 0 || c.snmpGateways || c.interval != 5*time.Minute || !c.restricted ||
		!slices.Equal(c.snmpArgs, []string{"-v", "3", "-auth", "SHA256", "-priv", "AES"}) {
		t.Errorf("settings: %+v", c)
	}
	c, _ = loadConfig(envOf("SETTING_SUBNETS", "none", "SETTING_AGENTS", "none"), "server", own)
	if len(c.subnets) != 0 || c.agents == nil || len(c.agents) != 0 {
		t.Errorf("none: %+v", c)
	}
	c, err = loadConfig(envOf("SETTING_SUBNETS", "10.0.0.0/16", "SETTING_LARGEST", "/16"), "agent", own)
	if err != nil || c.subnets[0].Bits() != 16 || c.targets != nil {
		t.Errorf("a /16 allowed: %+v %v", c, err)
	}
	for _, bad := range [][]string{
		{"SETTING_SUBNETS", "10.0.0.0/16"},
		{"SETTING_SUBNETS", "300.1.1.0/24"},
		{"SETTING_SUBNETS", "fd00::/120"},
		{"SETTING_LARGEST", "/8"},
		{"SETTING_RATE", "0"},
		{"SETTING_RATE", "fast"},
		{"SETTING_INTERVAL", "9999"},
		{"SETTING_SNMP", "sw!1"},
		{"SETTING_SNMP", "sw1:99999"},
		{"SETTING_VERSION", "3"},
		{"SETTING_VERSION", "3", "SETTING_USER", "u", "SETTING_AUTH_PASSWORD", "short"},
		{"SETTING_VERSION", "3", "SETTING_USER", "u", "SETTING_PRIV", "3DES"},
		{"SETTING_VERSION", "4"},
		{"SETTING_AGENTS", "a/b"},
		{"SETTING_STUN", "bad host!"},
		{"SETTING_FORGET", "-1"},
	} {
		if _, err := loadConfig(envOf(bad...), "server", own); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestLANPrefixes(t *testing.T) {
	got := lanPrefixes([]iface{
		{Name: "eth0", IPs: []string{"192.168.1.5/24", "203.0.113.5/24"}},
		{Name: "docker0", IPs: []string{"172.17.0.1/16"}},
		{Name: "tailscale0", IPs: []string{"100.92.0.1/32"}},
		{Name: "eth1", IPs: []string{"10.20.30.40/8"}},
		{Name: "wlan0", IPs: []string{"192.168.1.6/24"}},
		{Name: "ptp", IPs: []string{"10.9.9.1/31"}},
	}, 20)
	if s := prefixes(got); !slices.Equal(s, []string{"192.168.1.0/24", "10.20.16.0/20"}) {
		t.Errorf("LAN subnets: %v", s)
	}
}

func TestRootFiles(t *testing.T) {
	if dev, gw := defaultRoute("testdata/root"); dev != "eth0" || gw != "192.168.1.1" {
		t.Errorf("route: %s %s", dev, gw)
	}
	arp := readARP("testdata/root")
	if len(arp) != 5 || arp[0].ip.String() != "192.168.1.1" || arp[0].mac != rLAN || arp[0].dev != "eth0" {
		t.Errorf("ARP: %+v", arp)
	}
	v := ouiVendors("testdata/root", []string{rLAN, "b8:27:eb:01:02:03", "da:a1:19:00:00:01", "00:00:0c:01:02:03"})
	if v[rLAN] != "Routerboard.com" || v["b8:27:eb:01:02:03"] != "Raspberry Pi Foundation" || len(v) != 2 { // da:… is a private address
		t.Errorf("vendors: %v", v)
	}
	if v := ouiVendors("testdata/manuf", []string{"00:1b:21:00:00:01", "00:00:0c:00:00:01"}); v["00:1b:21:00:00:01"] != "Intel Corporate" || v["00:00:0c:00:00:01"] != "Cisco Systems, Inc" {
		t.Errorf("manuf vendors: %v", v)
	}
	if p, n := ouiLine("00000C Cisco Systems"); p != "00000C" || n != "Cisco Systems" {
		t.Errorf("nmap line: %s %s", p, n)
	}
	if v := ouiVendors(t.TempDir(), []string{rLAN}); len(v) != 0 {
		t.Errorf("vendors without a list: %v", v)
	}
}

type fakePinger struct {
	mu     sync.Mutex
	up     map[string]bool
	pinged []string
}

func (f *fakePinger) ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pinged = append(f.pinged, ip.String())
	return 1500 * time.Microsecond, f.up[ip.String()]
}

func TestSweep(t *testing.T) {
	p := &fakePinger{up: map[string]bool{"192.168.1.1": true, "192.168.1.10": true, "192.168.1.70": true}}
	sc := &scanner{root: "testdata/root", ping: p, lim: newLimiter(100000, 32),
		lookup:  func(ctx context.Context, ip string) string { return map[string]string{"192.168.1.1": "gw.lan"}[ip] },
		vendors: func(m []string) map[string]string { return ouiVendors("testdata/root", m) },
		skip:    func(a netip.Addr) bool { return a.String() == "192.168.1.5" }}
	hosts := sc.sweep(context.Background(), []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")})
	var ids []string
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	if !slices.Equal(ids, []string{rLAN, hA, "b8:27:eb:01:02:03", "da:a1:19:00:00:01", "192.168.1.70"}) {
		t.Fatalf("hosts: %v", ids)
	}
	if h := hosts[0]; h.Name != "gw.lan" || h.Vendor != "Routerboard.com" || h.Up == nil || h.RTT != 1.5 || h.Subnet != "192.168.1.0/24" {
		t.Errorf("gateway: %+v", h)
	}
	if hosts[2].Up != nil { // in the ARP cache but didn't answer: there, behind a firewall
		t.Errorf("ARP-only host: %+v", hosts[2])
	}
	if len(p.pinged) != 253 || slices.Contains(p.pinged, "192.168.1.0") || slices.Contains(p.pinged, "192.168.1.255") || slices.Contains(p.pinged, "192.168.1.5") {
		t.Errorf("pinged %d addresses", len(p.pinged))
	}
	for _, a := range p.pinged {
		if !strings.HasPrefix(a, "192.168.1.") {
			t.Errorf("pinged %s, outside the subnet", a)
		}
	}
	if got := addrs(netip.MustParsePrefix("10.0.0.4/31")); len(got) != 2 {
		t.Errorf("a /31: %v", got)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(100, 3)
	var running, most atomic.Int32
	start := time.Now()
	items := make([]int, 30)
	each(context.Background(), l, items, func(int) {
		n := running.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
	})
	if d := time.Since(start); d < 280*time.Millisecond {
		t.Errorf("30 at 100 a second took %v", d)
	}
	if most.Load() > 3 {
		t.Errorf("%d at once", most.Load())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var n atomic.Int32
	each(ctx, newLimiter(10, 32), make([]int, 100), func(int) { n.Add(1) })
	if n.Load() > 3 {
		t.Errorf("%d started after the context ended", n.Load())
	}
}

func TestMonitor(t *testing.T) {
	p := &fakePinger{up: map[string]bool{"10.0.0.1": true, "10.0.0.2": true}}
	mo := newMonitor(p, newLimiter(10000, 32), nil)
	ctx := context.Background()
	ips := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
	mo.round(ctx, ips, 50)
	p.up["10.0.0.2"] = false
	mo.round(ctx, ips, 50)
	if u := mo.stat("10.0.0.2").up(); u == nil || !*u {
		t.Error("down after one lost ping")
	}
	mo.round(ctx, ips, 50)
	if u := mo.stat("10.0.0.2").up(); u == nil || *u {
		t.Error("up after two lost pings")
	}
	if l := *mo.stat("10.0.0.2").loss(); l != 66.7 {
		t.Errorf("loss %v", l)
	}
	if mo.stat("10.0.0.3").up() != nil { // never answered: a firewall, not a node that's down
		t.Error("a node that never answers is down")
	}
	if s := mo.stat("10.0.0.1"); *s.up() != true || *s.loss() != 0 || s.rtt != 1.5 {
		t.Errorf("10.0.0.1: %+v", s)
	}
	mo.seed([]host{{IP: "10.0.0.9", Up: &[]bool{true}[0], RTT: 2}, {IP: "10.0.0.8"}})
	if s := mo.stat("10.0.0.9"); s == nil || *s.up() != true || s.rtt != 2 || mo.stat("10.0.0.8") != nil {
		t.Errorf("seeded: %+v", s)
	}
	mo.round(ctx, ips[:1], 50)
	if mo.stat("10.0.0.2") != nil || mo.stat("10.0.0.9") != nil {
		t.Error("an address no longer asked for is kept")
	}
	p.pinged = nil
	many := make([]string, 50)
	for i := range many {
		many[i] = netip.AddrFrom4([4]byte{10, 1, 0, byte(i)}).String()
	}
	mo.round(ctx, many, 1) // 20 a round at most
	if len(p.pinged) != 20 {
		t.Errorf("pinged %d in one round", len(p.pinged))
	}
	mo.round(ctx, many, 1)
	if len(p.pinged) != 40 || p.pinged[20] != many[20] {
		t.Errorf("the next round doesn't take its turn: %d, %s", len(p.pinged), p.pinged[20])
	}
}

func TestCymru(t *testing.T) {
	asked := []string{}
	txtLookup = func(ctx context.Context, name string) ([]string, error) {
		asked = append(asked, name)
		switch name {
		case "7.113.0.203.origin.asn.cymru.com":
			return []string{"64500 64501 | 203.0.113.0/24 | GB | ripencc | 2010-01-01"}, nil
		case "AS64500.asn.cymru.com":
			return []string{"64500 | GB | ripencc | 2010-01-01 | EXAMPLE-AS - Example Networks Ltd, GB"}, nil
		}
		return nil, errors.New("no such name")
	}
	defer func() {
		txtLookup = func(ctx context.Context, n string) ([]string, error) { return net.DefaultResolver.LookupTXT(ctx, n) }
	}()
	i, err := cymru(context.Background(), netip.MustParseAddr("203.0.113.7"))
	if err != nil || i.ASN != 64500 || i.Prefix != "203.0.113.0/24" || i.Registry != "ripencc" || i.name() != "Example Networks Ltd" {
		t.Errorf("AS: %+v %v (asked %v)", i, err, asked)
	}
	if _, err := cymru(context.Background(), netip.MustParseAddr("198.51.100.1")); err == nil {
		t.Error("an address without an AS")
	}
}

// stunServer answers binding requests as RFC 5389 says, with the address given (XOR-MAPPED-ADDRESS), or with
// an old server's MAPPED-ADDRESS.
func stunServer(t *testing.T, addr netip.Addr, xor bool) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf) != 1 {
				continue
			}
			resp := make([]byte, 32)
			binary.BigEndian.PutUint16(resp, 0x0101)
			binary.BigEndian.PutUint16(resp[2:], 12)
			copy(resp[4:20], buf[4:20])
			typ := uint16(0x0001)
			a := addr.As4()
			port := uint16(54321)
			if xor {
				typ, port = 0x0020, port^0x2112
				for i := range a {
					a[i] ^= buf[4+i]
				}
			}
			binary.BigEndian.PutUint16(resp[20:], typ)
			binary.BigEndian.PutUint16(resp[22:], 8)
			resp[25] = 1
			binary.BigEndian.PutUint16(resp[26:], port)
			copy(resp[28:], a[:])
			pc.WriteTo([]byte{0, 1, 2}, from) // junk first: it's skipped
			pc.WriteTo(resp, from)
		}
	}()
	return pc.LocalAddr().String()
}

func TestSTUN(t *testing.T) {
	want := netip.MustParseAddr("203.0.113.9")
	for _, xor := range []bool{true, false} {
		got, err := stun(context.Background(), stunServer(t, want, xor))
		if err != nil || got != want {
			t.Errorf("xor %v: %v %v", xor, got, err)
		}
	}
	pc, _ := net.ListenPacket("udp4", "127.0.0.1:0") // never answers
	defer pc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := stun(ctx, pc.LocalAddr().String()); err == nil {
		t.Error("an answer from a server that's silent")
	}
}

func TestISPLookup(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	asks, lookups := 0, 0
	l := &ispLookup{dir: dir, online: true, stun: "stun.test:3478", now: func() time.Time { return now },
		ask: func(ctx context.Context, s string) (netip.Addr, error) {
			asks++
			return netip.MustParseAddr("198.51.100.20"), nil
		},
		as: func(ctx context.Context, ip netip.Addr) (*ispInfo, error) {
			lookups++
			return &ispInfo{IP: ip.String(), ASN: 64511, AS: "TEST - Test ISP", Country: "NL"}, nil
		}}
	ctx := context.Background()
	i, err := l.find(ctx, "203.0.113.7", false) // the router's WAN address is public: no STUN
	if err != nil || i.Via != "snmp" || i.IP != "203.0.113.7" || i.ASN != 64511 || asks != 0 || lookups != 1 {
		t.Errorf("from the router: %+v %v", i, err)
	}
	i, _ = l.find(ctx, "203.0.113.7", false)
	if lookups != 1 || i.ASN != 64511 {
		t.Error("not cached")
	}
	now = now.Add(25 * time.Hour)
	l.find(ctx, "203.0.113.7", false)
	if lookups != 2 {
		t.Error("cached for more than a day")
	}
	i, _ = l.find(ctx, "100.64.3.4", true) // carrier NAT: STUN
	if i.Via != "stun" || i.IP != "198.51.100.20" || !i.CGNAT || asks != 1 {
		t.Errorf("behind carrier NAT: %+v", i)
	}
	l.online = false
	if i, _ := l.find(ctx, "", false); i.IP != "" || asks != 1 {
		t.Errorf("offline: %+v", i)
	}
	os.Remove(filepath.Join(dir, "isp.json"))
	if i, _ := l.find(ctx, "203.0.113.8", false); i.IP != "203.0.113.8" || i.ASN != 0 || lookups != 3 {
		t.Errorf("offline with the router's address: %+v (lookups %d)", i, lookups)
	}
	l.online = true
	l.ask = func(ctx context.Context, s string) (netip.Addr, error) {
		return netip.MustParseAddr("192.168.1.1"), nil
	}
	if _, err := l.find(ctx, "", false); err == nil {
		t.Error("a private address from STUN taken")
	}
	for a, want := range map[string]bool{"10.1.1.1": false, "100.64.1.1": false, "169.254.1.1": false, "224.0.0.1": false,
		"0.1.2.3": false, "255.255.255.255": false, "127.0.0.1": false, "8.8.8.8": true, "203.0.113.7": true} {
		if public(netip.MustParseAddr(a)) != want {
			t.Errorf("public(%s) isn't %v", a, want)
		}
	}
}

func TestReadAgents(t *testing.T) {
	sys := `{"host":"desk","net":[{"name":"eth0","mac":"AA:BB:CC:00:00:01","ipv4":["192.168.1.50/24"],"speed":1000,"state":"up","type":"ethernet","rx":100,"tx":50}],
		"route":{"iface":"eth0","gateway":"192.168.1.1"},"info":{"chassis":{"type":"Desktop"}}}`
	nodes := make([]host, 300)
	for i := range nodes {
		nodes[i] = host{ID: "x", IP: "192.168.1.1"}
	}
	all, _ := json.Marshal(map[string]any{"nodes": nodes})
	pressed := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/feeds":
			w.Write([]byte(`[{"id":"desk/system","module":"system"},{"id":"desk/netmap","module":"netmap"},{"id":"server/home","module":"netmap"},
				{"id":"*/netmap","module":"netmap"},{"id":"lab/netmap","module":"netmap"},{"id":"tv/logs","module":"logs"}]`))
		case "GET /api/feeds/desk/system":
			w.Write([]byte(`{"connected":true,"data":[` + sys + `]}`))
		case "GET /api/feeds/desk/netmap":
			w.Write([]byte(`{"connected":true,"data":[{"self":{"host":"desk","gateway":"192.168.1.1","gatewayMac":"4c:5e:0c:11:22:03","ifaces":[]},
				"subnets":["192.168.1.0/24"],"scanned":7,"nodes":[{"id":"a","ip":"192.168.1.9"}],"truncated":{"nodes":300}}]}`))
		case "POST /api/feeds/desk/netmap/actions/hosts":
			pressed++
			w.Write(all)
		case "GET /api/feeds/lab/netmap":
			w.Write([]byte(`{"connected":false,"data":[{"self":{"host":"lab","gateway":"10.0.0.1","iface":"eth0","ifaces":[{"name":"eth0","ips":["10.0.0.5/24"]}]},"scanned":9,"nodes":[]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	a := &api{base: ts.URL, token: "t", client: ts.Client()}
	ctx := context.Background()
	names, err := agentNames(ctx, a)
	if err != nil || !slices.Equal(names, []string{"desk", "lab"}) {
		t.Fatalf("names: %v %v", names, err)
	}
	d, err := readAgent(ctx, a, "desk")
	if err != nil || !d.Online || !d.System || d.M.Iface != "eth0" || d.M.Gateway != "192.168.1.1" || d.M.GatewayMAC != rLAN ||
		d.M.Ifaces[0].MAC != "aa:bb:cc:00:00:01" || d.M.Ifaces[0].Speed != 1000 || len(d.Hosts) != 300 || !d.Truncated || pressed != 1 || d.Scanned != 7 {
		t.Errorf("desk: %+v %v", d, err)
	}
	l, err := readAgent(ctx, a, "lab")
	if err != nil || l.Online || l.System || l.M == nil || l.M.Host != "lab" || l.M.Gateway != "10.0.0.1" {
		t.Errorf("lab: %+v %v", l, err)
	}
	if n, err := readAgent(ctx, a, "tv"); n != nil || err != nil {
		t.Errorf("an agent with neither module: %v %v", n, err)
	}
}

func TestEncode(t *testing.T) {
	var nodes []obj
	for i := range 300 {
		nodes = append(nodes, obj{"id": i})
	}
	b, err := encode(obj{"nodes": nodes, "ports": []obj{}}, "nodes", "ports")
	var m struct {
		Nodes     []any          `json:"nodes"`
		Truncated map[string]int `json:"truncated"`
	}
	if err != nil || json.Unmarshal(b, &m) != nil || len(m.Nodes) != 256 || m.Truncated["nodes"] != 300 {
		t.Errorf("cut to %d, truncated %v", len(m.Nodes), m.Truncated)
	}
	big := strings.Repeat("x", 2000)
	nodes = nodes[:200]
	for _, n := range nodes {
		n["name"] = big
	}
	b, _ = encode(obj{"nodes": nodes}, "nodes")
	if len(b) > maxBytes || json.Unmarshal(b, &m) != nil || m.Truncated["nodes"] != 200 {
		t.Errorf("a big message: %d bytes, truncated %v", len(b), m.Truncated)
	}
}

func TestPingers(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	if p, err := newICMPPinger(); err != nil {
		t.Logf("no ICMP datagram socket here (%v): the system's ping takes over", err)
	} else if _, ok := p.ping(context.Background(), lo, time.Second); !ok {
		t.Error("ICMP: no answer from 127.0.0.1")
	}
	path, err := exec.LookPath("ping")
	if err != nil {
		t.Skip("no ping command")
	}
	if rtt, ok := systemPinger(path).ping(context.Background(), lo, time.Second); !ok || rtt <= 0 {
		t.Errorf("ping: %v %v", rtt, ok)
	}
	if _, ok := systemPinger(path).ping(context.Background(), netip.MustParseAddr("192.0.2.1"), time.Second); ok {
		t.Error("an answer from TEST-NET-1")
	}
	if c := checksum([]byte{8, 0, 0, 0, 0, 1, 0, 1}); c != 0xf7fd {
		t.Errorf("checksum %04x", c)
	}
}

func TestActions(t *testing.T) {
	dir := t.TempDir()
	var b bytes.Buffer
	out = &b
	defer func() { out = os.Stdout }()
	if err := action("scan", dir); err != nil || b.String() != "Scanning now\n" {
		t.Errorf("scan: %v %q", err, b.String())
	}
	next := time.Now().Add(time.Hour)
	if !due(dir, &next, time.Hour) || due(dir, &next, time.Hour) {
		t.Error("the scan file isn't taken once")
	}
	if action("scan", "") == nil || action("nope", dir) == nil || action("edit", dir) != nil {
		t.Error("actions' errors")
	}
	b.Reset()
	action("hosts", dir)
	if b.String() != `{"nodes":[]}` {
		t.Errorf("hosts before a sweep: %s", b.String())
	}
}

// TestLinkRates: a link's traffic comes from its a end's port, else from its b end's turned round, and hidden links
// and links without numbers are left out.
func TestLinkRates(t *testing.T) {
	rows := map[string]row{
		"l1": {"id": "l1", "a": "sw", "aport": "gi1", "b": "pc", "bport": ""},
		"l2": {"id": "l2", "a": "gw", "aport": "", "b": "sw", "bport": "gi2"},
		"l3": {"id": "l3", "a": "x", "aport": "p", "b": "y", "hidden": true},
		"l4": {"id": "l4", "a": "q", "aport": "p9", "b": "r"},
	}
	ports := []obj{{"id": "sw/gi1", "rx": 100.0, "tx": 20.0}, {"id": "sw/gi2", "rx": 7.0, "tx": 3.0}, {"id": "x/p", "rx": 1.0}}
	got := linkRates(rows, ports)
	want := []obj{{"id": "l1", "rx": 100.0, "tx": 20.0, "bps": 120.0}, {"id": "l2", "rx": 3.0, "tx": 7.0, "bps": 10.0}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("linkRates = %v, want %v", got, want)
	}
}

// TestShownName: a device's own name, else its maker's first word, else its address; "_gateway" reads as Gateway.
func TestShownName(t *testing.T) {
	for _, c := range []struct {
		e    element
		want string
	}{
		{element{Name: "nas.lan", Vendor: "Synology Inc.", IP: "10.0.0.5"}, "nas.lan"},
		{element{Name: "_gateway", IP: "10.0.0.1"}, "Gateway"},
		{element{Vendor: "TP-LINK TECHNOLOGIES CO.,LTD.", IP: "10.0.0.7"}, "TP-LINK"},
		{element{Vendor: "Hiltron s.r.l.", IP: "10.0.0.8"}, "Hiltron"},
		{element{IP: "10.0.0.9"}, "10.0.0.9"},
	} {
		if got := shownName(&c.e); got != c.want {
			t.Errorf("shownName(%+v) = %q, want %q", c.e, got, c.want)
		}
	}
}
