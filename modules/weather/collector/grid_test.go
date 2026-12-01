package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMapSettings(t *testing.T) {
	eq(t, "off by default", mapSettings(env(nil)), mapConfig{points: 60, every: time.Hour})
	eq(t, "set", mapSettings(env(map[string]string{"SETTING_MAP": "World", "SETTING_MAP_POINTS": "5000", "SETTING_MAP_EVERY": "3"})),
		mapConfig{area: "world", points: 1000, every: 3 * time.Hour})
	eq(t, "junk", mapSettings(env(map[string]string{"SETTING_MAP": "moon", "SETTING_MAP_EVERY": "0"})), mapConfig{points: 60, every: time.Hour})
	eq(t, "world's own defaults", mapSettings(env(map[string]string{"SETTING_MAP": "world"})), mapConfig{area: "world", points: 500, every: 6 * time.Hour})
	eq(t, "region's", mapSettings(env(map[string]string{"SETTING_MAP": "region"})), mapConfig{area: "region", points: 60, every: time.Hour})
}

func TestLayout(t *testing.T) {
	lats, lons := layout("region", 60, place{Lat: 52.5, Lon: 13.4})
	eq(t, "region size", [2]int{len(lats), len(lons)}, [2]int{6, 10})
	eq(t, "rows north to south", [2]float64{lats[0], lats[len(lats)-1]}, [2]float64{60.5, 44.5})
	if lons[0] >= 13.4 || lons[len(lons)-1] <= 13.4 || lons[0] >= lons[1] {
		t.Errorf("columns west to east around the place: %v", lons)
	}
	lats, _ = layout("region", 60, place{Lat: 89, Lon: 0})
	eq(t, "a region stays on the earth", lats[0], 90.0)
	_, lons = layout("region", 60, place{Lat: 0, Lon: 179})
	if lons[0] < 0 || lons[len(lons)-1] > 0 {
		t.Errorf("a region across the date line wraps round: %v", lons)
	}
	lats, lons = layout("world", 200, place{Lat: 52.5, Lon: 13.4})
	eq(t, "world", [4]float64{lats[0], lats[len(lats)-1], lons[0], float64(len(lats) * len(lons))}, [4]float64{84, -60, -180, 200})
	if lons[len(lons)-1] >= 180 {
		t.Errorf("the world doesn't repeat its first meridian: %v", lons)
	}
}

// fakeMeteo answers like Open-Meteo's forecast and marine APIs, counting the places asked about: temperature is the
// latitude plus the hour, and there's sea east of Greenwich, without waves in the last hour. With fail set, it's down.
func fakeMeteo(t *testing.T, start int64, asked map[string]int, fail *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		lats, lons := strings.Split(q.Get("latitude"), ","), strings.Split(q.Get("longitude"), ",")
		n, _ := strconv.Atoi(q.Get("forecast_hours"))
		if n != 14 || q.Get("timeformat") != "unixtime" || q.Get("timezone") != "" { // 12 ahead, the hour under way, and one to the next update
			t.Errorf("query %v", q)
		}
		asked[r.URL.Path] += len(lats)
		if fail != nil && fail.Load() {
			http.Error(w, `{"error": true, "reason": "Too many requests"}`, http.StatusTooManyRequests)
			return
		}
		var list []any
		for i := range lats {
			la, _ := strconv.ParseFloat(lats[i], 64)
			lo, _ := strconv.ParseFloat(lons[i], 64)
			times, vals, waves, none := make([]int64, n), make([]any, n), make([]any, n), make([]any, n)
			for k := range n {
				times[k], vals[k], waves[k] = start+3600*int64(k), la+float64(k), 1.5+float64(k)/10
			}
			waves[n-1] = nil
			h := map[string]any{"time": times}
			for _, v := range gridVars {
				h[v[0]] = vals
			}
			if r.URL.Path == "/marine" {
				h = map[string]any{"time": times, "wave_height": none, "wave_direction": none, "wave_period": none}
				if lo > 0 {
					h["wave_height"], h["wave_direction"], h["wave_period"] = waves, waves, waves
				}
			}
			list = append(list, map[string]any{"latitude": la, "longitude": lo, "hourly": h})
		}
		if len(list) == 1 {
			json.NewEncoder(w).Encode(list[0])
		} else {
			json.NewEncoder(w).Encode(list)
		}
	}))
}

func TestGrid(t *testing.T) {
	now := time.Unix(1764500000, 0)
	start := now.Unix() / 3600 * 3600
	asked := map[string]int{}
	srv := fakeMeteo(t, start, asked, nil)
	defer srv.Close()
	a := api{client: srv.Client(), forecastURL: srv.URL + "/forecast"}
	dir := t.TempDir()
	cfg := config{wind: "km/h"}
	p := place{Name: "Home", Lat: 50, Lon: 0}
	g := newGrid(mapConfig{area: "region", points: 120, every: time.Hour}) // more than a batch
	g.marineURL = srv.URL + "/marine"

	if err := g.update(context.Background(), a, cfg, p, now, dir); err != nil {
		t.Fatal(err)
	}
	n := len(g.Lat) * len(g.Lon)
	eq(t, "the first time, every point twice", asked, map[string]int{"/forecast": n, "/marine": n})
	sea := 0
	for _, s := range g.Sea {
		if s {
			sea++
		}
	}
	if sea == 0 || sea == n {
		t.Fatalf("sea at %d of %d points", sea, n)
	}

	g.update(context.Background(), a, cfg, p, now.Add(30*time.Minute), dir)
	eq(t, "nothing before its hours are up", asked, map[string]int{"/forecast": n, "/marine": n})
	g.update(context.Background(), a, cfg, p, now.Add(time.Hour), dir)
	eq(t, "then waves only at sea", asked, map[string]int{"/forecast": 2 * n, "/marine": n + sea})

	m := g.message(now.Add(time.Hour), cfg, p)
	times := m["times"].([]int64)
	eq(t, "from the hour under way, 12 ahead", [2]int64{times[0], int64(len(times))}, [2]int64{start + 3600, 13})
	temps := m["temp"].([][]*float64)
	eq(t, "values row by row", [3]float64{*temps[0][0], *temps[1][n-1], float64(len(temps))}, [3]float64{g.Lat[0] + 1, g.Lat[len(g.Lat)-1] + 2, 13})
	eq(t, "units", m["units"].(obj)["wind"], "km/h")
	eq(t, "place", m["place"], obj{"name": "Home", "lat": 50.0, "lon": 0.0})
	if g.message(now.Add(14*time.Hour), cfg, p) != nil {
		t.Error("a map whose hours are up isn't shown")
	}
	for k, v := range m {
		if _, ok := v.(obj); !ok && k != "lat" && k != "lon" && k != "times" && !strings.Contains("temp precip clouds pressure wind windDir wave waveDir wavePeriod", k) {
			t.Errorf("%s isn't an object or a list", k)
		}
	}

	// After a restart it reads the last map, and asks again only when that's due; other settings ask again.
	g2 := newGrid(g.cfg)
	g2.marineURL = g.marineURL
	g2.update(context.Background(), a, cfg, p, now.Add(90*time.Minute), dir)
	eq(t, "kept", asked["/forecast"], 2*n)
	eq(t, "the same map", g2.Times, g.Times)
	g2.update(context.Background(), a, config{wind: "mph"}, p, now.Add(90*time.Minute), dir)
	eq(t, "other units", asked, map[string]int{"/forecast": 3 * n, "/marine": 2*n + sea})

	if newGrid(mapConfig{}).message(now, cfg, p) != nil || (*grid)(nil).message(now, cfg, p) != nil {
		t.Error("no map when it's off")
	}
}

func TestGridOnePoint(t *testing.T) {
	now := time.Unix(1764500000, 0)
	asked := map[string]int{}
	srv := fakeMeteo(t, now.Unix()/3600*3600, asked, nil)
	defer srv.Close()
	got, err := fetch(context.Background(), api{client: srv.Client()}, srv.URL+"/forecast", config{wind: "km/h"}, false, 14, []float64{10}, []float64{20})
	if err != nil || len(got) != 1 || *got[0].Hourly["temperature_2m"][0] != 10 {
		t.Fatalf("one point's answer: %v %v", got, err)
	}
}

// TestGridFails: while Open-Meteo is down the map says why, keeps the last grid, and asks again after 15 minutes, then
// twice as long each time up to the hours between updates, so a long outage costs no more calls than updates do.
func TestGridFails(t *testing.T) {
	now := time.Unix(1764500000, 0)
	asked, fail := map[string]int{}, new(atomic.Bool)
	srv := fakeMeteo(t, now.Unix()/3600*3600, asked, fail)
	defer srv.Close()
	a, cfg, p := api{client: srv.Client(), forecastURL: srv.URL + "/forecast"}, config{wind: "km/h"}, place{Name: "Home", Lat: 50, Lon: 0}
	g := newGrid(mapConfig{area: "region", points: 4, every: time.Hour})
	g.marineURL = srv.URL + "/marine"
	tries := func() int { return asked["/forecast"] / 4 }

	fail.Store(true)
	if g.update(context.Background(), a, cfg, p, now, "") == nil {
		t.Fatal("no error")
	}
	m := g.message(now, cfg, p)
	if f, _ := m["failed"].(obj); len(m) != 1 || !strings.Contains(f["error"].(string), "Too many requests") {
		t.Errorf("without a map, only why: %v", m)
	}
	for _, min := range []time.Duration{5, 15, 30, 45, 75, 105, 135} {
		g.update(context.Background(), a, cfg, p, now.Add(min*time.Minute), "")
	}
	eq(t, "asked at 0, 15, 45 and 105 minutes", tries(), 4)

	fail.Store(false)
	if err := g.update(context.Background(), a, cfg, p, now.Add(165*time.Minute), ""); err != nil {
		t.Fatal(err)
	}
	if m := g.message(now.Add(165*time.Minute), cfg, p); m["lat"] == nil || m["stale"] != nil || m["failed"] != nil {
		t.Errorf("once it works, the map alone: %v", m)
	}
	fail.Store(true)
	later := now.Add(225 * time.Minute)
	g.update(context.Background(), a, cfg, p, later, "")
	m = g.message(later, cfg, p)
	if s, _ := m["stale"].(obj); m["lat"] == nil || s["age"] != int64(3600) || !strings.Contains(s["error"].(string), "Too many requests") {
		t.Errorf("the last map, and why it's old: %v", m)
	}
}
