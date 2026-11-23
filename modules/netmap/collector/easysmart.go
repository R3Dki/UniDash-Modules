package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// easySmart reads a TP-Link Easy Smart switch (TL-SG105E, TL-SG108E, TL-SG116E…) through its web pages, with its
// login: its model and its ports' links and packet counters. These switches have no SNMP and no MAC address table,
// so the counters are all there is to find what's plugged in where (trace). They let 16 users in at once: logging in
// doesn't log anyone out.
type easySmart struct {
	base, user, pass string
	client           *http.Client
	in               bool
}

func newEasySmart(host, user, pass string) *easySmart {
	jar, _ := cookiejar.New(nil) // some firmware keeps the session in a cookie, others by address
	return &easySmart{base: "http://" + host, user: user, pass: pass, client: &http.Client{Timeout: 5 * time.Second, Jar: jar,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var (
	logonRe   = regexp.MustCompile(`logonInfo\s*=\s*new Array\(\s*(\d+)`)
	maxPortRe = regexp.MustCompile(`max_port_num\s*=\s*(\d+)`)
	hwRe      = regexp.MustCompile(`hardwareStr\s*:\s*\[\s*"([^"]*)"`)
	descrRe   = regexp.MustCompile(`descriStr\s*:\s*\[\s*"([^"]*)"`)
	logonErrs = map[string]string{"1": "the user name or the password is wrong", "2": "the user isn't allowed to log in",
		"3": "too many users are logged in", "4": "too many users are logged in", "5": "the session timed out"}
)

func (e *easySmart) get(ctx context.Context, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", e.base+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", path, resp.Status)
	}
	return string(b), err
}

func (e *easySmart) login(ctx context.Context) error {
	form := url.Values{"username": {e.user}, "password": {e.pass}, "cpassword": {""}, "logon": {"Login"}}
	req, err := http.NewRequestWithContext(ctx, "POST", e.base+"/logon.cgi", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if m := logonRe.FindSubmatch(b); m != nil && logonErrs[string(m[1])] != "" {
		return fmt.Errorf("logging in: %s", logonErrs[string(m[1])])
	}
	page, err := e.get(ctx, "/SystemInfoRpm.htm")
	if err != nil {
		return err
	}
	if strings.Contains(page, "logonInfo") {
		return fmt.Errorf("logging in: the switch didn't let it in (is it an Easy Smart switch?)")
	}
	e.in = true
	return nil
}

// page reads a page, logging in first, and again once when the session has ended.
func (e *easySmart) page(ctx context.Context, path string) (string, error) {
	if !e.in {
		if err := e.login(ctx); err != nil {
			return "", err
		}
	}
	p, err := e.get(ctx, path)
	if err == nil && strings.Contains(p, "logonInfo") {
		if err = e.login(ctx); err == nil {
			p, err = e.get(ctx, path)
		}
	}
	return p, err
}

// model is the switch's model, as its System Info page says.
func (e *easySmart) model(ctx context.Context) (string, error) {
	p, err := e.page(ctx, "/SystemInfoRpm.htm")
	if err != nil {
		return "", err
	}
	if m := hwRe.FindStringSubmatch(p); m != nil && m[1] != "" {
		w, _, _ := strings.Cut(strings.TrimSpace(m[1]), " ") // "TL-SG108E 4.0": the model and its hardware version
		return w, nil
	}
	if m := descrRe.FindStringSubmatch(p); m != nil {
		return strings.TrimSpace(m[1]), nil
	}
	return "", nil
}

// ports reads the Port Statistics page: each port's link and its good packets sent and received.
func (e *easySmart) ports(ctx context.Context) (map[string]portCount, error) {
	p, err := e.page(ctx, "/PortStatisticsRpm.htm")
	if err != nil {
		return nil, err
	}
	return parseEasyPorts(p)
}

// parseEasyPorts reads all_info's link_status (0 down, 2–3 10 Mb/s, 4–5 100 Mb/s, 6 1 Gb/s) and pkts (four a port:
// good and bad sent, good and bad received) for the first max_port_num ports.
func parseEasyPorts(p string) (map[string]portCount, error) {
	n := 0
	if m := maxPortRe.FindStringSubmatch(p); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	links, pkts := easyArray(p, "link_status"), easyArray(p, "pkts")
	if n <= 0 || n > 64 || len(links) < n || len(pkts) < 4*n {
		return nil, fmt.Errorf("the Port Statistics page isn't as expected: %d ports, %d links, %d counters", n, len(links), len(pkts))
	}
	speeds := map[uint64]int64{2: 10, 3: 10, 4: 100, 5: 100, 6: 1000}
	out := map[string]portCount{}
	for i := range n {
		out[fmt.Sprint("Port ", i+1)] = portCount{index: i + 1, tx: pkts[4*i], rx: pkts[4*i+2], bits: 32, up: links[i] != 0, speed: speeds[links[i]]}
	}
	return out, nil
}

func easyArray(p, name string) []uint64 {
	m := regexp.MustCompile(name + `\s*:\s*\[([^\]]*)\]`).FindStringSubmatch(p)
	if m == nil {
		return nil
	}
	var out []uint64
	for _, f := range strings.Split(m[1], ",") {
		if strings.TrimSpace(f) == "" {
			continue // a trailing comma
		}
		n, err := strconv.ParseUint(strings.TrimSpace(f), 10, 64)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func (e *easySmart) logout(ctx context.Context) {
	if e.in {
		e.get(ctx, "/Logout.htm")
		e.in = false
	}
}
