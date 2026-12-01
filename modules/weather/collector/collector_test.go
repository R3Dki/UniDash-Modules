package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestSettings(t *testing.T) {
	c, err := settings(env(map[string]string{"SETTING_CITY": " Berlin "}))
	eq(t, "error", err, nil)
	eq(t, "defaults", c, config{source: sources[0], old: oldPlace{city: "Berlin"}, wind: "km/h", every: 15 * time.Minute, hours: 24, days: 7})

	c, _ = settings(env(map[string]string{"SETTING_SOURCE": "met norway (yr.no)", "SETTING_LAT": "52,52", "SETTING_LON": "-13.4", "SETTING_UNITS": "Fahrenheit",
		"SETTING_WIND": "knots", "SETTING_EVERY": "1", "SETTING_HOURS": "500", "SETTING_DAYS": "soon"}))
	eq(t, "others", c, config{source: sources[1], old: oldPlace{lat: "52,52", lon: "-13.4"}, fahrenheit: true, wind: "knots", every: 5 * time.Minute, hours: 384, days: 7})
	temp, wind, rain := c.units()
	eq(t, "units", []string{temp, wind, rain}, []string{"°F", "kn", "in"})
	q := c.query(place{Lat: 52.52, Lon: -13.4})
	eq(t, "query", []string{q.Get("latitude"), q.Get("longitude"), q.Get("temperature_unit"), q.Get("precipitation_unit"), q.Get("wind_speed_unit"), q.Get("forecast_days")},
		[]string{"52.52", "-13.4", "fahrenheit", "inch", "kn", "16"})
	eq(t, "days for 24 hours", config{hours: 24, days: 1, wind: "km/h"}.query(place{}).Get("forecast_days"), "2")

	_, err = settings(env(map[string]string{"SETTING_SOURCE": "OpenWeatherMap"}))
	eq(t, "a key", err, errors.New("OpenWeatherMap needs an API key: give it in the source's settings"))
	c, err = settings(env(map[string]string{"SETTING_SOURCE": "Pirate Weather", "SETTING_KEY": " abc "}))
	eq(t, "with its key", []any{c.source.name, c.key, err}, []any{"Pirate Weather", "abc", nil})
	if _, err = settings(env(map[string]string{"SETTING_SOURCE": "the window"})); err == nil || !strings.Contains(err.Error(), "isn't one of Open-Meteo, MET Norway") {
		t.Errorf("unknown source: %v", err)
	}
}

func TestPlaceOf(t *testing.T) {
	row := func(js string) map[string]any {
		var m map[string]any
		d := json.NewDecoder(strings.NewReader(js))
		d.UseNumber()
		if err := d.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	p, err := placeOf(row(`{"id": "p1", "name": " Cabin ", "place": {"name": "Åre, Sweden", "lat": 63.4, "lon": 13.08, "tz": "Europe/Stockholm"}}`))
	eq(t, "named", []any{p, err}, []any{place{ID: "p1", Name: "Cabin", Lat: 63.4, Lon: 13.08, TZ: "Europe/Stockholm"}, nil})
	p, _ = placeOf(row(`{"id": "p2", "place": {"name": "Åre, Sweden", "lat": 63.4, "lon": 13.08}}`))
	eq(t, "by the place found", p.Name, "Åre, Sweden")
	p, _ = placeOf(row(`{"id": "p3", "place": {"lat": -33.87, "lon": 151.21}}`))
	eq(t, "by its coordinates", p.Name, "33.87°S, 151.21°E")
	for js, want := range map[string]string{
		`{"id": "p4", "name": "Nowhere"}`:                            "it needs a position",
		`{"id": "p5", "place": {"lat": "north", "lon": 1}}`:          "it needs a position",
		`{"id": "p6", "place": {"lat": 91, "lon": 1}}`:               "latitude goes from -90 to 90",
		`{"id": "p.7", "place": {"lat": 1, "lon": 1}}`:               "can't have . { or }",
		`{"id": "p8", "name": "", "place": {"lat": 1, "lon": 1000}}`: "latitude goes",
	} {
		p, err := placeOf(row(js))
		if !errors.As(err, new(permanent)) || !strings.Contains(err.Error(), want) || p.Name == "" {
			t.Errorf("%s: %v, %q", js, err, p.Name)
		}
	}
}

func TestSky(t *testing.T) {
	eq(t, "compass", []string{compass(0), compass(22), compass(23), compass(180), compass(337.4), compass(337.5), compass(360)},
		[]string{"N", "N", "NE", "S", "NW", "N", "N"})
	sky := func(code float64, day bool) [2]any {
		o := obj{}
		o.sky(&code, day)
		return [2]any{o["sky"], o["symbol"]}
	}
	eq(t, "clear by day", sky(0, true), [2]any{"Sunny", "☀️"})
	eq(t, "clear at night", sky(0, false), [2]any{"Clear", "🌙"})
	eq(t, "mostly clear at night", sky(1, false), [2]any{"Mostly clear", "🌙"})
	eq(t, "showers at night", sky(81, false), [2]any{"Showers", "🌧️"})
	eq(t, "snow showers", sky(85, true), [2]any{"Snow showers", "🌨️"})
	eq(t, "sleet", sky(69, true), [2]any{"Sleet", "🌨️"})
	eq(t, "sleet showers", sky(83, true), [2]any{"Light sleet showers", "🌨️"})
	eq(t, "haze", sky(5, true), [2]any{"Haze", "🌫️"})
	eq(t, "hail", sky(99, true), [2]any{"Thunderstorm with heavy hail", "⛈️"})
	eq(t, "a code it doesn't know", sky(42, true), [2]any{nil, nil})
}

func fixture(t *testing.T) *forecast {
	b, err := os.ReadFile("testdata/forecast.json")
	if err != nil {
		t.Fatal(err)
	}
	f := new(forecast)
	if err := json.Unmarshal(b, f); err != nil {
		t.Fatal(err)
	}
	return f
}

// roundTrip is a message as UniDash reads it.
func roundTrip(t *testing.T, m obj) map[string]any {
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.Unmarshal(b, &out)
	return out
}

func TestMessage(t *testing.T) {
	f := fixture(t)
	c := newCollector(config{source: sources[0], wind: "km/h", hours: 24, days: 7}, api{}, "", nil)
	now := time.Unix(f.Current.Time, 0)
	home := &spot{place: place{ID: "p0", Name: "Berlin, Germany", Lat: 52.52, Lon: 13.41}, last: f, fetched: now, fresh: true}
	away := &spot{place: place{ID: "p1", Name: "Away", Lat: 1, Lon: 2}, err: errors.New("can't reach Open-Meteo: no route to host")}
	bad := &spot{place: place{ID: "p2", Name: "Nowhere"}, bad: errors.New("it needs a position")}
	c.spots = []*spot{home, away, bad}
	m := roundTrip(t, c.message(now))
	eq(t, "places", m["places"], []any{map[string]any{"id": "p0", "name": "Berlin, Germany"}, map[string]any{"id": "p1", "name": "Away"},
		map[string]any{"id": "p2", "name": "Nowhere"}})
	eq(t, "units", []any{m["unit"], m["windUnit"], m["rainUnit"], m["source"]}, []any{"°C", "km/h", "mm", "Open-Meteo"})
	at := m["at"].(map[string]any)
	b := at["p0"].(map[string]any)
	for _, k := range []string{"temp", "feels", "humidity", "dew", "wind", "gusts", "windDir", "windFrom", "pressure", "precip", "clouds", "uv", "code", "sky", "symbol", "isDay", "elevation"} {
		if _, ok := b[k]; !ok {
			t.Errorf("no %s", k)
		}
	}
	eq(t, "place", []any{b["place"], b["age"], b["timezone"], b["stale"], b["error"]}, []any{"Berlin, Germany", 0.0, "Europe/Berlin", nil, nil})
	eq(t, "failed", at["p1"], map[string]any{"place": "Away", "lat": 1.0, "lon": 2.0, "error": "can't reach Open-Meteo: no route to host", "failed": true})
	eq(t, "bad", at["p2"].(map[string]any)["error"], "it needs a position")
	now0 := m["now"].([]any)
	eq(t, "the history's", len(now0), 1)
	eq(t, "its row", []any{now0[0].(map[string]any)["id"], now0[0].(map[string]any)["place"], now0[0].(map[string]any)["temp"], now0[0].(map[string]any)["hours"]},
		[]any{"p0", "Berlin, Germany", b["temp"], nil})
	hours, days := b["hours"].([]any), b["days"].([]any)
	eq(t, "hours", len(hours), 24)
	h0, h1 := hours[0].(map[string]any), hours[1].(map[string]any)
	eq(t, "first hour", h0["time"], "Now")
	if h1["t"].(float64)-h0["t"].(float64) != 3600 || !strings.HasSuffix(h1["time"].(string), ":00") {
		t.Errorf("second hour %v", h1)
	}
	for _, k := range []string{"temp", "feels", "chance", "precip", "wind", "code", "sky", "symbol"} {
		if _, ok := h0[k]; !ok {
			t.Errorf("no %s in the hour", k)
		}
	}
	eq(t, "days", len(days), 3) // the fixture has 3
	d0, d1 := days[0].(map[string]any), days[1].(map[string]any)
	eq(t, "today", d0["day"], "Today")
	eq(t, "tomorrow", d1["day"], time.Unix(f.Daily.Time[1]+12*3600, 0).In(f.location()).Format("Mon"))
	for _, k := range []string{"date", "high", "low", "chance", "precip", "wind", "uv", "daylight", "sunrise", "sunset", "code", "sky", "symbol"} {
		if _, ok := d0[k]; !ok {
			t.Errorf("no %s in the day", k)
		}
	}
	if s := d0["sunrise"].(string); len(s) != 5 || s[2] != ':' {
		t.Errorf("sunrise %q", s)
	}

	// Half a day later, without a new forecast: what's gone is left out, it says why, and the history gets nothing.
	later := now.Add(12 * time.Hour)
	home.err, home.fresh = errors.New("can't reach Open-Meteo: no route to host"), false
	m = roundTrip(t, c.message(later))
	b = m["at"].(map[string]any)["p0"].(map[string]any)
	eq(t, "stale", []any{b["stale"], b["error"], b["age"], b["failed"]}, []any{true, "can't reach Open-Meteo: no route to host", float64(12 * 3600), nil})
	eq(t, "nothing for the history", m["now"], []any{})
	hours, days = b["hours"].([]any), b["days"].([]any)
	if first := hours[0].(map[string]any); first["time"] != "Now" || later.Unix()-int64(first["t"].(float64)) >= 3600 {
		t.Errorf("first hour later %v", first)
	}
	eq(t, "days left", len(days), 2)
	eq(t, "today later", days[0].(map[string]any)["date"], later.In(f.location()).Format(time.DateOnly))

	c.cfg.hours, c.cfg.days = 3, 1
	b = roundTrip(t, c.message(now))["at"].(map[string]any)["p0"].(map[string]any)
	eq(t, "fewer", []int{len(b["hours"].([]any)), len(b["days"].([]any))}, []int{3, 1})

	c.spots, c.note = nil, "No places yet: add one with New place"
	eq(t, "none", roundTrip(t, c.message(now)), map[string]any{"source": "Open-Meteo", "unit": "°C", "windUnit": "km/h", "rainUnit": "mm",
		"places": []any{}, "at": map[string]any{}, "now": []any{}, "note": "No places yet: add one with New place"})
}

func TestLocation(t *testing.T) {
	f := &forecast{Timezone: "Nowhere/Atlantis", Abbr: "GMT+2", Offset: 7200}
	_, off := time.Unix(0, 0).In(f.location()).Zone()
	eq(t, "offset without the zone", off, 7200)
}

// stand is a stand-in for every source's API: Open-Meteo's forecast and geocoding, MET Norway, OpenWeatherMap,
// WeatherAPI.com and Pirate Weather, from testdata. fail makes it answer 503.
type stand struct {
	*httptest.Server
	mu    sync.Mutex
	fail  bool
	calls []string
	reqs  []*http.Request
}

func newOpenMeteo(t *testing.T) *stand {
	o := &stand{}
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.calls, o.reqs = append(o.calls, r.URL.Path), append(o.reqs, r)
		fail := o.fail
		o.mu.Unlock()
		q := r.URL.Query()
		switch {
		case fail:
			http.Error(w, `{"error":true,"reason":"busy"}`, http.StatusServiceUnavailable)
		case r.URL.Path == "/geo" && q.Get("name") == "Springfield":
			http.ServeFile(w, r, "testdata/springfield.json")
		case r.URL.Path == "/geo":
			w.Write([]byte(`{"generationtime_ms":0.05}`))
		case r.URL.Path == "/metno" && r.Header.Get("If-Modified-Since") == "Mon, 30 Nov 2026 22:45:23 GMT":
			w.Header().Set("Expires", "Mon, 30 Nov 2026 23:45:39 GMT")
			w.WriteHeader(http.StatusNotModified)
		case r.URL.Path == "/metno":
			w.Header().Set("Expires", "Mon, 30 Nov 2026 23:15:39 GMT")
			w.Header().Set("Last-Modified", "Mon, 30 Nov 2026 22:45:23 GMT")
			b, _ := os.ReadFile("testdata/metno.json") // not ServeFile, which has its own Last-Modified
			w.Write(b)
		case r.URL.Path == "/owm" && q.Get("appid") != "k", r.URL.Path == "/wa" && q.Get("key") != "k",
			strings.HasPrefix(r.URL.Path, "/pirate/") && r.Header.Get("apikey") != "k":
			http.Error(w, `{"cod":401,"message":"Invalid API key."}`, http.StatusUnauthorized)
		case r.URL.Path == "/owm":
			http.ServeFile(w, r, "testdata/openweathermap.json")
		case r.URL.Path == "/wa":
			http.ServeFile(w, r, "testdata/weatherapi.json")
		case strings.HasPrefix(r.URL.Path, "/pirate/"):
			http.ServeFile(w, r, "testdata/pirateweather.json")
		case q.Get("latitude") == "95":
			http.Error(w, `{"error":true,"reason":"Latitude must be in range of -90 to 90°. Given: 95.0."}`, http.StatusBadRequest)
		default:
			http.ServeFile(w, r, "testdata/forecast.json")
		}
	}))
	t.Cleanup(o.Close)
	return o
}

func (o *stand) api() api {
	return api{client: o.Client(), forecastURL: o.URL + "/forecast", geocodeURL: o.URL + "/geo", metnoURL: o.URL + "/metno", owmURL: o.URL + "/owm",
		weatherapiURL: o.URL + "/wa", pirateURL: o.URL + "/pirate"}
}

func (o *stand) asked() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.calls...)
}

func (o *stand) reset(fail bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.fail, o.calls, o.reqs = fail, nil, nil
}

func TestLocate(t *testing.T) {
	o, ctx := newOpenMeteo(t), context.Background()
	p, err := o.api().locate(ctx, "Springfield")
	eq(t, "the first", []any{p, err}, []any{place{Name: "Springfield, United States", Lat: 37.21533, Lon: -93.29824}, nil})
	p, _ = o.api().locate(ctx, "Springfield, illinois")
	eq(t, "in a state", p, place{Name: "Springfield, Illinois, United States", Lat: 39.80172, Lon: -89.64371})
	p, _ = o.api().locate(ctx, "Springfield, US, Clark")
	eq(t, "in a county", p.Lat, 39.92423)
	for _, city := range []string{"Springfield, France", "Atlantis"} {
		_, err = o.api().locate(ctx, city)
		if !errors.As(err, new(permanent)) || !strings.Contains(err.Error(), "can't find the city") {
			t.Errorf("%s: %v", city, err)
		}
	}
	found, _ := o.api().search(ctx, "Springfield", 2, true)
	eq(t, "a list says which", []string{found[0].Name, found[1].Name}, []string{"Springfield, Missouri, United States", "Springfield, Illinois, United States"})
	_, err = o.api().forecast(ctx, config{wind: "km/h"}.query(place{Lat: 95}))
	if !errors.As(err, new(permanent)) || err.Error() != "Open-Meteo says: Latitude must be in range of -90 to 90°. Given: 95.0." {
		t.Errorf("refused: %v", err)
	}
	o.reset(true)
	if _, err = o.api().forecast(ctx, config{wind: "km/h"}.query(place{})); errors.As(err, new(permanent)) || err.Error() != "Open-Meteo says: busy" {
		t.Errorf("busy: %v", err)
	}
	o.Close()
	if _, err = o.api().locate(ctx, "Springfield"); err == nil || !strings.HasPrefix(err.Error(), "can't reach Open-Meteo: ") || strings.Contains(err.Error(), "http://") {
		t.Errorf("down: %v", err)
	}
}

func TestGeocodeAction(t *testing.T) {
	o, ctx := newOpenMeteo(t), context.Background()
	var out bytes.Buffer
	eq(t, "found", action(ctx, "geocode", o.api(), env(map[string]string{"ARG_Q": "Springfield, Illinois"}), &out), 0)
	eq(t, "answer", strings.TrimSpace(out.String()), `[{"name":"Springfield, Illinois, United States","lat":39.80172,"lon":-89.64371}]`)
	out.Reset()
	eq(t, "nothing", action(ctx, "geocode", o.api(), env(map[string]string{"ARG_Q": "Atlantis"}), &out), 0)
	eq(t, "an empty list", strings.TrimSpace(out.String()), `[]`)
	out.Reset()
	eq(t, "no text", action(ctx, "geocode", o.api(), env(nil), &out), 1)
	if !strings.HasPrefix(out.String(), `{"error":"type a place`) {
		t.Errorf("no text: %s", out.String())
	}
}

// lines reads what the collector printed.
func lines(t *testing.T, b *bytes.Buffer) []map[string]any {
	var out []map[string]any
	for l := range strings.SplitSeq(strings.TrimSpace(b.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

// stopAfter ends the run once the collector has printed n messages.
type stopAfter struct {
	mu sync.Mutex
	bytes.Buffer
	n    int
	stop func()
}

func (s *stopAfter) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n--; s.n <= 0 {
		defer s.stop()
	}
	return s.Buffer.Write(b)
}

// home is the block of the first place of a message.
func home(m map[string]any) map[string]any {
	b, _ := m["at"].(map[string]any)["p0"].(map[string]any)
	return b
}

func TestRunByHand(t *testing.T) {
	o, dir := newOpenMeteo(t), t.TempDir()
	cfg := config{source: sources[0], old: oldPlace{city: "Springfield, Illinois"}, wind: "km/h", every: 10 * time.Millisecond, hours: 24, days: 7}

	// It finds the city, prints the forecast and keeps it; then Open-Meteo fails, and it prints it again, saying so.
	ctx, stop := context.WithCancel(context.Background())
	out := &stopAfter{n: 2, stop: stop}
	a := o.api()
	a.client = &http.Client{Transport: failAfter(o.Client().Transport, 2)} // the city and one forecast
	eq(t, "run", newCollector(cfg, a, dir, out).run(ctx), nil)
	msgs := lines(t, &out.Buffer)
	eq(t, "messages", len(msgs), 2)
	eq(t, "fresh", []any{home(msgs[0])["place"], home(msgs[0])["stale"], len(msgs[0]["now"].([]any))}, []any{"Springfield, Illinois, United States", nil, 1})
	eq(t, "stale", []any{home(msgs[1])["stale"], len(msgs[1]["now"].([]any))}, []any{true, 0})
	if !strings.HasPrefix(home(msgs[1])["error"].(string), "can't reach Open-Meteo") {
		t.Errorf("error %v", home(msgs[1])["error"])
	}

	// Started again while Open-Meteo is down, it has the forecast to show.
	o.reset(true)
	ctx, stop = context.WithCancel(context.Background())
	out = &stopAfter{n: 1, stop: stop}
	cfg.old = oldPlace{lat: "39.80172", lon: "-89.64371"}
	eq(t, "run again", newCollector(cfg, o.api(), dir, out).run(ctx), nil)
	msgs = lines(t, &out.Buffer)
	eq(t, "kept", []any{home(msgs[0])["place"], home(msgs[0])["stale"], home(msgs[0])["error"]}, []any{"39.80172°N, 89.64371°W", true, "Open-Meteo says: busy"})
	eq(t, "asked", o.asked(), []string{"/forecast"})

	// Other settings don't show it, and without anything to show it gives up after a few tries.
	o.reset(true)
	cfg.fahrenheit = true
	err := newCollector(cfg, o.api(), dir, &bytes.Buffer{}).run(context.Background())
	eq(t, "gives up", []any{err, len(o.asked())}, []any{errors.New("Open-Meteo says: busy"), tries})

	// A place it can't find says so, and waits.
	o.reset(false)
	cfg.old = oldPlace{city: "Atlantis"}
	ctx, stop = context.WithCancel(context.Background())
	out = &stopAfter{n: 1, stop: stop}
	eq(t, "no city", newCollector(cfg, o.api(), "", out).run(ctx), nil)
	if note, _ := lines(t, &out.Buffer)[0]["note"].(string); !strings.Contains(note, `can't find the city "Atlantis"`) {
		t.Errorf("no city: %v", note)
	}

	// And it stops when UniDash goes away.
	cfg.old = oldPlace{city: "Springfield"}
	eq(t, "unidash gone", newCollector(cfg, o.api(), "", brokenPipe{}).run(context.Background()), nil)
}

// unidash is a stand-in for UniDash's API for the source's own feed: its places, its settings, and a stream that
// says when the places change.
type unidash struct {
	*httptest.Server
	mu      sync.Mutex
	rows    map[string]map[string]any
	deleted []string
	events  chan struct{}
}

func newUnidash(t *testing.T, rows ...map[string]any) *unidash {
	u := &unidash{rows: map[string]map[string]any{}, events: make(chan struct{}, 10)}
	for _, r := range rows {
		u.rows[r["id"].(string)] = r
	}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "who?", http.StatusUnauthorized)
			return
		}
		u.mu.Lock()
		switch {
		case r.Method == "GET" && r.URL.Path == self+"/records/places":
			var list []map[string]any
			for _, k := range sortedKeys(u.rows) {
				list = append(list, u.rows[k])
			}
			json.NewEncoder(w).Encode(map[string]any{"rows": list, "next": nil})
		case r.Method == "POST" && r.URL.Path == self+"/records/places":
			var in struct{ Upsert []map[string]any }
			json.NewDecoder(r.Body).Decode(&in)
			for _, row := range in.Upsert {
				u.rows[row["id"].(string)] = row
			}
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, self+"/settings/"):
			u.deleted = append(u.deleted, strings.TrimPrefix(r.URL.Path, self+"/settings/"))
		case r.URL.Path == "/api/stream":
			u.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-u.events:
					w.Write([]byte(`{"f":"server/weather","m":"weather","records":"places"}` + "\n"))
					w.(http.Flusher).Flush()
				}
			}
		default:
			http.Error(w, "no", http.StatusNotFound)
		}
		u.mu.Unlock()
	}))
	t.Cleanup(u.Close)
	return u
}

func sortedKeys(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestRunWithPlaces(t *testing.T) {
	o := newOpenMeteo(t)
	u := newUnidash(t, map[string]any{"id": "p5", "name": "Cabin", "place": map[string]any{"lat": 60.0, "lon": 10.0}})
	cfg := config{source: sources[0], old: oldPlace{city: "Springfield, Illinois"}, wind: "km/h", every: time.Hour, hours: 24, days: 7}
	ctx, stop := context.WithCancel(context.Background())
	got := make(chan map[string]any, 10)
	c := newCollector(cfg, o.api(), "", writer(func(b []byte) {
		var m map[string]any
		json.Unmarshal(b, &m)
		got <- m
	}))
	c.own = &ownAPI{base: u.URL, token: "tok", client: u.Client()}
	done := make(chan error)
	go func() { done <- c.run(ctx) }()

	// The old settings' place moves into the places, first, and both are forecast.
	m := <-got
	eq(t, "places", m["places"], []any{map[string]any{"id": "p0", "name": "Springfield, Illinois, United States"}, map[string]any{"id": "p5", "name": "Cabin"}})
	eq(t, "moved", u.rows["p0"], map[string]any{"id": "p0", "name": "Springfield, Illinois, United States",
		"place": map[string]any{"name": "Springfield, Illinois, United States", "lat": 39.80172, "lon": -89.64371}})
	eq(t, "old settings taken away", u.deleted, []string{"city"})
	eq(t, "both forecast", []any{home(m)["temp"] != nil, m["at"].(map[string]any)["p5"].(map[string]any)["temp"] != nil, len(m["now"].([]any))}, []any{true, true, 2})

	// A new place is forecast as it comes, without asking again for the others.
	o.reset(false)
	u.mu.Lock()
	u.rows["p6"] = map[string]any{"id": "p6", "place": map[string]any{"lat": -33.87, "lon": 151.21}}
	u.rows["p5"]["name"] = "The cabin"
	u.mu.Unlock()
	u.events <- struct{}{}
	for m = <-got; len(m["places"].([]any)) < 3; m = <-got {
	}
	eq(t, "the new place", m["places"].([]any)[2], map[string]any{"id": "p6", "name": "33.87°S, 151.21°E"})
	eq(t, "renamed", m["at"].(map[string]any)["p5"].(map[string]any)["place"], "The cabin")
	eq(t, "asked for the new one only", o.asked(), []string{"/forecast"})
	stop()
	eq(t, "stops", <-done, nil)
}

type writer func([]byte)

func (w writer) Write(b []byte) (int, error) { w(append([]byte(nil), b...)); return len(b), nil }

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// failAfter lets n requests through, and fails those after.
func failAfter(rt http.RoundTripper, n int) http.RoundTripper {
	var mu sync.Mutex
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		n--
		left := n
		mu.Unlock()
		if left < 0 {
			return nil, errors.New("no route to host")
		}
		return rt.RoundTrip(r)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
