package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// config is a source's settings, checked. Settings arrive as SETTING_<KEY>; empty means the default.
type config struct {
	role     string
	subnets  []netip.Prefix // what the sweep may ping: never anything outside these
	largest  int            // the shortest prefix length a subnet may have (20: a /20 at most)
	rate     int            // pings a second
	interval time.Duration  // between scans
	identify bool           // ask network gear's own web page what it is

	// the server's only
	targets      []string // SNMP agents, host:port
	snmpGateways bool     // also ask the gateways found, with the same credentials
	snmpArgs     []string // -v, -auth, -priv
	agents       []string // nil: every agent
	online       bool     // STUN and Team Cymru lookups
	stun         string
	forget       time.Duration // scanned hosts unseen this long are removed; 0 never
	switches     []string      // Easy Smart switches to read with their login: addresses
	switchUser   string
	switchPass   string
	guessBehind  bool // devices that look wired are guessed behind the one switch nothing can see into
	restricted   bool // UNIDASH_OUTBOUND=restricted: never ping the server's own or link-local addresses
}

const (
	maxTargets  = 256
	maxAgents   = 1024
	concurrency = 32 // pings in flight at once, at most
)

var (
	agentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hostRe  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252})$`)
)

// fields splits a setting into its entries: lines, commas or spaces, # comments dropped.
func fields(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l, _, _ = strings.Cut(l, "#")
		out = append(out, strings.FieldsFunc(l, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\r' })...)
	}
	return out
}

func none(f []string) bool { return len(f) == 1 && (strings.EqualFold(f[0], "none") || f[0] == "-") }

// loadConfig reads the settings; own gives the machine's LAN subnets for the default.
func loadConfig(env func(string) string, role string, own func(largest int) []netip.Prefix) (*config, error) {
	c := &config{role: role, largest: 20, rate: 50, interval: 10 * time.Minute, online: true,
		stun: "stun.cloudflare.com:3478", forget: 30 * 24 * time.Hour, snmpGateways: true,
		restricted: env("UNIDASH_OUTBOUND") == "restricted"}
	if s := strings.TrimPrefix(strings.TrimSpace(env("SETTING_LARGEST")), "/"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 16 || n > 32 {
			return nil, fmt.Errorf("Largest subnet is /16 to /32, not %q", s)
		}
		c.largest = n
	}
	num := func(key, label string, lo, hi int, def int) (int, error) {
		s := strings.TrimSpace(env("SETTING_" + key))
		if s == "" {
			return def, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < lo || n > hi {
			return 0, fmt.Errorf("%s is a whole number from %d to %d, not %q", label, lo, hi, s)
		}
		return n, nil
	}
	var err error
	if c.rate, err = num("RATE", "Pings a second", 1, 500, 50); err != nil {
		return nil, err
	}
	mins, err := num("INTERVAL", "Minutes between scans", 1, 1440, 10)
	if err != nil {
		return nil, err
	}
	c.interval = time.Duration(mins) * time.Minute

	f := fields(env("SETTING_SUBNETS"))
	switch {
	case none(f):
	case len(f) == 0:
		c.subnets = own(c.largest)
	default:
		for _, s := range f {
			p, err := parseSubnet(s)
			if err != nil {
				return nil, err
			}
			if p.Bits() < c.largest {
				return nil, fmt.Errorf("%s is larger than /%d: set Largest subnet to allow it, or scan it in parts", p, c.largest)
			}
			if !slices.Contains(c.subnets, p) {
				c.subnets = append(c.subnets, p)
			}
		}
		if len(c.subnets) > 64 {
			return nil, errors.New("at most 64 subnets")
		}
	}
	c.identify = env("SETTING_IDENTIFY") != "off"
	if role != "server" {
		return c, nil
	}

	for _, t := range fields(env("SETTING_SNMP")) {
		hp, err := parseTarget(t)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(c.targets, hp) {
			c.targets = append(c.targets, hp)
		}
	}
	if len(c.targets) > maxTargets {
		return nil, fmt.Errorf("at most %d SNMP devices", maxTargets)
	}
	c.snmpGateways = env("SETTING_SNMP_GATEWAYS") != "off"
	v := strings.TrimPrefix(cmpOr(env("SETTING_VERSION"), "2c"), "v")
	switch v {
	case "1", "2c":
		c.snmpArgs = []string{"-v", v}
	case "3":
		if env("SETTING_USER") == "" {
			return nil, errors.New("SNMP v3 needs a user")
		}
		auth, priv := cmpOr(env("SETTING_AUTH"), "SHA"), cmpOr(env("SETTING_PRIV"), "AES")
		if !slices.Contains([]string{"MD5", "SHA", "SHA224", "SHA256", "SHA384", "SHA512"}, auth) || priv != "AES" && priv != "DES" {
			return nil, fmt.Errorf("SNMP v3 auth is MD5, SHA, SHA224, SHA256, SHA384 or SHA512 and privacy AES or DES, not %s and %s", auth, priv)
		}
		for _, k := range []string{"SETTING_AUTH_PASSWORD", "SETTING_PRIV_PASSWORD"} {
			if p := env(k); p != "" && len(p) < 8 {
				return nil, errors.New("SNMP v3 passphrases have 8 characters at least")
			}
		}
		c.snmpArgs = []string{"-v", "3", "-auth", auth, "-priv", priv}
	default:
		return nil, fmt.Errorf("SNMP version is 1, 2c or 3, not %q", v)
	}

	if f := fields(env("SETTING_AGENTS")); none(f) {
		c.agents = []string{}
	} else if len(f) > 0 && !(len(f) == 1 && strings.EqualFold(f[0], "all")) {
		for _, a := range f {
			if !agentRe.MatchString(a) {
				return nil, fmt.Errorf("%q isn't an agent name", a)
			}
			if !slices.Contains(c.agents, a) {
				c.agents = append(c.agents, a)
			}
		}
		if len(c.agents) > maxAgents {
			return nil, fmt.Errorf("at most %d agents", maxAgents)
		}
	}
	for _, h := range fields(env("SETTING_SWITCHES")) {
		a, err := netip.ParseAddr(h)
		if err != nil || !a.Is4() {
			return nil, fmt.Errorf("switches with a login are IPv4 addresses, not %q", h)
		}
		if !slices.Contains(c.switches, a.String()) {
			c.switches = append(c.switches, a.String())
		}
	}
	if len(c.switches) > maxTargets {
		return nil, fmt.Errorf("at most %d switches with a login", maxTargets)
	}
	c.switchUser, c.switchPass = cmpOr(strings.TrimSpace(env("SETTING_SWITCH_USER")), "admin"), env("SETTING_SWITCH_PASSWORD")
	if len(c.switches) > 0 && c.switchPass == "" {
		return nil, errors.New("switches with a login need the switch password")
	}
	c.guessBehind = env("SETTING_BEHIND") != "gateway"
	c.online = env("SETTING_ONLINE") != "off"
	if s := strings.TrimSpace(env("SETTING_STUN")); s != "" {
		hp, err := parseHostPort(s, "3478")
		if err != nil {
			return nil, fmt.Errorf("STUN server: %v", err)
		}
		c.stun = hp
	}
	days, err := num("FORGET", "Forget hosts after days", 0, 3650, 30)
	if err != nil {
		return nil, err
	}
	c.forget = time.Duration(days) * 24 * time.Hour
	return c, nil
}

func cmpOr(s, def string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return def
}

// parseSubnet reads 192.168.1.0/24, or one address as a /32. IPv4 only: an IPv6 subnet is too big to sweep.
func parseSubnet(s string) (netip.Prefix, error) {
	if !strings.Contains(s, "/") {
		s += "/32"
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, fmt.Errorf("%q isn't a subnet: write it like 192.168.1.0/24", s)
	}
	if !p.Addr().Is4() {
		return p, fmt.Errorf("%s: only IPv4 subnets can be swept", s)
	}
	return p.Masked(), nil
}

func parseTarget(s string) (string, error) {
	hp, err := parseHostPort(s, "161")
	if err != nil {
		return "", fmt.Errorf("SNMP device %q: %v", s, err)
	}
	return hp, nil
}

// parseHostPort checks host[:port] (or [v6]:port) and adds the default port.
func parseHostPort(s, port string) (string, error) {
	host, p, err := net.SplitHostPort(s)
	if err != nil {
		host, p = strings.Trim(s, "[]"), port
	}
	if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
		return "", errors.New("bad port")
	}
	if _, err := netip.ParseAddr(host); err != nil && !hostRe.MatchString(host) {
		return "", errors.New("write it as host or host:port")
	}
	return net.JoinHostPort(host, p), nil
}

// virtualIface says an interface is a container's, a VM's or a VPN's: their addresses repeat across machines.
func virtualIface(name string) bool {
	for _, p := range []string{"lo", "docker", "br-", "veth", "virbr", "vnet", "lxc", "lxd", "cni", "flannel", "podman",
		"vboxnet", "vmnet", "tailscale", "wg", "tun", "tap", "zt", "kube", "cali", "weave"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// lanPrefixes are the private IPv4 subnets of the machine's own interfaces: the default to scan. A subnet larger
// than the largest allowed is narrowed to the part around the machine's address.
func lanPrefixes(ifs []iface, largest int) []netip.Prefix {
	var out []netip.Prefix
	for _, i := range ifs {
		if virtualIface(i.Name) {
			continue
		}
		for _, s := range i.IPs {
			p, err := netip.ParsePrefix(s)
			if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() > 30 {
				continue
			}
			if p.Bits() < largest {
				p = netip.PrefixFrom(p.Addr(), largest)
			}
			if p = p.Masked(); !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
