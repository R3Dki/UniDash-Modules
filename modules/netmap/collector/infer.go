package main

import (
	"cmp"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// agentData is one agent as read from its feeds: its system feed (interfaces, route, what it is) and its own
// netmap copy (the sweep of its subnets).
type agentData struct {
	Name      string
	Online    bool
	System    bool // it has the system module: its feed is tied to the node
	M         *machine
	Info      map[string]any   // the system feed's info
	Net       []map[string]any // the system feed's interfaces, with their rates
	Hosts     []host
	Subnets   []string
	Scanned   int64
	Truncated bool
}

// element is one node of the map as found this round.
type element struct {
	ID, Kind, Name, IP, MAC, Vendor, Model, Agent, Tied, Icon, Found string
	Info                                                             map[string]any
	ips                                                              []string
	device                                                           *device
	agent                                                            *agentData
	status                                                           *host // an agent's sweep's view of it
	pingable                                                         bool  // in the map's own subnets: the server may ping it
}

type port struct {
	ID, Element, Name string
	Index             int
	MAC               string
	Speed, Freq       int64 // Mb/s; a Wi-Fi interface's channel, MHz
	State             string
	VLANs             []int
}

// link is one connection. Kind is what carries it, cable or wifi ("" not known, as the ISP's), Guess says that's
// only likely, and Via is how the link was found: lldp, cdp, fdb (forwarding tables), gateway or wan.
type link struct {
	ID, A, APort, B, BPort, Kind, Via, Found string
	Guess                                    bool
	Speed                                    int64  // Mb/s: the slower end's
	Band                                     string // a Wi-Fi link's: 2.4 GHz, 5 GHz…
	rank                                     int    // 3 LLDP/CDP, 2 forwarding tables, 1 gateways, 0 the ISP
	leaf                                     string // a gateway link's end that isn't the gateway: a link made by hand to it replaces this one
}

// inputs is everything one round discovered.
type inputs struct {
	self    *machine // the server, when it sweeps its own subnets
	agents  []*agentData
	devices []*device
	hosts   []host // the server's sweep
	isp     *ispInfo
	scope   []netip.Prefix                   // the map's subnets: what the server may ping
	vendors func([]string) map[string]string // MAC → maker

	switches    []*switchInfo // switches read by their counters, and what tracing found behind them
	guessBehind bool          // devices that look wired go behind the one switch nothing sees into
}

type model struct {
	els       map[string]*element
	byMAC     map[string]*element
	byIP      map[string]*element
	byName    map[string]*element // SNMP devices by sysName, for CDP
	ports     map[string]*port
	links     map[string]*link
	ends      map[string][]*link // links by element id
	portsRead map[string]bool    // elements whose whole port list was read this round
	devEl     map[*device]*element
	portName  map[*device]map[int]string
	self      *element          // the server, when it sweeps
	uplinkOf  map[string]string // a traced switch's port toward the router
	edge      *element          // the router the ISP links to
	wan       string            // its port toward the ISP
}

var foundRank = map[string]int{"agent": 3, "snmp": 2, "scan": 1, "stun": 1}

// add puts an element in, or merges it into the one already there with one of its MACs, or with one of its
// addresses when one of them has no MAC (or it's an SNMP device, whose addresses are its own).
func (m *model) add(e *element, macs, ips []string) *element {
	var have *element
	for _, mac := range macs {
		if have = m.byMAC[mac]; mac != "" && have != nil {
			break
		}
	}
	if have == nil {
		for _, ip := range ips {
			if x := m.byIP[ip]; ip != "" && x != nil && (x.MAC == "" || e.MAC == "" || x.device != nil || e.device != nil) {
				have = x
				break
			}
		}
	}
	if have == nil {
		have = m.els[e.ID]
	}
	if have == nil {
		if e.Icon == "" {
			e.Icon = icons[e.Kind]
		}
		m.els[e.ID] = e
		have = e
	} else {
		fill := func(dst *string, src string) {
			if *dst == "" {
				*dst = src
			}
		}
		fill(&have.Name, e.Name)
		fill(&have.IP, e.IP)
		fill(&have.MAC, e.MAC)
		fill(&have.Vendor, e.Vendor)
		fill(&have.Model, e.Model)
		fill(&have.Agent, e.Agent)
		fill(&have.Tied, e.Tied)
		if (have.Kind == "" || have.Kind == "host") && e.Kind != "" && e.Kind != "host" {
			have.setKind(e.Kind)
		}
		if foundRank[e.Found] > foundRank[have.Found] {
			have.Found = e.Found
		}
		for k, v := range e.Info {
			if have.Info == nil {
				have.Info = map[string]any{}
			}
			if _, ok := have.Info[k]; !ok {
				have.Info[k] = v
			}
		}
		if have.device == nil {
			have.device = e.device
		}
		if have.agent == nil {
			have.agent = e.agent
		}
		if have.status == nil {
			have.status = e.status
		}
		have.pingable = have.pingable || e.pingable
	}
	for _, mac := range macs {
		if mac != "" && m.byMAC[mac] == nil {
			m.byMAC[mac] = have
		}
	}
	for _, ip := range ips {
		if ip != "" && m.byIP[ip] == nil {
			m.byIP[ip] = have
		}
		if ip != "" && !slices.Contains(have.ips, ip) {
			have.ips = append(have.ips, ip)
		}
	}
	return have
}

func (e *element) setKind(k string) {
	if e.Icon == "" || e.Icon == icons[e.Kind] {
		e.Icon = icons[k]
	}
	e.Kind = k
}

// icons are each kind's default icon (UniDash's icon names).
var icons = map[string]string{"router": "router", "switch": "switch", "ap": "access-point", "phone": "voip-phone",
	"printer": "printer", "host": "desktop", "isp": "globe", "firewall": "firewall", "nas": "nas", "camera": "camera", "iot": "cpu"}

// link adds a link between two ports (a port may be "" when it isn't known), keyed by its sorted ends; l says the
// rest. A surer link between the same ports replaces what one found before said.
func (m *model) link(a *element, ap string, b *element, bp string, l link) *link {
	if a == nil || b == nil || a == b {
		return nil
	}
	x, y := a.ID+":"+ap, b.ID+":"+bp
	if x > y {
		a, ap, b, bp, x, y = b, bp, a, ap, y, x
	}
	id := x + "|" + y
	if have := m.links[id]; have != nil {
		if l.rank > have.rank {
			have.Kind, have.Via, have.Found, have.Guess, have.rank, have.leaf = l.Kind, l.Via, l.Found, l.Guess, l.rank, l.leaf
		}
		return have
	}
	l.ID, l.A, l.APort, l.B, l.BPort = id, a.ID, ap, b.ID, bp
	m.links[id] = &l
	m.ends[a.ID] = append(m.ends[a.ID], &l)
	m.ends[b.ID] = append(m.ends[b.ID], &l)
	return &l
}

// ownMedium is what a machine's own interface toward its gateway says it's connected by (an agent's, or the
// server's, whose port isn't named: its links were found before it had one), and that interface; "" for the rest.
func (m *model) ownMedium(e *element, self *machine) (md, port string) {
	if f := m.ownIface(e, self); f != nil {
		md = ifaceMedium(f.Type)
	}
	if a := e.agent; a != nil && a.M != nil {
		port = a.M.Iface
	}
	return md, port
}

// ownIface is the interface a machine with an agent, or the server itself, reaches the network by; nil for others.
func (m *model) ownIface(e *element, self *machine) *iface {
	mc := self
	if e.agent != nil {
		mc = e.agent.M
	} else if e != m.self {
		return nil
	}
	if mc == nil {
		return nil
	}
	for i := range mc.Ifaces {
		if mc.Ifaces[i].Name == mc.Iface {
			return &mc.Ifaces[i]
		}
	}
	return nil
}

// band is a Wi-Fi channel's band, from its frequency in MHz.
func band(mhz int64) string {
	switch {
	case mhz >= 2400 && mhz < 2500:
		return "2.4 GHz"
	case mhz >= 4900 && mhz < 5925:
		return "5 GHz"
	case mhz >= 5925 && mhz < 7200:
		return "6 GHz"
	case mhz >= 57000 && mhz < 71000:
		return "60 GHz"
	}
	return ""
}

// portMedium is what an SNMP device's port carries: Wi-Fi on an 802.11 interface (an access point's radio), else
// a cable.
func portMedium(d *device, i int) string {
	if f := d.Ifs[i]; f != nil && f.Type == 71 {
		return "wifi"
	}
	return "cable"
}

// ifaceMedium is what a machine's own interface type says: certain, or "" when it doesn't say.
func ifaceMedium(t string) string {
	switch t {
	case "wifi":
		return "wifi"
	case "ethernet":
		return "cable"
	}
	return ""
}

// medium guesses how a device is connected when nothing says: Wi-Fi for a private (randomized) MAC address, as
// phones and laptops use on Wi-Fi, and for makers of things that only have Wi-Fi; network gear and the rest by cable.
func medium(e *element) string {
	switch e.Kind {
	case "router", "switch", "ap", "firewall", "isp":
		return "cable"
	}
	if wireless(e.MAC, e.Vendor) {
		return "wifi"
	}
	return "cable"
}

// wifiMakers are makers (as the OUI list writes them, lower case) whose devices are almost always on Wi-Fi: smart
// home things, phones, Wi-Fi modules.
var wifiMakers = []string{"espressif", "tuya", "amazon technologies", "shelly", "allterco", "itead", "xiaomi", "google",
	"ring llc", "wyze", "murata", "azurewave", "apple", "samsung electronics", "oneplus", "huawei device", "vivo mobile",
	"oppo", "motorola mobility", "nintendo", "irobot", "ecobee", "realme", "hmd global", "fitbit", "garmin", "nest labs",
	"chongqing fugui", "gaoshengda", "universal global scientific", "lg innotek", "roborock", "ecovacs", "dreame"}

func wireless(mac, vendor string) bool {
	if b, err := strconv.ParseUint(mac[:min(2, len(mac))], 16, 8); err == nil && b&2 != 0 && !strings.HasPrefix(mac, "52:54:00") && !strings.HasPrefix(mac, "02:42:") {
		return true // locally administered, and not a virtual machine's (QEMU) or a container's (Docker)
	}
	v := strings.ToLower(vendor)
	for _, w := range wifiMakers {
		if strings.Contains(v, w) {
			return true
		}
	}
	return false
}

// vendorKind is what a maker's devices are, for makers that make one kind of thing: storage, printers, cameras,
// smart home modules. "" for the rest.
func vendorKind(vendor string) string {
	v := strings.ToLower(vendor)
	for _, k := range []struct{ kind, makers string }{
		{"nas", "synology|qnap|asustor|terramaster"},
		{"printer", "brother industries|seiko epson|kyocera|lexmark|xerox|ricoh|konica minolta"},
		{"camera", "hikvision|dahua|reolink|axis communications|amcrest|hanwha|uniview"},
		{"iot", "espressif|tuya|shelly|allterco|itead"},
	} {
		for _, w := range strings.Split(k.makers, "|") {
			if strings.Contains(v, w) {
				return k.kind
			}
		}
	}
	return ""
}

// best is the highest rank of an element's links.
func (m *model) best(id string) int {
	r := -1
	for _, l := range m.ends[id] {
		r = max(r, l.rank)
	}
	return r
}

// linked says two elements already have a link of at least this rank, and on which of a's ports.
func (m *model) linked(a, b *element, rank int) bool {
	for _, l := range m.ends[a.ID] {
		if l.rank >= rank && (l.A == b.ID || l.B == b.ID) {
			return true
		}
	}
	return false
}

// portLinked says a port already has a link of at least this rank.
func (m *model) portLinked(e *element, p string, rank int) bool {
	for _, l := range m.ends[e.ID] {
		if l.rank >= rank && (l.A == e.ID && l.APort == p || l.B == e.ID && l.BPort == p) {
			return true
		}
	}
	return false
}

func inScope(scope []netip.Prefix, ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	for _, p := range scope {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// build makes the map from what a round discovered: elements merged by MAC and address, their ports, and the links
// between them, most certain first: LLDP and CDP, then forwarding tables, then gateways, then the ISP.
func build(in inputs) *model {
	m := &model{els: map[string]*element{}, byMAC: map[string]*element{}, byIP: map[string]*element{},
		byName: map[string]*element{}, ports: map[string]*port{}, links: map[string]*link{}, ends: map[string][]*link{},
		portsRead: map[string]bool{}, devEl: map[*device]*element{}, portName: map[*device]map[int]string{}}
	gwMAC := map[string]string{} // gateway address → MAC, as machines' ARP caches say

	// 1. agents: the machine itself, its interfaces as ports
	for _, a := range in.agents {
		e := &element{ID: a.Name, Kind: "host", Name: a.Name, Agent: a.Name, Found: "agent", agent: a, Icon: agentIcon(a.Info)}
		if a.System { // the node shows the agent's system figures
			e.Tied = a.Name + "/system"
		}
		if p, ok := a.Info["product"].(map[string]any); ok {
			e.Vendor, _ = p["vendor"].(string)
			e.Model, _ = p["name"].(string)
		}
		e.Info = map[string]any{}
		if o, ok := a.Info["os"].(map[string]any); ok && o["name"] != nil {
			e.Info["os"] = o["name"]
		}
		for _, k := range []string{"hostname", "kernel", "arch"} {
			if v, ok := a.Info[k].(string); ok && v != "" {
				e.Info[k] = v
			}
		}
		var macs, ips []string
		if a.M != nil {
			for _, i := range a.M.Ifaces {
				if virtualIface(i.Name) {
					continue
				}
				macs = append(macs, i.MAC)
				for _, s := range i.IPs {
					if p, err := netip.ParsePrefix(s); err == nil {
						ips = append(ips, p.Addr().String())
						if i.Name == a.M.Iface && e.IP == "" {
							e.IP, e.MAC = p.Addr().String(), i.MAC
						}
					}
				}
			}
			if a.M.Gateway != "" && a.M.GatewayMAC != "" {
				gwMAC[a.M.Gateway] = a.M.GatewayMAC
			}
		}
		el := m.add(e, macs, ips)
		if a.M != nil {
			for _, i := range a.M.Ifaces {
				if !virtualIface(i.Name) && i.MAC != "" {
					m.ports[el.ID+"/"+i.Name] = &port{ID: el.ID + "/" + i.Name, Element: el.ID, Name: i.Name, MAC: i.MAC, Speed: i.Speed, Freq: i.Freq, State: i.State}
				}
			}
			m.portsRead[el.ID] = true
		}
	}

	// 2. SNMP devices, their interfaces as ports
	for _, d := range in.devices {
		ips := []string{}
		ip := ""
		if a, err := netip.ParseAddr(d.Host); err == nil {
			ip = a.String()
			ips = append(ips, ip)
		}
		for _, a := range d.Addrs {
			if !a.IP.IsLoopback() {
				ips = append(ips, a.IP.String())
				if ip == "" {
					ip = a.IP.String()
				}
			}
		}
		info := map[string]any{"snmp": d.Addr}
		for k, v := range map[string]string{"descr": d.Descr, "objectID": d.OID, "location": d.Location, "contact": d.Contact} {
			if v != "" {
				info[k] = v
			}
		}
		e := &element{ID: cmpOr(d.Chassis, "snmp:"+d.Host), Kind: capsKind(d.Caps), Name: d.Name, IP: ip, MAC: d.Chassis,
			Vendor: enterprise(d.OID), Model: d.Model, Found: "snmp", Info: info, device: d, pingable: inScope(in.scope, ip)}
		el := m.add(e, d.macs(), ips)
		el.device = d
		m.devEl[d] = el
		if d.Name != "" {
			m.byName[strings.ToLower(d.Name)] = el
		}
		names := map[int]string{}
		used := map[string]bool{}
		for _, i := range slices.Sorted(maps.Keys(d.Ifs)) {
			f := d.Ifs[i]
			if f.Type == 24 { // software loopback
				continue
			}
			n := d.port(i)
			if used[n] {
				n += "#" + strconv.Itoa(i)
			}
			used[n], names[i] = true, n
			p := &port{ID: el.ID + "/" + n, Element: el.ID, Name: n, Index: i, MAC: f.MAC, Speed: f.Speed, State: ifState(f.Admin, f.Oper)}
			if v := d.PVID[i]; v > 0 {
				p.VLANs = []int{v}
			}
			m.ports[p.ID] = p
		}
		m.portName[d] = names
		m.portsRead[el.ID] = true
	}

	// 3. the server itself, on the subnets it sweeps
	if s := in.self; s != nil {
		var macs, ips []string
		e := &element{Kind: "host", Name: s.Host, Found: "scan", Icon: "server", Info: map[string]any{"unidash": true}}
		for _, i := range s.Ifaces {
			for _, c := range i.IPs {
				p, err := netip.ParsePrefix(c)
				if err != nil || virtualIface(i.Name) || !inScope(in.scope, p.Addr().String()) {
					continue
				}
				macs, ips = append(macs, i.MAC), append(ips, p.Addr().String())
				if e.IP == "" {
					e.IP, e.MAC = p.Addr().String(), i.MAC
				}
			}
		}
		if s.Gateway != "" && s.GatewayMAC != "" {
			gwMAC[s.Gateway] = s.GatewayMAC
		}
		if e.IP != "" {
			e.ID = cmpOr(e.MAC, e.IP)
			m.self = m.add(e, macs, ips)
		}
	}

	// 4. hosts the sweeps found: the server's, then each agent's
	addHost := func(h host, mine bool, from *agentData) {
		e := &element{ID: cmpOr(h.MAC, h.IP), Kind: cmpOr(h.Kind, "host"), Name: h.Name, IP: h.IP, MAC: h.MAC, Vendor: h.Vendor, Found: "scan",
			pingable: mine && inScope(in.scope, h.IP)}
		if h.Web != "" {
			e.Info = map[string]any{"web": h.Web}
		}
		if from != nil {
			hh := h
			e.status = &hh
		}
		m.add(e, []string{h.MAC}, []string{h.IP})
	}
	for _, h := range in.hosts {
		addHost(h, true, nil)
	}
	agentScope := slices.Clone(in.scope)
	for _, a := range in.agents {
		for _, s := range a.Subnets {
			if p, err := netip.ParsePrefix(s); err == nil {
				agentScope = append(agentScope, p)
			}
		}
		for _, h := range a.Hosts {
			addHost(h, false, a)
		}
	}

	// 5. the devices' ARP tables: addresses for MACs, and the hosts on the map's subnets no sweep found
	arpIP := map[string]string{}
	for _, d := range in.devices {
		for _, r := range d.ARP {
			if arpIP[r.MAC] == "" {
				arpIP[r.MAC] = r.IP.String()
			}
			if m.byMAC[r.MAC] == nil && m.byIP[r.IP.String()] == nil && inScope(agentScope, r.IP.String()) {
				m.add(&element{ID: r.MAC, Kind: "host", IP: r.IP.String(), MAC: r.MAC, Found: "snmp",
					pingable: inScope(in.scope, r.IP.String())}, []string{r.MAC}, []string{r.IP.String()})
			}
		}
	}
	for _, e := range m.els {
		if e.IP == "" && arpIP[e.MAC] != "" {
			e.IP = arpIP[e.MAC]
			e.pingable = e.pingable || inScope(in.scope, e.IP)
		}
	}

	// 6. LLDP and CDP neighbors: the surest links, port to port
	for _, d := range in.devices {
		dEl := m.devEl[d]
		for _, n := range d.Neighbors {
			r := m.byMAC[n.Chassis]
			if r == nil && n.IP != "" {
				r = m.byIP[n.IP]
			}
			if r == nil && n.Name != "" {
				nm := strings.ToLower(n.Name)
				if r = m.byName[nm]; r == nil {
					short, _, _ := strings.Cut(nm, ".")
					short, _, _ = strings.Cut(short, "(")
					r = m.byName[short]
				}
			}
			if r == nil {
				id := cmpOr(n.Chassis, n.IP)
				if id == "" {
					id = n.Proto + ":" + n.ID
				}
				r = m.add(&element{ID: id, Kind: cmpOr(n.Kind, "host"), Name: n.Name, IP: n.IP, MAC: n.Chassis, Model: n.Platform,
					Found: "snmp", Info: map[string]any{"descr": n.Descr}, pingable: inScope(in.scope, n.IP)},
					[]string{n.Chassis}, []string{n.IP})
				if n.Descr == "" {
					delete(r.Info, "descr")
				}
			} else if (r.Kind == "host" || r.Kind == "") && n.Kind != "" && n.Kind != "host" {
				r.setKind(n.Kind)
			}
			rp := n.Port
			if rd := r.device; rd != nil {
				i := rd.ifByName(n.Port, n.PortDesc)
				if i == 0 {
					if k, err := strconv.Atoi(n.Port); err == nil && rd.Ifs[k] != nil {
						i = k
					}
				}
				if i != 0 {
					rp = m.portName[rd][i]
				}
			} else if ra := r.agent; ra != nil && ra.M != nil {
				for _, f := range ra.M.Ifaces {
					if f.Name == n.Port || f.Name == n.PortDesc || f.MAC != "" && f.MAC == normMAC(n.Port) {
						rp = f.Name
					}
				}
			} else if normMAC(rp) != "" && n.PortDesc != "" {
				rp = n.PortDesc
			}
			lp := m.portName[d][n.If]
			if m.portLinked(dEl, lp, 3) && m.linked(dEl, r, 3) || rp != "" && m.portLinked(r, rp, 3) && m.linked(r, dEl, 3) {
				continue // the other side told it already
			}
			m.link(dEl, lp, r, rp, link{Kind: portMedium(d, n.If), Via: n.Proto, Found: "snmp", rank: 3})
		}
	}

	// 7. forwarding tables: switch to switch where each learns the other, then hosts alone on a port
	type learned map[int]map[string]bool // ifIndex → MACs
	tables := map[*device]learned{}
	var switches []*device
	for _, d := range in.devices {
		if len(d.FDB) == 0 {
			continue
		}
		own := map[string]bool{}
		for _, mac := range d.macs() {
			own[mac] = true
		}
		t := learned{}
		for _, r := range d.FDB {
			if r.If == 0 || own[r.MAC] {
				continue
			}
			if t[r.If] == nil {
				t[r.If] = map[string]bool{}
			}
			t[r.If][r.MAC] = true
			if p := m.ports[m.devEl[d].ID+"/"+m.portName[d][r.If]]; p != nil && r.VLAN > 0 && !slices.Contains(p.VLANs, r.VLAN) {
				p.VLANs = append(p.VLANs, r.VLAN)
				slices.Sort(p.VLANs)
			}
		}
		tables[d] = t
		switches = append(switches, d)
	}
	toward := func(s, t *device) int { // the port of s where it learned t's MACs most
		best, n := 0, 0
		for i, macs := range tables[s] {
			c := 0
			for _, mac := range t.macs() {
				if macs[mac] {
					c++
				}
			}
			if c > n || c == n && c > 0 && i < best {
				best, n = i, c
			}
		}
		return best
	}
	uplink := map[*device]map[int]bool{}
	for _, d := range switches {
		uplink[d] = map[int]bool{}
	}
	isSwitch := map[string]*device{}
	for _, d := range in.devices {
		for _, mac := range d.macs() {
			if mac != "" {
				isSwitch[mac] = d
			}
		}
	}
	for i, s := range switches {
		for _, t := range switches[i+1:] {
			ps, qt := toward(s, t), toward(t, s)
			if ps != 0 {
				uplink[s][ps] = true
			}
			if qt != 0 {
				uplink[t][qt] = true
			}
			sEl, tEl := m.devEl[s], m.devEl[t]
			if ps == 0 && qt == 0 || sEl == tEl || m.linked(sEl, tEl, 3) {
				continue
			}
			between := false // a third switch learned on both sides sits between them
			for _, x := range in.devices {
				if x == s || x == t {
					continue
				}
				onS, onT := ps != 0 && has(tables[s][ps], x.macs()), qt != 0 && has(tables[t][qt], x.macs())
				if onS && onT || onS && qt == 0 || onT && ps == 0 {
					between = true
				}
			}
			if !between {
				md := "cable"
				if ps != 0 && portMedium(s, ps) == "wifi" || qt != 0 && portMedium(t, qt) == "wifi" {
					md = "wifi" // a wireless bridge
				}
				m.link(sEl, m.portName[s][ps], tEl, m.portName[t][qt], link{Kind: md, Via: "fdb", Found: "snmp", rank: 2})
			}
		}
	}
	routerMAC := map[string]bool{} // a port that learned a router's MAC leads toward it
	for _, mac := range gwMAC {
		routerMAC[mac] = true
	}
	for _, d := range in.devices {
		if d.Forwarding {
			for _, mac := range d.macs() {
				routerMAC[mac] = true
			}
		}
	}
	// attach links a host by its MAC to a port of to (port "" when it has none), unless it has a sure link already
	attach := func(to *element, toPort, mac string, l link) {
		h := m.byMAC[mac]
		if h == nil {
			h = m.add(&element{ID: mac, Kind: "host", MAC: mac, IP: arpIP[mac], Found: "snmp", pingable: inScope(in.scope, arpIP[mac])},
				[]string{mac}, []string{arpIP[mac]})
		}
		if h.device != nil && m.linked(to, h, 2) || h.device == nil && m.best(h.ID) >= 2 {
			return // a host plugs in once; a router or AP may have several links
		}
		hp := ""
		if rd := h.device; rd != nil {
			for _, f := range rd.Ifs {
				if f.MAC == mac {
					hp = m.portName[rd][f.Index]
				}
			}
		} else if h.agent != nil && h.agent.M != nil {
			for _, f := range h.agent.M.Ifaces {
				if f.MAC == mac {
					hp = f.Name
				}
			}
		}
		if l.Guess {
			l.Kind = medium(h)
		}
		m.link(to, toPort, h, hp, l)
	}
	for _, d := range switches {
		dEl := m.devEl[d]
		for _, i := range slices.Sorted(maps.Keys(tables[d])) {
			macs, pn := tables[d][i], m.portName[d][i]
			if uplink[d][i] {
				continue
			}
			devs, routers := false, false
			for mac := range macs {
				devs, routers = devs || isSwitch[mac] != nil, routers || routerMAC[mac]
			}
			switch {
			case portMedium(d, i) == "wifi" && !routers:
				for _, mac := range slices.Sorted(maps.Keys(macs)) { // an access point's radio: each of its clients
					if isSwitch[mac] == nil {
						attach(dEl, pn, mac, link{Kind: "wifi", Via: "fdb", Found: "snmp", rank: 2})
					}
				}
			case len(macs) == 1:
				for mac := range macs { // alone on the port; switch to switch was done above
					if sw := isSwitch[mac]; sw == nil || tables[sw] == nil {
						attach(dEl, pn, mac, link{Kind: portMedium(d, i), Via: "fdb", Found: "snmp", rank: 2})
					}
				}
			case len(macs) > 1 && !devs && !routers && !m.portLinked(dEl, pn, 3):
				// several devices behind one port and no router among them: something without an address joins them
				// there, an unmanaged switch most likely. Its links to them are guesses.
				hub := m.add(&element{ID: "hub:" + dEl.ID + "/" + pn, Kind: "switch", Name: "Unmanaged switch", Found: "snmp",
					Info: map[string]any{"guess": "devices behind " + cmpOr(dEl.Name, dEl.ID) + " " + pn}}, nil, nil)
				m.link(dEl, pn, hub, "", link{Kind: portMedium(d, i), Via: "fdb", Found: "snmp", rank: 2})
				for _, mac := range slices.Sorted(maps.Keys(macs)) {
					attach(hub, "", mac, link{Guess: true, Via: "fdb", Found: "snmp", rank: 2})
				}
			}
		}
	}

	// 7b. switches read by their counters: their ports, and what tracing found behind each, a port with several
	// devices behind it having a switch (or access point) of its own there
	m.uplinkOf = map[string]string{}
	traced := map[*element]bool{}
	for _, sw := range in.switches {
		el := m.devEl[sw.dev]
		if sw.dev == nil {
			if el = m.byIP[sw.ip]; el == nil {
				el = m.add(&element{ID: sw.ip, Kind: "switch", IP: sw.ip, Found: "scan", pingable: inScope(in.scope, sw.ip)}, nil, []string{sw.ip})
			}
			el.setKind("switch")
			if el.Model == "" {
				el.Model = sw.model
			}
			for name, p := range sw.ports {
				st := map[bool]string{true: "up", false: "down"}[p.up]
				m.ports[el.ID+"/"+name] = &port{ID: el.ID + "/" + name, Element: el.ID, Name: name, Index: p.index, Speed: p.speed, State: st}
			}
			m.portsRead[el.ID] = true
		}
		t := sw.trace
		if el == nil || t == nil {
			continue
		}
		traced[el], m.uplinkOf[el.ID] = true, t.uplink
		byPort := map[string][]string{}
		for mac, p := range t.at {
			byPort[p] = append(byPort[p], mac)
		}
		for _, p := range slices.Sorted(maps.Keys(byPort)) {
			macs := byPort[p]
			slices.Sort(macs)
			if len(macs) == 1 {
				attach(el, p, macs[0], link{Kind: "cable", Via: "trace", Found: "scan", rank: 2})
				continue
			}
			hub := m.add(&element{ID: "hub:" + el.ID + "/" + p, Kind: "switch", Name: "Unmanaged switch", Found: "scan",
				Info: map[string]any{"guess": "devices behind " + cmpOr(el.Name, el.ID) + " " + p}}, nil, nil)
			m.link(el, p, hub, "", link{Kind: "cable", Via: "trace", Found: "scan", rank: 2})
			for _, mac := range macs {
				attach(hub, "", mac, link{Guess: true, Via: "trace", Found: "scan", rank: 2})
			}
		}
		if t.server != "" && m.self != nil && !m.linked(el, m.self, 2) {
			m.link(el, t.server, m.self, "", link{Kind: "cable", Via: "trace", Found: "scan", rank: 2})
		}
	}

	// 7c. a switch with an address nothing sees into (no forwarding table, no login): when it's the only one, the
	// devices on its subnet that look wired are guessed behind it
	placed := map[string]bool{}
	if in.guessBehind {
		var blind []*element
		for _, id := range slices.Sorted(maps.Keys(m.els)) {
			if e := m.els[id]; e.Kind == "switch" && e.IP != "" && !traced[e] && (e.device == nil || tables[e.device] == nil) && !strings.HasPrefix(id, "hub:") {
				blind = append(blind, e)
			}
		}
		var net netip.Prefix
		if len(blind) == 1 {
			if a, err := netip.ParseAddr(blind[0].IP); err == nil {
				for _, p := range agentScope {
					if p.Contains(a) && (!net.IsValid() || p.Bits() > net.Bits()) {
						net = p
					}
				}
			}
		}
		gws := map[string]bool{} // routers aren't behind it, though they aren't known as routers yet
		if in.self != nil {
			gws[in.self.Gateway] = true
		}
		for _, a := range in.agents {
			if a.M != nil {
				gws[a.M.Gateway] = true
			}
		}
		for _, id := range slices.Sorted(maps.Keys(m.els)) {
			h := m.els[id]
			if !net.IsValid() || h == blind[0] || !inScope([]netip.Prefix{net}, h.IP) || m.best(id) >= 2 || gws[h.IP] || h.device != nil && h.device.Forwarding {
				continue
			}
			switch h.Kind {
			case "router", "switch", "ap", "firewall", "isp":
				continue
			}
			md, hp := m.ownMedium(h, in.self)
			if cmpOr(md, medium(h)) == "wifi" {
				continue
			}
			m.link(blind[0], "", h, hp, link{Kind: "cable", Guess: true, Via: "guess", Found: cmpOr(h.Found, "scan"), rank: 1, leaf: h.ID})
			placed[id] = true
		}
	}

	// 8. gateways: each subnet's, from machines' default routes and routers' addresses; then everything with
	// no surer link joins its subnet's gateway
	gw := map[netip.Prefix]string{}
	gwFound := map[string]string{}
	route := func(mc *machine, found string) {
		if mc == nil || mc.Gateway == "" {
			return
		}
		g, err := netip.ParseAddr(mc.Gateway)
		if err != nil {
			return
		}
		for _, i := range mc.Ifaces {
			for _, c := range i.IPs {
				if p, err := netip.ParsePrefix(c); err == nil && p.Masked().Contains(g) && gw[p.Masked()] == "" {
					gw[p.Masked()], gwFound[mc.Gateway] = mc.Gateway, found
				}
			}
		}
	}
	if in.self != nil {
		route(in.self, "scan")
	}
	for _, a := range in.agents {
		route(a.M, "agent")
	}
	for _, d := range in.devices {
		if !d.Forwarding {
			continue
		}
		for _, a := range d.Addrs {
			if a.Prefix.IsValid() && a.Prefix.Bits() < 31 && a.IP.IsPrivate() && gw[a.Prefix] == "" { // a WAN subnet's gateway is the ISP's
				gw[a.Prefix] = a.IP.String()
			}
		}
	}
	gateways := map[*element]bool{}
	gwEl := map[netip.Prefix]*element{}
	for _, p := range slices.SortedFunc(maps.Keys(gw), func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) }) {
		ip := gw[p]
		g := m.byIP[ip]
		if g == nil {
			g = m.add(&element{ID: cmpOr(gwMAC[ip], ip), Kind: "router", IP: ip, MAC: gwMAC[ip], Found: cmpOr(gwFound[ip], "scan"),
				pingable: inScope(in.scope, ip)}, []string{gwMAC[ip]}, []string{ip})
		}
		gateways[g], gwEl[p] = true, g
	}
	for _, d := range in.devices {
		el := m.devEl[d]
		if k := d.kind(gateways[el]); el.Kind == "" || el.Kind == "host" {
			el.setKind(k)
		}
	}
	for g := range gateways {
		if g.Kind == "" || g.Kind == "host" {
			g.setKind("router")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(m.els)) {
		e := m.els[id]
		if up := m.uplinkOf[id]; placed[id] || m.best(id) >= 2 && (up == "" || m.portLinked(e, up, 2)) {
			continue // a traced switch still joins its gateway by its uplink, unless something sure is there
		}
		var g *element
		bits := -1
		for _, ip := range append([]string{e.IP}, e.ips...) {
			a, err := netip.ParseAddr(ip)
			if err != nil {
				continue
			}
			for p, x := range gwEl {
				if x != e && p.Contains(a) && p.Bits() > bits {
					g, bits = x, p.Bits()
				}
			}
			if g != nil {
				break
			}
		}
		if g == nil {
			continue
		}
		md, ep := m.ownMedium(e, in.self)
		ep = cmpOr(m.uplinkOf[e.ID], ep) // a traced switch's port toward the router
		m.link(e, ep, g, "", link{Kind: cmpOr(md, medium(e)), Guess: md == "", Via: "gateway", Found: cmpOr(e.Found, "scan"), rank: 1, leaf: e.ID})
	}

	// 9. the ISP, beyond the edge router: the one with a public address, else the server's gateway, else an agent's
	for _, d := range in.devices {
		for _, a := range d.Addrs {
			if public(a.IP) && m.edge == nil {
				m.edge, m.wan = m.devEl[d], m.portName[d][a.If]
			}
		}
	}
	if m.edge == nil && in.self != nil && in.self.Gateway != "" {
		m.edge = m.byIP[in.self.Gateway]
	}
	for _, a := range in.agents {
		if m.edge == nil && a.M != nil && a.M.Gateway != "" {
			m.edge = m.byIP[a.M.Gateway]
		}
	}
	if m.edge != nil {
		i := in.isp
		if i == nil {
			i = &ispInfo{}
		}
		info := map[string]any{}
		for k, v := range map[string]any{"asn": i.ASN, "as": i.AS, "country": i.Country, "registry": i.Registry, "prefix": i.Prefix, "cgnat": i.CGNAT} {
			if v != 0 && v != "" && v != false {
				info[k] = v
			}
		}
		isp := m.add(&element{ID: "isp", Kind: "isp", Name: i.name(), IP: i.IP, Found: cmpOr(i.Via, "scan"), Info: info}, nil, nil)
		if m.edge.Kind == "" || m.edge.Kind == "host" {
			m.edge.setKind("router")
		}
		m.link(isp, "", m.edge, m.wan, link{Via: "wan", Found: isp.Found})
	}

	// 10. makers of MACs no sweep named, and link speeds: the slower end's
	var need []string
	for _, e := range m.els {
		if e.Vendor == "" && e.MAC != "" {
			need = append(need, e.MAC)
		}
	}
	if len(need) > 0 && in.vendors != nil {
		v := in.vendors(need)
		for _, e := range m.els {
			if e.Vendor == "" {
				e.Vendor = v[e.MAC]
			}
		}
	}
	for _, e := range m.els { // devices of makers that make one kind of thing; machines with agents say what they are
		if k := vendorKind(e.Vendor); k != "" && (e.Kind == "" || e.Kind == "host") && e.agent == nil && e.device == nil && e != m.self {
			e.setKind(k)
		}
	}
	for _, l := range m.links { // the slower end's speed, and a Wi-Fi end's band; a machine that says sets its own end
		for _, end := range [][2]string{{l.A, l.APort}, {l.B, l.BPort}} {
			var speed, freq int64
			if p := m.ports[end[0]+"/"+end[1]]; p != nil {
				speed, freq = p.Speed, p.Freq
			} else if e := m.els[end[0]]; e != nil && end[1] == "" {
				if f := m.ownIface(e, in.self); f != nil {
					speed, freq = f.Speed, f.Freq
				}
			}
			if speed > 0 && (l.Speed == 0 || speed < l.Speed) {
				l.Speed = speed
			}
			l.Band = cmpOr(band(freq), l.Band)
		}
	}
	return m
}

func has(set map[string]bool, macs []string) bool {
	for _, m := range macs {
		if m != "" && set[m] {
			return true
		}
	}
	return false
}

// agentIcon picks an agent's icon from its chassis: a laptop, a desktop, a board, or a server.
func agentIcon(info map[string]any) string {
	t := ""
	if c, ok := info["chassis"].(map[string]any); ok {
		t, _ = c["type"].(string)
	}
	switch t {
	case "Portable", "Laptop", "Notebook", "Sub Notebook", "Convertible", "Detachable", "Hand Held":
		return "laptop"
	case "Tablet":
		return "tablet"
	case "Desktop", "Low Profile Desktop", "Mini Tower", "Tower", "All in One", "Mini PC", "Space-saving", "Stick PC":
		return "desktop"
	}
	if a, _ := info["arch"].(string); t == "" && (strings.HasPrefix(a, "arm") || a == "aarch64") {
		return "sbc"
	}
	return "server"
}

type row = map[string]any

// rows are the elements, ports and links as records: only the values found, so a scan never clears one.
func (m *model) rows() (els, ports, links map[string]row) {
	els, ports, links = map[string]row{}, map[string]row{}, map[string]row{}
	for id, e := range m.els {
		r := row{"id": id}
		for k, v := range map[string]string{"kind": e.Kind, "name": realName(e.Name), "ip": e.IP, "mac": e.MAC, "vendor": e.Vendor,
			"model": e.Model, "agent": e.Agent, "tied": e.Tied, "icon": e.Icon, "found": e.Found} {
			if v != "" {
				r[k] = v
			}
		}
		if len(e.Info) > 0 {
			r["info"] = e.Info
		}
		if s := shownName(e); r["name"] == nil && s != "" {
			r[standIn] = s // only for a row with no name yet: see merge
		}
		els[id] = r
	}
	for id, p := range m.ports {
		r := row{"id": id, "element": p.Element, "name": p.Name}
		if p.Index > 0 {
			r["index"] = p.Index
		}
		if p.MAC != "" {
			r["mac"] = p.MAC
		}
		if p.Speed > 0 {
			r["speed"] = p.Speed
		}
		if p.State != "" {
			r["state"] = p.State
		}
		if len(p.VLANs) > 0 {
			r["vlans"] = p.VLANs
		}
		ports[id] = r
	}
	for id, l := range m.links {
		r := row{"id": id, "a": l.A, "aport": l.APort, "b": l.B, "bport": l.BPort, "kind": l.Kind, "via": l.Via, "guess": l.Guess, "found": l.Found}
		if l.Speed > 0 {
			r["speed"] = l.Speed
		}
		if l.Band != "" {
			r["band"] = l.Band
		}
		links[id] = r
	}
	return
}

// sortedEls is the elements in a steady order: infrastructure first, then by id.
func (m *model) sortedEls() []*element {
	out := slices.Collect(maps.Values(m.els))
	rank := map[string]int{"isp": 0, "router": 1, "firewall": 1, "switch": 2, "ap": 3}
	slices.SortFunc(out, func(a, b *element) int {
		ra, ok := rank[a.Kind]
		if !ok {
			ra = 9
		}
		rb, ok := rank[b.Kind]
		if !ok {
			rb = 9
		}
		return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// realName is a device's name as found, with systemd's stand-in "_gateway" read as Gateway.
func realName(n string) string {
	if n == "_gateway" {
		return "Gateway"
	}
	return n
}

// standIn is the column a row carries, never written, with the name to give a device that has none yet.
const standIn = "\x00name"

// shownName is what a device without a name is called on the map: its maker's first word ("TP-LINK", "Amazon"),
// else its address. A name found later replaces it; a scan that misses a name never erases one found before.
func shownName(e *element) string {
	switch {
	case e.Name != "":
		return realName(e.Name)
	case e.Vendor != "":
		w, _, _ := strings.Cut(e.Vendor, " ")
		return strings.TrimRight(w, ",.")
	}
	return e.IP
}
