package main

// MET Norway's Locationforecast, the forecasts on yr.no: free and without a key, for anywhere. Its terms: a
// User-Agent that says what asks, coordinates with 4 decimals at most, never asking again before the answer's
// Expires, and If-Modified-Since with its Last-Modified. Its hours are hourly for about two and a half days, then
// every 6 hours, which still make the days. It gives no time zone (a place found by name has its own, one typed as
// coordinates asks Open-Meteo), no sunrise and sunset, and the UV index for a clear sky only, which isn't the UV
// index: those stay out.

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
)

const metnoURL = "https://api.met.no/weatherapi/locationforecast/2.0/complete"

type metPeriod struct {
	Summary struct {
		Symbol string `json:"symbol_code"`
	} `json:"summary"`
	Details struct {
		Precip *float64 `json:"precipitation_amount"`
		Chance *float64 `json:"probability_of_precipitation"`
		High   *float64 `json:"air_temperature_max"`
		Low    *float64 `json:"air_temperature_min"`
	} `json:"details"`
}

type metAnswer struct {
	Geometry struct {
		Coordinates []float64 `json:"coordinates"` // longitude, latitude, height
	} `json:"geometry"`
	Properties struct {
		Timeseries []struct {
			Time time.Time `json:"time"`
			Data struct {
				Instant struct {
					Details struct {
						Temp     *float64 `json:"air_temperature"`
						Feels    *float64 `json:"apparent_air_temperature"` // since 2026, where it has one
						Humidity *float64 `json:"relative_humidity"`
						Dew      *float64 `json:"dew_point_temperature"`
						Pressure *float64 `json:"air_pressure_at_sea_level"`
						Clouds   *float64 `json:"cloud_area_fraction"`
						Wind     *float64 `json:"wind_speed"`
						WindDir  *float64 `json:"wind_from_direction"`
						Gusts    *float64 `json:"wind_speed_of_gust"`
					} `json:"details"`
				} `json:"instant"`
				Next1 *metPeriod `json:"next_1_hours"`
				Next6 *metPeriod `json:"next_6_hours"`
			} `json:"data"`
		} `json:"timeseries"`
	} `json:"properties"`
}

func metno(ctx context.Context, a api, c config, s *spot) (*forecast, error) {
	four := func(x float64) string { return ftoa(math.Trunc(x*1e4) / 1e4) }
	hdr := map[string]string{}
	if s.modified != "" && s.last != nil {
		hdr["If-Modified-Since"] = s.modified
	}
	var r metAnswer
	resp, err := a.call(ctx, "MET Norway", a.metnoURL+"?lat="+four(s.Lat)+"&lon="+four(s.Lon), hdr, &r)
	if err != nil {
		return nil, err
	}
	if t, err := http.ParseTime(resp.Header.Get("Expires")); err == nil {
		s.expires = t
	}
	if resp.StatusCode == http.StatusNotModified {
		return nil, nil
	}
	if resp.StatusCode == http.StatusNonAuthoritativeInfo { // its way of saying this version will end soon
		fmt.Fprintln(os.Stderr, "MET Norway says this version of its forecast is deprecated: the module needs an update")
	}
	s.modified = resp.Header.Get("Last-Modified")
	if s.TZ == "" && s.zone == "" { // a place typed as coordinates: its time zone, once, from Open-Meteo
		s.zone = a.zone(ctx, s.place)
	}
	f := &forecast{Timezone: cmp.Or(s.TZ, s.zone)}
	f.Abbr, f.Offset = time.Now().Zone() // without any time zone, the server's
	if co := r.Geometry.Coordinates; len(co) > 2 {
		f.Elevation = v(co[2])
	}
	loc := f.location()
	var days []day
	late := map[int64]bool{} // the days it has a step of from 18:00 on, so they're whole
	for _, e := range r.Properties.Timeseries {
		d, t := e.Data.Instant.Details, e.Time.Unix()
		p := e.Data.Next1 // the period this step stands for: an hour, then 6 hours
		if p == nil {
			p = e.Data.Next6
		}
		if e.Data.Next1 != nil {
			isDay, code := metSky(p.Summary.Symbol)
			f.hour(t, current{Temp: d.Temp, Feels: d.Feels, Humidity: d.Humidity, Dew: d.Dew, Pressure: d.Pressure, Clouds: d.Clouds,
				Wind: d.Wind, WindDir: d.WindDir, Gusts: d.Gusts, Precip: p.Details.Precip, Code: code, IsDay: isDay}, p.Details.Chance)
		}
		m := midnight(t, loc)
		if len(days) == 0 || days[len(days)-1].t != m {
			days = append(days, day{t: m})
		}
		late[m] = late[m] || e.Time.In(loc).Hour() >= 18
		dd := &days[len(days)-1]
		dd.high, dd.low = most(dd.high, d.Temp, 1), most(dd.low, d.Temp, -1)
		if p != nil {
			_, code := metSky(p.Summary.Symbol)
			dd.code, dd.chance = most(dd.code, code, 1), most(dd.chance, p.Details.Chance, 1)
			if p == e.Data.Next6 {
				dd.high, dd.low = most(dd.high, p.Details.High, 1), most(dd.low, p.Details.Low, -1)
			}
		}
	}
	for i, d := range days {
		if i == 0 || late[d.t] { // today, as much as is left of it, and whole days after
			f.day(d)
		}
	}
	f.toUnits(c, "m/s")
	return f, enough(f, "MET Norway")
}

// most is the larger of a and b (or the smaller, for sign -1), as a new value; either may be nil.
func most(a, b *float64, sign float64) *float64 {
	switch {
	case b == nil:
		return a
	case a == nil || (*b-*a)*sign > 0:
		return v(*b)
	}
	return a
}

// metSky is a MET Norway symbol as whether it's day (nil when it doesn't say) and a WMO weather code.
func metSky(symbol string) (isDay, code *float64) {
	name, when, _ := strings.Cut(symbol, "_")
	switch when {
	case "day":
		isDay = v(1)
	case "night", "polartwilight":
		isDay = v(0)
	}
	if strings.Contains(name, "thunder") {
		return isDay, v(95)
	}
	if n, ok := metCodes[name]; ok {
		return isDay, v(n)
	}
	return isDay, nil
}

var metCodes = map[string]float64{
	"clearsky": 0, "fair": 1, "partlycloudy": 2, "cloudy": 3, "fog": 45,
	"lightrain": 61, "rain": 63, "heavyrain": 65, "lightrainshowers": 80, "rainshowers": 81, "heavyrainshowers": 82,
	"lightsleet": 68, "sleet": 69, "heavysleet": 69, "lightsleetshowers": 83, "sleetshowers": 84, "heavysleetshowers": 84,
	"lightsnow": 71, "snow": 73, "heavysnow": 75, "lightsnowshowers": 85, "snowshowers": 85, "heavysnowshowers": 86,
}
