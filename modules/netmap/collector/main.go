// Command collector maps a network for UniDash's netmap module. As a server source it finds the network's nodes
// and how they're wired, from UniDash agents, SNMP (LLDP, CDP, forwarding and ARP tables) and subnet sweeps, keeps
// them in the source's records, and every 30 seconds prints each node's and port's figures. On an agent it sweeps
// the agent's own subnets and prints what it found, for the server's maps to merge.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const every = 30 * time.Second // between messages

var (
	outMu sync.Mutex
	out   io.Writer = os.Stdout // where messages go; tests take them
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	role := cmpOr(os.Getenv("UNIDASH_ROLE"), "server")
	if len(os.Args) > 1 {
		if err := action(os.Args[1], os.Getenv("UNIDASH_STATE")); err != nil {
			fmt.Fprintln(os.Stderr, "netmap:", err)
			os.Exit(1)
		}
		return
	}
	cfg, err := loadConfig(os.Getenv, role, func(l int) []netip.Prefix { return lanPrefixes(localIfaces(), l) })
	if err != nil {
		fmt.Fprintln(os.Stderr, "netmap:", err)
		os.Exit(1)
	}
	if role == "agent" {
		runAgent(ctx, cfg)
	} else {
		runServer(ctx, cfg)
	}
}

// action runs one of the module's actions and exits.
func action(name, state string) error {
	switch name {
	case "edit": // the permission to write the map's records from dashboards; nothing to do
		return nil
	case "scan":
		if state == "" {
			return fmt.Errorf("this machine gives the module no state folder, so it can't be asked to scan")
		}
		if err := os.WriteFile(filepath.Join(state, "scan-now"), nil, 0o600); err != nil {
			return err
		}
		fmt.Fprintln(out, "Scanning now")
		return nil
	case "hosts": // an agent's whole last sweep, for the server when the message had to leave some out
		b, err := os.ReadFile(filepath.Join(state, "scan.json"))
		if state == "" || err != nil {
			b = []byte(`{"nodes":[]}`)
		}
		out.Write(b)
		return nil
	}
	return fmt.Errorf("no action %q", name)
}

func say(b []byte) bool {
	outMu.Lock()
	defer outMu.Unlock()
	_, err := out.Write(append(b, '\n'))
	return err == nil
}

// skipper says which addresses are never pinged: the machine's own, and in restricted mode loopback and link-local.
func skipper(restricted bool) func(netip.Addr) bool {
	own := map[netip.Addr]bool{netip.MustParseAddr("127.0.0.1"): true}
	for _, i := range localIfaces() {
		for _, s := range i.IPs {
			if p, err := netip.ParsePrefix(s); err == nil {
				own[p.Addr()] = true
			}
		}
	}
	return func(a netip.Addr) bool { return own[a] || a.IsLoopback() || restricted && a.IsLinkLocalUnicast() }
}

// identifierFor asks devices what they are, unless the identify setting is off; never at addresses skipped, and not
// over mDNS when outbound connections are restricted (the server's own responder answers it too).
func identifierFor(cfg *config, skip func(netip.Addr) bool) *identifier {
	if !cfg.identify {
		return nil
	}
	d := newIdentifier(func(ip string) bool {
		a, err := netip.ParseAddr(ip)
		return err != nil || skip(a)
	})
	if !cfg.restricted {
		d.names = mdnsNames
	}
	return d
}

// due reports a scan asked for with the scan action (a file in the state folder) or whose time has come.
func due(state string, next *time.Time, interval time.Duration) bool {
	if state != "" {
		if err := os.Remove(filepath.Join(state, "scan-now")); err == nil {
			*next = time.Now().Add(interval)
			return true
		}
	}
	if !time.Now().Before(*next) {
		*next = time.Now().Add(interval)
		return true
	}
	return false
}

func prefixes(ps []netip.Prefix) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

// ---- on an agent: sweep its own subnets, print what's there

func runAgent(ctx context.Context, cfg *config) {
	state := os.Getenv("UNIDASH_STATE")
	skip := skipper(cfg.restricted)
	sc := newScanner("/", cfg.rate, skip)
	sc.ids = identifierFor(cfg, skip)
	mon := newMonitor(sc.ping, sc.lim, skip)
	type result struct {
		hosts []host
		at    time.Time
		took  time.Duration
	}
	results := make(chan result, 1)
	var hosts []host
	var scanned time.Time
	var took time.Duration
	scanning := false
	start := func() {
		if scanning {
			return
		}
		scanning = true
		go func() {
			t := time.Now()
			h := sc.sweep(ctx, cfg.subnets)
			results <- result{h, t, time.Since(t)}
		}()
	}
	report := func() bool {
		var nodes []obj
		down := 0
		for _, h := range hosts {
			n := obj{"id": h.ID, "ip": h.IP}
			for k, v := range map[string]string{"mac": h.MAC, "name": h.Name, "vendor": h.Vendor, "subnet": h.Subnet} {
				if v != "" {
					n[k] = v
				}
			}
			if st := mon.stat(h.IP); st != nil && st.up() != nil {
				n["up"], n["rtt"], n["loss"] = *st.up(), st.rtt, *st.loss()
				if !*st.up() {
					down++
				}
			} else if h.Up != nil {
				n["up"], n["rtt"] = true, h.RTT
			}
			nodes = append(nodes, n)
		}
		slices.SortStableFunc(nodes, func(a, b obj) int { // the down ones first: they're what a cut list mustn't lose
			ua, ub := a["up"] == false, b["up"] == false
			if ua == ub {
				return 0
			}
			if ua {
				return -1
			}
			return 1
		})
		if nodes == nil {
			nodes = []obj{}
		}
		m := obj{"self": localMachine("/"), "subnets": prefixes(cfg.subnets), "nodes": nodes, "nodeCount": len(hosts), "downCount": down}
		if !scanned.IsZero() {
			m["scanned"], m["took"] = scanned.Unix(), round(took.Seconds(), 1)
		}
		if scanning {
			m["scanning"] = true
		}
		if sc.ping == nil && len(cfg.subnets) > 0 {
			m["errors"] = []string{"ping: no ICMP socket allowed (net.ipv4.ping_group_range) and no ping command: only the ARP cache is read"}
		}
		b, err := encode(m, "nodes")
		return err == nil && say(b)
	}
	next := time.Now().Add(cfg.interval)
	start()
	if !report() {
		return
	}
	tick, poll := time.NewTicker(every), time.NewTicker(2*time.Second)
	defer tick.Stop()
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-results:
			hosts, scanned, took, scanning = r.hosts, r.at, r.took, false
			mon.seed(hosts)
			if state != "" {
				if b, err := json.Marshal(obj{"nodes": hosts, "subnets": prefixes(cfg.subnets), "scanned": scanned.Unix()}); err == nil {
					os.WriteFile(filepath.Join(state, "scan.json"), b, 0o600)
				}
			}
			if !report() {
				return
			}
		case <-tick.C:
			var ips []string
			for _, h := range hosts {
				ips = append(ips, h.IP)
			}
			mon.round(ctx, ips, cfg.rate)
			if !report() {
				return
			}
		case <-poll.C:
			if due(state, &next, cfg.interval) {
				start()
			}
		}
	}
}

// ---- on the server: a map

type srv struct {
	cfg   *config
	api   *api     // nil outside UniDash
	rs    *records // nil while UniDash has no records for the source
	sc    *scanner
	mon   *monitor
	isp   *ispLookup
	snmp  snmpRun // nil without $UNIDASH_BIN
	state string

	mu       sync.Mutex
	self     *machine
	hosts    []host
	devices  []*device
	ispInfo  *ispInfo
	scanned  time.Time
	took     time.Duration
	scanning bool
	agents   map[string]*agentData
	names    []string // agents, from the feed list at the last scan
	model    *model
	tables   [3]map[string]row // elements, ports, links as kept
	errs     map[string]string
	prev     map[string]map[int]*counters // by device address
	prevAt   map[string]time.Time
	portRate map[string]obj // port id → its figures
	portOper map[string]int
	snmpUp   map[string]bool
	wrote    time.Time // when its own writes to the records last ended: the changes they cause aren't anyone else's
	switches []*switchInfo
	tr       *tracer
	send     func(ctx context.Context, ip string) int // a burst for tracing; tests fake it
}

func (s *srv) setErr(topic string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.errs, topic)
	} else {
		s.errs[topic] = clean(err.Error())
	}
}

func runServer(ctx context.Context, cfg *config) {
	skip := skipper(cfg.restricted)
	s := &srv{cfg: cfg, sc: newScanner("/", cfg.rate, skip), state: os.Getenv("UNIDASH_STATE"),
		agents: map[string]*agentData{}, errs: map[string]string{}, prev: map[string]map[int]*counters{},
		prevAt: map[string]time.Time{}, portRate: map[string]obj{}, portOper: map[string]int{}, snmpUp: map[string]bool{}}
	s.sc.ids = identifierFor(cfg, skip)
	s.mon = newMonitor(s.sc.ping, s.sc.lim, skip)
	s.tr, s.send = newTracer(), udpBurst
	s.isp = &ispLookup{dir: s.state, online: cfg.online, stun: cfg.stun, ask: stun, as: cymru, now: time.Now}
	if bin := os.Getenv("UNIDASH_BIN"); bin != "" {
		s.snmp = unidashSNMP(bin)
	}
	if u, t := os.Getenv("UNIDASH_URL"), os.Getenv("UNIDASH_TOKEN"); u != "" && t != "" {
		s.api = &api{base: u, token: t, client: &http.Client{Timeout: 30 * time.Second}}
		s.rs = &records{api: s.api, feed: "self/netmap"}
	}
	if s.sc.ping == nil && len(cfg.subnets) > 0 {
		s.errs["ping"] = "no ICMP socket allowed (net.ipv4.ping_group_range) and no ping command: sweeps read only the ARP cache"
	}
	s.loadTables(ctx)
	work := make(chan string, 2)
	ask := func(job string) {
		select {
		case work <- job:
		default:
		}
	}
	go func() {
		for job := range work {
			if job == "scan" {
				s.scan(ctx)
			}
			s.merge(ctx)
			if ctx.Err() != nil || !s.report() {
				return
			}
		}
	}()
	if !s.report() {
		return
	}
	if s.api != nil {
		go s.followRecords(ctx, func() { ask("merge") })
	}
	ask("scan")
	next := time.Now().Add(cfg.interval)
	tick, poll := time.NewTicker(every), time.NewTicker(2*time.Second)
	defer tick.Stop()
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if s.metrics(ctx) {
				ask("merge")
			}
			if !s.report() {
				return
			}
		case <-poll.C:
			if due(s.state, &next, cfg.interval) {
				ask("scan")
			}
		}
	}
}

// loadTables reads the map as kept. A UniDash without records for modules answers 404: then the map lives in
// memory only.
func (s *srv) loadTables(ctx context.Context) bool {
	if s.rs == nil {
		return false
	}
	var t [3]map[string]row
	for i, name := range []string{"elements", "ports", "links"} {
		r, err := s.rs.all(ctx, name)
		if err != nil {
			if notFound(err) {
				s.rs = nil
				err = fmt.Errorf("this UniDash keeps no records for modules yet (%v): the map lives in memory only", err)
			}
			s.setErr("records", err)
			return false
		}
		t[i] = r
	}
	s.setErr("records", nil)
	s.mu.Lock()
	s.tables = t
	s.mu.Unlock()
	return true
}

// scan sweeps the subnets, asks the SNMP devices and finds the ISP.
func (s *srv) scan(ctx context.Context) {
	start := time.Now()
	s.mu.Lock()
	s.scanning = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.scanning = false; s.mu.Unlock() }()

	names := s.cfg.agents
	if s.api != nil && names == nil {
		var err error
		if names, err = agentNames(ctx, s.api); err != nil {
			s.setErr("agents", fmt.Errorf("listing the agents: %v", err))
		} else {
			s.setErr("agents", nil)
			s.mu.Lock()
			s.names = names
			s.mu.Unlock()
		}
	}
	s.readAgents(ctx, names)
	s.mu.Lock()
	agents := slices.Collect(maps.Values(s.agents))
	s.mu.Unlock()
	var self *machine
	var hosts []host
	if len(s.cfg.subnets) > 0 {
		self = localMachine("/")
		s.withSystem(ctx, self)
		hosts = s.sc.sweep(ctx, s.cfg.subnets)
		s.mon.seed(hosts)
	}
	targets := slices.Clone(s.cfg.targets)
	auto := map[string]bool{}
	if s.cfg.snmpGateways {
		gws := []string{}
		if self != nil {
			gws = append(gws, self.Gateway)
		}
		for _, a := range agents {
			if a.M != nil {
				gws = append(gws, a.M.Gateway)
			}
		}
		for _, g := range gws {
			t := g + ":161"
			if g != "" && inScope(s.cfg.subnets, g) && !slices.ContainsFunc(targets, func(x string) bool { return strings.HasPrefix(x, g+":") }) {
				targets, auto[t] = append(targets, t), true
			}
		}
	}
	var devices []*device
	if len(targets) > 0 && s.snmp == nil {
		s.setErr("snmp", fmt.Errorf("UNIDASH_BIN isn't set, so SNMP devices can't be asked"))
	} else {
		var mu sync.Mutex
		each(ctx, newLimiter(10, 4), targets, func(t string) {
			d, err := readDump(ctx, &snmpTarget{run: s.snmp, addr: t, args: s.cfg.snmpArgs})
			if !auto[t] {
				s.setErr("snmp "+t, err)
			}
			if err != nil {
				return
			}
			dv := buildDevice(t, d)
			dv.Auto = auto[t]
			mu.Lock()
			devices = append(devices, dv)
			mu.Unlock()
		})
		slices.SortFunc(devices, func(a, b *device) int { return strings.Compare(a.Addr, b.Addr) })
	}

	var info *ispInfo
	gateway := self != nil && self.Gateway != ""
	for _, a := range agents {
		gateway = gateway || a.M != nil && a.M.Gateway != ""
	}
	wan, cg := "", false
	for _, d := range devices {
		for _, a := range d.Addrs {
			gateway = gateway || d.Forwarding
			if public(a.IP) && wan == "" {
				wan = a.IP.String()
			}
			cg = cg || d.Forwarding && cgnat.Contains(a.IP)
		}
	}
	if gateway {
		var err error
		info, err = s.isp.find(ctx, wan, cg && wan == "")
		s.setErr("isp", err)
	}
	s.mu.Lock()
	switches := s.readSwitches(ctx, self, hosts, devices)
	s.self, s.hosts, s.devices, s.ispInfo, s.switches = self, hosts, devices, info, switches
	s.scanned, s.took = start, time.Since(start)
	s.mu.Unlock()
}

// merge builds the map from the last scan and the agents' latest, and writes what changed to the records.
func (s *srv) merge(ctx context.Context) {
	if ctx.Err() != nil { // stopping: what a cut-short scan found isn't the map
		return
	}
	s.mu.Lock()
	in := inputs{self: s.self, hosts: s.hosts, devices: s.devices, isp: s.ispInfo, scope: s.cfg.subnets, switches: s.switches, guessBehind: s.cfg.guessBehind,
		vendors: func(macs []string) map[string]string { return ouiVendors("/", macs) }}
	for _, n := range slices.Sorted(maps.Keys(s.agents)) {
		in.agents = append(in.agents, s.agents[n])
	}
	s.mu.Unlock()
	m := build(in)
	now := time.Now().Unix()
	var t [3]map[string]row
	if s.rs != nil && s.loadTables(ctx) {
		s.mu.Lock()
		have := s.tables
		s.mu.Unlock()
		p := makePlan(m, have, now, int64(s.cfg.forget/time.Second), int64(3*s.cfg.interval/time.Second))
		err := p.write(ctx, s.rs)
		s.mu.Lock()
		s.wrote = time.Now()
		s.mu.Unlock()
		s.setErr("records", err)
		if err == nil {
			t = p.applied(have)
		} else {
			t = have
		}
	} else {
		e, p, l := m.rows()
		t = [3]map[string]row{e, p, l}
	}
	s.mu.Lock()
	s.model, s.tables = m, t
	s.mu.Unlock()
}

// readAgents reads the agents' feeds, and says whether one swept again (or came or went) since last time.
func (s *srv) readAgents(ctx context.Context, names []string) bool {
	if s.api == nil {
		return false
	}
	var mu sync.Mutex
	fresh := map[string]*agentData{}
	failed := ""
	each(ctx, newLimiter(50, 8), names, func(n string) {
		a, err := readAgent(ctx, s.api, n)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failed = n + ": " + err.Error()
		} else if a != nil {
			fresh[n] = a
		}
	})
	if ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := len(fresh) != len(s.agents)
	for n, a := range fresh {
		if old := s.agents[n]; old == nil || old.Scanned != a.Scanned || (old.M == nil) != (a.M == nil) {
			changed = true
		}
	}
	s.agents = fresh
	if failed != "" {
		s.errs["agents"] = clean(failed)
	} else if s.errs["agents"] != "" && !strings.HasPrefix(s.errs["agents"], "listing") {
		delete(s.errs, "agents")
	}
	return changed
}

// metrics reads the agents' feeds, pings the nodes and reads the devices' counters. It says whether an agent
// swept again since the map was last built.
func (s *srv) metrics(ctx context.Context) bool {
	s.mu.Lock()
	names := s.cfg.agents
	if names == nil {
		names = s.names
	}
	m, devices := s.model, s.devices
	s.mu.Unlock()

	changed := s.readAgents(ctx, names)

	var ips []string
	s.mu.Lock()
	if m != nil {
		for id, e := range m.els {
			if r := s.tables[0][id]; e.pingable && e.IP != "" && (r == nil || !hidden(r)) {
				ips = append(ips, e.IP)
			}
		}
	}
	for id, r := range s.tables[0] {
		if ip := str(r["ip"]); !hidden(r) && inScope(s.cfg.subnets, ip) && (m == nil || m.els[id] == nil) {
			ips = append(ips, ip)
		}
	}
	s.mu.Unlock()
	slices.Sort(ips)
	s.mon.round(ctx, ips, s.cfg.rate)

	if s.snmp != nil {
		var mu sync.Mutex
		each(ctx, newLimiter(10, 4), devices, func(d *device) {
			c, err := pollCounters(ctx, &snmpTarget{run: s.snmp, addr: d.Addr, args: s.cfg.snmpArgs})
			now := time.Now()
			mu.Lock()
			defer mu.Unlock()
			s.mu.Lock()
			defer s.mu.Unlock()
			s.snmpUp[d.Addr] = err == nil
			if err != nil {
				return
			}
			if m != nil && m.devEl[d] != nil {
				el := m.devEl[d]
				secs := now.Sub(s.prevAt[d.Addr]).Seconds()
				for i, cur := range c {
					name, ok := m.portName[d][i]
					if !ok {
						continue
					}
					id := el.ID + "/" + name
					var speed int64
					if f := d.Ifs[i]; f != nil {
						speed = f.Speed
					}
					s.portRate[id] = rates(s.prev[d.Addr][i], cur, secs, speed)
					s.portOper[id] = cur.oper
				}
			}
			s.prev[d.Addr], s.prevAt[d.Addr] = c, now
		})
	}
	return changed
}

// report prints the message: the counts, each node's and port's figures, and the ISP's.
func (s *srv) report() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.model
	var nodes []obj
	down := 0
	nodeCount, linkCount := 0, 0
	var isp obj
	for _, id := range sortedKeys(s.tables[0]) {
		r := s.tables[0][id]
		if hidden(r) {
			continue
		}
		nodeCount++
		n := obj{"id": id}
		var e *element
		if m != nil {
			e = m.els[id]
		}
		ip := str(r["ip"])
		var st *nodeStat
		if e == nil || e.pingable || e.device != nil {
			st = s.mon.stat(ip)
		}
		if st != nil && st.up() != nil {
			n["up"], n["rtt"], n["loss"] = *st.up(), st.rtt, *st.loss()
		}
		switch {
		case e == nil:
		case e.agent != nil:
			n["up"] = e.agent.Online
		case e.device != nil && n["up"] == nil:
			if up, ok := s.snmpUp[e.device.Addr]; ok {
				n["up"] = up
			}
		case e.Info["unidash"] == true:
			n["up"] = true
		case n["up"] == nil && e.status != nil && e.status.Up != nil:
			n["up"], n["rtt"] = *e.status.Up, e.status.RTT
			if e.status.Loss != nil {
				n["loss"] = *e.status.Loss
			}
		case e.Kind == "isp":
			isp = obj{"name": e.Name}
			if e.IP != "" {
				isp["ip"] = e.IP
			}
			if asn, ok := e.Info["asn"]; ok {
				isp["asn"] = fmt.Sprint("AS", asn) // AS1267, as it's written, not a quantity
			}
			if m.edge != nil && m.wan != "" {
				wan := m.edge.ID + "/" + m.wan
				for k, v := range s.portRate[wan] {
					if k == "rx" || k == "tx" {
						isp[k] = v
					}
				}
				if o, ok := s.portOper[wan]; ok {
					isp["up"], n["up"] = o == 1, o == 1
				}
			} else if s.ispInfo != nil && s.ispInfo.Via == "stun" {
				isp["up"], n["up"] = true, true
			}
		}
		if n["up"] == false {
			down++
		}
		if up, ok := n["up"].(bool); ok { // for the map's tones: a state it reads alongside the node's record
			n["state"] = map[bool]string{true: "up", false: "down"}[up]
		}
		if len(n) > 1 {
			nodes = append(nodes, n)
		}
	}
	for _, r := range s.tables[2] {
		if !hidden(r) {
			linkCount++
		}
	}
	linked := map[string]bool{}
	for _, r := range s.tables[2] {
		linked[str(r["a"])+"/"+str(r["aport"])], linked[str(r["b"])+"/"+str(r["bport"])] = true, true
	}
	var ports []obj
	add := func(id, el, name string, f obj) {
		if len(f) == 0 {
			return
		}
		p := obj{"id": id, "element": el, "port": name}
		maps.Copy(p, f)
		ports = append(ports, p)
	}
	if m != nil {
		for d, el := range m.devEl {
			for _, name := range m.portName[d] {
				id := el.ID + "/" + name
				add(id, el.ID, name, s.portRate[id])
			}
		}
		for _, e := range m.els {
			if e.agent == nil {
				continue
			}
			for _, n := range e.agent.Net {
				name := str(n["name"])
				if name == "" || virtualIface(name) || m.ports[e.ID+"/"+name] == nil {
					continue
				}
				f := obj{}
				for k, src := range map[string]string{"rx": "rx", "tx": "tx", "rxp": "rxPackets", "txp": "txPackets"} {
					if v, ok := n[src].(float64); ok {
						f[k] = v
					}
				}
				add(e.ID+"/"+name, e.ID, name, f)
			}
		}
	}
	slices.SortStableFunc(nodes, func(a, b obj) int { // down ones first: what a cut list mustn't lose
		return cmpBool(a["up"] == false, b["up"] == false)
	})
	slices.SortFunc(ports, func(a, b obj) int {
		if c := cmpBool(linked[str(a["id"])], linked[str(b["id"])]); c != 0 {
			return c
		}
		return strings.Compare(str(a["id"]), str(b["id"]))
	})
	if nodes == nil {
		nodes = []obj{}
	}
	if ports == nil {
		ports = []obj{}
	}
	links := linkRates(s.tables[2], ports)
	msg := obj{"nodeCount": nodeCount, "linkCount": linkCount, "downCount": down, "nodes": nodes, "ports": ports, "links": links}
	if isp != nil {
		msg["isp"] = isp
	}
	if !s.scanned.IsZero() {
		msg["scanned"], msg["took"] = s.scanned.Unix(), round(s.took.Seconds(), 1)
	}
	if s.scanning {
		msg["scanning"] = true
	}
	if len(s.errs) > 0 {
		var errs []string
		for _, k := range slices.Sorted(maps.Keys(s.errs)) {
			if len(errs) < 16 {
				errs = append(errs, k+": "+s.errs[k])
			}
		}
		msg["errors"] = errs
	}
	b, err := encode(msg, "nodes", "ports", "links")
	if err != nil {
		fmt.Fprintln(os.Stderr, "netmap:", err)
		return false
	}
	return say(b)
}

// cmpBool sorts true first.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// linkRates is each link's traffic, from the port at one of its ends (the a end's when both have numbers), as the
// a end sees it: rx is what came from b, tx what went to it; bps is both together, for the graph's flowing dots.
func linkRates(rows map[string]row, ports []obj) []obj {
	rate := map[string]obj{}
	for _, p := range ports {
		rate[str(p["id"])] = p
	}
	out := []obj{}
	for _, k := range slices.Sorted(maps.Keys(rows)) { // in key order, so messages don't reorder for nothing
		r := rows[k]
		if hidden(r) || str(r["id"]) == "" {
			continue
		}
		rx, tx, ok := 0.0, 0.0, false
		if p := rate[str(r["a"])+"/"+str(r["aport"])]; p != nil && str(r["aport"]) != "" {
			rx, _ = p["rx"].(float64)
			tx, _ = p["tx"].(float64)
			ok = p["rx"] != nil || p["tx"] != nil
		} else if p := rate[str(r["b"])+"/"+str(r["bport"])]; p != nil && str(r["bport"]) != "" {
			tx, _ = p["rx"].(float64) // b's received is what a sent
			rx, _ = p["tx"].(float64)
			ok = p["rx"] != nil || p["tx"] != nil
		}
		if ok {
			out = append(out, obj{"id": str(r["id"]), "rx": rx, "tx": tx, "bps": rx + tx})
		}
	}
	return out
}
