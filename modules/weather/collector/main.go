// Command collector prints the weather now and the forecast for each of the weather module's places, from the
// source its settings pick, as one JSON line, and again every 15 minutes. When a place's forecast can't be had it
// prints the last one it had, saying how old it is, and asks again sooner. It keeps those forecasts in
// $UNIDASH_STATE for after a restart. "collector geocode" finds places by name, for the places' form.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	stateFile  = "forecast.json"
	firstRetry = 30 * time.Second // after a failure; it doubles up to the time between updates
	tries      = 3                // without any forecast to show, it gives up after these and says why
)

func main() {
	runtime.GOMAXPROCS(1) // a request every few minutes: fewer threads, less memory
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if len(os.Args) > 1 {
		os.Exit(action(ctx, os.Args[1], newAPI(), os.Getenv, os.Stdout))
	}
	cfg, err := settings(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	c := newCollector(cfg, newAPI(), os.Getenv("UNIDASH_STATE"), os.Stdout)
	c.errs = os.Stderr
	if c.own = newOwnAPI(os.Getenv); c.own == nil && !cfg.old.set() {
		fmt.Fprintln(os.Stderr, "run by hand, it needs a city, or a latitude and longitude: SETTING_CITY, or SETTING_LAT and SETTING_LON")
		os.Exit(1)
	}
	c.grid = newGrid(mapSettings(os.Getenv))
	if c.run(ctx) != nil {
		os.Exit(1) // it said why
	}
}

// action runs one of the module's actions: geocode, which finds the places named like ARG_Q, for the places' form.
func action(ctx context.Context, name string, a api, env func(string) string, w io.Writer) int {
	fail := func(err error) int {
		b, _ := json.Marshal(obj{"error": err.Error()})
		fmt.Fprintln(w, string(b))
		return 1
	}
	if name != "geocode" {
		return fail(fmt.Errorf("no action %q", name))
	}
	q := strings.TrimSpace(env("ARG_Q"))
	if q == "" {
		return fail(errors.New("type a place to look for, like Berlin or 10115, DE"))
	}
	found, err := a.search(ctx, q, 10, true)
	if err != nil {
		return fail(err)
	}
	b, _ := json.Marshal(append([]place{}, found...))
	fmt.Fprintln(w, string(b))
	return 0
}

// config is the module's settings.
type config struct {
	source      *source
	key         string   // the source's API key
	old         oldPlace // the settings before places, moved into them
	fahrenheit  bool     // and rain in inches
	wind        string   // km/h, m/s, mph or knots
	every       time.Duration
	hours, days int
}

func settings(env func(string) string) (config, error) {
	get := func(k string) string { return strings.TrimSpace(env("SETTING_" + k)) }
	c := config{source: sourceNamed(get("SOURCE")), key: get("KEY"), old: oldPlace{get("CITY"), get("LAT"), get("LON")},
		fahrenheit: strings.EqualFold(get("UNITS"), "fahrenheit"), wind: "km/h",
		every: time.Duration(number(get("EVERY"), 15, 5, 1440) * float64(time.Minute)),
		hours: int(number(get("HOURS"), 24, 1, 384)), days: int(number(get("DAYS"), 7, 1, 16))}
	if _, ok := windUnits[get("WIND")]; ok {
		c.wind = get("WIND")
	}
	switch {
	case c.source == nil:
		names := make([]string, len(sources))
		for i, s := range sources {
			names[i] = s.name
		}
		return c, fmt.Errorf("the source %q isn't one of %s", get("SOURCE"), strings.Join(names, ", "))
	case c.source.key && c.key == "":
		return c, fmt.Errorf("%s needs an API key: give it in the source's settings", c.source.name)
	}
	return c, nil
}

// number is a setting's number, the default when it's empty or junk, kept between lo and hi.
func number(s string, def, lo, hi float64) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return def
	}
	return min(max(f, lo), hi)
}

// windUnits are Open-Meteo's names of the wind setting's units, and how the widgets write them.
var windUnits = map[string][2]string{"km/h": {"kmh", "km/h"}, "m/s": {"ms", "m/s"}, "mph": {"mph", "mph"}, "knots": {"kn", "kn"}}

// units are how the widgets write temperatures, wind and rain.
func (c config) units() (temp, wind, rain string) {
	if c.fahrenheit {
		return "°F", windUnits[c.wind][1], "in"
	}
	return "°C", windUnits[c.wind][1], "mm"
}

// forecastDays is how many days to ask for, up to most: enough for the hours too, as today has begun already.
func (c config) forecastDays(most int) int { return min(max(c.days, 1+(c.hours+23)/24), most) }

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

type collector struct {
	cfg   config
	api   api
	own   *ownAPI // UniDash's API, for the places; nil when it runs by hand, with the old settings' place
	dir   string  // $UNIDASH_STATE, or "" for nowhere
	out   io.Writer
	errs  io.Writer // each failure, so the error UniDash shows when it gives up says what happened before; nil for none
	now   func() time.Time
	spots []*spot              // the places, in their order, with what it has of their forecasts
	saved map[string]savedSpot // the forecasts kept in $UNIDASH_STATE, by their spots' keys
	note  string               // what's wrong with the places as a whole: there are none, they can't be read
	stuck string               // why the old settings' place can't move into the places, when trying again can't help
	place *place               // the first place, which the weather map is around (grid.go); nil while there's none
	grid  *grid                // the weather map (grid.go); nil or its area "" when it's off
}

// spot is a place and what the collector has of its forecast.
type spot struct {
	place
	bad      error     // why the place can't be asked for, as its row is
	key      string    // what the forecast answers: the source, place and settings; one for others isn't shown
	last     *forecast // nil until it has one
	fetched  time.Time
	err      error     // why the last update failed, nil after one that didn't
	fails    int       // updates failed in a row
	due      time.Time // when to ask again
	expires  time.Time // not before this, as the source said (MET Norway)
	modified string    // the forecast's Last-Modified, to ask whether there's a newer one (MET Norway)
	zone     string    // the place's time zone when it has none of its own, for a source without one (MET Norway)
	fresh    bool      // the last update got the weather now, for the history
}

func newCollector(cfg config, a api, dir string, out io.Writer) *collector {
	return &collector{cfg: cfg, api: a, dir: dir, out: out, now: time.Now}
}

// run prints the forecasts now and after each update, until ctx ends, reading the places again whenever they
// change. It gives up when no place has anything to show after a few tries, or asking again can't help.
func (c *collector) run(ctx context.Context) error {
	changed := make(chan struct{}, 1)
	if c.own != nil {
		go c.own.follow(ctx, func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		})
	}
	c.restore()
	c.places(ctx)
	for {
		if err := c.update(ctx); err != nil || ctx.Err() != nil {
			return err
		}
		if !c.print() {
			return nil // UniDash went away
		}
		t := time.NewTimer(c.wait())
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-changed:
			t.Stop()
			if !sleep(ctx, 500*time.Millisecond) { // a few changes in a row (a batch, the first connect) make one
				return nil
			}
		case <-t.C:
		}
		c.places(ctx) // also when the stream is down, a change is read by the next update
	}
}

// places reads the places, moving the old settings' place into them first, and keeps what it has of each place
// that's still there. Without UniDash's API (run by hand), the old settings' place is the one.
func (c *collector) places(ctx context.Context) {
	var rows []map[string]any
	var err error
	c.note = ""
	switch {
	case c.own != nil:
		if rows, err = c.own.rows(ctx); err == nil && c.cfg.old.set() && c.stuck == "" {
			if err := c.own.move(ctx, c.api, c.cfg.old, rows); err != nil {
				// A setting it can't move stays, so nothing is lost; it says why, and tries again at the next update
				// unless that can't help.
				c.note = fmt.Sprintf("The place of the settings (%s) can't move into the places: %v", strings.Join(c.cfg.old.keys(), ", "), err)
				if errors.As(err, new(permanent)) {
					c.stuck = c.note
				}
			} else {
				c.cfg.old = oldPlace{}
				rows, err = c.own.rows(ctx)
			}
		}
		if err != nil {
			if len(c.spots) == 0 {
				c.note = "Can't read the places: " + err.Error()
			}
			return
		}
		c.note = cmp.Or(c.note, c.stuck)
	case c.cfg.old.set():
		var row map[string]any
		if row, err = c.cfg.old.row(ctx, c.api); err != nil {
			c.note = "Can't find the place of the settings: " + err.Error()
			return
		}
		rows = []map[string]any{row}
	}
	had := map[string]*spot{}
	for _, s := range c.spots {
		had[s.ID] = s
	}
	c.spots, c.place = nil, nil
	for _, r := range rows {
		p, bad := placeOf(r)
		s := &spot{place: p, bad: bad, key: c.keyOf(p)}
		if h := had[p.ID]; h != nil && h.key == s.key && h.bad == nil && bad == nil {
			h.place, s = p, h // a new name only: what it has stays
		} else if k, ok := c.saved[s.key]; ok && bad == nil {
			s.last, s.fetched, s.modified = k.Forecast, time.Unix(k.Fetched, 0), k.Modified
			if k.Expires != 0 {
				s.expires = time.Unix(k.Expires, 0)
			}
		}
		c.spots = append(c.spots, s)
		if bad == nil && c.place == nil {
			c.place = &s.place
		}
	}
	if len(rows) == 0 && c.note == "" {
		c.note = "No places yet: add one with New place"
	}
}

// keyOf is what a place's forecast answers: one kept for another source, place or settings isn't shown.
func (c *collector) keyOf(p place) string {
	return fmt.Sprint(c.cfg.source.name, p.Lat, p.Lon, p.TZ, c.cfg.fahrenheit, c.cfg.wind, c.cfg.hours, c.cfg.days)
}

// update asks for the forecast of each place that's due, one after another, then runs what else each update
// fetches (the weather map, grid.go). It says why it gives up: places were asked for and none has anything to
// show, and asking again soon can't help or it tried enough.
func (c *collector) update(ctx context.Context) error {
	var asked []*spot
	for _, s := range c.spots {
		if s.bad != nil || s.due.After(c.now()) {
			continue
		}
		c.fetch(ctx, s)
		if ctx.Err() != nil {
			return nil
		}
		asked = append(asked, s)
	}
	c.updateMap(ctx)
	if len(asked) > 0 {
		c.save()
		c.api.client.CloseIdleConnections() // the next request is minutes away: give back what the connection holds
		debug.FreeOSMemory()
	}
	for _, s := range c.spots {
		if s.last != nil || s.bad == nil && s.err == nil {
			return nil
		}
	}
	for _, s := range asked {
		if !errors.As(s.err, new(permanent)) && s.fails < tries {
			return nil
		}
	}
	if len(asked) > 0 {
		return asked[0].err
	}
	return nil
}

// fetch asks for a place's forecast: not before the source said (it keeps the one it has until then), and after a
// failure again soon, sooner the first times, unless asking again can't help.
func (c *collector) fetch(ctx context.Context, s *spot) {
	now := c.now()
	if s.last != nil && now.Before(s.expires) {
		s.due = s.expires
		return
	}
	f, err := c.cfg.source.fetch(ctx, c.api, c.cfg, s)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.err, s.fails = err, s.fails+1
		if c.errs != nil {
			fmt.Fprintf(c.errs, "%s: %v\n", s.Name, err)
		}
		wait := c.cfg.every
		if !errors.As(err, new(permanent)) {
			wait = min(firstRetry<<min(s.fails-1, 10), c.cfg.every)
		}
		s.due = now.Add(wait)
		return
	}
	if f != nil {
		s.last = f
	} // else it hasn't changed, and is current
	s.fetched, s.err, s.fails, s.fresh = now, nil, 0, true
	s.due = now.Add(c.cfg.every)
	if s.expires.After(s.due) {
		s.due = s.expires
	}
}

// wait is how long until a place is due; while there are none, a minute, to try moving the old settings again.
func (c *collector) wait() time.Duration {
	next := c.now().Add(c.cfg.every)
	if len(c.spots) == 0 {
		next = c.now().Add(min(c.cfg.every, time.Minute))
	}
	for _, s := range c.spots {
		if s.bad == nil && s.due.Before(next) {
			next = s.due
		}
	}
	return max(time.Second, next.Sub(c.now()))
}

// print writes the message, with the weather map when it has one; false when UniDash went away.
func (c *collector) print() bool {
	m := c.message(c.now())
	if c.place != nil {
		m = c.withMap(m)
	}
	b, _ := json.Marshal(m)
	for _, s := range c.spots {
		s.fresh = false
	}
	_, err := c.out.Write(append(b, '\n'))
	return err == nil
}

// savedSpot is a forecast kept in $UNIDASH_STATE, to show after a restart while it can't be had, and to know when
// the source said to ask again.
type savedSpot struct {
	Fetched  int64     `json:"fetched"`
	Expires  int64     `json:"expires,omitempty"`
	Modified string    `json:"modified,omitempty"`
	Forecast *forecast `json:"forecast"`
}

func (c *collector) restore() {
	if c.dir == "" {
		return
	}
	if b, err := os.ReadFile(filepath.Join(c.dir, stateFile)); err == nil {
		json.Unmarshal(b, &c.saved) // the version before kept one forecast in another shape: it's not read
	}
}

// save writes the forecasts, through a new file so a crash can't leave half of it. Not being able to is no reason
// to stop: it only matters after a restart.
func (c *collector) save() {
	if c.dir == "" {
		return
	}
	c.saved = map[string]savedSpot{}
	for _, s := range c.spots {
		if s.last != nil {
			k := savedSpot{Fetched: s.fetched.Unix(), Modified: s.modified, Forecast: s.last}
			if !s.expires.IsZero() {
				k.Expires = s.expires.Unix()
			}
			c.saved[s.key] = k
		}
	}
	b, _ := json.Marshal(c.saved)
	tmp := filepath.Join(c.dir, stateFile+".new")
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, filepath.Join(c.dir, stateFile))
	}
}

// sleep waits, and says false when it's time to stop.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
