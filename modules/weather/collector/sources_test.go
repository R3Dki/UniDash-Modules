package main

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// fetched asks a source for a place through the stand-in, and the message's block for it as of now.
func fetched(t *testing.T, o *stand, cfg config, s *spot, now time.Time) map[string]any {
	t.Helper()
	f, err := cfg.source.fetch(context.Background(), o.api(), cfg, s)
	if err != nil || f == nil {
		t.Fatalf("%s: %v", cfg.source.name, err)
	}
	s.last, s.fetched = f, now
	c := newCollector(cfg, o.api(), "", nil)
	return roundTrip(t, c.block(s, now))
}

func near(t *testing.T, what string, got any, want float64) {
	t.Helper()
	if g, ok := got.(float64); !ok || math.Abs(g-want) > 0.01 {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func cfgFor(name string) config {
	return config{source: sourceNamed(name), key: "k", wind: "km/h", every: 15 * time.Minute, hours: 24, days: 7}
}

func TestMetno(t *testing.T) {
	o := newOpenMeteo(t)
	now := time.Date(2026, 11, 30, 22, 30, 0, 0, time.UTC)
	s := &spot{place: place{Name: "Oslo", Lat: 59.913912345, Lon: 10.75225, TZ: "Europe/Oslo"}}
	b := fetched(t, o, cfgFor("MET Norway (yr.no)"), s, now)
	r := o.reqs[0]
	eq(t, "four decimals", []string{r.URL.Query().Get("lat"), r.URL.Query().Get("lon")}, []string{"59.9139", "10.7522"})
	eq(t, "says who asks", r.Header.Get("User-Agent"), userAgent)
	eq(t, "kept", []any{s.expires, s.modified}, []any{time.Date(2026, 11, 30, 23, 15, 39, 0, time.UTC), "Mon, 30 Nov 2026 22:45:23 GMT"})

	// The weather now is the hour under way: 22:00 UTC, in km/h.
	near(t, "temp", b["temp"], 6.3)
	near(t, "feels", b["feels"], 1.7)
	near(t, "wind", b["wind"], 8.5*3.6)
	near(t, "gusts", b["gusts"], 14.2*3.6)
	near(t, "precip, the coming hour", b["precip"], 1.0)
	eq(t, "sky", []any{b["code"], b["sky"], b["windFrom"], b["timezone"], b["elevation"]}, []any{63.0, "Rain", "S", "Europe/Oslo", 5.0})
	for _, k := range []string{"uv", "isDay"} { // a clear sky's UV index isn't the UV index; "rain" doesn't say day or night
		if _, ok := b[k]; ok {
			t.Errorf("%s = %v", k, b[k])
		}
	}
	hours, days := b["hours"].([]any), b["days"].([]any)
	eq(t, "hours", []any{len(hours), hours[0].(map[string]any)["time"], hours[1].(map[string]any)["time"]}, []any{24, "Now", "00:00"})
	near(t, "chance", hours[0].(map[string]any)["chance"], 94)
	eq(t, "today, as much as is left of it, then whole days", []any{len(days), days[0].(map[string]any)["day"], days[1].(map[string]any)["date"]}, []any{7, "Today", "2026-12-01"})
	d1 := days[1].(map[string]any)
	if d1["high"].(float64) < d1["low"].(float64) || d1["chance"] == nil || d1["code"] == nil || d1["sunrise"] != nil || d1["wind"] != nil {
		t.Errorf("a day: %v", d1)
	}

	// Before its Expires it isn't asked; after, it's asked whether there's a newer one, and there isn't.
	c := newCollector(cfgFor("MET Norway (yr.no)"), o.api(), "", nil)
	c.now = func() time.Time { return now }
	o.reset(false)
	c.fetch(context.Background(), s)
	eq(t, "not before", []any{len(o.asked()), s.due}, []any{0, s.expires})
	c.now = func() time.Time { return s.expires.Add(time.Second) }
	last := s.last
	c.fetch(context.Background(), s)
	eq(t, "not modified", []any{o.reqs[0].Header.Get("If-Modified-Since"), s.last == last, s.fresh, s.expires},
		[]any{"Mon, 30 Nov 2026 22:45:23 GMT", true, true, time.Date(2026, 11, 30, 23, 45, 39, 0, time.UTC)})

	// Typed as coordinates, its time zone is Open-Meteo's, asked once; and in °F, inches and knots.
	cfg := cfgFor("MET Norway (yr.no)")
	cfg.fahrenheit, cfg.wind = true, "knots"
	o.reset(false)
	typed := &spot{place: place{Name: "Oslo", Lat: 59.9139, Lon: 10.7522}}
	b = fetched(t, o, cfg, typed, now)
	near(t, "°F", b["temp"], 6.3*9/5+32)
	near(t, "knots", b["wind"], 8.5/0.514444)
	near(t, "inches", b["precip"], 1/25.4)
	eq(t, "its zone", []any{b["timezone"], o.asked()}, []any{"Europe/Berlin", []string{"/metno", "/forecast"}})
	o.reset(false)
	typed.modified = "" // a whole answer again, not "not modified"
	fetched(t, o, cfg, typed, now)
	eq(t, "once", o.asked(), []string{"/metno"})

	// Without one, the server's.
	a := o.api()
	a.forecastURL = "http://127.0.0.1:1" // nothing listens there
	if f, _ := metno(context.Background(), a, cfg, &spot{place: place{Lat: 1, Lon: 1}}); f == nil || f.Timezone != "" {
		t.Errorf("no zone: %+v", f)
	}

	eq(t, "symbols", [][2]any{sym("partlycloudy_night"), sym("heavysnowshowersandthunder_day"), sym("lightssleetshowersandthunder"), sym("sleet"), sym("someday")},
		[][2]any{{0.0, 2.0}, {1.0, 95.0}, {nil, 95.0}, {nil, 69.0}, {nil, nil}})
}

func sym(s string) [2]any {
	d, c := metSky(s)
	out := [2]any{}
	if d != nil {
		out[0] = *d
	}
	if c != nil {
		out[1] = *c
	}
	return out
}

// keyed checks what every keyed source's testdata says, alike: New York, 15:20 on 1 December 2026.
func keyed(t *testing.T, name string) (map[string]any, *stand) {
	o := newOpenMeteo(t)
	now := time.Unix(1796156400, 0)
	b := fetched(t, o, cfgFor(name), &spot{place: place{Name: "New York", Lat: 40.71, Lon: -74.01}}, now)
	near(t, name+" temp", b["temp"], 4.5)
	near(t, name+" feels", b["feels"], 1.2)
	near(t, name+" humidity", b["humidity"], 71)
	near(t, name+" dew", b["dew"], -0.4)
	near(t, name+" clouds", b["clouds"], 75)
	near(t, name+" uv", b["uv"], 0.8)
	eq(t, name+" place", []any{b["windFrom"], b["timezone"]}, []any{"W", "America/New_York"})
	hours, days := b["hours"].([]any), b["days"].([]any)
	h0, d0, d1 := hours[0].(map[string]any), days[0].(map[string]any), days[1].(map[string]any)
	eq(t, name+" hours", []any{len(hours), h0["time"], hours[1].(map[string]any)["time"]}, []any{24, "Now", "16:00"})
	eq(t, name+" days", []any{d0["day"], d0["date"], d1["date"]}, []any{"Today", "2026-12-01", "2026-12-02"})
	if s, _ := d0["sunrise"].(string); !strings.HasPrefix(s, "07:0") {
		t.Errorf("%s sunrise %v", name, d0["sunrise"])
	}
	if d1["high"].(float64) <= d1["low"].(float64) || d1["chance"] == nil || d1["code"] == nil {
		t.Errorf("%s day: %v", name, d1)
	}

	bad := cfgFor(name)
	bad.key = "wrong"
	_, err := bad.source.fetch(context.Background(), o.api(), bad, &spot{place: place{Lat: 1, Lon: 1}})
	if !errors.As(err, new(permanent)) || !strings.Contains(err.Error(), name+" says: ") {
		t.Errorf("%s with a wrong key: %v", name, err)
	}
	return b, o
}

func TestOpenWeatherMap(t *testing.T) {
	b, o := keyed(t, "OpenWeatherMap")
	q := o.reqs[0].URL.Query()
	eq(t, "asks", []string{q.Get("lat"), q.Get("units"), q.Get("appid")}, []string{"40.71", "metric", "k"})
	near(t, "wind in km/h", b["wind"], 5.1*3.6)
	near(t, "precip, the last hour", b["precip"], 0.25)
	eq(t, "light rain by day", []any{b["code"], b["sky"], b["isDay"]}, []any{61.0, "Light rain", true})
	h := b["hours"].([]any)
	near(t, "chance", h[0].(map[string]any)["chance"], 40)
	eq(t, "no rain is none", h[5].(map[string]any)["precip"], 0.0)
	d1 := b["days"].([]any)[1].(map[string]any)
	near(t, "rain and snow", d1["precip"], 3.0)
	eq(t, "snow", []any{d1["sky"], d1["wind"], d1["daylight"]}, []any{"Light snow", nil, 9.5 * 3600})
}

func TestWeatherAPI(t *testing.T) {
	b, o := keyed(t, "WeatherAPI.com")
	q := o.reqs[0].URL.Query()
	eq(t, "asks", []string{q.Get("q"), q.Get("days"), q.Get("key")}, []string{"40.71,-74.01", "7", "k"})
	near(t, "wind from km/h", b["wind"], 18.4)
	eq(t, "light rain", []any{b["code"], b["isDay"]}, []any{61.0, true})
	d := b["days"].([]any)
	near(t, "the strongest wind", d[0].(map[string]any)["wind"], 25.2)
	near(t, "snow's chance", d[1].(map[string]any)["chance"], 85)
	eq(t, "sunset", d[0].(map[string]any)["sunset"], "16:29")
}

func TestPirateWeather(t *testing.T) {
	b, o := keyed(t, "Pirate Weather")
	r := o.reqs[0]
	eq(t, "asks", []string{r.URL.Path, r.URL.Query().Get("units"), r.Header.Get("apikey")}, []string{"/pirate/key/40.71,-74.01", "si", "k"})
	near(t, "wind in km/h", b["wind"], 5.1*3.6)
	eq(t, "rain, by day from the sunrise", []any{b["code"], b["isDay"]}, []any{63.0, true})
	h := b["hours"].([]any)
	near(t, "chance as a percentage", h[0].(map[string]any)["chance"], 50)
	eq(t, "night from the icon", h[3].(map[string]any)["symbol"], "☁️")
	d := b["days"].([]any)
	eq(t, "no depth of snow as rain", []any{d[1].(map[string]any)["precip"], d[1].(map[string]any)["sky"]}, []any{nil, "Snow"})
}
