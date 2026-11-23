package main

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"time"
)

// portCount is one switch port's packet counters, and its link.
type portCount struct {
	index  int
	tx, rx uint64 // packets sent and received
	bits   int    // how the counters wrap: 32 or 64
	up     bool
	speed  int64 // Mb/s
}

// portReader reads a switch's ports, by name.
type portReader func(ctx context.Context) (map[string]portCount, error)

// target is a host to find: its address, and its MAC, by which the answer is kept.
type target struct{ ip, mac string }

// traceResult is where hosts are, seen from one switch.
type traceResult struct {
	at     map[string]string // host MAC → the port it's behind
	uplink string            // the port toward the router; "" when no burst crossed the switch
	server string            // the port the server is behind; "" when it isn't
}

// trace finds which of a switch's ports each host is behind, from the switch's own packet counters: a burst of
// packets sent to a host leaves the switch by the port that leads to it, so that port's sent counter jumps by about
// the burst. The router's burst shows the port toward it when the server is behind the switch; otherwise the port
// the bursts come in by is that one. Counters move with other traffic too: each port's usual rate, measured first,
// is taken off, and a port has to stand out clearly. send sends a burst and says how many packets it sent.
func trace(ctx context.Context, read portReader, send func(ctx context.Context, ip string) int, gateway target, hosts []target) (*traceResult, error) {
	c0, t0, err := readAt(ctx, read)
	if err != nil {
		return nil, err
	}
	if !sleep(ctx, traceWait[0]) {
		return nil, ctx.Err()
	}
	prev, at, err := readAt(ctx, read)
	if err != nil {
		return nil, err
	}
	base := map[string][2]float64{} // each port's usual packets a second, out and in
	if secs := at.Sub(t0).Seconds(); secs > 0 {
		for name, c := range prev {
			if p, ok := c0[name]; ok {
				dt, _ := delta(p.tx, c.tx, c.bits)
				dr, _ := delta(p.rx, c.rx, c.bits)
				base[name] = [2]float64{float64(dt) / secs, float64(dr) / secs}
			}
		}
	}
	// burst sends to ip and says the port its packets left by and the one they came in by
	burst := func(ip string) (out, in string, err error) {
		n := send(ctx, ip)
		if !sleep(ctx, traceWait[1]) { // let the last ones through
			return "", "", ctx.Err()
		}
		cur, now, err := readAt(ctx, read)
		if err != nil {
			return "", "", err
		}
		secs := now.Sub(at).Seconds()
		pick := func(side int) string {
			best, second, name := 0.0, 0.0, ""
			for _, p := range slices.Sorted(maps.Keys(cur)) {
				c, was := cur[p], prev[p]
				a, b := was.tx, c.tx
				if side == 1 {
					a, b = was.rx, c.rx
				}
				d, ok := delta(a, b, c.bits)
				if !ok {
					continue
				}
				v := float64(d) - base[p][side]*secs
				if v > best {
					best, second, name = v, best, p
				} else if v > second {
					second = v
				}
			}
			if n == 0 || best < 0.6*float64(n) || second > 0.5*best {
				return "" // not through this switch, or not clear
			}
			return name
		}
		out, in = pick(0), pick(1)
		prev, at = cur, now
		return out, in, nil
	}
	r := &traceResult{at: map[string]string{}}
	outs, ins := map[string]string{}, map[string]int{}
	gwOut := ""
	if gateway.ip != "" {
		if gwOut, _, err = burst(gateway.ip); err != nil {
			return nil, err
		}
	}
	for _, h := range hosts {
		out, in, err := burst(h.ip)
		if err != nil {
			return r, err
		}
		if out != "" {
			outs[h.mac] = out
			if in != "" && in != out {
				ins[in]++
			}
		}
	}
	from := "" // the port the bursts came in by: the server's, or the one toward it
	for p, n := range ins {
		if n > ins[from] || n == ins[from] && p < from {
			from = p
		}
	}
	switch {
	case gwOut != "": // the router's burst crossed the switch: the server is behind it
		r.uplink = gwOut
		if from != gwOut {
			r.server = from
		}
	default:
		r.uplink = from
	}
	for mac, p := range outs {
		if p != r.uplink {
			r.at[mac] = p
		}
	}
	return r, nil
}

// traceWait is how long to measure the usual traffic, and to let a burst through; tests shorten them.
var traceWait = [2]time.Duration{time.Second, 300 * time.Millisecond}

func readAt(ctx context.Context, read portReader) (map[string]portCount, time.Time, error) {
	c, err := read(ctx)
	return c, time.Now(), err
}

// udpBurst sends 100 one-byte UDP datagrams to the host's discard port, 5 ms apart, from an unconnected socket (so an
// answer saying the port is closed doesn't stop it). No privileges needed; the host drops them or answers that the
// port is closed.
func udpBurst(ctx context.Context, ip string) int {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return 0
	}
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return 0
	}
	defer c.Close()
	to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, 9))
	n := 0
	for i := 0; i < 100 && ctx.Err() == nil; i++ {
		if _, err := c.WriteTo([]byte{0}, to); err == nil {
			n++
		}
		time.Sleep(5 * time.Millisecond)
	}
	return n
}

// snmpPorts reads an SNMP switch's ports: their unicast packet counters (64-bit, else 32-bit) and states.
func snmpPorts(t *snmpTarget, d *device) portReader {
	return func(ctx context.Context) (map[string]portCount, error) {
		cs, err := pollCounters(ctx, t)
		if err != nil {
			return nil, err
		}
		out := map[string]portCount{}
		for i, c := range cs {
			if f := d.Ifs[i]; f == nil || f.Type == 24 {
				continue // a loopback, or an interface the walk at the scan didn't have
			}
			out[d.port(i)] = portCount{index: i, tx: c.txp, rx: c.rxp, bits: c.bits, up: c.oper == 1, speed: d.Ifs[i].Speed}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%s has no port counters", t.addr)
		}
		return out, nil
	}
}

// switchInfo is a switch the map reads itself: by its web pages (its login) or SNMP without a forwarding table.
type switchInfo struct {
	ip, model string
	dev       *device // the SNMP device, or nil for a web switch
	ports     map[string]portCount
	trace     *traceResult // merged with what was found in the last day
}

// tracer keeps what tracing found, so each host is traced once a day; the ports toward the router and the server
// with it, from the last trace that crossed the switch.
type tracer struct {
	now func() time.Time
	sw  map[string]*swTrace // by switch address
}

type swTrace struct {
	hosts          map[string]traced // by MAC
	uplink, server string
}

type traced struct {
	port string // "" beyond the uplink, or not through the switch
	at   time.Time
}

func newTracer() *tracer { return &tracer{now: time.Now, sw: map[string]*swTrace{}} }

// due is the hosts a switch still has to trace: those not traced in a day.
func (tr *tracer) due(sw string, hosts []target) []target {
	var out []target
	for _, h := range hosts {
		t, ok := tr.sw[sw].hostAt(h.mac)
		if !ok || tr.now().Sub(t.at) >= 24*time.Hour {
			out = append(out, h)
		}
	}
	return out
}

func (s *swTrace) hostAt(mac string) (traced, bool) {
	if s == nil {
		return traced{}, false
	}
	t, ok := s.hosts[mac]
	return t, ok
}

// keep adds what a trace of these hosts found.
func (tr *tracer) keep(sw string, r *traceResult, hosts []target) {
	st := tr.sw[sw]
	if st == nil {
		st = &swTrace{hosts: map[string]traced{}}
		tr.sw[sw] = st
	}
	for _, h := range hosts {
		st.hosts[h.mac] = traced{r.at[h.mac], tr.now()}
	}
	if r.uplink != "" {
		st.uplink, st.server = r.uplink, r.server
	}
}

// picture is the switch's last day of findings, for the hosts still on the map; nil when it was never traced.
func (tr *tracer) picture(sw string, hosts []target) *traceResult {
	st := tr.sw[sw]
	if st == nil {
		return nil
	}
	out := &traceResult{at: map[string]string{}, uplink: st.uplink, server: st.server}
	for _, h := range hosts {
		if t, ok := st.hosts[h.mac]; ok && t.port != "" && t.port != st.uplink {
			out.at[h.mac] = t.port
		}
	}
	return out
}

// readSwitches reads the switches the map sees into without a forwarding table, Easy Smart ones by their login and SNMP
// ones by their counters, and traces through them the hosts on the server's own subnets: each host once a day, at
// most 64 a scan.
func (s *srv) readSwitches(ctx context.Context, self *machine, hosts []host, devices []*device) []*switchInfo {
	skip := func(ip string) bool {
		a, err := netip.ParseAddr(ip)
		return err != nil || s.sc != nil && s.sc.skip != nil && s.sc.skip(a)
	}
	var targets []target
	gw := target{}
	if self != nil { // tracing needs the server on the switches' network
		for _, h := range hosts {
			if h.MAC != "" && inScope(s.cfg.subnets, h.IP) && !skip(h.IP) && h.IP != self.Gateway {
				targets = append(targets, target{h.IP, h.MAC})
			}
		}
		if self.Gateway != "" && !skip(self.Gateway) {
			gw = target{self.Gateway, self.GatewayMAC}
		}
	}
	var out []*switchInfo
	one := func(addr, ip, model string, read portReader, dev *device) {
		ports, err := read(ctx)
		if err != nil {
			s.setErr("switch "+addr, err)
			return
		}
		sw := &switchInfo{ip: ip, model: model, dev: dev, ports: ports}
		mine := slices.DeleteFunc(slices.Clone(targets), func(t target) bool { return t.ip == ip })
		if due := s.tr.due(addr, mine); len(due) > 0 && s.send != nil {
			due = due[:min(len(due), 64)]
			r, err := trace(ctx, read, s.send, gw, due)
			if err == nil {
				s.tr.keep(addr, r, due)
			}
			if err != nil {
				err = fmt.Errorf("tracing: %v", err)
			}
			s.setErr("switch "+addr, err)
		} else {
			s.setErr("switch "+addr, nil)
		}
		sw.trace = s.tr.picture(addr, mine)
		out = append(out, sw)
	}
	for _, ip := range s.cfg.switches {
		if skip(ip) {
			s.setErr("switch "+ip, fmt.Errorf("its address is one never asked"))
			continue
		}
		es := newEasySmart(ip, s.cfg.switchUser, s.cfg.switchPass)
		model, err := es.model(ctx)
		if err != nil {
			s.setErr("switch "+ip, err)
			es.logout(ctx)
			continue
		}
		one(ip, ip, model, es.ports, nil)
		es.logout(ctx)
	}
	for _, d := range devices {
		if k := d.kind(false); len(d.FDB) > 0 || k != "switch" && k != "ap" || s.snmp == nil {
			continue
		}
		ip := d.Host
		if a, err := netip.ParseAddr(ip); err != nil || !a.Is4() {
			ip = ""
		}
		one(d.Addr, ip, "", snmpPorts(&snmpTarget{run: s.snmp, addr: d.Addr, args: s.cfg.snmpArgs}, d), d)
	}
	return out
}
