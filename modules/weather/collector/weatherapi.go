package main

// WeatherAPI.com's forecast: the weather now, and hours and days in one request, up to 14 days (3 on the free plan).

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

const weatherapiURL = "https://api.weatherapi.com/v1/forecast.json"

type waPoint struct {
	Time      int64    `json:"time_epoch"`
	Updated   int64    `json:"last_updated_epoch"`
	Temp      *float64 `json:"temp_c"`
	Feels     *float64 `json:"feelslike_c"`
	Humidity  *float64 `json:"humidity"`
	Dew       *float64 `json:"dewpoint_c"`
	Wind      *float64 `json:"wind_kph"`
	WindDir   *float64 `json:"wind_degree"`
	Gusts     *float64 `json:"gust_kph"`
	Pressure  *float64 `json:"pressure_mb"`
	Precip    *float64 `json:"precip_mm"`
	Clouds    *float64 `json:"cloud"`
	UV        *float64 `json:"uv"`
	IsDay     *float64 `json:"is_day"`
	Rain      *float64 `json:"chance_of_rain"`
	Snow      *float64 `json:"chance_of_snow"`
	Condition struct {
		Code int `json:"code"`
	} `json:"condition"`
}

type waAnswer struct {
	Location struct {
		TZ string `json:"tz_id"`
	} `json:"location"`
	Current  waPoint `json:"current"`
	Forecast struct {
		Forecastday []struct {
			Date string `json:"date"`
			Day  struct {
				High      *float64 `json:"maxtemp_c"`
				Low       *float64 `json:"mintemp_c"`
				Wind      *float64 `json:"maxwind_kph"`
				Precip    *float64 `json:"totalprecip_mm"`
				Rain      *float64 `json:"daily_chance_of_rain"`
				Snow      *float64 `json:"daily_chance_of_snow"`
				UV        *float64 `json:"uv"`
				Condition struct {
					Code int `json:"code"`
				} `json:"condition"`
			} `json:"day"`
			Astro struct {
				Sunrise string `json:"sunrise"` // 07:51 AM, or No sunrise
				Sunset  string `json:"sunset"`
			} `json:"astro"`
			Hour []waPoint `json:"hour"`
		} `json:"forecastday"`
	} `json:"forecast"`
}

func weatherAPI(ctx context.Context, a api, c config, s *spot) (*forecast, error) {
	q := url.Values{"key": {c.key}, "q": {ftoa(s.Lat) + "," + ftoa(s.Lon)}, "days": {strconv.Itoa(c.forecastDays(14))}, "aqi": {"no"}, "alerts": {"no"}}
	var r waAnswer
	if _, err := a.call(ctx, "WeatherAPI.com", a.weatherapiURL+"?"+q.Encode(), nil, &r); err != nil {
		return nil, err
	}
	f := &forecast{Timezone: r.Location.TZ}
	loc := f.location()
	cur := r.Current
	f.Current = current{Time: cur.Updated, Temp: cur.Temp, Feels: cur.Feels, Humidity: cur.Humidity, Dew: cur.Dew, IsDay: cur.IsDay,
		Precip: cur.Precip, Code: waCode(cur.Condition.Code), Clouds: cur.Clouds, Pressure: cur.Pressure, Wind: cur.Wind, WindDir: cur.WindDir,
		Gusts: cur.Gusts, UV: cur.UV}
	for _, fd := range r.Forecast.Forecastday {
		for _, h := range fd.Hour {
			f.hour(h.Time, current{Temp: h.Temp, Feels: h.Feels, Humidity: h.Humidity, Dew: h.Dew, IsDay: h.IsDay, Precip: h.Precip,
				Code: waCode(h.Condition.Code), Clouds: h.Clouds, Pressure: h.Pressure, Wind: h.Wind, WindDir: h.WindDir, Gusts: h.Gusts}, most(h.Rain, h.Snow, 1))
		}
		date, err := time.ParseInLocation(time.DateOnly, fd.Date, loc)
		if err != nil {
			continue
		}
		clock := func(s string) *float64 {
			t, err := time.ParseInLocation("2006-01-02 03:04 PM", fd.Date+" "+s, loc)
			if err != nil {
				return nil // No sunrise, in the polar night
			}
			return v(float64(t.Unix()))
		}
		d := fd.Day
		f.day(day{t: date.Unix(), code: waCode(d.Condition.Code), high: d.High, low: d.Low, chance: most(d.Rain, d.Snow, 1), precip: d.Precip,
			wind: d.Wind, uv: d.UV, sunrise: clock(fd.Astro.Sunrise), sunset: clock(fd.Astro.Sunset)})
	}
	f.toUnits(c, "km/h")
	return f, enough(f, "WeatherAPI.com")
}

// waCode is a WeatherAPI.com condition as a WMO weather code; nil for one it doesn't know.
func waCode(code int) *float64 {
	if n, ok := waCodes[code]; ok {
		return v(n)
	}
	return nil
}

var waCodes = map[int]float64{
	1000: 0, 1003: 2, 1006: 3, 1009: 3, 1030: 10, 1063: 80, 1066: 85, 1069: 83, 1072: 56, 1087: 95, 1114: 73, 1117: 75,
	1135: 45, 1147: 48, 1150: 51, 1153: 51, 1168: 56, 1171: 57, 1180: 61, 1183: 61, 1186: 63, 1189: 63, 1192: 65, 1195: 65,
	1198: 66, 1201: 67, 1204: 68, 1207: 69, 1210: 71, 1213: 71, 1216: 73, 1219: 73, 1222: 75, 1225: 75, 1237: 79,
	1240: 80, 1243: 81, 1246: 82, 1249: 83, 1252: 84, 1255: 85, 1258: 86, 1261: 79, 1264: 79,
	1273: 95, 1276: 95, 1279: 95, 1282: 95,
}
