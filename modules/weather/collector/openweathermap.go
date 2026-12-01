package main

// OpenWeatherMap's One Call API 3.0: the weather now, 48 hours and 8 days in one request. It needs a key with the
// "One Call by Call" subscription (1,000 calls a day free); the free plan's key alone is refused.

import (
	"context"
	"net/url"
	"strings"
)

const owmURL = "https://api.openweathermap.org/data/3.0/onecall"

type owmSky []struct {
	ID   int    `json:"id"`
	Icon string `json:"icon"` // ending in d by day, n at night
}

type owmPoint struct {
	Dt       int64    `json:"dt"`
	Temp     *float64 `json:"temp"`
	Feels    *float64 `json:"feels_like"`
	Pressure *float64 `json:"pressure"`
	Humidity *float64 `json:"humidity"`
	Dew      *float64 `json:"dew_point"`
	UV       *float64 `json:"uvi"`
	Clouds   *float64 `json:"clouds"`
	Wind     *float64 `json:"wind_speed"`
	Gusts    *float64 `json:"wind_gust"`
	WindDir  *float64 `json:"wind_deg"`
	Pop      *float64 `json:"pop"` // 0 to 1
	Rain     *struct {
		H1 float64 `json:"1h"`
	} `json:"rain"` // there only when it rains
	Snow *struct {
		H1 float64 `json:"1h"`
	} `json:"snow"`
	Weather owmSky `json:"weather"`
}

// precip is the rain and snow of the last hour (the weather now) or the coming one, 0 when it gives none.
func (p owmPoint) precip() *float64 {
	x := 0.0
	if p.Rain != nil {
		x += p.Rain.H1
	}
	if p.Snow != nil {
		x += p.Snow.H1
	}
	return v(x)
}

type owmAnswer struct {
	Timezone string     `json:"timezone"`
	Offset   int        `json:"timezone_offset"`
	Current  owmPoint   `json:"current"`
	Hourly   []owmPoint `json:"hourly"`
	Daily    []struct {
		Dt      int64    `json:"dt"`
		Sunrise *float64 `json:"sunrise"`
		Sunset  *float64 `json:"sunset"`
		Temp    struct {
			Min *float64 `json:"min"`
			Max *float64 `json:"max"`
		} `json:"temp"`
		UV      *float64 `json:"uvi"`
		Pop     *float64 `json:"pop"`
		Rain    *float64 `json:"rain"`
		Snow    *float64 `json:"snow"`
		Weather owmSky   `json:"weather"`
	} `json:"daily"`
}

func openWeatherMap(ctx context.Context, a api, c config, s *spot) (*forecast, error) {
	q := url.Values{"lat": {ftoa(s.Lat)}, "lon": {ftoa(s.Lon)}, "appid": {c.key}, "units": {"metric"}, "exclude": {"minutely,alerts"}}
	var r owmAnswer
	if _, err := a.call(ctx, "OpenWeatherMap", a.owmURL+"?"+q.Encode(), nil, &r); err != nil {
		return nil, err
	}
	f := &forecast{Timezone: r.Timezone, Offset: r.Offset}
	loc := f.location()
	pct := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		return v(*p * 100)
	}
	cur := r.Current
	isDay, code := cur.Weather.sky()
	f.Current = current{Time: cur.Dt, Temp: cur.Temp, Feels: cur.Feels, Humidity: cur.Humidity, Dew: cur.Dew, IsDay: isDay,
		Precip: cur.precip(), Code: code, Clouds: cur.Clouds, Pressure: cur.Pressure, Wind: cur.Wind, WindDir: cur.WindDir, Gusts: cur.Gusts, UV: cur.UV}
	for _, h := range r.Hourly {
		isDay, code := h.Weather.sky()
		f.hour(h.Dt, current{Temp: h.Temp, Feels: h.Feels, Humidity: h.Humidity, Dew: h.Dew, IsDay: isDay, Precip: h.precip(), Code: code,
			Clouds: h.Clouds, Pressure: h.Pressure, Wind: h.Wind, WindDir: h.WindDir, Gusts: h.Gusts}, pct(h.Pop))
	}
	for _, d := range r.Daily {
		_, code := d.Weather.sky()
		precip := 0.0 // as for the hours: none said is none
		for _, x := range []*float64{d.Rain, d.Snow} {
			if x != nil {
				precip += *x
			}
		}
		// Its days' wind is no day's strongest, so it stays out.
		f.day(day{t: midnight(d.Dt, loc), code: code, high: d.Temp.Max, low: d.Temp.Min, chance: pct(d.Pop), precip: v(precip),
			uv: d.UV, sunrise: d.Sunrise, sunset: d.Sunset})
	}
	f.toUnits(c, "m/s")
	return f, enough(f, "OpenWeatherMap")
}

// sky is OpenWeatherMap's weather as whether it's day and a WMO weather code; nil for what it doesn't say.
func (w owmSky) sky() (isDay, code *float64) {
	if len(w) == 0 {
		return nil, nil
	}
	switch {
	case strings.HasSuffix(w[0].Icon, "d"):
		isDay = v(1)
	case strings.HasSuffix(w[0].Icon, "n"):
		isDay = v(0)
	}
	id := w[0].ID
	if n, ok := owmCodes[id]; ok {
		return isDay, v(n)
	}
	if id >= 200 && id < 300 {
		return isDay, v(95)
	}
	return isDay, nil
}

var owmCodes = map[int]float64{
	300: 51, 310: 51, 301: 53, 311: 53, 313: 53, 321: 53, 302: 55, 312: 55, 314: 55,
	500: 61, 501: 63, 502: 65, 503: 65, 504: 65, 511: 66, 520: 80, 521: 81, 522: 82, 531: 82,
	600: 71, 601: 73, 602: 75, 611: 68, 612: 83, 613: 84, 615: 68, 616: 69, 620: 85, 621: 85, 622: 86,
	701: 10, 711: 4, 721: 5, 731: 6, 741: 45, 751: 6, 761: 6,
	800: 0, 801: 1, 802: 2, 803: 2, 804: 3,
}
