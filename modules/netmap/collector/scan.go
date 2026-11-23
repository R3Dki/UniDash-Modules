package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// host is one address a sweep found: it answered a ping, or the ARP cache has its MAC.
type host struct {
	ID     string   `json:"id"`
	IP     string   `json:"ip"`
	MAC    string   `json:"mac,omitempty"`
	Name   string   `json:"name,omitempty"`
	Vendor string   `json:"vendor,omitempty"`
	Kind   string   `json:"kind,omitempty"` // what its web page says it is: switch, ap, router…
	Web    string   `json:"web,omitempty"`  // its web page's title
	Up     *bool    `json:"up,omitempty"`
	RTT    float64  `json:"rtt,omitempty"`
	Loss   *float64 `json:"loss,omitempty"`
	Subnet string   `json:"subnet,omitempty"`
}

// machine is one computer's own view: its interfaces and default route (the server's, or an agent's).
type machine struct {
	Host       string  `json:"host"`
	Gateway    string  `json:"gateway,omitempty"`
	GatewayMAC string  `json:"gatewayMac,omitempty"`
	Iface      string  `json:"iface,omitempty"` // the default route's
	Ifaces     []iface `json:"ifaces"`
}

type iface struct {
	Name  string   `json:"name"`
	MAC   string   `json:"mac,omitempty"`
	IPs   []string `json:"ips,omitempty"` // 192.168.1.10/24
	Type  string   `json:"type,omitempty"`
	Speed int64    `json:"speed,omitempty"` // Mb/s
	Freq  int64    `json:"freq,omitempty"`  // a connected Wi-Fi interface's channel, MHz
	State string   `json:"state,omitempty"`
}

// localIfaces is this machine's interfaces with their MACs and IPv4 addresses; tests fake it.
var localIfaces = func() []iface {
	var out []iface
	ifs, _ := net.Interfaces()
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		i := iface{Name: ifi.Name, MAC: normMAC(ifi.HardwareAddr.String())}
		if _, err := os.Stat("/sys/class/net/" + ifi.Name + "/wireless"); err == nil {
			i.Type = "wifi"
		} else if _, err := os.Stat("/sys/class/net/" + ifi.Name + "/device"); err == nil {
			i.Type = "ethernet" // a real device that isn't a radio; virtual ones have no device
		}
		if ifi.Flags&net.FlagUp != 0 {
			i.State = "up"
		} else {
			i.State = "down"
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				i.IPs = append(i.IPs, n.String())
			}
		}
		out = append(out, i)
	}
	return out
}

// localMachine is this machine: its interfaces, default gateway (from root's /proc/net/route) and the gateway's MAC.
func localMachine(root string) *machine {
	m := &machine{Ifaces: localIfaces()}
	m.Host, _ = os.Hostname()
	m.Iface, m.Gateway = defaultRoute(root)
	if m.Gateway != "" {
		for _, e := range readARP(root) {
			if e.ip.String() == m.Gateway {
				m.GatewayMAC = e.mac
			}
		}
	}
	return m
}

// defaultRoute is the IPv4 default route with the lowest metric: its interface and gateway.
func defaultRoute(root string) (dev, gw string) {
	best := int64(-1)
	for _, l := range lines(filepath.Join(root, "proc/net/route")) {
		f := strings.Fields(l)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, _ := strconv.ParseUint(f[3], 16, 32)
		metric, _ := strconv.ParseInt(f[6], 10, 64)
		if flags&1 == 0 || best >= 0 && metric >= best {
			continue
		}
		best, dev, gw = metric, f[0], ""
		if g, err := hex.DecodeString(f[2]); err == nil && len(g) == 4 && f[2] != "00000000" {
			gw = netip.AddrFrom4([4]byte{g[3], g[2], g[1], g[0]}).String() // in the host's (little-endian) order
		}
	}
	return dev, gw
}

type arpEntry struct {
	ip  netip.Addr
	mac string
	dev string
}

// readARP is the kernel's ARP cache: complete entries only (flag 0x2), which reading needs no privileges for.
func readARP(root string) []arpEntry {
	var out []arpEntry
	for _, l := range lines(filepath.Join(root, "proc/net/arp")) {
		f := strings.Fields(l)
		if len(f) < 6 {
			continue
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(f[2], "0x"), 16, 32)
		ip, err2 := netip.ParseAddr(f[0])
		mac := normMAC(f[3])
		if err != nil || err2 != nil || flags&2 == 0 || mac == "" {
			continue
		}
		out = append(out, arpEntry{ip, mac, f[5]})
	}
	return out
}

func lines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// normMAC writes a MAC as aa:bb:cc:dd:ee:ff; "" for anything else, all zeros and broadcast.
func normMAC(s string) string {
	hw, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(hw) != 6 {
		return ""
	}
	return macBytes(hw)
}

func macBytes(b []byte) string {
	if len(b) != 6 || slices.Equal(b, make([]byte, 6)) || slices.Equal(b, []byte{255, 255, 255, 255, 255, 255}) {
		return ""
	}
	return net.HardwareAddr(b).String()
}

// addrs lists a subnet's addresses to ping: all of a /31 or /32, else all but the network and broadcast ones.
func addrs(p netip.Prefix) []netip.Addr {
	var out []netip.Addr
	a := p.Masked().Addr()
	for ; p.Contains(a); a = a.Next() {
		out = append(out, a)
	}
	if p.Bits() <= 30 && len(out) > 2 {
		out = out[1 : len(out)-1]
	}
	return out
}

// scanner sweeps subnets: pings every address, then reads the ARP cache, names and vendors.
type scanner struct {
	root    string // "/" but in tests
	ping    pinger
	lim     *limiter
	lookup  func(ctx context.Context, ip string) string // reverse DNS
	vendors func(macs []string) map[string]string
	skip    func(netip.Addr) bool // addresses never pinged: the machine's own, and in restricted mode internal ones
	settle  time.Duration         // wait for the ARP cache after the last ping
	ids     *identifier           // nil: devices aren't asked what they are
}

func newScanner(root string, rate int, skip func(netip.Addr) bool) *scanner {
	return &scanner{root: root, ping: newPinger(), lim: newLimiter(rate, concurrency), lookup: reverseDNS,
		vendors: func(macs []string) map[string]string { return ouiVendors(root, macs) }, skip: skip, settle: 2 * time.Second}
}

func reverseDNS(ctx context.Context, ip string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	return clean(strings.TrimSuffix(names[0], "."))
}

// sweep scans the subnets and returns every host found, sorted by address.
func (s *scanner) sweep(ctx context.Context, subnets []netip.Prefix) []host {
	type answer struct {
		rtt time.Duration
		ok  bool
	}
	var todo []netip.Addr
	in := map[netip.Addr]string{}
	for _, p := range subnets {
		for _, a := range addrs(p) {
			if _, dup := in[a]; dup || s.skip != nil && s.skip(a) {
				continue
			}
			in[a] = p.String()
			todo = append(todo, a)
		}
	}
	var mu sync.Mutex
	got := map[netip.Addr]answer{}
	if s.ping != nil {
		each(ctx, s.lim, todo, func(a netip.Addr) {
			if rtt, ok := s.ping.ping(ctx, a, time.Second); ok {
				mu.Lock()
				got[a] = answer{rtt, true}
				mu.Unlock()
			}
		})
	}
	if len(todo) > 0 && !sleep(ctx, s.settle) {
		return nil
	}
	macs := map[netip.Addr]string{}
	for _, e := range readARP(s.root) {
		if _, ok := in[e.ip]; ok {
			macs[e.ip] = e.mac
		}
	}
	var out []host
	for _, a := range todo {
		r, answered := got[a]
		mac := macs[a]
		if !answered && mac == "" {
			continue
		}
		h := host{IP: a.String(), MAC: mac, Subnet: in[a]}
		if answered {
			up := true
			h.Up, h.RTT = &up, ms(r.rtt)
		}
		h.ID = cmpOr(mac, h.IP)
		out = append(out, h)
	}
	s.enrich(ctx, out)
	return out
}

// enrich adds reverse DNS names and the vendors of MACs.
func (s *scanner) enrich(ctx context.Context, hs []host) {
	var macs []string
	for _, h := range hs {
		if h.MAC != "" {
			macs = append(macs, h.MAC)
		}
	}
	v := s.vendors(macs)
	idx := make([]int, len(hs))
	for i := range hs {
		hs[i].Vendor = v[hs[i].MAC]
		idx[i] = i
	}
	if s.lookup != nil {
		each(ctx, newLimiter(50, 8), idx, func(i int) { hs[i].Name = s.lookup(ctx, hs[i].IP) })
	}
	if s.ids != nil {
		s.ids.identify(ctx, hs)
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// ouiFiles are where systems keep the IEEE's list of MAC prefixes (hwdata, ieee-data, Wireshark, nmap).
var ouiFiles = []string{"usr/share/hwdata/oui.txt", "usr/share/misc/oui.txt", "usr/share/ieee-data/oui.txt",
	"var/lib/ieee-data/oui.txt", "usr/share/wireshark/manuf", "usr/share/nmap/nmap-mac-prefixes"}

// ouiVendors finds the makers of MACs in the first list there is, reading it once through for just these.
// Locally administered MACs (phones' private addresses, VMs) have no maker.
func ouiVendors(root string, macs []string) map[string]string {
	want := map[string][]string{}
	for _, m := range macs {
		hw, err := net.ParseMAC(m)
		if err != nil || len(hw) != 6 || hw[0]&2 != 0 {
			continue
		}
		k := strings.ToUpper(hex.EncodeToString(hw[:3]))
		want[k] = append(want[k], m)
	}
	out := map[string]string{}
	if len(want) == 0 {
		return out
	}
	for _, f := range ouiFiles {
		fh, err := os.Open(filepath.Join(root, f))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() && len(want) > 0 {
			prefix, vendor := ouiLine(sc.Text())
			if ms, ok := want[prefix]; ok && vendor != "" {
				for _, m := range ms {
					out[m] = vendor
				}
				delete(want, prefix)
			}
		}
		fh.Close()
		return out
	}
	return out
}

// ouiLine reads one line of oui.txt ("00-00-0C   (hex)\t\tCisco Systems, Inc"), Wireshark's manuf
// ("00:00:0C\tCisco\tCisco Systems, Inc") or nmap's ("00000C Cisco Systems"): the prefix as 6 hex digits.
func ouiLine(l string) (string, string) {
	switch {
	case len(l) > 18 && l[2] == '-' && strings.Contains(l[:18], "(hex)"):
		return strings.ReplaceAll(l[:8], "-", ""), clean(l[strings.Index(l, "(hex)")+5:])
	case len(l) > 9 && l[2] == ':' && l[5] == ':' && (l[8] == '\t' || l[8] == ' '):
		f := strings.Split(l, "\t")
		return strings.ToUpper(strings.ReplaceAll(l[:8], ":", "")), clean(f[len(f)-1])
	case len(l) > 7 && l[6] == ' ' && isHex(l[:6]):
		return strings.ToUpper(l[:6]), clean(l[7:])
	}
	return "", ""
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// clean trims a text value, drops control characters and anything past 128 bytes.
func clean(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == 0xfffd {
			return -1
		}
		return r
	}, s))
	if len(s) > 128 {
		s = strings.ToValidUTF8(s[:128], "")
	}
	return s
}
