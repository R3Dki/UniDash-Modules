package main

import (
	"encoding/hex"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// netCounters are one /proc/net/dev line's totals.
type netCounters struct{ rx, rxPackets, rxErrors, tx, txPackets, txErrors uint64 }

// netdev is /proc/net/dev: the interfaces of this network namespace, in their order.
func netdev(root string) ([]string, map[string]netCounters) {
	var names []string
	m := map[string]netCounters{}
	for _, l := range lines(filepath.Join(root, "proc/net/dev")) {
		name, rest, ok := strings.Cut(l, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 16 {
			continue
		}
		u := func(i int) uint64 { return uint64(atoi(f[i])) }
		name = strings.TrimSpace(name)
		names = append(names, name)
		m[name] = netCounters{rx: u(0), rxPackets: u(1), rxErrors: u(2), tx: u(8), txPackets: u(9), txErrors: u(10)}
	}
	return names, m
}

var arpTypes = map[string]string{"1": "ethernet", "32": "infiniband", "280": "can", "512": "ppp", "768": "ipip",
	"769": "ip6ip6", "776": "sit", "778": "gre", "823": "ip6gre", "65534": "none"}

// netInfo is what an interface is: MAC, kind and driver.
func netInfo(root, name string) obj {
	dir := filepath.Join(root, "sys/class/net", name)
	o := obj{"name": name}
	if mac := read(filepath.Join(dir, "address")); mac != "00:00:00:00:00:00" {
		o.set("mac", mac)
	}
	typ := keyValues(filepath.Join(dir, "uevent"))["DEVTYPE"]
	arp := read(filepath.Join(dir, "type"))
	switch {
	case typ == "wlan" || exists(filepath.Join(dir, "wireless")) || exists(filepath.Join(dir, "phy80211")):
		typ = "wifi"
	case typ != "":
	case exists(filepath.Join(dir, "bridge")):
		typ = "bridge"
	case exists(filepath.Join(dir, "bonding")):
		typ = "bond"
	case exists(filepath.Join(dir, "tun_flags")):
		typ = "tun"
	case arp == "1" && !exists(filepath.Join(dir, "device")):
		typ = "virtual"
	default:
		typ = arpTypes[arp]
	}
	o.set("type", typ)
	o.set("driver", linkBase(filepath.Join(dir, "device/driver")))
	return o
}

// netLive sets an interface's state, link speed (Mb/s), MTU, and rates against the previous sample.
func netLive(o obj, root, name string, prev, cur netCounters, havePrev bool, secs float64) {
	dir := filepath.Join(root, "sys/class/net", name)
	o.set("state", read(filepath.Join(dir, "operstate")))
	if s, ok := num(filepath.Join(dir, "speed")); ok && s > 0 && s < 1e7 {
		o["speed"] = s
	}
	if m, ok := num(filepath.Join(dir, "mtu")); ok {
		o["mtu"] = m
	}
	o["rxErrors"], o["txErrors"] = cur.rxErrors, cur.txErrors
	if !havePrev || secs <= 0 || cur.rx < prev.rx || cur.tx < prev.tx {
		return
	}
	o["rx"] = int64(float64(cur.rx-prev.rx) / secs)
	o["tx"] = int64(float64(cur.tx-prev.tx) / secs)
	o["rxPackets"] = round(float64(cur.rxPackets-min(prev.rxPackets, cur.rxPackets))/secs, 1)
	o["txPackets"] = round(float64(cur.txPackets-min(prev.txPackets, cur.txPackets))/secs, 1)
}

// ifaceAddrs is each interface's addresses as "192.168.1.10/24", IPv6 link-local ones left out; tests fake it.
var ifaceAddrs = func() map[string][2][]string {
	m := map[string][2][]string{}
	ifs, err := net.Interfaces()
	if err != nil {
		return m
	}
	for _, ifi := range ifs {
		addrs, _ := ifi.Addrs()
		var a [2][]string
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok || ipn.IP.IsLinkLocalUnicast() && ipn.IP.To4() == nil {
				continue
			}
			if ipn.IP.To4() != nil {
				a[0] = append(a[0], ipn.String())
			} else {
				a[1] = append(a[1], ipn.String())
			}
		}
		a[0], a[1] = a[0][:min(len(a[0]), 8)], a[1][:min(len(a[1]), 8)]
		m[ifi.Name] = a
	}
	return m
}

// wireless is /proc/net/wireless: each Wi-Fi interface's signal level in dBm.
func wireless(root string) map[string]float64 {
	m := map[string]float64{}
	for _, l := range lines(filepath.Join(root, "proc/net/wireless")) {
		name, rest, ok := strings.Cut(l, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 3 {
			continue
		}
		if v, ok := atof(strings.TrimSuffix(f[2], ".")); ok && v < 0 {
			m[strings.TrimSpace(name)] = v
		}
	}
	return m
}

// route is the default IPv4 and IPv6 routes with the lowest metric: interface and gateway.
func route(root string) obj {
	o := obj{}
	best := int64(-1)
	for _, l := range lines(filepath.Join(root, "proc/net/route")) {
		f := strings.Fields(l)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, _ := strconv.ParseUint(f[3], 16, 32)
		metric := atoi(f[6])
		if flags&1 == 0 || best >= 0 && metric >= best {
			continue
		}
		best = metric
		o["iface"] = f[0]
		delete(o, "gateway")
		if g, err := hex.DecodeString(f[2]); err == nil && len(g) == 4 && f[2] != "00000000" {
			o["gateway"] = net.IPv4(g[3], g[2], g[1], g[0]).String() // written in the host's (little-endian) order
		}
	}
	best = -1
	for _, l := range lines(filepath.Join(root, "proc/net/ipv6_route")) {
		f := strings.Fields(l)
		if len(f) < 10 || f[1] != "00" || strings.Trim(f[0], "0") != "" || f[9] == "lo" {
			continue
		}
		flags, _ := strconv.ParseUint(f[8], 16, 32)
		metric, _ := strconv.ParseInt(f[5], 16, 64)
		if flags&1 == 0 || flags&0x200 != 0 || best >= 0 && metric >= best { // up, not a reject route
			continue
		}
		best = metric
		o["iface6"] = f[9]
		delete(o, "gateway6")
		if g, err := hex.DecodeString(f[4]); err == nil && len(g) == 16 && strings.Trim(f[4], "0") != "" {
			o["gateway6"] = net.IP(g).String()
		}
	}
	return o
}

// dns is the name servers in resolv.conf, or systemd-resolved's own when resolv.conf only names its stub.
func dns(root string) []string {
	servers := func(f string) []string {
		var out []string
		for _, l := range lines(filepath.Join(root, f)) {
			if f := strings.Fields(l); len(f) >= 2 && f[0] == "nameserver" && len(out) < 8 {
				out = append(out, f[1])
			}
		}
		return out
	}
	s := servers("etc/resolv.conf")
	if len(s) == 1 && (s[0] == "127.0.0.53" || s[0] == "127.0.0.54") {
		if r := servers("run/systemd/resolve/resolv.conf"); len(r) > 0 {
			return r
		}
	}
	return s
}
