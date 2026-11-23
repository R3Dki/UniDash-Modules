package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// snmpVal is one line of `unidash snmp get|walk`: {"oid","type","value"} or {"oid","type","hex"} for octets that
// aren't text. Values stay raw so 64-bit counters keep every digit.
type snmpVal struct {
	OID   string          `json:"oid"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value,omitempty"`
	Hex   string          `json:"hex,omitempty"`
}

func (v snmpVal) missing() bool {
	return v.Type == "" || v.Type == "null" || v.Type == "nosuchobject" || v.Type == "nosuchinstance" || v.Type == "endofmibview"
}

// raw is an octet string's bytes, whichever way it was printed.
func (v snmpVal) raw() []byte {
	if v.Hex != "" {
		b, _ := hex.DecodeString(v.Hex)
		return b
	}
	var s string
	json.Unmarshal(v.Value, &s)
	return []byte(s)
}

// text is a value as text: octets that are text, an OID, an IP, or a number.
func (v snmpVal) text() string {
	if v.Hex != "" || v.missing() {
		return ""
	}
	var s string
	if json.Unmarshal(v.Value, &s) == nil {
		return clean(s)
	}
	return string(v.Value)
}

func (v snmpVal) uint() (uint64, bool) {
	n, err := strconv.ParseUint(string(v.Value), 10, 64)
	return n, err == nil && !v.missing()
}

func (v snmpVal) int() int64 {
	n, _ := strconv.ParseInt(string(v.Value), 10, 64)
	return n
}

// mac reads a MAC: 6 bytes (printed as hex, or as text when they happen to be printable), or text like aa:bb:….
func (v snmpVal) mac() string {
	if b := v.raw(); len(b) == 6 {
		return macBytes(b)
	}
	return normMAC(v.text())
}

// dump is everything read from one device, in OID order.
type dump []snmpVal

// get is the value of one OID.
func (d dump) get(oid string) snmpVal {
	for _, v := range d {
		if v.OID == oid {
			return v
		}
	}
	return snmpVal{}
}

// column is the values under a table column, by the rest of their OID (the row's index).
func (d dump) column(oid string) map[string]snmpVal {
	out := map[string]snmpVal{}
	p := oid + "."
	for _, v := range d {
		if rest, ok := strings.CutPrefix(v.OID, p); ok && !v.missing() {
			out[rest] = v
		}
	}
	return out
}

// rows gathers a table's columns by row: index → column → value, for rows whose index has parts numbers.
func rows(d dump, table string, parts int, cols ...int) map[string]map[int]snmpVal {
	out := map[string]map[int]snmpVal{}
	for _, c := range cols {
		for k, v := range d.column(table + "." + strconv.Itoa(c)) {
			if strings.Count(k, ".") != parts-1 {
				continue
			}
			if out[k] == nil {
				out[k] = map[int]snmpVal{}
			}
			out[k][c] = v
		}
	}
	return out
}

// snmpRun runs `unidash snmp` with these arguments and returns what it printed.
type snmpRun func(ctx context.Context, args []string) ([]byte, error)

// unidashSNMP runs $UNIDASH_BIN snmp. The community and v3 passphrases stay in the environment
// ($SETTING_COMMUNITY, $SETTING_AUTH_PASSWORD, $SETTING_PRIV_PASSWORD), never on its command line.
func unidashSNMP(bin string) snmpRun {
	return func(ctx context.Context, args []string) ([]byte, error) {
		var errb bytes.Buffer
		cmd := exec.CommandContext(ctx, bin, append([]string{"snmp"}, args...)...)
		cmd.Stderr = &errb
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if err != nil {
			msg := strings.TrimSpace(errb.String())
			if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
				msg = msg[i+1:]
			}
			if msg == "" {
				msg = err.Error()
			}
			return out, errors.New(clean(msg))
		}
		return out, nil
	}
}

// snmpTarget is one device to ask.
type snmpTarget struct {
	run  snmpRun
	addr string   // host:port
	args []string // -v 2c, or -v 3 -auth … -priv …
}

func (t *snmpTarget) do(ctx context.Context, cmd string, extra []string, oids ...string) (dump, error) {
	args := append([]string{cmd}, t.args...)
	args = append(append(append(args, "-timeout", "2s", "-retries", "1"), extra...), t.addr)
	out, err := t.run(ctx, append(args, oids...))
	var d dump
	for _, l := range bytes.Split(out, []byte("\n")) {
		var v snmpVal
		if len(bytes.TrimSpace(l)) > 0 && json.Unmarshal(l, &v) == nil && v.OID != "" {
			d = append(d, v)
		}
	}
	return d, err
}

func (t *snmpTarget) get(ctx context.Context, oids ...string) (dump, error) {
	return t.do(ctx, "get", nil, oids...)
}

func (t *snmpTarget) walk(ctx context.Context, oid string) (dump, error) {
	return t.do(ctx, "walk", []string{"-max-repetitions", "25"}, oid)
}

const (
	oidSys      = "1.3.6.1.2.1.1"
	oidIf       = "1.3.6.1.2.1.2.2.1"
	oidIfX      = "1.3.6.1.2.1.31.1.1.1"
	oidIPAddr   = "1.3.6.1.2.1.4.20.1"
	oidARP      = "1.3.6.1.2.1.4.22.1.2"
	oidBridge   = "1.3.6.1.2.1.17"
	oidQFdb     = "1.3.6.1.2.1.17.7.1.2.2.1.2"
	oidFdb      = "1.3.6.1.2.1.17.4.3.1.2"
	oidPvid     = "1.3.6.1.2.1.17.7.1.4.5.1.1"
	oidLLDPLoc  = "1.0.8802.1.1.2.1.3"
	oidLLDPRem  = "1.0.8802.1.1.2.1.4.1.1"
	oidLLDPAddr = "1.0.8802.1.1.2.1.4.2.1"
	oidCDP      = "1.3.6.1.4.1.9.9.23.1.2.1.1"
	oidModel    = "1.3.6.1.2.1.47.1.1.1.1.13"
)

// scanWalks are the columns and tables a scan reads from each device, after the gets. Each is one walk: a device
// without that MIB answers at once with nothing.
var scanWalks = []string{
	oidIf + ".2", oidIf + ".3", oidIf + ".5", oidIf + ".6", oidIf + ".7", oidIf + ".8", // descr, type, speed, MAC, admin, oper
	oidIfX + ".1", oidIfX + ".15", oidIfX + ".18", // name, high speed, alias
	oidIPAddr + ".2", oidIPAddr + ".3", oidARP, // addresses and their ifIndex and mask, the ARP table
	oidBridge + ".1.4.1.2", oidQFdb, oidPvid, // bridge port → ifIndex, forwarding table (Q-BRIDGE), PVIDs
	oidLLDPLoc + ".7.1", oidLLDPRem, oidLLDPAddr, oidCDP, oidModel,
}

// readDump reads what a scan needs from a device. A device that doesn't answer the first get is an error.
func readDump(ctx context.Context, t *snmpTarget) (dump, error) {
	d, err := t.get(ctx, oidSys+".1.0", oidSys+".2.0", oidSys+".3.0", oidSys+".4.0", oidSys+".5.0", oidSys+".6.0", oidSys+".7.0")
	if err != nil {
		return nil, err
	}
	if d.get(oidSys+".2.0").missing() && d.get(oidSys+".5.0").missing() {
		return nil, errors.New("no system group")
	}
	more, _ := t.get(ctx, "1.3.6.1.2.1.4.1.0", oidBridge+".1.1.0", oidLLDPLoc+".1.0", oidLLDPLoc+".2.0", oidLLDPLoc+".6.0")
	d = append(d, more...)
	for _, oid := range scanWalks {
		if ctx.Err() != nil {
			return d, ctx.Err()
		}
		w, _ := t.walk(ctx, oid)
		if oid == oidQFdb && len(w) == 0 { // no Q-BRIDGE: the plain BRIDGE-MIB's table
			w, _ = t.walk(ctx, oidFdb)
		}
		d = append(d, w...)
	}
	return d, nil
}

// device is what a scan learned of one SNMP device.
type device struct {
	Addr, Host        string // host:port as asked, and the host
	Auto              bool   // a gateway asked without being listed
	Name, Descr, OID  string
	Location, Contact string
	Services          int64
	Forwarding        bool
	Chassis           string // the chassis MAC: LLDP's, the bridge's, or an interface's
	Caps              int    // LLDP capabilities enabled (bit 0x20 bridge, 0x10 AP, 0x08 router…)
	Model             string
	Ifs               map[int]*snmpIf
	Addrs             []ipAddr
	ARP               []arpRow
	FDB               []fdbRow
	PVID              map[int]int // ifIndex → VLAN
	Neighbors         []neighbor
}

type snmpIf struct {
	Index              int
	Name, Descr, Alias string
	MAC                string
	Type               int
	Speed              int64 // Mb/s
	Admin, Oper        int
}

type ipAddr struct {
	IP     netip.Addr
	Prefix netip.Prefix
	If     int
}

type arpRow struct {
	IP  netip.Addr
	MAC string
	If  int
}

type fdbRow struct {
	MAC  string
	If   int
	VLAN int
}

// neighbor is an LLDP or CDP neighbor seen on one of the device's ports.
type neighbor struct {
	Proto           string // lldp or cdp
	If              int    // the device's own port
	Chassis         string // the neighbor's chassis MAC, when it says one
	ID              string // its chassis id or CDP device id, as text
	Port, PortDesc  string
	Name, Descr, IP string
	Platform        string
	Kind            string
}

// buildDevice reads a device's dump.
func buildDevice(addr string, d dump) *device {
	host, _, _ := net.SplitHostPort(addr)
	dv := &device{Addr: addr, Host: host, Ifs: map[int]*snmpIf{}, PVID: map[int]int{}}
	dv.Descr = d.get(oidSys + ".1.0").text()
	dv.OID = d.get(oidSys + ".2.0").text()
	dv.Contact = d.get(oidSys + ".4.0").text()
	dv.Name = d.get(oidSys + ".5.0").text()
	dv.Location = d.get(oidSys + ".6.0").text()
	dv.Services = d.get(oidSys + ".7.0").int()
	dv.Forwarding = d.get("1.3.6.1.2.1.4.1.0").int() == 1
	if b := d.get(oidLLDPLoc + ".6.0").raw(); len(b) > 0 {
		dv.Caps = int(b[0])
	}

	ifOf := func(i int) *snmpIf {
		if dv.Ifs[i] == nil {
			dv.Ifs[i] = &snmpIf{Index: i}
		}
		return dv.Ifs[i]
	}
	for k, v := range d.column(oidIf + ".2") {
		ifOf(atoi(k)).Descr = v.text()
	}
	for k, v := range d.column(oidIf + ".3") {
		ifOf(atoi(k)).Type = int(v.int())
	}
	for k, v := range d.column(oidIf + ".5") {
		if n, ok := v.uint(); ok && n < 4294967295 {
			ifOf(atoi(k)).Speed = int64(n / 1000000)
		}
	}
	for k, v := range d.column(oidIf + ".6") {
		ifOf(atoi(k)).MAC = v.mac()
	}
	for k, v := range d.column(oidIf + ".7") {
		ifOf(atoi(k)).Admin = int(v.int())
	}
	for k, v := range d.column(oidIf + ".8") {
		ifOf(atoi(k)).Oper = int(v.int())
	}
	for k, v := range d.column(oidIfX + ".1") {
		ifOf(atoi(k)).Name = v.text()
	}
	for k, v := range d.column(oidIfX + ".15") {
		if n, ok := v.uint(); ok && n > 0 {
			ifOf(atoi(k)).Speed = int64(n)
		}
	}
	for k, v := range d.column(oidIfX + ".18") {
		ifOf(atoi(k)).Alias = v.text()
	}
	delete(dv.Ifs, 0)

	masks := d.column(oidIPAddr + ".3")
	for k, v := range d.column(oidIPAddr + ".2") {
		ip, err := netip.ParseAddr(k)
		if err != nil || !ip.Is4() {
			continue
		}
		a := ipAddr{IP: ip, If: int(v.int())}
		if m, err := netip.ParseAddr(masks[k].text()); err == nil {
			ones, _ := net.IPMask(m.AsSlice()).Size()
			if ones > 0 {
				a.Prefix = netip.PrefixFrom(ip, ones).Masked()
			}
		}
		dv.Addrs = append(dv.Addrs, a)
	}
	slices.SortFunc(dv.Addrs, func(a, b ipAddr) int { return a.IP.Compare(b.IP) })
	for k, v := range d.column(oidARP) { // ifIndex.a.b.c.d
		f := strings.SplitN(k, ".", 2)
		if len(f) != 2 {
			continue
		}
		if ip, err := netip.ParseAddr(f[1]); err == nil && v.mac() != "" {
			dv.ARP = append(dv.ARP, arpRow{ip, v.mac(), atoi(f[0])})
		}
	}

	bridge := map[int]int{} // bridge port → ifIndex
	for k, v := range d.column(oidBridge + ".1.4.1.2") {
		bridge[atoi(k)] = int(v.int())
	}
	toIf := func(bp int) int {
		if i, ok := bridge[bp]; ok {
			return i
		}
		return bp
	}
	for k, v := range d.column(oidQFdb) { // fdbId.m1…m6
		f := strings.Split(k, ".")
		if len(f) == 7 && v.int() > 0 {
			if mac := macIndex(f[1:]); mac != "" {
				dv.FDB = append(dv.FDB, fdbRow{mac, toIf(int(v.int())), atoi(f[0])})
			}
		}
	}
	for k, v := range d.column(oidFdb) { // m1…m6
		if f := strings.Split(k, "."); len(f) == 6 && v.int() > 0 {
			if mac := macIndex(f); mac != "" {
				dv.FDB = append(dv.FDB, fdbRow{mac, toIf(int(v.int())), 0})
			}
		}
	}
	for k, v := range d.column(oidPvid) {
		if n := int(v.int()); n > 0 {
			dv.PVID[toIf(atoi(k))] = n
		}
	}

	// LLDP: the local port numbers, then each remote, then their management addresses.
	locPort := map[int]int{}
	locIDs, locDescs := d.column(oidLLDPLoc+".7.1.3"), d.column(oidLLDPLoc+".7.1.4")
	for k := range locIDs {
		n := atoi(k)
		locPort[n] = dv.ifByName(locIDs[k].text(), locDescs[k].text(), "")
		if locPort[n] == 0 {
			if _, ok := bridge[n]; ok {
				locPort[n] = bridge[n]
			} else if dv.Ifs[n] != nil {
				locPort[n] = n
			}
		}
	}
	rem := map[string]*neighbor{}
	for k, r := range rows(d, oidLLDPRem, 3, 4, 5, 6, 7, 8, 9, 10, 12) { // timeMark.localPort.index
		lp := atoi(strings.Split(k, ".")[1])
		n := &neighbor{Proto: "lldp", If: cmpInt(locPort[lp], toIf(lp)), ID: r[5].text(), PortDesc: r[8].text(),
			Name: r[9].text(), Descr: r[10].text()}
		if n.ID == "" {
			n.ID = hex.EncodeToString(r[5].raw())
		}
		if r[4].int() == 4 { // the chassis id is a MAC
			n.Chassis = r[5].mac()
		}
		if r[6].int() == 3 { // so is the port id
			n.Port = r[7].mac()
		} else {
			n.Port = r[7].text()
		}
		if b := r[12].raw(); len(b) > 0 {
			n.Kind = capsKind(int(b[0]))
		}
		rem[k] = n
	}
	for k := range d.column(oidLLDPAddr + ".3") { // timeMark.localPort.index.subtype.len.a.b.c.d
		f := strings.Split(k, ".")
		if len(f) < 8 || f[3] != "1" {
			continue
		}
		ipf := f[4:]
		if len(ipf) == 5 && ipf[0] == "4" {
			ipf = ipf[1:]
		}
		if n := rem[strings.Join(f[:3], ".")]; n != nil && len(ipf) == 4 {
			if ip, err := netip.ParseAddr(strings.Join(ipf, ".")); err == nil && n.IP == "" {
				n.IP = ip.String()
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(rem)) {
		dv.Neighbors = append(dv.Neighbors, *rem[k])
	}
	cdp := rows(d, oidCDP, 2, 3, 4, 6, 7, 8, 9) // ifIndex.deviceIndex
	for _, k := range slices.Sorted(maps.Keys(cdp)) {
		r := cdp[k]
		n := neighbor{Proto: "cdp", If: atoi(strings.Split(k, ".")[0]), ID: r[6].text(), Name: r[6].text(),
			Port: r[7].text(), Platform: r[8].text(), Kind: cdpKind(r[9])}
		if b := r[4].raw(); len(b) == 4 && r[3].int() == 1 {
			n.IP = netip.AddrFrom4([4]byte(b)).String()
		}
		dv.Neighbors = append(dv.Neighbors, n)
	}

	best := -1 // the chassis is usually the first entity with a model name
	for k, v := range d.column(oidModel) {
		if n := atoi(k); v.text() != "" && (best < 0 || n < best) {
			best, dv.Model = n, v.text()
		}
	}
	dv.Chassis = dv.chassis(d)
	return dv
}

// chassis is the device's own MAC: LLDP's chassis id, else the bridge's, else its address's interface, else the
// lowest interface MAC.
func (dv *device) chassis(d dump) string {
	if d.get(oidLLDPLoc+".1.0").int() == 4 {
		if m := d.get(oidLLDPLoc + ".2.0").mac(); m != "" {
			return m
		}
	}
	if m := d.get(oidBridge + ".1.1.0").mac(); m != "" {
		return m
	}
	for _, a := range dv.Addrs {
		if a.IP.String() == dv.Host && dv.Ifs[a.If] != nil && dv.Ifs[a.If].MAC != "" {
			return dv.Ifs[a.If].MAC
		}
	}
	best := ""
	for _, i := range dv.Ifs {
		if i.MAC != "" && i.Type != 24 && (best == "" || i.MAC < best) {
			best = i.MAC
		}
	}
	return best
}

// macs is every MAC the device has: its chassis and each interface's.
func (dv *device) macs() []string {
	out := []string{dv.Chassis}
	for _, i := range dv.Ifs {
		out = append(out, i.MAC)
	}
	return out
}

// ifByName finds the interface a name refers to: its name, description or alias, or a MAC.
func (dv *device) ifByName(names ...string) int {
	for _, n := range names {
		if n == "" {
			continue
		}
		for _, i := range dv.Ifs {
			if i.Name == n || i.Descr == n || i.Alias == n || i.MAC != "" && i.MAC == normMAC(n) {
				return i.Index
			}
		}
	}
	return 0
}

// port is the name an interface goes by in the map: its name, else its description.
func (dv *device) port(i int) string {
	if f := dv.Ifs[i]; f != nil {
		return cmpOr(f.Name, cmpOr(f.Descr, strconv.Itoa(i)))
	}
	if i == 0 {
		return ""
	}
	return strconv.Itoa(i)
}

// kind is what the device is, from LLDP's capabilities, else from what it does.
func (dv *device) kind(gateway bool) string {
	if k := capsKind(dv.Caps); k != "" {
		return k
	}
	switch {
	case dv.Forwarding && (gateway || !strings.HasPrefix(dv.OID, "1.3.6.1.4.1.8072.")): // Net-SNMP hosts forward for containers
		return "router"
	case len(dv.FDB) > 0 || dv.Services&2 != 0 && dv.Services&4 == 0:
		return "switch"
	case printerRe.MatchString(dv.Descr):
		return "printer"
	}
	return "host"
}

var printerRe = regexp.MustCompile(`(?i)printer|jetdirect|laserjet|officejet|imagerunner|bizhub|workcentre`)

// capsKind reads LLDP's system capabilities (the first byte of the BITS).
func capsKind(b int) string {
	switch {
	case b&0x08 != 0:
		return "router"
	case b&0x10 != 0:
		return "ap"
	case b&0x20 != 0:
		return "switch"
	case b&0x04 != 0:
		return "phone"
	case b&0x01 != 0:
		return "host"
	}
	return ""
}

// cdpKind reads CDP's capabilities: 0x01 router, 0x02 transparent bridge (APs), 0x08 switch, 0x10 host, 0x80 phone.
func cdpKind(v snmpVal) string {
	b := v.raw()
	if len(b) != 4 {
		return ""
	}
	c := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	switch {
	case c&0x01 != 0:
		return "router"
	case c&0x08 != 0:
		return "switch"
	case c&0x80 != 0:
		return "phone"
	case c&0x02 != 0:
		return "ap"
	case c&0x10 != 0:
		return "host"
	}
	return ""
}

func macIndex(f []string) string {
	b := make([]byte, 6)
	for i, s := range f {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 255 {
			return ""
		}
		b[i] = byte(n)
	}
	return macBytes(b)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func cmpInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

// enterprises are the makers of common network gear, by their number under 1.3.6.1.4.1 (sysObjectID).
var enterprises = map[string]string{"9": "Cisco", "11": "HPE", "43": "3Com", "171": "D-Link", "207": "Allied Telesis",
	"311": "Microsoft", "674": "Dell", "890": "Zyxel", "1916": "Extreme Networks", "1991": "Brocade", "2011": "Huawei",
	"2435": "Brother", "2620": "Check Point", "2636": "Juniper", "3375": "F5", "3955": "Linksys", "4413": "Ubiquiti",
	"4526": "Netgear", "6486": "Alcatel-Lucent", "6527": "Nokia", "6574": "Synology", "6876": "VMware", "8072": "Net-SNMP",
	"8741": "SonicWall", "10002": "Ubiquiti", "11863": "TP-Link", "12325": "FreeBSD", "12356": "Fortinet", "14823": "Aruba",
	"14988": "MikroTik", "17713": "Cambium", "24681": "QNAP", "25461": "Palo Alto Networks", "25506": "H3C",
	"30065": "Arista", "41112": "Ubiquiti", "47196": "Aruba", "1602": "Canon", "367": "Ricoh", "1347": "Kyocera", "253": "Xerox",
	"641": "Lexmark"}

func enterprise(oid string) string {
	rest, ok := strings.CutPrefix(oid, "1.3.6.1.4.1.")
	if !ok {
		return ""
	}
	n, _, _ := strings.Cut(rest, ".")
	if n == "8072" || n == "12325" { // the SNMP agent's maker, not the machine's
		return ""
	}
	return enterprises[n]
}

// counters are one interface's totals as last read.
type counters struct {
	rx, tx, rxp, txp, errs, discards uint64
	bits                             int // 64, or 32 for devices without the 64-bit columns
	oper                             int
}

// pollCounters reads every interface's counters: the 64-bit ones (ifXTable), else the 32-bit ones (ifTable).
func pollCounters(ctx context.Context, t *snmpTarget) (map[int]*counters, error) {
	out := map[int]*counters{}
	at := func(k string) *counters {
		i := atoi(k)
		if out[i] == nil {
			out[i] = &counters{bits: 64}
		}
		return out[i]
	}
	read := func(oid string, set func(c *counters, n uint64)) error {
		d, err := t.walk(ctx, oid)
		for k, v := range d.column(oid) {
			if n, ok := v.uint(); ok {
				set(at(k), n)
			}
		}
		if err == nil && len(d) == 0 {
			return errEmpty
		}
		return err
	}
	if err := read(oidIfX+".6", func(c *counters, n uint64) { c.rx = n }); err != nil {
		if err != errEmpty {
			return nil, err
		}
		read(oidIf+".10", func(c *counters, n uint64) { c.rx, c.bits = n, 32 })
		read(oidIf+".16", func(c *counters, n uint64) { c.tx, c.bits = n, 32 })
		read(oidIf+".11", func(c *counters, n uint64) { c.rxp = n })
		read(oidIf+".17", func(c *counters, n uint64) { c.txp = n })
	} else {
		read(oidIfX+".10", func(c *counters, n uint64) { c.tx = n })
		read(oidIfX+".7", func(c *counters, n uint64) { c.rxp = n })
		read(oidIfX+".11", func(c *counters, n uint64) { c.txp = n })
	}
	read(oidIf+".14", func(c *counters, n uint64) { c.errs += n })
	read(oidIf+".20", func(c *counters, n uint64) { c.errs += n })
	read(oidIf+".13", func(c *counters, n uint64) { c.discards += n })
	read(oidIf+".19", func(c *counters, n uint64) { c.discards += n })
	read(oidIf+".8", func(c *counters, n uint64) { c.oper = int(n) })
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no interface counters", t.addr)
	}
	return out, nil
}

var errEmpty = errors.New("nothing there")

// delta is how far a counter moved: across one wrap for 32-bit counters (errors and discards are sums of two
// 32-bit ones), and false when it went back (the device restarted, or the counter was cleared).
func delta(prev, cur uint64, bits int) (uint64, bool) {
	if cur >= prev {
		return cur - prev, true
	}
	if bits == 32 && prev < 1<<32 {
		if d := 1<<32 - prev + cur; d < 1<<31 {
			return d, true
		}
	}
	return 0, false
}

// ifState says an interface's state in words.
func ifState(admin, oper int) string {
	if admin == 2 {
		return "disabled"
	}
	if s := []string{"", "up", "down", "testing", "unknown", "dormant", "notPresent", "lowerLayerDown"}; oper > 0 && oper < len(s) {
		return s[oper]
	}
	return ""
}

// readLines is a convenience for tests and the fake runner: a dump written as `unidash snmp walk` prints it.
func readLines(b []byte) dump {
	var d dump
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		var v snmpVal
		if json.Unmarshal(sc.Bytes(), &v) == nil && v.OID != "" {
			d = append(d, v)
		}
	}
	return d
}
