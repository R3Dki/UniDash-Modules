package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	rCh  = "4c:5e:0c:11:22:01" // the router's chassis
	rWAN = "4c:5e:0c:11:22:02"
	rLAN = "4c:5e:0c:11:22:03"
	sCh  = "00:1b:21:aa:bb:00" // the switch's
	hA   = "00:11:22:33:44:55" // alone on the switch's gi2
	hB   = "00:11:22:33:44:66" // with C on gi3
	hC   = "00:11:22:33:44:77"
)

func loadDump(t *testing.T, name string) dump {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return readLines(b)
}

func oidLess(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		if c := atoi(x[i]) - atoi(y[i]); c != 0 {
			return c
		}
	}
	return len(x) - len(y)
}

// fakeSNMP answers as `unidash snmp get|walk` would from each host's dump; hosts not there don't answer.
func fakeSNMP(dumps map[string]dump) (snmpRun, func() []string) {
	var mu sync.Mutex
	var calls []string
	return func(ctx context.Context, args []string) ([]byte, error) {
			var pos []string
			for i := 1; i < len(args); i++ {
				if strings.HasPrefix(args[i], "-") {
					i++
					continue
				}
				pos = append(pos, args[i])
			}
			mu.Lock()
			calls = append(calls, strings.Join(args, " "))
			mu.Unlock()
			d, ok := dumps[pos[0]]
			if !ok {
				return nil, errors.New("snmp " + args[0] + ": no answer from " + pos[0])
			}
			var b bytes.Buffer
			out := func(v snmpVal) {
				j, _ := json.Marshal(v)
				b.Write(append(j, '\n'))
			}
			switch args[0] {
			case "get":
				for _, o := range pos[1:] {
					if v := d.get(o); v.OID != "" {
						out(v)
					} else {
						out(snmpVal{OID: o, Type: "nosuchobject"})
					}
				}
			case "walk":
				sorted := slices.Clone(d)
				slices.SortFunc(sorted, func(a, b snmpVal) int { return oidLess(a.OID, b.OID) })
				for _, v := range sorted {
					if strings.HasPrefix(v.OID, pos[1]+".") {
						out(v)
					}
				}
			}
			return b.Bytes(), nil
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(calls)
		}
}

func readDevices(t *testing.T) (*device, *device) {
	t.Helper()
	run, calls := fakeSNMP(map[string]dump{"192.168.1.1:161": loadDump(t, "router.jsonl"), "192.168.1.2:161": loadDump(t, "switch.jsonl")})
	var out []*device
	for _, a := range []string{"192.168.1.1:161", "192.168.1.2:161"} {
		d, err := readDump(context.Background(), &snmpTarget{run: run, addr: a, args: []string{"-v", "2c"}})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, buildDevice(a, d))
	}
	for _, c := range calls() {
		if strings.Contains(c, "public") || strings.Contains(c, "community") {
			t.Errorf("a secret on the command line: %s", c)
		}
		if !strings.Contains(c, "-v 2c") {
			t.Errorf("no version: %s", c)
		}
	}
	return out[0], out[1]
}

func TestBuildDevice(t *testing.T) {
	r, s := readDevices(t)
	if r.Name != "gw" || r.Chassis != rCh || !r.Forwarding || r.Caps != 0x28 || r.Model != "RB5009UG+S+IN" || r.Location != "Hall cupboard" {
		t.Errorf("router: %+v", r)
	}
	if r.kind(true) != "router" || enterprise(r.OID) != "MikroTik" {
		t.Errorf("router kind %s, maker %s", r.kind(true), enterprise(r.OID))
	}
	if f := r.Ifs[1]; f == nil || f.Name != "ether1-wan" || f.Speed != 1000 || f.MAC != rWAN || f.Alias != "uplink to ISP" || f.Oper != 1 {
		t.Errorf("router ether1: %+v", r.Ifs[1])
	}
	if len(r.Addrs) != 3 || r.Addrs[1].IP.String() != "192.168.1.1" || r.Addrs[1].Prefix.String() != "192.168.1.0/24" || r.Addrs[1].If != 2 {
		t.Errorf("router addresses: %+v", r.Addrs)
	}
	if len(r.ARP) != 4 {
		t.Errorf("router ARP: %+v", r.ARP)
	}
	if len(r.Neighbors) != 1 {
		t.Fatalf("router neighbors: %+v", r.Neighbors)
	}
	if n := r.Neighbors[0]; n.Proto != "lldp" || n.If != 2 || n.Chassis != sCh || n.Port != "gi1" || n.Name != "sw1" || n.IP != "192.168.1.2" || n.Kind != "switch" {
		t.Errorf("router's neighbor: %+v", n)
	}

	if s.Chassis != sCh || s.Name != "sw1" || s.kind(false) != "switch" || enterprise(s.OID) != "Netgear" || s.Forwarding {
		t.Errorf("switch: %+v", s)
	}
	if len(s.FDB) != 4 || s.PVID[2] != 10 || s.Ifs[3].Speed != 100 || ifState(s.Ifs[4].Admin, s.Ifs[4].Oper) != "down" {
		t.Errorf("switch tables: %+v %v", s.FDB, s.PVID)
	}
	if len(s.Neighbors) != 1 {
		t.Fatalf("switch neighbors: %+v", s.Neighbors)
	}
	if n := s.Neighbors[0]; n.If != 1 || n.Chassis != rCh || n.Port != "ether2" || n.Kind != "router" { // local port 1 is "Port 1"
		t.Errorf("switch's neighbor: %+v", n)
	}
}

func TestSNMPValues(t *testing.T) {
	d := readLines([]byte(`{"oid":"1.1","type":"counter64","value":18446744073709551000}
{"oid":"1.2","type":"octets","value":"ABCDEF"}
{"oid":"1.3","type":"octets","hex":"001122334455"}
{"oid":"1.4","type":"octets","value":"aa-bb-cc-dd-ee-ff"}
{"oid":"1.5","type":"nosuchinstance"}
{"oid":"1.6","type":"octets","value":"line\twith tab"}
not json
{"oid":"1.7","type":"int","value":-3}`))
	if len(d) != 7 {
		t.Fatalf("read %d values", len(d))
	}
	if n, ok := d.get("1.1").uint(); !ok || n != 18446744073709551000 {
		t.Errorf("counter64 lost digits: %d", n)
	}
	if m := d.get("1.2").mac(); m != "41:42:43:44:45:46" { // 6 bytes that happen to be printable
		t.Errorf("printable MAC: %q", m)
	}
	if m := d.get("1.3").mac(); m != "00:11:22:33:44:55" {
		t.Errorf("hex MAC: %q", m)
	}
	if m := d.get("1.4").mac(); m != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("text MAC: %q", m)
	}
	if !d.get("1.5").missing() || d.get("1.5").text() != "" {
		t.Error("nosuchinstance isn't missing")
	}
	if s := d.get("1.6").text(); s != "linewith tab" {
		t.Errorf("control characters kept: %q", s)
	}
	if d.get("1.7").int() != -3 {
		t.Error("negative int")
	}
}

func TestCDP(t *testing.T) {
	d := readLines([]byte(`{"oid":"1.3.6.1.2.1.1.5.0","type":"octets","value":"core"}
{"oid":"1.3.6.1.2.1.31.1.1.1.1.10101","type":"octets","value":"Gi1/0/1"}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.3.10101.1","type":"int","value":1}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.4.10101.1","type":"octets","hex":"c0a80a02"}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.6.10101.1","type":"octets","value":"access2.example.com"}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.7.10101.1","type":"octets","value":"GigabitEthernet0/48"}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.8.10101.1","type":"octets","value":"cisco WS-C2960X-48TS-L"}
{"oid":"1.3.6.1.4.1.9.9.23.1.2.1.1.9.10101.1","type":"octets","hex":"00000028"}`))
	core := buildDevice("10.0.0.1:161", d)
	if len(core.Neighbors) != 1 {
		t.Fatalf("neighbors: %+v", core.Neighbors)
	}
	n := core.Neighbors[0]
	if n.Proto != "cdp" || n.If != 10101 || n.IP != "192.168.10.2" || n.Port != "GigabitEthernet0/48" || n.Kind != "switch" || n.Platform != "cisco WS-C2960X-48TS-L" {
		t.Errorf("CDP neighbor: %+v", n)
	}
	// the neighbor is walked too, known by its short sysName: the link joins its real port
	access := &device{Addr: "access2:161", Host: "access2", Name: "access2", Chassis: "00:00:0c:00:00:02",
		Ifs: map[int]*snmpIf{48: {Index: 48, Name: "Gi0/48", Descr: "GigabitEthernet0/48"}}}
	core.Chassis = "00:00:0c:00:00:01"
	m := build(inputs{devices: []*device{core, access}})
	l := m.links["00:00:0c:00:00:01:Gi1/0/1|00:00:0c:00:00:02:Gi0/48"]
	if l == nil || l.Via != "cdp" || l.Kind != "cable" || len(m.links) != 1 {
		t.Errorf("CDP link: %v", slices.Collect(mapKeys(m.links)))
	}
}

func TestPollCounters(t *testing.T) {
	run, _ := fakeSNMP(map[string]dump{"r:161": loadDump(t, "router.jsonl")})
	c, err := pollCounters(context.Background(), &snmpTarget{run: run, addr: "r:161"})
	if err != nil {
		t.Fatal(err)
	}
	if c[1].rx != 18446744073709551000 || c[1].tx != 9007199254740993 || c[1].bits != 64 || c[1].errs != 2 || c[1].discards != 2 || c[1].oper != 1 {
		t.Errorf("counters: %+v", c[1])
	}
	old := readLines([]byte(`{"oid":"1.3.6.1.2.1.2.2.1.10.1","type":"counter32","value":4294967000}
{"oid":"1.3.6.1.2.1.2.2.1.16.1","type":"counter32","value":7}`))
	run, _ = fakeSNMP(map[string]dump{"old:161": old})
	c, err = pollCounters(context.Background(), &snmpTarget{run: run, addr: "old:161"})
	if err != nil || c[1].bits != 32 || c[1].rx != 4294967000 || c[1].tx != 7 {
		t.Errorf("32-bit counters: %+v %v", c[1], err)
	}
	run, _ = fakeSNMP(nil)
	if _, err := pollCounters(context.Background(), &snmpTarget{run: run, addr: "gone:161"}); err == nil {
		t.Error("a device that doesn't answer has counters")
	}
}

func TestDelta(t *testing.T) {
	for _, c := range []struct {
		prev, cur uint64
		bits      int
		want      uint64
		ok        bool
	}{
		{10, 15, 64, 5, true},
		{4294967290, 5, 32, 11, true}, // wrapped once
		{100, 50, 32, 0, false},       // went back: a restart, not a wrap
		{100, 50, 64, 0, false},       // 64-bit counters don't wrap
		{1 << 40, 3, 32, 0, false},    // not a 32-bit value at all
		{18446744073709551000, 18446744073709551615, 64, 615, true},
	} {
		if got, ok := delta(c.prev, c.cur, c.bits); got != c.want || ok != c.ok {
			t.Errorf("delta(%d, %d, %d) = %d, %v", c.prev, c.cur, c.bits, got, ok)
		}
	}
}

func TestRates(t *testing.T) {
	prev := &counters{rx: 0, tx: 4294967000, rxp: 0, errs: 0, bits: 32}
	cur := &counters{rx: 1250000, tx: 704, rxp: 105, errs: 3, discards: 0, bits: 32}
	o := rates(prev, cur, 10, 1) // 1 Mb/s: 125000 bytes a second at most, and half again
	if o["rx"] != int64(125000) || o["tx"] != int64(100) || o["rxp"] != 10.5 || o["errors"] != 0.3 || o["discards"] != 0.0 {
		t.Errorf("rates: %v", o)
	}
	cur.rx = 12500000 // ten times what the link carries: a reset mistaken for a wrap
	if o := rates(prev, cur, 10, 1); o["rx"] != nil {
		t.Errorf("impossible rate kept: %v", o)
	}
	if o := rates(nil, cur, 10, 0); len(o) != 0 {
		t.Errorf("rates without a previous reading: %v", o)
	}
}

func TestIfState(t *testing.T) {
	for in, want := range map[[2]int]string{{1, 1}: "up", {1, 2}: "down", {2, 1}: "disabled", {1, 7}: "lowerLayerDown", {1, 9}: ""} {
		if got := ifState(in[0], in[1]); got != want {
			t.Errorf("ifState(%v) = %q", in, got)
		}
	}
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func TestUnidashSNMP(t *testing.T) {
	// a stand-in for $UNIDASH_BIN: prints a value, and fails with what unidash prints on errors
	dir := t.TempDir()
	bin := dir + "/unidash"
	script := "#!/bin/sh\ncase \"$*\" in\n*fail*) echo 'snmp get: no answer from x' >&2; exit 1;;\nesac\n" +
		"echo '{\"oid\":\"1.3.6.1.2.1.1.5.0\",\"type\":\"octets\",\"value\":\"'\"$SETTING_COMMUNITY\"'\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SETTING_COMMUNITY", "s3cret")
	tg := &snmpTarget{run: unidashSNMP(bin), addr: "x:161", args: []string{"-v", "2c"}}
	d, err := tg.get(context.Background(), "1.3.6.1.2.1.1.5.0")
	if err != nil || d.get("1.3.6.1.2.1.1.5.0").text() != "s3cret" { // the community reaches it through the environment
		t.Errorf("get: %v %v", d, err)
	}
	tg.addr = "fail"
	if _, err := tg.get(context.Background(), "1.3.6.1.2.1.1.5.0"); err == nil || err.Error() != "snmp get: no answer from x" {
		t.Errorf("error: %v", err)
	}
}
