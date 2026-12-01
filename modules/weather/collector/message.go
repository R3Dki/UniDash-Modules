package main

// The message the widgets draw: each place's last forecast as of now, under at.<id> (the hours and days gone are
// left out, so an old forecast still starts at the present); the places, for the widgets' choice of one; and the
// weather now of each place this update got, for the history.

import (
	"math"
	"time"
)

// obj is one JSON object of the message.
type obj map[string]any

// num sets a value the source gave, leaving out one it hasn't.
func (o obj) num(k string, v *float64) {
	if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
		o[k] = *v
	}
}

// sky sets the weather code, its words and its symbol, by day or at night.
func (o obj) sky(code *float64, day bool) {
	if code == nil {
		return
	}
	n := int(*code)
	o["code"] = n
	if w, ok := words[n]; ok {
		if day && n <= 1 {
			w = [...]string{"Sunny", "Mostly sunny"}[n]
		}
		o["sky"], o["symbol"] = w, symbol(n, day)
	}
}

func at(list []*float64, i int) *float64 {
	if i < len(list) {
		return list[i]
	}
	return nil
}

// historyKeys are the weather now's keys the history keeps.
var historyKeys = []string{"temp", "feels", "humidity", "dew", "wind", "gusts", "windDir", "pressure", "precip", "clouds", "uv", "code", "isDay"}

func (c *collector) message(now time.Time) obj {
	temp, wind, rain := c.cfg.units()
	places, byID, fresh := []obj{}, obj{}, []obj{}
	for _, s := range c.spots {
		b := c.block(s, now)
		byID[s.ID] = b
		places = append(places, obj{"id": s.ID, "name": s.Name})
		if s.fresh && s.last != nil {
			row := obj{"id": s.ID, "place": s.Name}
			for _, k := range historyKeys {
				if x, ok := b[k]; ok {
					row[k] = x
				}
			}
			fresh = append(fresh, row)
		}
	}
	m := obj{"source": c.cfg.source.name, "unit": temp, "windUnit": wind, "rainUnit": rain, "places": places, "at": byID, "now": fresh}
	if c.note != "" {
		m["note"] = c.note
	}
	return m
}

// block is what the widgets show of a place: its forecast as of now, and why it's old (stale) or missing (failed).
func (c *collector) block(s *spot, now time.Time) obj {
	m := obj{"place": s.Name, "lat": s.Lat, "lon": s.Lon}
	failed := s.bad
	if failed == nil {
		failed = s.err
	}
	if failed != nil {
		m["error"] = failed.Error()
	}
	if s.last == nil {
		if failed != nil {
			m["failed"] = true
		}
		return m
	}
	f, loc := s.last, s.last.location()
	m["updated"], m["age"] = s.fetched.Unix(), max(0, int64(now.Sub(s.fetched)/time.Second))
	if failed != nil {
		m["stale"] = true
	}
	if f.Timezone != "" {
		m["timezone"] = f.Timezone
	}
	m.num("elevation", f.Elevation)
	cur := f.now(now.Unix())
	m.num("temp", cur.Temp)
	m.num("feels", cur.Feels)
	m.num("humidity", cur.Humidity)
	m.num("dew", cur.Dew)
	m.num("precip", cur.Precip)
	m.num("clouds", cur.Clouds)
	m.num("pressure", cur.Pressure)
	m.num("wind", cur.Wind)
	m.num("gusts", cur.Gusts)
	m.num("uv", cur.UV)
	if cur.WindDir != nil {
		m["windDir"], m["windFrom"] = *cur.WindDir, compass(*cur.WindDir)
	}
	day := cur.IsDay == nil || *cur.IsDay != 0
	if cur.IsDay != nil {
		m["isDay"] = day
	}
	m.sky(cur.Code, day)
	m["hours"], m["days"] = hours(f, now, loc, c.cfg.hours), days(f, now, loc, c.cfg.days)
	return m
}

// location is the forecast's time zone; without the time zone database, or a name, its offset.
func (f *forecast) location() *time.Location {
	if l, err := time.LoadLocation(f.Timezone); err == nil && f.Timezone != "" {
		return l
	}
	return time.FixedZone(f.Abbr, f.Offset)
}

// hours are the coming hours, from the one under way ("Now").
func hours(f *forecast, now time.Time, loc *time.Location, n int) []obj {
	h, out := f.Hourly, []obj{}
	for i, t := range h.Time {
		if t+3600 <= now.Unix() {
			continue
		}
		if len(out) == n {
			break
		}
		o := obj{"time": time.Unix(t, 0).In(loc).Format("15:04"), "t": t}
		if t <= now.Unix() {
			o["time"] = "Now"
		}
		o.num("temp", at(h.Temp, i))
		o.num("feels", at(h.Feels, i))
		o.num("chance", at(h.Chance, i))
		o.num("precip", at(h.Precip, i))
		o.num("wind", at(h.Wind, i))
		isDay := at(h.IsDay, i)
		o.sky(at(h.Code, i), isDay == nil || *isDay != 0)
		out = append(out, o)
	}
	return out
}

// days are the coming days, from today.
func days(f *forecast, now time.Time, loc *time.Location, n int) []obj {
	d, out := f.Daily, []obj{}
	today := now.In(loc).Format(time.DateOnly)
	for i, t := range d.Time {
		date := time.Unix(t+12*3600, 0).In(loc) // its noon: midnight is a day off where only the offset is known
		if date.Format(time.DateOnly) < today {
			continue
		}
		if len(out) == n {
			break
		}
		o := obj{"day": date.Format("Mon"), "date": date.Format(time.DateOnly)}
		if o["date"] == today {
			o["day"] = "Today"
		}
		o.num("high", at(d.High, i))
		o.num("low", at(d.Low, i))
		o.num("chance", at(d.Chance, i))
		o.num("precip", at(d.Precip, i))
		o.num("wind", at(d.Wind, i))
		o.num("uv", at(d.UV, i))
		o.num("daylight", at(d.Daylight, i))
		rise, set := at(d.Sunrise, i), at(d.Sunset, i)
		if _, ok := o["daylight"]; !ok && rise != nil && set != nil && *set > *rise {
			o["daylight"] = *set - *rise
		}
		for k, v := range map[string]*float64{"sunrise": rise, "sunset": set} {
			if v != nil {
				o[k] = time.Unix(int64(*v), 0).In(loc).Format("15:04")
			}
		}
		o.sky(at(d.Code, i), true)
		out = append(out, o)
	}
	return out
}

// compass is where the wind comes from: N, NE, E…
func compass(deg float64) string {
	return [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}[int(math.Mod(math.Round(deg/45)+8, 8))]
}

// words are the WMO weather codes, in words: those Open-Meteo gives, and the others' sources map to.
var words = map[int]string{
	0: "Clear", 1: "Mostly clear", 2: "Partly cloudy", 3: "Overcast", 4: "Smoke", 5: "Haze", 6: "Dust", 10: "Mist",
	45: "Fog", 48: "Freezing fog",
	51: "Light drizzle", 53: "Drizzle", 55: "Heavy drizzle", 56: "Light freezing drizzle", 57: "Freezing drizzle",
	61: "Light rain", 63: "Rain", 65: "Heavy rain", 66: "Light freezing rain", 67: "Freezing rain", 68: "Light sleet", 69: "Sleet",
	71: "Light snow", 73: "Snow", 75: "Heavy snow", 77: "Snow grains", 79: "Ice pellets",
	80: "Light showers", 81: "Showers", 82: "Heavy showers", 83: "Light sleet showers", 84: "Sleet showers",
	85: "Snow showers", 86: "Heavy snow showers",
	95: "Thunderstorm", 96: "Thunderstorm with hail", 99: "Thunderstorm with heavy hail",
}

// symbol is a weather code as a symbol, by day or at night.
func symbol(code int, day bool) string {
	pick := func(d, n string) string {
		if day {
			return d
		}
		return n
	}
	switch {
	case code == 0:
		return pick("☀️", "🌙")
	case code == 1:
		return pick("🌤️", "🌙")
	case code == 2:
		return pick("⛅", "☁️")
	case code == 3:
		return "☁️"
	case code <= 48:
		return "🌫️"
	case code <= 57, code >= 80 && code <= 82:
		return pick("🌦️", "🌧️")
	case code <= 67:
		return "🌧️"
	case code <= 86:
		return "🌨️"
	}
	return "⛈️"
}
