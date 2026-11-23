package main

import (
	"context"
	"encoding/binary"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// mdnsServices are the services whose names are a device's own, best first: an Apple device's ("Tony's iPad"), a TV's
// or a speaker's, a Google Cast device's (its TXT fn), a printer's model, a computer's.
var mdnsServices = []string{"_companion-link._tcp", "_airplay._tcp", "_googlecast._tcp", "_ipp._tcp", "_printer._tcp",
	"_pdl-datastream._tcp", "_scanner._tcp", "_raop._tcp", "_workstation._tcp", "_smb._tcp", "_device-info._tcp"}

var mdnsGroup = netip.MustParseAddrPort("224.0.0.251:5353")

// mdnsNames asks the addresses' links over multicast DNS (what Bonjour, Avahi and Android answer) for their names: one
// of a device's services' names, else its host name. It asks as Avahi does, from port 5353 (shared with any responder
// there) on each interface with one of the addresses, since some devices (Android's) answer no other way; when 5353
// can't be shared, from a port of its own, which devices that answer then answer straight back (RFC 6762 6.7).
// No privileges needed.
func mdnsNames(ctx context.Context, ips []string) map[string]string {
	out := map[string]string{}
	want := map[netip.Addr]bool{}
	var revs [][]string
	for _, ip := range ips {
		if a, err := netip.ParseAddr(ip); err == nil && a.Is4() && !want[a] {
			want[a] = true
			revs = append(revs, reverseName(a))
		}
	}
	if len(want) == 0 {
		return out
	}
	wanted := slices.Collect(maps.Keys(want))
	shared := func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, 0xf, 1) // SO_REUSEPORT, which Avahi sets too
		})
	}
	pc, err := (&net.ListenConfig{Control: shared}).ListenPacket(ctx, "udp4", ":5353")
	if err != nil {
		pc, err = net.ListenPacket("udp4", ":0")
	}
	if err != nil {
		return out
	}
	conn := pc.(*net.UDPConn)
	defer conn.Close()
	raw, err := conn.SyscallConn()
	if err != nil {
		return out
	}
	for _, i := range localIfaces() {
		ifi, err := net.InterfaceByName(i.Name)
		if err != nil || i.State != "up" || ifi.Flags&net.FlagMulticast == 0 || !slices.ContainsFunc(i.IPs, func(s string) bool {
			p, err := netip.ParsePrefix(s)
			return err == nil && slices.ContainsFunc(wanted, p.Contains)
		}) {
			continue
		}
		mreq := &syscall.IPMreqn{Multiaddr: mdnsGroup.Addr().As4(), Ifindex: int32(ifi.Index)}
		raw.Control(func(fd uintptr) {
			syscall.SetsockoptIPMreqn(int(fd), syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, mreq) // the answers come to the group
			syscall.SetsockoptIPMreqn(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, mreq)
		})
		for _, q := range mdnsQueries(revs) {
			conn.WriteToUDPAddrPort(q, mdnsGroup)
		}
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn.SetReadDeadline(deadline)
	best := map[netip.Addr]int{}
	buf := make([]byte, 9000)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return out
		}
		a := from.Addr().Unmap()
		if !want[a] {
			continue
		}
		if name, rank := mdnsName(buf[:n], a); name != "" {
			if r, ok := best[a]; !ok || rank < r {
				best[a], out[a.String()] = rank, name
			}
		}
	}
}

// mdnsQueries asks for the services above, then for the addresses' reverse names, 40 a packet; all PTR.
func mdnsQueries(revs [][]string) [][]byte {
	var svcs [][]string
	for _, s := range mdnsServices {
		svcs = append(svcs, append(strings.Split(s, "."), "local"))
	}
	out := [][]byte{dnsQuery(svcs)}
	for c := range slices.Chunk(revs, 40) {
		out = append(out, dnsQuery(c))
	}
	return out
}

// dnsQuery is a standard query, id 0, for each name's PTR.
func dnsQuery(names [][]string) []byte {
	msg := make([]byte, 12)
	binary.BigEndian.PutUint16(msg[4:], uint16(len(names)))
	for _, labels := range names {
		for _, l := range labels {
			msg = append(append(msg, byte(len(l))), l...)
		}
		msg = append(msg, 0, 0, 12, 0, 1) // PTR, IN
	}
	return msg
}

// reverseName is an IPv4 address's name under in-addr.arpa, as labels.
func reverseName(a netip.Addr) []string {
	b := a.As4()
	return []string{strconv.Itoa(int(b[3])), strconv.Itoa(int(b[2])), strconv.Itoa(int(b[1])), strconv.Itoa(int(b[0])), "in-addr", "arpa"}
}

// mdnsName is the best name an answer from a gives, and its rank (lower is better): a service's instance name by the
// services' order, else the host its reverse name points to.
func mdnsName(msg []byte, a netip.Addr) (string, int) {
	rrs := dnsRecords(msg)
	var hasA, mine bool // a Bonjour sleep proxy answers for a sleeping device: its address isn't the sender's
	for _, rr := range rrs {
		if rr.typ == 1 && rr.n == 4 {
			hasA, mine = true, mine || netip.AddrFrom4([4]byte(msg[rr.off:rr.off+4])) == a
		}
	}
	name, rank := "", len(mdnsServices)+1
	for _, rr := range rrs {
		if rr.typ != 12 || len(rr.name) < 2 {
			continue
		}
		target, _, ok := dnsName(msg, rr.off)
		if !ok || len(target) == 0 {
			continue
		}
		svc := strings.Join(rr.name[:len(rr.name)-1], ".")
		if i := slices.Index(mdnsServices, svc); i >= 0 && i < rank && rr.name[len(rr.name)-1] == "local" && (mine || !hasA) {
			n := target[0]
			if svc == "_googlecast._tcp" {
				n = txtValue(msg, rrs, target, "fn")
			}
			if n = deviceName(svc, n); n != "" {
				name, rank = n, i
			}
		} else if rank > len(mdnsServices) && slices.Equal(rr.name, reverseName(a)) {
			if n := deviceName("", target[0]); n != "" {
				name, rank = n, len(mdnsServices)
			}
		}
	}
	return name, rank
}

// deviceName tidies a service's instance name or a host name; "" for ones that say nothing.
func deviceName(svc, n string) string {
	if svc == "_raop._tcp" { // AABBCCDDEEFF@Living Room
		_, n, _ = strings.Cut(n, "@")
	}
	if i := strings.LastIndex(n, " ["); i > 0 && strings.HasSuffix(n, "]") { // "HP OfficeJet 5200 series [0755FE]", "box [aa:bb:…]"
		n = n[:i]
	}
	n = clean(n)
	switch strings.ToLower(n) {
	case "none", "localhost", "unknown", "android", "":
		return ""
	}
	return n
}

// txtValue is key's value in the TXT record of name, if the answer carries it.
func txtValue(msg []byte, rrs []dnsRR, name []string, key string) string {
	for _, rr := range rrs {
		if rr.typ != 16 || !slices.Equal(rr.name, name) {
			continue
		}
		for b := msg[rr.off : rr.off+rr.n]; len(b) > 0 && int(b[0]) < len(b); b = b[1+int(b[0]):] {
			if v, ok := strings.CutPrefix(string(b[1:1+int(b[0])]), key+"="); ok {
				return v
			}
		}
	}
	return ""
}

// dnsRR is one resource record of a DNS answer: its owner's labels, type, and where its data is in the message.
type dnsRR struct {
	name   []string
	typ    uint16
	off, n int
}

// dnsRecords is every record of a DNS response (answers, authority and additional), as far as it reads.
func dnsRecords(msg []byte) []dnsRR {
	if len(msg) < 12 || msg[2]&0x80 == 0 {
		return nil
	}
	off := 12
	for range binary.BigEndian.Uint16(msg[4:]) {
		_, end, ok := dnsName(msg, off)
		if !ok || end+4 > len(msg) {
			return nil
		}
		off = end + 4
	}
	var out []dnsRR
	for range int(binary.BigEndian.Uint16(msg[6:])) + int(binary.BigEndian.Uint16(msg[8:])) + int(binary.BigEndian.Uint16(msg[10:])) {
		name, end, ok := dnsName(msg, off)
		if !ok || end+10 > len(msg) {
			return out
		}
		n := int(binary.BigEndian.Uint16(msg[end+8:]))
		if end+10+n > len(msg) {
			return out
		}
		out = append(out, dnsRR{name, binary.BigEndian.Uint16(msg[end:]), end + 10, n})
		off = end + 10 + n
	}
	return out
}

// dnsName reads the name at off, following compression pointers: its labels, and where it ends in the message.
func dnsName(msg []byte, off int) (labels []string, end int, ok bool) {
	end = -1
	for range 64 { // a pointer loop ends here
		if off >= len(msg) {
			return nil, 0, false
		}
		l := int(msg[off])
		switch {
		case l == 0:
			if end < 0 {
				end = off + 1
			}
			return labels, end, true
		case l&0xc0 == 0xc0:
			if off+1 >= len(msg) {
				return nil, 0, false
			}
			if end < 0 {
				end = off + 2
			}
			off = int(binary.BigEndian.Uint16(msg[off:]) & 0x3fff)
		case l&0xc0 != 0 || off+1+l > len(msg):
			return nil, 0, false
		default:
			labels = append(labels, string(msg[off+1:off+1+l]))
			off += 1 + l
		}
	}
	return nil, 0, false
}
