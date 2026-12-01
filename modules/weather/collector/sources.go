package main

// The weather services the source setting picks from, and what they share: how they're asked, their errors, and
// the forecast each answer becomes, in the units the settings ask for, so the widgets read the same message from any.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// MET Norway's terms ask for a User-Agent that says what asks: the product, never a person. It has no public site
	// to name, and a made-up one would point at someone else.
	userAgent = "UniDash-weather/2.1"
	maxAnswer = 4 << 20 // a 16-day forecast is about 60 KB; MET Norway's complete one about 200 KB
)

// source is a weather service.
type source struct {
	name string // as the source setting, errors and the message say it
	key  bool   // it needs an API key
	// fetch asks for a place's forecast. A nil forecast without an error says the one the spot has is still current.
	fetch func(ctx context.Context, a api, c config, s *spot) (*forecast, error)
}

var sources = []*source{
	{name: "Open-Meteo", fetch: openMeteo},
	{name: "MET Norway (yr.no)", fetch: metno},
	{name: "OpenWeatherMap", key: true, fetch: openWeatherMap},
	{name: "WeatherAPI.com", key: true, fetch: weatherAPI},
	{name: "Pirate Weather", key: true, fetch: pirateWeather},
}

// sourceNamed is the source a setting names, in any case; Open-Meteo for none.
func sourceNamed(s string) *source {
	if s == "" {
		return sources[0]
	}
	for _, src := range sources {
		if strings.EqualFold(src.name, s) {
			return src
		}
	}
	return nil
}

// api is where the collector asks: every service's address, which the tests point at a stand-in.
type api struct {
	client                                     *http.Client
	forecastURL, geocodeURL                    string // Open-Meteo's
	metnoURL, owmURL, weatherapiURL, pirateURL string
}

func newAPI() api {
	return api{client: &http.Client{Timeout: 20 * time.Second}, forecastURL: forecastURL, geocodeURL: geocodeURL,
		metnoURL: metnoURL, owmURL: owmURL, weatherapiURL: weatherapiURL, pirateURL: pirateURL}
}

// permanent is an error that asking again soon won't mend: a city that isn't there, a key or a request refused.
type permanent struct{ error }

// call asks who (the service, as errors name it) and reads its JSON answer into v. The answer is there for its
// status and headers: a 304 (not modified since If-Modified-Since) leaves v as it was.
func (a api) call(ctx context.Context, who, u string, header map[string]string, v any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	for k, x := range header {
		req.Header.Set(k, x)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		for e := err; e != nil; e = errors.Unwrap(e) {
			err = e // the cause alone, like "no such host", without the URL (which may hold a key) and each layer that passed it on
		}
		return nil, fmt.Errorf("can't reach %s: %w", who, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return nil, fmt.Errorf("can't read %s's answer: %w", who, err)
	}
	if resp.StatusCode == http.StatusNotModified {
		return resp, nil
	}
	if resp.StatusCode/100 != 2 {
		err := fmt.Errorf("%s says: %s", who, cmp.Or(reason(body), resp.Status))
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound: // 429 and 5xx pass
			return nil, permanent{err}
		}
		return nil, err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fmt.Errorf("can't read %s's answer: %w", who, err)
	}
	return resp, nil
}

// reason is what an error answer says: Open-Meteo's reason, OpenWeatherMap's and Pirate Weather's message,
// WeatherAPI.com's error.message.
func reason(b []byte) string {
	var e struct {
		Reason, Message string
		Error           struct{ Message string }
	}
	json.Unmarshal(b, &e) // Open-Meteo's "error": true doesn't fit, and is skipped
	return cmp.Or(e.Reason, e.Message, e.Error.Message)
}

// forecast is the weather now and the forecast for a place, as Open-Meteo answers (its names), its times in Unix
// seconds; every source's answer becomes one. A value a source doesn't give is nil.
type forecast struct {
	Timezone  string   `json:"timezone"`
	Abbr      string   `json:"timezone_abbreviation"`
	Offset    int      `json:"utc_offset_seconds"`
	Elevation *float64 `json:"elevation"`
	Current   current  `json:"current"` // without a time, it's the hour under way of Hourly (MET Norway)
	Hourly    struct {
		Time     []int64    `json:"time"`
		Temp     []*float64 `json:"temperature_2m"`
		Feels    []*float64 `json:"apparent_temperature"`
		Chance   []*float64 `json:"precipitation_probability"`
		Precip   []*float64 `json:"precipitation"`
		Code     []*float64 `json:"weather_code"`
		Wind     []*float64 `json:"wind_speed_10m"`
		IsDay    []*float64 `json:"is_day"`
		Humidity []*float64 `json:"relative_humidity_2m"` // these for the weather now of a source without one
		Dew      []*float64 `json:"dew_point_2m"`
		Pressure []*float64 `json:"pressure_msl"`
		Clouds   []*float64 `json:"cloud_cover"`
		Gusts    []*float64 `json:"wind_gusts_10m"`
		WindDir  []*float64 `json:"wind_direction_10m"`
	} `json:"hourly"`
	Daily struct {
		Time     []int64    `json:"time"` // the day's midnight
		Code     []*float64 `json:"weather_code"`
		High     []*float64 `json:"temperature_2m_max"`
		Low      []*float64 `json:"temperature_2m_min"`
		Chance   []*float64 `json:"precipitation_probability_max"`
		Precip   []*float64 `json:"precipitation_sum"`
		Wind     []*float64 `json:"wind_speed_10m_max"`
		UV       []*float64 `json:"uv_index_max"`
		Sunrise  []*float64 `json:"sunrise"`
		Sunset   []*float64 `json:"sunset"`
		Daylight []*float64 `json:"daylight_duration"`
	} `json:"daily"`
}

type current struct {
	Time     int64    `json:"time"`
	Temp     *float64 `json:"temperature_2m"`
	Feels    *float64 `json:"apparent_temperature"`
	Humidity *float64 `json:"relative_humidity_2m"`
	Dew      *float64 `json:"dew_point_2m"`
	IsDay    *float64 `json:"is_day"`
	Precip   *float64 `json:"precipitation"`
	Code     *float64 `json:"weather_code"`
	Clouds   *float64 `json:"cloud_cover"`
	Pressure *float64 `json:"pressure_msl"`
	Wind     *float64 `json:"wind_speed_10m"`
	WindDir  *float64 `json:"wind_direction_10m"`
	Gusts    *float64 `json:"wind_gusts_10m"`
	UV       *float64 `json:"uv_index"`
}

// hour adds an hour to the forecast. Each value must be its own: toUnits changes them in place.
func (f *forecast) hour(t int64, h current, chance *float64) {
	l := &f.Hourly
	l.Time = append(l.Time, t)
	l.Temp, l.Feels, l.Chance, l.Precip = append(l.Temp, h.Temp), append(l.Feels, h.Feels), append(l.Chance, chance), append(l.Precip, h.Precip)
	l.Code, l.Wind, l.IsDay, l.Humidity = append(l.Code, h.Code), append(l.Wind, h.Wind), append(l.IsDay, h.IsDay), append(l.Humidity, h.Humidity)
	l.Dew, l.Pressure, l.Clouds = append(l.Dew, h.Dew), append(l.Pressure, h.Pressure), append(l.Clouds, h.Clouds)
	l.Gusts, l.WindDir = append(l.Gusts, h.Gusts), append(l.WindDir, h.WindDir)
}

// day is one day of a forecast, for day to add.
type day struct {
	t                                                          int64
	code, high, low, chance, precip, wind, uv, sunrise, sunset *float64
}

func (f *forecast) day(d day) {
	l := &f.Daily
	l.Time, l.Code, l.High, l.Low = append(l.Time, d.t), append(l.Code, d.code), append(l.High, d.high), append(l.Low, d.low)
	l.Chance, l.Precip, l.Wind, l.UV = append(l.Chance, d.chance), append(l.Precip, d.precip), append(l.Wind, d.wind), append(l.UV, d.uv)
	l.Sunrise, l.Sunset, l.Daylight = append(l.Sunrise, d.sunrise), append(l.Sunset, d.sunset), append(l.Daylight, nil)
}

// now is the weather now: the source's own, else the hour under way of the hours, as of t.
func (f *forecast) now(t int64) current {
	if f.Current.Time != 0 {
		return f.Current
	}
	h := f.Hourly
	for i, ht := range h.Time {
		if ht+3600 > t || i == len(h.Time)-1 {
			return current{Time: ht, Temp: at(h.Temp, i), Feels: at(h.Feels, i), Humidity: at(h.Humidity, i), Dew: at(h.Dew, i),
				IsDay: at(h.IsDay, i), Precip: at(h.Precip, i), Code: at(h.Code, i), Clouds: at(h.Clouds, i), Pressure: at(h.Pressure, i),
				Wind: at(h.Wind, i), WindDir: at(h.WindDir, i), Gusts: at(h.Gusts, i)}
		}
	}
	return current{}
}

// speed is each wind setting's unit in m/s.
var speed = map[string]float64{"m/s": 1, "km/h": 1 / 3.6, "mph": 0.44704, "knots": 0.514444}

// toUnits turns a forecast in °C, mm and wind in windFrom into the settings' units.
func (f *forecast) toUnits(c config, windFrom string) {
	each := func(fn func(float64) float64, lists ...[]*float64) {
		for _, l := range lists {
			for _, v := range l {
				if v != nil {
					*v = fn(*v)
				}
			}
		}
	}
	cur := &f.Current
	if c.fahrenheit {
		toF := func(x float64) float64 { return x*9/5 + 32 }
		toIn := func(x float64) float64 { return x / 25.4 }
		each(toF, []*float64{cur.Temp, cur.Feels, cur.Dew}, f.Hourly.Temp, f.Hourly.Feels, f.Hourly.Dew, f.Daily.High, f.Daily.Low)
		each(toIn, []*float64{cur.Precip}, f.Hourly.Precip, f.Daily.Precip)
	}
	if k := speed[windFrom] / speed[c.wind]; k != 1 {
		each(func(x float64) float64 { return x * k }, []*float64{cur.Wind, cur.Gusts}, f.Hourly.Wind, f.Hourly.Gusts, f.Daily.Wind)
	}
}

// v is a new value of its own.
func v(x float64) *float64 { return &x }

// midnight is the start of the day t is in, where loc is.
func midnight(t int64, loc *time.Location) int64 {
	y, m, d := time.Unix(t, 0).In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc).Unix()
}

// enough says whether a forecast has hours and days.
func enough(f *forecast, who string) error {
	if len(f.Hourly.Time) == 0 || len(f.Daily.Time) == 0 {
		return fmt.Errorf("%s sent no forecast", who)
	}
	return nil
}
