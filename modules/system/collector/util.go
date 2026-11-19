package main

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// obj is one JSON object of the message; set leaves out empty values, so missing hardware leaves its keys out.
type obj map[string]any

// list puts a list in, empty when there's none, so a widget can say there are none rather than show nothing.
func (o obj) list(k string, v []obj) {
	if v == nil {
		v = []obj{}
	}
	o[k] = v
}

func (o obj) set(k string, v any) {
	switch x := v.(type) {
	case string:
		if x = clean(x); x == "" {
			return
		}
		v = x
	case nil:
		return
	case obj:
		if len(x) == 0 {
			return
		}
	case []obj:
		if len(x) == 0 {
			return
		}
	case []string:
		if len(x) == 0 {
			return
		}
	}
	o[k] = v
}

func (o obj) clone() obj {
	c := make(obj, len(o)+8)
	for k, v := range o {
		c[k] = v
	}
	return c
}

// read returns a file's content, trimmed, or "" when it can't be read.
func read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

// num reads a file holding one integer.
func num(path string) (int64, bool) {
	n, err := strconv.ParseInt(read(path), 10, 64)
	return n, err == nil
}

func lines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func glob(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	sort.Strings(m)
	return m
}

// linkBase is the last part of a symlink's target: a device's driver, say.
func linkBase(path string) string {
	t, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	return filepath.Base(t)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func atoi(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func atof(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func round(x float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(x*p) / p
}

// scale divides a sysfs integer (millidegrees, microwatts) exactly, then rounds: 73850 m°C is 73.9 °C.
func scale(v int64, div float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(float64(v)*p/div) / p
}

// pct is part of whole as 0–100 with one decimal.
func pct(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return round(math.Max(0, math.Min(100, 100*part/whole)), 1)
}

// keyValues reads KEY=value lines (os-release, locale.conf, uevent), unquoting values.
func keyValues(path string) map[string]string {
	m := map[string]string{}
	for _, l := range lines(path) {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		} else {
			v = strings.Trim(v, `"'`)
		}
		m[strings.TrimSpace(k)] = v
	}
	return m
}

// junk is what firmware puts in fields its maker didn't fill.
var junk = map[string]bool{
	"to be filled by o.e.m.": true, "to be filled by oem": true, "default string": true, "not applicable": true,
	"not specified": true, "not available": true, "none": true, "n/a": true, "na": true, "o.e.m.": true, "oem": true,
	"system product name": true, "system manufacturer": true, "system version": true, "system serial number": true,
	"base board serial number": true, "chassis serial number": true, "unknown": true, "invalid": true,
	"0123456789": true, "123456789": true, "type1productconfigid": true, "0": true, "00000000": true,
	"03000200-0400-0500-0006-000700080009": true, "00000000-0000-0000-0000-000000000000": true,
}

// clean trims a text value, drops control characters, firmware placeholders and anything past 128 bytes.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == 0xfffd {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if junk[strings.ToLower(s)] {
		return ""
	}
	if len(s) > 128 {
		s = strings.ToValidUTF8(s[:128], "")
	}
	return s
}

// command runs an optional program: "" when it's missing, fails or takes longer than the timeout.
func command(ctx context.Context, timeout time.Duration, name string, args ...string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(bytes.TrimSpace(out))
}
