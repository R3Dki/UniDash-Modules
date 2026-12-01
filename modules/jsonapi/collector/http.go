package main

// The same in the prometheus, influxdb and jsonapi modules: asking the data source, safely.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const answerLimit = 16 << 20 // the largest answer read, so a huge result can't take the server's memory

// restricted is set by the server (UNIDASH_OUTBOUND=restricted) for an organization's sources, unless a server admin
// allowed internal addresses: they may not reach the server itself, loopback or link-local addresses (cloud metadata).
var restricted = os.Getenv("UNIDASH_OUTBOUND") == "restricted"

var (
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

// outbound refuses, for a restricted source, an address it may not reach.
func outbound(ip netip.Addr) error {
	ip = ip.Unmap()
	if restricted && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() ||
		slices.Contains(metadataAddrs, ip) || slices.Contains(ownAddrs(), ip)) {
		return fmt.Errorf("%s is internal to the server: an organization's sources may not reach it, unless a server admin allows internal addresses for the source", ip)
	}
	return nil
}

// source asks the data source. Each address is checked after DNS, as it's connected to, so a name can't lead inside;
// redirects aren't followed, as following one could hand the credentials to another host.
var source = &http.Client{
	Timeout: 25 * time.Second,
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			return outbound(ap.Addr())
		}}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     2 * time.Minute,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// netError is a request that got no answer at all, so the source isn't reached.
type netError struct{ error }

// ask sends one request and returns the answer's body, or an error with the server's own message.
func ask(ctx context.Context, method, u string, body []byte, headers map[string]string) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := source.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // without the URL, which may hold a key
			err = ue.Err
		}
		var oe *net.OpError
		if errors.As(err, &oe) && oe.Err != nil {
			err = oe.Err
		}
		return nil, netError{err}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, fmt.Errorf("HTTP %d: it redirects to %s; set that URL instead", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		text := strings.TrimSpace(string(b))
		var d map[string]any
		if json.Unmarshal(b, &d) == nil {
			for _, k := range []string{"error", "message"} {
				if s, ok := d[k].(string); ok && s != "" {
					text = s
					break
				}
			}
		}
		if len(text) > 300 {
			text = text[:300]
		}
		if text == "" {
			text = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, text)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit+1))
	if err != nil {
		return nil, err
	}
	if len(b) > answerLimit {
		return nil, errors.New("the answer is over 16 MB: narrow the query, or give a larger step")
	}
	return b, nil
}
