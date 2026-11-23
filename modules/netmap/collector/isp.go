package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ispInfo is what's known of the internet provider: its address as the world sees ours, and its AS.
type ispInfo struct {
	IP       string `json:"ip,omitempty"`
	Via      string `json:"via,omitempty"` // snmp (the router's WAN address) or stun
	ASN      int    `json:"asn,omitempty"`
	AS       string `json:"as,omitempty"` // the AS's name as registered
	Country  string `json:"country,omitempty"`
	Registry string `json:"registry,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	CGNAT    bool   `json:"cgnat,omitempty"` // the router's WAN address is carrier NAT (100.64.0.0/10)
	At       int64  `json:"at,omitempty"`    // when the AS was looked up
}

// name is how the ISP shows: the AS's organization ("COMCAST-7922 - Comcast Cable Communications, LLC, US"
// becomes "Comcast Cable Communications, LLC"); "" while it isn't known.
func (i *ispInfo) name() string {
	n := i.AS
	if _, org, ok := strings.Cut(n, " - "); ok {
		n = org
	}
	if c := i.Country; c != "" {
		n = strings.TrimSuffix(n, ", "+c)
	}
	return strings.TrimSpace(n)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// public says an address is on the internet: not private, carrier NAT, loopback, link-local, multicast or reserved.
func public(a netip.Addr) bool {
	return a.IsValid() && a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a) &&
		a.As4()[0] != 0 && a.As4()[0] < 240
}

// txtLookup asks DNS for TXT records; tests fake it.
var txtLookup = func(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// cymru looks up an address's AS at Team Cymru, over DNS: <reversed address>.origin.asn.cymru.com says
// "13335 | 1.1.1.0/24 | AU | apnic | 2011-08-11", then AS13335.asn.cymru.com "13335 | US | arin | 2010-07-14 | NAME".
func cymru(ctx context.Context, ip netip.Addr) (*ispInfo, error) {
	b := ip.As4()
	first, cancel := context.WithTimeout(ctx, 5*time.Second) // each lookup its own time: a slow first mustn't starve the second
	defer cancel()
	txt, err := txtLookup(first, strconv.Itoa(int(b[3]))+"."+strconv.Itoa(int(b[2]))+"."+strconv.Itoa(int(b[1]))+"."+strconv.Itoa(int(b[0]))+".origin.asn.cymru.com")
	if err != nil || len(txt) == 0 {
		return nil, cmpErr(err, "no AS for "+ip.String())
	}
	f := splitBar(txt[0])
	if len(f) < 3 {
		return nil, errors.New("Team Cymru's answer isn't readable")
	}
	asns := strings.Fields(f[0])
	if len(asns) == 0 {
		return nil, errors.New("no AS for " + ip.String())
	}
	asn, _ := strconv.Atoi(asns[0])
	i := &ispInfo{IP: ip.String(), ASN: asn, Prefix: f[1], Country: f[2]}
	if len(f) > 3 {
		i.Registry = f[3]
	}
	second, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	if txt, err := txtLookup(second, "AS"+asns[0]+".asn.cymru.com"); err == nil && len(txt) > 0 {
		if g := splitBar(txt[0]); len(g) >= 5 {
			i.AS = clean(g[4])
		}
	}
	return i, nil
}

func splitBar(s string) []string {
	f := strings.Split(s, "|")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	return f
}

func cmpErr(err error, msg string) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

// stun asks a STUN server (RFC 5389) which address and port our packets come from: one binding request,
// answered with an XOR-MAPPED-ADDRESS (or an old server's MAPPED-ADDRESS). It tries twice.
func stun(ctx context.Context, server string) (netip.Addr, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp4", server)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req[0:], 0x0001) // binding request, no attributes
	binary.BigEndian.PutUint32(req[4:], 0x2112A442)
	rand.Read(req[8:20])
	buf := make([]byte, 1500)
	for try := 0; try < 2; try++ {
		if _, err := conn.Write(req); err != nil {
			return netip.Addr{}, err
		}
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		for {
			n, err := conn.Read(buf)
			if err != nil {
				break // timed out: ask again
			}
			if a, ok := stunAnswer(buf[:n], req[8:20]); ok {
				return a, nil
			}
		}
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
	}
	return netip.Addr{}, errors.New("no answer from the STUN server " + server)
}

// stunAnswer reads a binding success response to the transaction id.
func stunAnswer(b, id []byte) (netip.Addr, bool) {
	if len(b) < 20 || binary.BigEndian.Uint16(b) != 0x0101 || binary.BigEndian.Uint32(b[4:]) != 0x2112A442 || !slices.Equal(b[8:20], id) {
		return netip.Addr{}, false
	}
	end := min(len(b), 20+int(binary.BigEndian.Uint16(b[2:])))
	var mapped netip.Addr
	for p := 20; p+4 <= end; {
		typ, l := binary.BigEndian.Uint16(b[p:]), int(binary.BigEndian.Uint16(b[p+2:]))
		v := b[p+4 : min(end, p+4+l)]
		if len(v) >= 8 && v[1] == 1 { // IPv4
			a := [4]byte(v[4:8])
			switch typ {
			case 0x0020: // XOR-MAPPED-ADDRESS: the address XORed with the magic cookie
				for i := range a {
					a[i] ^= b[4+i]
				}
				return netip.AddrFrom4(a), true
			case 0x0001:
				mapped = netip.AddrFrom4(a)
			}
		}
		p += 4 + (l+3)&^3
	}
	return mapped, mapped.IsValid()
}

// ispLookup finds the ISP: the router's public WAN address when there is one, else (online) STUN's; then its AS,
// from the day's cache in dir, else (online) from Team Cymru.
type ispLookup struct {
	dir    string // $UNIDASH_STATE, "" for no cache
	online bool
	stun   string
	ask    func(ctx context.Context, server string) (netip.Addr, error)
	as     func(ctx context.Context, ip netip.Addr) (*ispInfo, error)
	now    func() time.Time
}

func (l *ispLookup) find(ctx context.Context, wan string, cg bool) (*ispInfo, error) {
	i := &ispInfo{CGNAT: cg}
	if a, err := netip.ParseAddr(wan); err == nil && public(a) {
		i.IP, i.Via = a.String(), "snmp"
	} else if l.online {
		a, err := l.ask(ctx, l.stun)
		if err != nil {
			return i, err
		}
		if !public(a) {
			return i, errors.New("STUN says our address is " + a.String() + ", not a public one")
		}
		i.IP, i.Via = a.String(), "stun"
	}
	if i.IP == "" {
		return i, nil
	}
	path := ""
	if l.dir != "" {
		path = filepath.Join(l.dir, "isp.json")
		var c ispInfo
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &c) == nil && c.IP == i.IP && l.now().Unix()-c.At < 86400 &&
			(c.AS != "" || !l.online) { // one kept without the name is looked up again, when it may be
			c.Via, c.CGNAT = i.Via, cg
			return &c, nil
		}
	}
	if !l.online {
		return i, nil
	}
	a, err := l.as(ctx, netip.MustParseAddr(i.IP))
	if err != nil {
		return i, err
	}
	a.Via, a.CGNAT, a.At = i.Via, cg, l.now().Unix()
	if path != "" && a.AS != "" { // without the name, look again next scan rather than for a day
		if b, err := json.Marshal(a); err == nil {
			os.WriteFile(path, b, 0o600)
		}
	}
	return a, nil
}
