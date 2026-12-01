package main

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"syscall"
)

// As unidash's probe does (its probe.go): UNIDASH_OUTBOUND=restricted is set by the server for an organization's
// sources, unless a server admin allowed internal addresses. They may not reach this machine, loopback or link-local
// addresses (cloud metadata), checked after DNS on every connection, so a name or a redirect can't lead inside.
var (
	restricted    = os.Getenv("UNIDASH_OUTBOUND") == "restricted"
	metadataAddrs = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200")} // AWS IPv6, Alibaba
	ownAddrs      = sync.OnceValue(func() (out []netip.Addr) {
		as, _ := net.InterfaceAddrs()
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p.Addr())
			}
		}
		return out
	})
)

func outboundCheck(ip netip.Addr) error {
	ip = ip.Unmap()
	if restricted && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() ||
		slices.Contains(metadataAddrs, ip) || slices.Contains(ownAddrs(), ip)) {
		return fmt.Errorf("%s is internal to the server: an organization's sources may not reach it, unless a server admin allows internal addresses for the source", ip)
	}
	return nil
}

func outboundDialer() *net.Dialer {
	return &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		if !restricted {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		return outboundCheck(ap.Addr())
	}}
}
