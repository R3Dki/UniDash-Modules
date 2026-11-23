package main

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// limiter paces work: at most rate starts a second, and at most conc running at once.
type limiter struct {
	mu    sync.Mutex
	next  time.Time
	gap   time.Duration
	slots chan struct{}
}

func newLimiter(rate, conc int) *limiter {
	return &limiter{gap: time.Second / time.Duration(max(rate, 1)), slots: make(chan struct{}, max(conc, 1))}
}

// each runs f for every item through the limiter and waits for them all; it stops starting new ones once ctx ends.
func each[T any](ctx context.Context, l *limiter, items []T, f func(T)) {
	var wg sync.WaitGroup
	for _, it := range items {
		select {
		case l.slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		l.mu.Lock()
		now := time.Now()
		if l.next.Before(now) {
			l.next = now
		}
		at := l.next
		l.next = l.next.Add(l.gap)
		l.mu.Unlock()
		if !sleep(ctx, time.Until(at)) {
			<-l.slots
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-l.slots; wg.Done() }()
			f(it)
		}()
	}
	wg.Wait()
}

// sleep waits, and says false when it's time to stop.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// pinger sends one echo request and says how long the answer took.
type pinger interface {
	ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, bool)
}

// newPinger is ICMP through an unprivileged datagram socket when the kernel allows it (net.ipv4.ping_group_range),
// else the system's ping; nil when there's neither.
func newPinger() pinger {
	if p, err := newICMPPinger(); err == nil {
		return p
	}
	if path, err := exec.LookPath("ping"); err == nil {
		return systemPinger(path)
	}
	return nil
}

// icmpPinger shares one socket: the kernel gives it an ICMP id of its own and only hands it the answers to it.
type icmpPinger struct {
	conn net.PacketConn
	mu   sync.Mutex
	seq  uint16
	wait map[echoKey]chan time.Time
}

type echoKey struct {
	ip  netip.Addr
	seq uint16
}

func newICMPPinger() (*icmpPinger, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if err != nil {
		return nil, err
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{}); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "icmp")
	conn, err := net.FilePacketConn(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	p := &icmpPinger{conn: conn, wait: map[echoKey]chan time.Time{}}
	go p.read()
	return p, nil
}

func (p *icmpPinger) read() {
	buf := make([]byte, 1500)
	for {
		n, from, err := p.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		at := time.Now()
		ua, ok := from.(*net.UDPAddr)
		if !ok || n < 8 || buf[0] != 0 { // 0: echo reply
			continue
		}
		ip, _ := netip.AddrFromSlice(ua.IP)
		k := echoKey{ip.Unmap(), binary.BigEndian.Uint16(buf[6:8])}
		p.mu.Lock()
		if ch := p.wait[k]; ch != nil {
			ch <- at
			delete(p.wait, k)
		}
		p.mu.Unlock()
	}
}

func (p *icmpPinger) ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, bool) {
	ch := make(chan time.Time, 1)
	p.mu.Lock()
	p.seq++
	k := echoKey{ip, p.seq}
	p.wait[k] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.wait, k); p.mu.Unlock() }()
	msg := []byte{8, 0, 0, 0, 0, 0, byte(k.seq >> 8), byte(k.seq), 'u', 'n', 'i', 'd', 'a', 's', 'h', 0}
	binary.BigEndian.PutUint16(msg[2:], checksum(msg)) // the kernel fills the id and checks this again
	start := time.Now()
	if _, err := p.conn.WriteTo(msg, &net.UDPAddr{IP: ip.AsSlice()}); err != nil {
		return 0, false
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case at := <-ch:
		return at.Sub(start), true
	case <-t.C:
	case <-ctx.Done():
	}
	return 0, false
}

func checksum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s > 0xffff {
		s = s>>16 + s&0xffff
	}
	return ^uint16(s)
}

// systemPinger runs the system's ping (iputils or busybox) once per address.
type systemPinger string

var pingTime = regexp.MustCompile(`time[=<]([0-9.]+) ?ms`)

func (p systemPinger) ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	secs := strconv.Itoa(max(1, int(timeout.Round(time.Second)/time.Second)))
	cmd := exec.CommandContext(ctx, string(p), "-n", "-c", "1", "-W", secs, ip.String())
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	if m := pingTime.FindSubmatch(out); m != nil {
		if ms, err := strconv.ParseFloat(string(m[1]), 64); err == nil {
			return time.Duration(ms * float64(time.Millisecond)), true
		}
	}
	return 0, true
}
