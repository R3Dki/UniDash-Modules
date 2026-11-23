package main

import (
	"context"
	"encoding/json"
	"math"
	"net/netip"
	"sync"
	"time"
)

const (
	window   = 10        // pings a node's loss is counted over: the last 10 rounds, 5 minutes
	maxBytes = 192 << 10 // well under the server's message limit
	maxRows  = 256       // a history table from an array keeps this many elements of a message
)

// nodeStat is what the last rounds of pings said of one address.
type nodeStat struct {
	seen     []bool // the last rounds, newest last
	misses   int    // rounds in a row without an answer
	answered bool   // it has answered at least once: only then can it be down
	rtt      float64
}

// up says the node is up: it answered within the last two rounds. nil when it never answers pings (a firewall).
func (s *nodeStat) up() *bool {
	if s == nil || !s.answered {
		return nil
	}
	u := s.misses < 2
	return &u
}

func (s *nodeStat) loss() *float64 {
	if s == nil || !s.answered || len(s.seen) == 0 {
		return nil
	}
	lost := 0
	for _, ok := range s.seen {
		if !ok {
			lost++
		}
	}
	l := math.Round(1000*float64(lost)/float64(len(s.seen))) / 10
	return &l
}

// monitor pings the nodes every round and keeps what they said.
type monitor struct {
	mu    sync.Mutex
	stats map[string]*nodeStat // by address
	ping  pinger
	lim   *limiter
	skip  func(netip.Addr) bool
	off   int // where the next round starts, when a round can't ping them all
}

func newMonitor(p pinger, lim *limiter, skip func(netip.Addr) bool) *monitor {
	return &monitor{stats: map[string]*nodeStat{}, ping: p, lim: lim, skip: skip}
}

// round pings each address once, at most as many as the rate allows in 20 seconds (taking turns when there are
// more), and forgets addresses no longer asked for.
func (mo *monitor) round(ctx context.Context, ips []string, rate int) {
	if mo.ping == nil {
		return
	}
	want := map[string]bool{}
	var todo []netip.Addr
	for _, s := range ips {
		if a, err := netip.ParseAddr(s); err == nil && !want[s] && (mo.skip == nil || !mo.skip(a)) {
			want[s] = true
			todo = append(todo, a)
		}
	}
	mo.mu.Lock()
	for k := range mo.stats {
		if !want[k] {
			delete(mo.stats, k)
		}
	}
	mo.mu.Unlock()
	if n := rate * 20; len(todo) > n {
		start := mo.off % len(todo)
		todo = append(todo[start:], todo[:start]...)[:n]
		mo.off = start + n
	}
	each(ctx, mo.lim, todo, func(a netip.Addr) {
		rtt, ok := mo.ping.ping(ctx, a, time.Second)
		if ctx.Err() == nil {
			mo.record(a.String(), ok, ms(rtt))
		}
	})
}

// seed takes a sweep's answers as a round, so nodes have figures before the first round.
func (mo *monitor) seed(hosts []host) {
	for _, h := range hosts {
		if h.Up != nil {
			mo.record(h.IP, true, h.RTT)
		}
	}
}

func (mo *monitor) record(ip string, ok bool, rtt float64) {
	mo.mu.Lock()
	defer mo.mu.Unlock()
	s := mo.stats[ip]
	if s == nil {
		s = &nodeStat{}
		mo.stats[ip] = s
	}
	s.seen = append(s.seen, ok)
	if len(s.seen) > window {
		s.seen = s.seen[1:]
	}
	if ok {
		s.misses, s.answered, s.rtt = 0, true, rtt
	} else {
		s.misses++
	}
}

func (mo *monitor) stat(ip string) *nodeStat {
	mo.mu.Lock()
	defer mo.mu.Unlock()
	if s := mo.stats[ip]; s != nil {
		c := *s
		return &c
	}
	return nil
}

// rates turns two readings of an interface's counters into figures a second: bytes, packets, errors and
// discards. A counter that went back is left out; so is a rate the link's speed can't carry (a reset mistaken
// for a wrap).
func rates(prev, cur *counters, secs float64, speed int64) obj {
	o := obj{}
	if prev == nil || cur == nil || secs <= 0 {
		return o
	}
	limit := math.Inf(1)
	if speed > 0 {
		limit = float64(speed) * 1e6 / 8 * 1.5
	}
	set := func(k string, p, c uint64, bits int, bytes bool, digits int) {
		d, ok := delta(p, c, bits)
		if !ok {
			return
		}
		r := float64(d) / secs
		if bytes && r > limit {
			return
		}
		if digits == 0 {
			o[k] = int64(r)
		} else {
			o[k] = round(r, digits)
		}
	}
	set("rx", prev.rx, cur.rx, cur.bits, true, 0)
	set("tx", prev.tx, cur.tx, cur.bits, true, 0)
	set("rxp", prev.rxp, cur.rxp, cur.bits, false, 1)
	set("txp", prev.txp, cur.txp, cur.bits, false, 1)
	set("errors", prev.errs, cur.errs, 64, false, 3)
	set("discards", prev.discards, cur.discards, 64, false, 3)
	return o
}

func round(x float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(x*p) / p
}

// obj is one JSON object of a message.
type obj = map[string]any

// encode writes a message, cutting its lists to what history keeps of them, and to half again while it's too
// big; "truncated" says which lists were cut, from how many.
func encode(m obj, lists ...string) ([]byte, error) {
	full := map[string][]obj{}
	for _, k := range lists {
		if l, ok := m[k].([]obj); ok {
			full[k] = l
		}
	}
	for limit := maxRows; ; limit /= 2 {
		cut := obj{}
		for k, l := range full {
			if len(l) > limit {
				m[k], cut[k] = l[:limit], len(l)
			} else {
				m[k] = l
			}
		}
		delete(m, "truncated")
		if len(cut) > 0 {
			m["truncated"] = cut
		}
		b, err := json.Marshal(m)
		if err != nil || len(b) <= maxBytes || limit <= 1 {
			return b, err
		}
	}
}
