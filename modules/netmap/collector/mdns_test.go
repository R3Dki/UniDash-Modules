package main

import (
	"context"
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
)

func dnsLabels(labels ...string) []byte {
	var b []byte
	for _, l := range labels {
		b = append(append(b, byte(len(l))), l...)
	}
	return append(b, 0)
}

func dnsRec(name []byte, typ uint16, data []byte) []byte {
	b := append(slices.Clone(name), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	binary.BigEndian.PutUint16(b[len(name):], typ)
	binary.BigEndian.PutUint16(b[len(name)+8:], uint16(len(data)))
	return append(b, data...)
}

func dnsResp(rrs ...[]byte) []byte {
	b := []byte{0, 0, 0x84, 0, 0, 0, 0, byte(len(rrs)), 0, 0, 0, 0}
	for _, r := range rrs {
		b = append(b, r...)
	}
	return b
}

func TestMDNSName(t *testing.T) {
	a := netip.MustParseAddr("192.168.1.156")
	svc := dnsLabels("_ipp", "_tcp", "local") // at offset 12, the first record's owner
	inst := append([]byte{33}, "HP OfficeJet 5200 series [0755FE]"...)
	ptr := append(slices.Clone(inst), 0xc0, 12) // the instance, then a pointer to _ipp._tcp.local
	host := dnsLabels("HPF8B46A0755FE", "local")
	msg := dnsResp(dnsRec(svc, 12, ptr), dnsRec(host, 1, a.AsSlice()))
	if n, rank := mdnsName(msg, a); n != "HP OfficeJet 5200 series" || rank != 3 {
		t.Errorf("printer: %q %d", n, rank)
	}
	if n, _ := mdnsName(msg, netip.MustParseAddr("192.168.1.9")); n != "" {
		t.Errorf("a sleep proxy's answer for another device was taken: %q", n)
	}
	if n, _ := mdnsName(dnsResp(dnsRec(svc, 12, ptr)), a); n == "" {
		t.Error("an answer with no address record is the sender's own")
	}

	rev := dnsLabels(reverseName(a)...)
	both := dnsResp(dnsRec(rev, 12, dnsLabels("Android_0TJVGM0Z", "local")),
		dnsRec(dnsLabels("_googlecast", "_tcp", "local"), 12, dnsLabels("Chromecast-1a2b", "_googlecast", "_tcp", "local")),
		dnsRec(dnsLabels("Chromecast-1a2b", "_googlecast", "_tcp", "local"), 16, append(append([]byte{4}, "id=1"...), append([]byte{14}, "fn=Living Room"...)...)))
	if n, rank := mdnsName(both, a); n != "Living Room" || rank != 2 {
		t.Errorf("a Cast device's own name before its host name: %q %d", n, rank)
	}
	if n, _ := mdnsName(dnsResp(dnsRec(rev, 12, dnsLabels("Android_0TJVGM0Z", "local"))), a); n != "Android_0TJVGM0Z" {
		t.Errorf("host name: %q", n)
	}
	if n, _ := mdnsName(dnsResp(dnsRec(rev, 12, dnsLabels("Android_0TJVGM0Z", "local"))), netip.MustParseAddr("192.168.1.82")); n != "" {
		t.Errorf("another address's reverse name: %q", n)
	}
	if n, _ := mdnsName(dnsResp(dnsRec(rev, 12, dnsLabels("none", "local"))), a); n != "" {
		t.Errorf("a name that says nothing: %q", n)
	}

	for in, want := range map[[2]string]string{{"_raop._tcp", "AABBCCDDEEFF@Kitchen"}: "Kitchen",
		{"_workstation._tcp", "box [aa:bb:cc:dd:ee:ff]"}: "box", {"", "localhost"}: "", {"_airplay._tcp", "Living Room [TV]"}: "Living Room"} {
		if got := deviceName(in[0], in[1]); got != want {
			t.Errorf("deviceName(%q) = %q, want %q", in, got, want)
		}
	}

	if _, _, ok := dnsName([]byte{0xc0, 0}, 0); ok {
		t.Error("a pointer to itself")
	}
	if rrs := dnsRecords(append(dnsResp(dnsRec(host, 1, a.AsSlice())), 0)[:20]); len(rrs) != 0 {
		t.Errorf("cut short: %v", rrs)
	}
	if rrs := dnsRecords(dnsQuery([][]string{{"_ipp", "_tcp", "local"}})); rrs != nil {
		t.Error("a query isn't an answer")
	}
	if q := mdnsQueries(make([][]string, 81)); len(q) != 4 {
		t.Errorf("services, then 40 reverse names a packet: %d packets", len(q))
	}
}

func TestIdentifyNames(t *testing.T) {
	var asked []string
	d := &identifier{seen: map[string]idSeen{}, skip: func(ip string) bool { return ip == "192.168.1.1" },
		names: func(_ context.Context, ips []string) map[string]string {
			asked = ips
			return map[string]string{"192.168.1.5": "HP OfficeJet", "192.168.1.6": "Wrong"}
		}}
	hs := []host{{IP: "192.168.1.1"}, {IP: "192.168.1.5"}, {IP: "192.168.1.6", Name: "nas.lan"}, {IP: "192.168.1.7"}}
	d.identify(context.Background(), hs)
	if !slices.Equal(asked, []string{"192.168.1.5", "192.168.1.7"}) {
		t.Errorf("asked %v: only the nameless, never a skipped address", asked)
	}
	if hs[1].Name != "HP OfficeJet" || hs[2].Name != "nas.lan" || hs[3].Name != "" {
		t.Errorf("names: %+v", hs)
	}
}
