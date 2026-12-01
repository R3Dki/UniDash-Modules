package main

// Open-Meteo: the forecast, the default source, and the geocoding that finds places by name for every source. Both
// are free and need no key.

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	forecastURL = "https://api.open-meteo.com/v1/forecast"
	geocodeURL  = "https://geocoding-api.open-meteo.com/v1/search"

	// What it asks for; forecast's fields read them.
	currentVars = "temperature_2m,apparent_temperature,relative_humidity_2m,dew_point_2m,is_day,precipitation,weather_code,cloud_cover,pressure_msl,wind_speed_10m,wind_direction_10m,wind_gusts_10m,uv_index"
	hourlyVars  = "temperature_2m,apparent_temperature,precipitation_probability,precipitation,weather_code,wind_speed_10m,is_day"
	dailyVars   = "weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max,precipitation_sum,wind_speed_10m_max,uv_index_max,sunrise,sunset,daylight_duration"
)

// get asks one of Open-Meteo's APIs and reads its JSON answer into v.
func (a api) get(ctx context.Context, base string, q url.Values, v any) error {
	_, err := a.call(ctx, "Open-Meteo", base+"?"+q.Encode(), nil, v)
	return err
}

// query is the forecast's request for a place, in the settings' units.
func (c config) query(p place) url.Values {
	q := url.Values{"latitude": {ftoa(p.Lat)}, "longitude": {ftoa(p.Lon)}, "timezone": {"auto"}, "timeformat": {"unixtime"},
		"current": {currentVars}, "hourly": {hourlyVars}, "daily": {dailyVars}, "wind_speed_unit": {windUnits[c.wind][0]},
		"forecast_days": {strconv.Itoa(c.forecastDays(16))}}
	if c.fahrenheit {
		q.Set("temperature_unit", "fahrenheit")
		q.Set("precipitation_unit", "inch")
	}
	return q
}

// openMeteo is the Open-Meteo source.
func openMeteo(ctx context.Context, a api, c config, s *spot) (*forecast, error) {
	return a.forecast(ctx, c.query(s.place))
}

// forecast asks for the weather now and the forecast.
func (a api) forecast(ctx context.Context, q url.Values) (*forecast, error) {
	f := new(forecast)
	if err := a.get(ctx, a.forecastURL, q, f); err != nil {
		return nil, err
	}
	return f, enough(f, "Open-Meteo")
}

// zone is a place's time zone, for a source without one; "" when it can't be had.
func (a api) zone(ctx context.Context, p place) string {
	var r struct {
		Timezone string `json:"timezone"`
	}
	q := url.Values{"latitude": {ftoa(p.Lat)}, "longitude": {ftoa(p.Lon)}, "timezone": {"auto"}, "forecast_days": {"1"}}
	if a.get(ctx, a.forecastURL, q, &r) != nil {
		return ""
	}
	return r.Timezone
}

type geoResult struct {
	Name        string  `json:"name"`
	Lat         float64 `json:"latitude"`
	Lon         float64 `json:"longitude"`
	Country     string  `json:"country"`
	CountryCode string  `json:"country_code"`
	Admin1      string  `json:"admin1"`
	Admin2      string  `json:"admin2"`
	Timezone    string  `json:"timezone"`
}

// search finds up to n places by name or postal code, best first: "Paris", or "Paris, FR" and "Springfield,
// Illinois" to say which one, where what follows a comma must be its country, country code, region or district. Their
// names have the region when it's asked for, or always with full, so a list of them tells them apart.
func (a api) search(ctx context.Context, text string, n int, full bool) ([]place, error) {
	parts := strings.Split(text, ",")
	var want []string
	for _, p := range parts[1:] {
		if p = strings.TrimSpace(p); p != "" {
			want = append(want, p)
		}
	}
	q := url.Values{"name": {strings.TrimSpace(parts[0])}, "count": {strconv.Itoa(n)}, "format": {"json"}}
	if len(want) > 0 {
		q.Set("count", "50") // the best matches first; keep those in the region asked for
	}
	var r struct {
		Results []geoResult `json:"results"`
	}
	if err := a.get(ctx, a.geocodeURL, q, &r); err != nil {
		return nil, err
	}
	var out []place
	for _, g := range r.Results {
		if !g.in(want) || len(out) == n {
			continue
		}
		name := []string{g.Name}
		if g.Admin1 != "" && g.Admin1 != g.Name && (full || slices.ContainsFunc(want, func(w string) bool { return strings.EqualFold(w, g.Admin1) })) {
			name = append(name, g.Admin1) // which Springfield
		}
		if g.Country != "" {
			name = append(name, g.Country)
		}
		out = append(out, place{Name: strings.Join(name, ", "), Lat: g.Lat, Lon: g.Lon, TZ: g.Timezone})
	}
	return out, nil
}

// locate finds a city, as search does: the best match.
func (a api) locate(ctx context.Context, city string) (place, error) {
	found, err := a.search(ctx, city, 1, false)
	if err != nil {
		return place{}, err
	}
	if len(found) == 0 {
		return place{}, permanent{fmt.Errorf("can't find the city %q; check its spelling, or give its latitude and longitude", city)}
	}
	return found[0], nil
}

// in says whether a place is in each of the regions: its country, country code, region or district.
func (g geoResult) in(regions []string) bool {
	for _, r := range regions {
		if !slices.ContainsFunc([]string{g.CountryCode, g.Country, g.Admin1, g.Admin2}, func(s string) bool { return strings.EqualFold(s, r) }) {
			return false
		}
	}
	return true
}
