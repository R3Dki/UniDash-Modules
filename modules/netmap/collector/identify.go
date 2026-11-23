package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// identifier asks devices their names over mDNS, and network gear what it is: the title of its own web page, or the
// name its login asks for, says a switch, an access point, a router and the like. Only makers of network gear are
// asked that, each device once a day: one page, and the page it sends on to, on the device's own address.
type identifier struct {
	get   func(ctx context.Context, ip string) (kind, title string) // webPage; tests fake it
	names func(ctx context.Context, ips []string) map[string]string // mdnsNames, for hosts with no name; nil: not asked
	skip  func(ip string) bool                                      // addresses never to ask
	now   func() time.Time
	mu    sync.Mutex
	seen  map[string]idSeen // by MAC, else address
}

type idSeen struct {
	kind, title string
	at          time.Time
}

func newIdentifier(skip func(string) bool) *identifier {
	return &identifier{get: webPage, skip: skip, now: time.Now, seen: map[string]idSeen{}}
}

// identify fills in the kind and page title of the hosts made by network gear makers, and the names hosts with none
// give over mDNS.
func (d *identifier) identify(ctx context.Context, hs []host) {
	if d.names != nil {
		var ips []string
		for _, h := range hs {
			if h.Name == "" && (d.skip == nil || !d.skip(h.IP)) {
				ips = append(ips, h.IP)
			}
		}
		if len(ips) > 0 {
			names := d.names(ctx, ips)
			for i := range hs {
				hs[i].Name = cmpOr(hs[i].Name, names[hs[i].IP])
			}
		}
	}
	var todo []int
	d.mu.Lock()
	for i, h := range hs {
		if !gearMaker(h.Vendor) || d.skip != nil && d.skip(h.IP) {
			continue
		}
		if s, ok := d.seen[cmpOr(h.MAC, h.IP)]; ok && d.now().Sub(s.at) < 24*time.Hour {
			hs[i].Kind, hs[i].Web = s.kind, s.title
			continue
		}
		todo = append(todo, i)
	}
	d.mu.Unlock()
	each(ctx, newLimiter(20, 8), todo, func(i int) {
		k, t := d.get(ctx, hs[i].IP)
		hs[i].Kind, hs[i].Web = k, t
		if ctx.Err() == nil {
			d.mu.Lock()
			d.seen[cmpOr(hs[i].MAC, hs[i].IP)] = idSeen{k, t, d.now()}
			d.mu.Unlock()
		}
	})
}

// gearMakers are makers of switches, routers, access points and firewalls, as the OUI list writes them (lower case).
var gearMakers = []string{"tp-link", "tenda", "netgear", "d-link", "zyxel", "ubiquiti", "mikrotik", "routerboard", "cisco",
	"linksys", "aruba", "hewlett packard enterprise", "juniper", "ruckus", "cambium", "edimax", "asustek", "avm", "huawei technologies",
	"zte", "sagemcom", "technicolor", "draytek", "grandstream", "engenius", "buffalo", "mercusys", "cudy", "totolink", "keenetic",
	"gl technologies", "teltonika", "peplink", "fortinet", "sophos", "sonicwall", "watchguard", "extreme networks", "allied telesis",
	"h3c", "ruijie", "netis", "wavlink", "arcadyan", "askey", "sercomm", "vantiva", "intelbras", "comfast", "meraki", "eero", "plume"}

func gearMaker(vendor string) bool {
	v := strings.ToLower(vendor)
	for _, g := range gearMakers {
		if strings.Contains(v, g) {
			return true
		}
	}
	return false
}

// pageKinds read a page's title, login realm and server name, in this order: the first that matches says the kind.
var pageKinds = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"firewall", regexp.MustCompile(`(?i)firewall|fortigate|sophos|pfsense|opnsense|sonicwall|watchguard`)},
	{"switch", regexp.MustCompile(`(?i)\bswitch|easy smart|prosafe|\bTL-S[GLX]\d|\bT[1-3]\d{3}|\b[JX]?GS\d{3}|\bXS\d{3}|\bS[GF]\d{3}|\bD[GE]S-\d|\bGS1[29]\d{2}|\bTEG\d|\bTEM\d|\bUSW\b|edgeswitch|\bCRS\d|\bCSS\d|catalyst|procurve|omada.*\bS[GX]\d`)},
	{"ap", regexp.MustCompile(`(?i)access point|\bEAP\d|\bUAP\b|unifi ap|\bWAP\d|range extender|repeater|\bRE\d{3}\b|\bTL-WA\d|instant on|\bdeco\b`)},
	{"router", regexp.MustCompile(`(?i)router|gateway|modem|archer|fritz!box|\bRT-[A-Z]{1,2}\d|livebox|vodafone station|edgerouter|routeros|openwrt|luci|dd-wrt|\bAX\d{4}\b`)},
	{"printer", regexp.MustCompile(`(?i)printer|laserjet|officejet|deskjet|epson|brother|kyocera|lexmark|xerox|imagerunner|pixma`)},
	{"camera", regexp.MustCompile(`(?i)camera|ipcam|\bNVR\b|\bDVR\b|hikvision|dahua|reolink`)},
	{"nas", regexp.MustCompile(`(?i)synology|diskstation|qnap|truenas|freenas|unraid|openmediavault|readynas`)},
}

// bodyKinds are pages that say nothing in their title but are known by what's in them: every marker there.
var bodyKinds = []struct {
	kind    string
	markers []string
}{
	{"switch", []string{"logon.cgi", "logonInfo"}}, // TP-Link's Easy Smart switches (TL-SG105E, TL-SG108E…): a login page with no title
}

func bodyKind(b []byte) string {
	for _, k := range bodyKinds {
		if !slices.ContainsFunc(k.markers, func(m string) bool { return !bytes.Contains(b, []byte(m)) }) {
			return k.kind
		}
	}
	return ""
}

func pageKind(s string) string {
	for _, k := range pageKinds {
		if k.re.MatchString(s) {
			return k.kind
		}
	}
	return ""
}

var (
	titleRe   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	realmRe   = regexp.MustCompile(`(?i)realm="([^"]*)"`)
	refreshRe = regexp.MustCompile(`(?i)<meta[^>]+http-equiv=["']?refresh["']?[^>]+url=([^"'>\s]+)|(?:window\.|top\.|document\.)?location(?:\.href)?\s*=\s*["']([^"']+)["']`)
	webClient = &http.Client{
		Timeout: 4 * time.Second,
		// Devices' own pages have certificates they made themselves: only a title is read, nothing is sent.
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true, Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

// webPage reads a device's own web page, over http then https, and the page it sends on to (a redirect, a refresh, a
// script setting the location) on the same address: what kind it says it is and its title.
func webPage(ctx context.Context, ip string) (kind, title string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, scheme := range []string{"http", "https"} {
		u := scheme + "://" + ip + "/"
		for hop := 0; hop < 2 && u != ""; hop++ {
			k, t, next, ok := fetchPage(ctx, u)
			if !ok {
				break
			}
			title = cmpOr(title, t)
			if k != "" {
				return k, title
			}
			u = next
		}
		if title != "" {
			return "", title
		}
	}
	return "", title
}

// fetchPage reads one page: the kind it says (by its title, login realm and server, else what's in it), its title,
// and where it sends on to on the same address.
func fetchPage(ctx context.Context, u string) (kind, title, next string, ok bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "UniDash netmap")
	resp, err := webClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if m := titleRe.FindSubmatch(b); m != nil {
		title = strings.Join(strings.Fields(html.UnescapeString(string(m[1]))), " ")
		if r := []rune(title); len(r) > 80 {
			title = string(r[:80])
		}
	}
	realm := ""
	if m := realmRe.FindStringSubmatch(resp.Header.Get("WWW-Authenticate")); m != nil {
		realm = m[1]
		title = cmpOr(title, realm)
	}
	kind = cmpOr(pageKind(title+" "+realm+" "+resp.Header.Get("Server")), bodyKind(b))
	to := resp.Header.Get("Location")
	if to == "" {
		if m := refreshRe.FindSubmatch(b); m != nil {
			to = string(m[1]) + string(m[2])
		}
	}
	if to != "" {
		if base, err := url.Parse(u); err == nil {
			if n, err := base.Parse(to); err == nil && n.Hostname() == base.Hostname() && (n.Scheme == "http" || n.Scheme == "https") && n.String() != u {
				next = n.String()
			}
		}
	}
	return kind, title, next, true
}
