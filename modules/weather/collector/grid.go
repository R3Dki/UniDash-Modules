package main

// The weather map: a grid of the weather over the area the map widget shows (the region around the place, or the
// whole world), for the coming hours, from Open-Meteo's forecast and marine APIs. Every grid point counts as one of
// Open-Meteo's 10,000 free calls a day, so it's off unless the map setting asks for it, it's fetched every few hours
// at most (the hours ahead keep it current in between), and after the first time waves are asked for at sea only.
// When an update fails it keeps the last map, says so, and tries again later, waiting longer each time.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	marineURL = "https://marine-api.open-meteo.com/v1/marine"
	mapFile   = "map.json"
	mapHours  = 12               // hours ahead the message has, for the map's time slider
	mapBatch  = 100              // locations per request, to keep its URL short
	mapRetry  = 15 * time.Minute // the wait after a failed update, doubling each time up to the hours between updates
)

// gridVars and waveVars are what the map asks for, by the message's names.
var (
	gridVars = [][2]string{{"temperature_2m", "temp"}, {"precipitation", "precip"}, {"cloud_cover", "clouds"},
		{"pressure_msl", "pressure"}, {"wind_speed_10m", "wind"}, {"wind_direction_10m", "windDir"}}
	waveVars = [][2]string{{"wave_height", "wave"}, {"wave_direction", "waveDir"}, {"wave_period", "wavePeriod"}}
)

// mapConfig is the map's settings.
type mapConfig struct {
	area   string // "" (off), "region" or "world"
	points int    // about how many grid points
	every  time.Duration
}

func mapSettings(env func(string) string) mapConfig {
	get := func(k string) string { return strings.TrimSpace(env("SETTING_" + k)) }
	var c mapConfig
	if a := strings.ToLower(get("MAP")); a == "region" || a == "world" {
		c.area = a
	}
	points, every := 60.0, 1.0 // a region: fine enough at 60, and as fresh as the hourly models
	if c.area == "world" {
		points, every = 500, 6 // cells about 11° wide, as fresh as the global models (every 6 hours), ~4,000 calls a day
	}
	c.points, c.every = int(number(get("MAP_POINTS"), points, 4, 1000)), time.Duration(number(get("MAP_EVERY"), every, 1, 24))*time.Hour
	return c
}

// grid is the last map fetched, kept in $UNIDASH_STATE for after a restart.
type grid struct {
	cfg       mapConfig
	marineURL string
	err       error                   // why the last update failed; nil once one works
	fails     int                     // updates failed in a row
	retry     time.Time               // after a failure, the next update not before then
	Key       string                  `json:"key"` // the request it answers; one for other settings isn't shown
	Lat       []float64               `json:"lat"` // rows, north to south
	Lon       []float64               `json:"lon"` // columns, west to east
	Times     []int64                 `json:"times"`
	Vals      map[string][][]*float64 `json:"vals"` // by the message's name, then hour, then point, row by row
	Sea       []bool                  `json:"sea"`  // the points with waves; nil until the first answer says
	Fetched   int64                   `json:"fetched"`
}

func newGrid(cfg mapConfig) *grid { return &grid{cfg: cfg, marineURL: marineURL} }

// layout is the grid over the area: rows from north to south and columns from west to east, about n points, in
// steps about as long on the ground both ways. A region is 16° of latitude tall and half again as wide; the world
// goes from 84°N to 60°S, as the map shows it, its columns all the way round.
func layout(area string, n int, p place) (lats, lons []float64) {
	h, w, lat0, aspect := 16.0, 360.0, p.Lat, 1.5
	if area == "world" {
		h, lat0, aspect = 144, 12, 2.2
	} else {
		lat0 = min(max(lat0, -90+h/2), 90-h/2)
		w = min(360, h*aspect/math.Cos(lat0*math.Pi/180))
	}
	ny := max(2, int(math.Round(math.Sqrt(float64(n)/aspect))))
	nx := max(2, int(math.Round(float64(n)/float64(ny))))
	round := func(f float64) float64 { return math.Round(f*100) / 100 }
	for i := range ny {
		lats = append(lats, round(lat0+h/2-h*float64(i)/float64(ny-1)))
	}
	for j := range nx {
		lon := p.Lon - w/2 + w*float64(j)/float64(nx-1)
		if w >= 360 {
			lon = -180 + 360*float64(j)/float64(nx) // once round, without the same meridian twice
		}
		lons = append(lons, round(math.Mod(lon+540, 360)-180))
	}
	return lats, lons
}

// gridQuery asks for the coming hours at the points, the weather's or the waves', in the module's units, its times in
// UTC like every point's.
func (c config) gridQuery(waves bool, hours int, lats, lons []float64) url.Values {
	vars := gridVars
	if waves {
		vars = waveVars
	}
	names := make([]string, len(vars))
	for i, v := range vars {
		names[i] = v[0]
	}
	la, lo := make([]string, len(lats)), make([]string, len(lons))
	for i := range lats {
		la[i], lo[i] = ftoa(lats[i]), ftoa(lons[i])
	}
	q := url.Values{"latitude": {strings.Join(la, ",")}, "longitude": {strings.Join(lo, ",")}, "hourly": {strings.Join(names, ",")},
		"forecast_hours": {strconv.Itoa(hours)}, "timeformat": {"unixtime"}}
	if waves {
		if c.fahrenheit {
			q.Set("length_unit", "imperial")
		}
		return q
	}
	q.Set("wind_speed_unit", windUnits[c.wind][0])
	if c.fahrenheit {
		q.Set("temperature_unit", "fahrenheit")
		q.Set("precipitation_unit", "inch")
	}
	return q
}

// hourly is one point's answer.
type hourly struct {
	Hourly map[string][]*float64 `json:"hourly"`
}

// fetch asks base for hours at the points, a batch at a time: each point's answer, in the order asked.
func fetch(ctx context.Context, a api, base string, c config, waves bool, hours int, lats, lons []float64) ([]hourly, error) {
	var out []hourly
	for i := 0; i < len(lats); i += mapBatch {
		j := min(i+mapBatch, len(lats))
		var raw json.RawMessage
		if err := a.get(ctx, base, c.gridQuery(waves, hours, lats[i:j], lons[i:j]), &raw); err != nil {
			return nil, err
		}
		var list []hourly
		if j-i == 1 { // one point's answer is an object, more points' a list
			list = make([]hourly, 1)
			err := json.Unmarshal(raw, &list[0])
			if err != nil {
				return nil, fmt.Errorf("can't read Open-Meteo's answer: %w", err)
			}
		} else if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("can't read Open-Meteo's answer: %w", err)
		}
		if len(list) != j-i {
			return nil, fmt.Errorf("Open-Meteo answered for %d of %d places", len(list), j-i)
		}
		out = append(out, list...)
	}
	return out, nil
}

// update fetches the map when it's due: never yet, its hours are up, or the settings changed. It keeps the last one
// when it can't, and tries again after mapRetry, then twice as long each time, up to the hours between updates.
func (g *grid) update(ctx context.Context, a api, c config, p place, now time.Time, dir string) (err error) {
	lats, lons := layout(g.cfg.area, g.cfg.points, p)
	temp, wind, rain := c.units()
	key := fmt.Sprint(g.cfg.area, lats, lons, temp, wind, rain)
	if g.Key == "" && dir != "" { // after a restart: the last map, if it's for these settings
		var s grid
		if b, err := os.ReadFile(filepath.Join(dir, mapFile)); err == nil && json.Unmarshal(b, &s) == nil && s.Key == key {
			g.Key, g.Lat, g.Lon, g.Times, g.Vals, g.Sea, g.Fetched = s.Key, s.Lat, s.Lon, s.Times, s.Vals, s.Sea, s.Fetched
		}
	}
	if g.Key == key && now.Sub(time.Unix(g.Fetched, 0)) < g.cfg.every || now.Before(g.retry) {
		return nil
	}
	defer func() {
		if g.err = err; err == nil {
			g.fails, g.retry = 0, time.Time{}
		} else {
			g.fails++
			g.retry = now.Add(min(g.cfg.every, mapRetry<<min(g.fails-1, 8)))
		}
	}()
	// Enough hours that the message has mapHours ahead until the next update: more hours cost no more calls.
	hours := mapHours + 1 + int(g.cfg.every/time.Hour)
	if g.Key != key {
		g.Sea = nil
	}
	var la, lo []float64 // every point, row by row
	for _, y := range lats {
		for _, x := range lons {
			la, lo = append(la, y), append(lo, x)
		}
	}
	got, err := fetch(ctx, a, a.forecastURL, c, false, hours, la, lo)
	if err != nil {
		return err
	}
	times := got[0].Hourly["time"]
	if len(times) == 0 {
		return errors.New("Open-Meteo sent no hours for the map")
	}
	vals := map[string][][]*float64{}
	put := func(name string, pt, n int, list []*float64) {
		if vals[name] == nil {
			vals[name] = make([][]*float64, len(times))
			for h := range vals[name] {
				vals[name][h] = make([]*float64, n)
			}
		}
		for h := range times {
			if h < len(list) {
				vals[name][h][pt] = list[h]
			}
		}
	}
	for i, r := range got {
		for _, v := range gridVars {
			put(v[1], i, len(la), r.Hourly[v[0]])
		}
	}
	// Waves: at every point the first time, then only where there were some, as land has none.
	var sla, slo []float64
	var at []int
	for i := range la {
		if g.Sea == nil || i < len(g.Sea) && g.Sea[i] {
			sla, slo, at = append(sla, la[i]), append(slo, lo[i]), append(at, i)
		}
	}
	sea := make([]bool, len(la))
	if len(at) > 0 {
		waves, err := fetch(ctx, a, g.marineURL, c, true, hours, sla, slo)
		if err != nil {
			return err
		}
		for k, r := range waves {
			for _, v := range waveVars {
				put(v[1], at[k], len(la), r.Hourly[v[0]])
			}
			for _, x := range r.Hourly["wave_height"] {
				sea[at[k]] = sea[at[k]] || x != nil
			}
		}
	}
	g.Key, g.Lat, g.Lon, g.Vals, g.Sea, g.Fetched = key, lats, lons, vals, sea, now.Unix()
	g.Times = make([]int64, len(times))
	for i, t := range times {
		if t != nil {
			g.Times[i] = int64(*t)
		}
	}
	if dir != "" {
		b, _ := json.Marshal(g)
		tmp := filepath.Join(dir, mapFile+".new")
		if os.WriteFile(tmp, b, 0o600) == nil {
			os.Rename(tmp, filepath.Join(dir, mapFile))
		}
	}
	return nil
}

// message is the map as the widget reads it, mapHours ahead from the hour under way, with stale when the last update
// failed; nil when it's off, or there's none (or its hours are up) and nothing failed, else only why: failed.
// Everything in it but the grid's lists is an object, so the map element never reads it as countries' values.
func (g *grid) message(now time.Time, c config, p place) obj {
	if g == nil || g.cfg.area == "" {
		return nil
	}
	i := 0
	for i < len(g.Times) && g.Times[i]+3600 <= now.Unix() {
		i++
	}
	if i == len(g.Times) {
		if g.err != nil {
			return obj{"failed": obj{"error": g.err.Error()}}
		}
		return nil
	}
	j := min(i+mapHours+1, len(g.Times))
	temp, wind, rain := c.units()
	length := "m"
	if c.fahrenheit {
		length = "ft"
	}
	m := obj{"lat": g.Lat, "lon": g.Lon, "times": g.Times[i:j], "place": obj{"name": p.Name, "lat": p.Lat, "lon": p.Lon},
		"units": obj{"temp": temp, "precip": rain, "clouds": "%", "pressure": "hPa", "wind": wind, "windDir": "°",
			"wave": length, "waveDir": "°", "wavePeriod": "s"}}
	for k, hours := range g.Vals {
		m[k] = hours[i:j]
	}
	if g.err != nil {
		m["stale"] = obj{"error": g.err.Error(), "age": now.Unix() - g.Fetched}
	}
	return m
}

// updateMap fetches the map when it's due, without holding up the rest: a failure is said, and tried again at the
// next update.
func (c *collector) updateMap(ctx context.Context) {
	if c.grid == nil || c.grid.cfg.area == "" || c.place == nil {
		return
	}
	if err := c.grid.update(ctx, c.api, c.cfg, *c.place, c.now(), c.dir); err != nil && c.errs != nil {
		fmt.Fprintln(c.errs, "weather map:", err)
	}
}

// withMap is a message with the map in it, when there's one.
func (c *collector) withMap(m obj) obj {
	if g := c.grid.message(c.now(), c.cfg, *c.place); g != nil {
		m["map"] = g
	}
	return m
}
