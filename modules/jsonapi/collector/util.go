package main

// The same in the prometheus, influxdb and jsonapi modules: reading numbers and times, the query action's range, and
// writing values for people.

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var numRe = regexp.MustCompile(`^-?(0|[1-9]\d*)(\.\d+)?([eE][-+]?\d+)?$`)

// number reads v as a finite number: JSON numbers, true and false as 1 and 0, and text that's plainly a number ("007"
// isn't, nor "NaN" or "+Inf").
func number(v any) (float64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case json.Number:
		return number(string(x))
	case string:
		x = strings.TrimSpace(x)
		if !numRe.MatchString(x) {
			return 0, false
		}
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil && !math.IsInf(f, 0)
	}
	return 0, false
}

var isoRe = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)(?:[Tt ](\d\d):(\d\d)(?::(\d\d)(?:[.,](\d+))?)?)?\s*([Zz]|[+-]\d\d(?::?\d\d)?)?$`)

// nanos reads a time as nanoseconds since 1970: seconds, milliseconds, microseconds or nanoseconds (told apart by
// size), or ISO 8601 text (UTC when it has no offset).
func nanos(v any) (int64, bool) {
	if _, isBool := v.(bool); !isBool {
		if n, ok := number(v); ok {
			a := math.Abs(n)
			switch {
			case a < 1e11:
				return int64(math.Round(n*1e6)) * 1e3, true // to the microsecond: all a float holds
			case a < 1e14:
				return int64(math.Round(n*1e3)) * 1e3, true
			case a < 1e17:
				return int64(math.Round(n)) * 1e3, true
			}
			if s, ok := v.(string); ok { // nanoseconds as text keep every digit
				if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
					return i, true
				}
			}
			return int64(n), true
		}
	}
	s, ok := v.(string)
	if !ok {
		return 0, false
	}
	m := isoRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	at := func(i int) int { n, _ := strconv.Atoi(m[i]); return n }
	t := time.Date(at(1), time.Month(at(2)), at(3), at(4), at(5), at(6), 0, time.UTC).Unix()
	if tz := m[8]; len(tz) > 1 { // +05, +05:30 or +0530
		h, _ := strconv.Atoi(tz[1:3])
		mins, _ := strconv.Atoi(strings.TrimPrefix(tz[3:], ":"))
		if off := int64(h*3600 + mins*60); tz[0] == '+' {
			t -= off
		} else {
			t += off
		}
	}
	frac := (m[7] + "000000000")[:9]
	f, _ := strconv.ParseInt(frac, 10, 64)
	return t*1e9 + f, true
}

// window is the query action's range and step in seconds, from ARG_FROM, ARG_TO and ARG_STEP: by default the last
// hour, in about 300 steps.
func window(now time.Time) (from, to, step float64, err error) {
	arg := func(key string) (float64, bool, error) {
		v := strings.TrimSpace(os.Getenv("ARG_" + strings.ToUpper(key)))
		if v == "" {
			return 0, false, nil
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return 0, false, errors.New(key + " must be a number of seconds")
		}
		return f, true, nil
	}
	var ok bool
	if to, ok, err = arg("to"); err != nil {
		return
	}
	if !ok || to == 0 {
		to = float64(now.UnixMilli()) / 1000
	}
	if from, ok, err = arg("from"); err != nil {
		return
	}
	if !ok {
		from = to - 3600
	}
	if from >= to {
		return 0, 0, 0, errors.New("from must be before to")
	}
	if step, _, err = arg("step"); err != nil {
		return
	}
	if step == 0 {
		step = max(1, math.Round((to-from)/300))
	}
	if (to-from)/step > 11000 {
		return 0, 0, 0, errors.New("that is over 11,000 steps: give a larger step")
	}
	return from, to, step, nil
}

// seconds writes seconds as Prometheus and Grafana write a step: 60, 0.5.
func seconds(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// show writes a value for people: numbers to about four significant digits, with thousands separated, and a unit
// after them (B is written as KB, MB, GB…); text as it is.
func show(v any, unit string) string {
	f, ok := v.(float64)
	if !ok {
		s, _ := v.(string)
		return s
	}
	if unit == "B" {
		for _, u := range []struct {
			n    float64
			name string
		}{{1 << 40, "TB"}, {1 << 30, "GB"}, {1 << 20, "MB"}, {1 << 10, "KB"}} {
			if math.Abs(f) >= u.n {
				return group(strconv.FormatFloat(f/u.n, 'f', 1, 64)) + " " + u.name
			}
		}
	}
	digits := 0
	if f != math.Trunc(f) && f != 0 {
		digits = min(4, max(0, 3-int(math.Floor(math.Log10(math.Abs(f))))))
	}
	s := strconv.FormatFloat(f, 'f', digits, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	s = group(s)
	switch {
	case unit == "":
		return s
	case strings.HasPrefix(unit, "%") || strings.HasPrefix(unit, "°"):
		return s + unit
	}
	return s + " " + unit
}

// group puts commas between thousands in a number written in digits.
func group(s string) string {
	sign, rest := "", s
	if strings.HasPrefix(s, "-") {
		sign, rest = "-", s[1:]
	}
	whole, frac, dot := strings.Cut(rest, ".")
	if len(whole) > 18 { // 1e21 and up: as Go writes it
		return s
	}
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if dot {
		return sign + b.String() + "." + frac
	}
	return sign + b.String()
}

// level is how a value stands against its query's thresholds: "plain" without any, else "good", "warn" or "bad".
// Higher is worse, unless bad is set below warn (like free space), as the dashboard's bars and gauges read them.
func level(v any, warn, bad *float64) string {
	f, ok := v.(float64)
	if !ok || warn == nil && bad == nil {
		return "plain"
	}
	up := !(warn != nil && bad != nil && *bad < *warn)
	past := func(t *float64) bool { return t != nil && (up && f >= *t || !up && f <= *t) }
	switch {
	case past(bad):
		return "bad"
	case past(warn):
		return "warn"
	}
	return "good"
}

// interval is SETTING_INTERVAL in whole seconds: 60 when it's empty, at least 5.
func interval(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 60, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, errors.New("Seconds between polls: give a whole number, like 60")
	}
	return min(max(n, 5), 86400), nil
}
