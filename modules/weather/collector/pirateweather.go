package main

// Pirate Weather: Dark Sky's API, open source, the weather now, 48 hours (168 asked for more) and 8 days in one
// request. The key goes in a header, so it's in no URL.

import (
	"context"
	"strings"
)

const pirateURL = "https://api.pirateweather.net/forecast"

type pwPoint struct {
	Time     int64    `json:"time"`
	Icon     string   `json:"icon"`
	Temp     *float64 `json:"temperature"`
	Feels    *float64 `json:"apparentTemperature"`
	Dew      *float64 `json:"dewPoint"`
	Humidity *float64 `json:"humidity"` // 0 to 1, as cloudCover and precipProbability
	Pressure *float64 `json:"pressure"`
	Wind     *float64 `json:"windSpeed"`
	Gusts    *float64 `json:"windGust"`
	WindDir  *float64 `json:"windBearing"` // where it comes from, as Dark Sky's
	Clouds   *float64 `json:"cloudCover"`
	UV       *float64 `json:"uvIndex"`
	Precip   *float64 `json:"precipIntensity"` // mm an hour, as water
	Chance   *float64 `json:"precipProbability"`
	High     *float64 `json:"temperatureMax"` // the days': midnight to midnight
	Low      *float64 `json:"temperatureMin"`
	Sunrise  *float64 `json:"sunriseTime"`
	Sunset   *float64 `json:"sunsetTime"`
}

type pwAnswer struct {
	Timezone  string   `json:"timezone"`
	Offset    float64  `json:"offset"` // hours
	Elevation *float64 `json:"elevation"`
	Currently pwPoint  `json:"currently"`
	Hourly    struct {
		Data []pwPoint `json:"data"`
	} `json:"hourly"`
	Daily struct {
		Data []pwPoint `json:"data"`
	} `json:"daily"`
}

func pirateWeather(ctx context.Context, a api, c config, s *spot) (*forecast, error) {
	u := a.pirateURL + "/key/" + ftoa(s.Lat) + "," + ftoa(s.Lon) + "?units=si&exclude=minutely,alerts"
	if c.hours > 48 {
		u += "&extend=hourly"
	}
	var r pwAnswer
	if _, err := a.call(ctx, "Pirate Weather", u, map[string]string{"apikey": c.key}, &r); err != nil {
		return nil, err
	}
	f := &forecast{Timezone: r.Timezone, Offset: int(r.Offset * 3600), Elevation: r.Elevation}
	loc := f.location()
	for _, d := range r.Daily.Data {
		d.fix()
		// Its days' wind is no day's strongest, and their rain and snow are snow's depth, not its water: they stay out.
		f.day(day{t: midnight(d.Time, loc), code: pwCode(d.Icon), high: d.High, low: d.Low, chance: d.Chance, uv: d.UV,
			sunrise: d.Sunrise, sunset: d.Sunset})
	}
	// isDay is whether the sun is up then, by the icon, else by the day's sunrise and sunset.
	isDay := func(p pwPoint) *float64 {
		switch {
		case strings.HasSuffix(p.Icon, "-day"):
			return v(1)
		case strings.HasSuffix(p.Icon, "-night"):
			return v(0)
		}
		for i, t := range f.Daily.Time {
			rise, set := f.Daily.Sunrise[i], f.Daily.Sunset[i]
			if rise != nil && set != nil && p.Time >= t && p.Time < t+86400 {
				if p.Time >= int64(*rise) && p.Time < int64(*set) {
					return v(1)
				}
				return v(0)
			}
		}
		return nil
	}
	cur := r.Currently
	cur.fix()
	f.Current = current{Time: cur.Time, Temp: cur.Temp, Feels: cur.Feels, Humidity: cur.Humidity, Dew: cur.Dew, IsDay: isDay(cur),
		Precip: cur.Precip, Code: pwCode(cur.Icon), Clouds: cur.Clouds, Pressure: cur.Pressure, Wind: cur.Wind, WindDir: cur.WindDir,
		Gusts: cur.Gusts, UV: cur.UV}
	for _, h := range r.Hourly.Data {
		h.fix()
		f.hour(h.Time, current{Temp: h.Temp, Feels: h.Feels, Humidity: h.Humidity, Dew: h.Dew, IsDay: isDay(h), Precip: h.Precip,
			Code: pwCode(h.Icon), Clouds: h.Clouds, Pressure: h.Pressure, Wind: h.Wind, WindDir: h.WindDir, Gusts: h.Gusts}, h.Chance)
	}
	f.toUnits(c, "m/s")
	return f, enough(f, "Pirate Weather")
}

// fix leaves out what Pirate Weather marks as missing (-999), and gives its fractions as percentages.
func (p *pwPoint) fix() {
	for _, x := range []**float64{&p.Temp, &p.Feels, &p.Dew, &p.Humidity, &p.Pressure, &p.Wind, &p.Gusts, &p.WindDir, &p.Clouds, &p.UV,
		&p.Precip, &p.Chance, &p.High, &p.Low, &p.Sunrise, &p.Sunset} {
		if *x != nil && **x <= -999 {
			*x = nil
		}
	}
	for _, x := range []*float64{p.Humidity, p.Clouds, p.Chance} {
		if x != nil {
			*x *= 100
		}
	}
}

// pwCode is a Pirate Weather icon as a WMO weather code; nil for wind, hail and none, which have none.
func pwCode(icon string) *float64 {
	icon = strings.TrimSuffix(strings.TrimSuffix(icon, "-day"), "-night")
	if n, ok := map[string]float64{"clear": 0, "partly-cloudy": 2, "cloudy": 3, "fog": 45, "rain": 63, "sleet": 69, "snow": 73,
		"thunderstorm": 95}[icon]; ok {
		return v(n)
	}
	return nil
}
