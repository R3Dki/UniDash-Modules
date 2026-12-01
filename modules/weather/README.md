# Weather

The weather now, the coming hours and the coming days for your places, every 15 minutes. It reads
[Open-Meteo](https://open-meteo.com) unless *Source* picks another (see *Sources*), and needs nothing installed: `run`
starts a small collector built for the machine. Its history keeps the weather now of each place, so the charts go back
as far as your history settings do.

Add it as a server source (*Server settings → Server sources → Add*), then add places on its *Weather places* card or
with *New place* on a *Weather* card (see *Places*). One source forecasts all its places; add a second only for
another source or other units. Or install it on an agent (`sudo unidash module install ./weather`), with that
machine's places.

**Sources**: *Source* picks where the forecasts come from. Each update asks once for each place, so a place costs 96
calls a day at the default 15 minutes, about 2,900 a month. What a source doesn't give shows as missing (—), never as
a guess.

| Source | Key | Free | It doesn't give |
|---|---|---|---|
| [Open-Meteo](https://open-meteo.com) (the default) | none | for non-commercial use, 10,000 calls a day | |
| [MET Norway](https://api.met.no) (yr.no) | none | under 20 calls a second | sunrise and sunset, the UV index, gusts and the chance of rain in some places, day or night for some skies; the coming hours stop after about two and a half days |
| [OpenWeatherMap](https://openweathermap.org/api/one-call-3) | One Call API 3.0 | 1,000 calls a day, then paid by the call | the days' strongest wind; 48 hours and 8 days at most |
| [WeatherAPI.com](https://www.weatherapi.com) | yes | 100,000 calls a month, 3 days (up to 14 on a paid plan) | |
| [Pirate Weather](https://pirateweather.net) | yes | 10,000 calls a month | the days' rain and snow and strongest wind; 48 hours (168 with *Hours ahead* over 48) and 8 days at most |

- Open-Meteo's data is under CC BY 4.0: weather data by Open-Meteo.com. MET Norway's is under CC BY 4.0 and NLOD:
  data from MET Norway. It asks again only after the time MET Norway's answer says, and then only whether there's a
  newer forecast, so it often asks less. It says who asks with the User-Agent `UniDash-weather/2.1`, with no contact,
  as UniDash has no public site. A place typed as coordinates asks Open-Meteo for its time zone once, as MET Norway
  gives none.
- OpenWeatherMap needs the *One Call by Call* subscription on its account (the free plan's key alone is refused); its
  account can cap the calls a day so it stays free. On WeatherAPI.com and Pirate Weather, sign up for a free key.
- Keep within the free calls: at 15 minutes, OpenWeatherMap's cover 10 places, WeatherAPI.com's 34, Pirate Weather's 3.
  *Minutes between updates* makes room for more.
- *Find a place* (the places' search) always asks Open-Meteo's geocoding, whatever the source, and keeps each answer an
  hour.

**Places**: *Weather places* lists them, with *New place*, and *Edit* and *Delete* on each. A place has a *Name*,
what the widgets call it (left empty, the name of the place found, or its coordinates), and *Where* it is, given one
of three ways:

- *Search for a place*: like `Berlin`. Say which one after a comma, with its country, country code, region or
  district: `Paris, FR`, `Springfield, Illinois`. A postal code works too, best with its country: `10115, DE`. Press
  Enter or *Search* and pick one of what it finds. The source searches, on the server, as its *Find a place* button,
  so the viewer must be allowed to press it.
- *Latitude* and *Longitude*: like `52.52` and `13.41` (south and west are negative). The widgets then call it
  `52.52°N, 13.41°E`.
- *Use my location*: where the browser is, to about 10 m, with its time zone. Browsers give it only to pages on HTTPS,
  and ask first.

Each widget's *Place* in Edit picks the place it starts with (the first, without one), and viewers can pick another at
its top. Writing places takes the *Edit places* permission. The settings before places, *City* or *Latitude* and
*Longitude*, move into a first place, `p0`, by themselves, and leave the settings.

**Settings**

- *Source*: Open-Meteo (the default), MET Norway (yr.no), OpenWeatherMap, WeatherAPI.com or Pirate Weather.
- *API key*: for OpenWeatherMap, WeatherAPI.com or Pirate Weather; without it they stop, saying so. It's kept
  secret, and only the collector gets it.
- *Units*: `celsius` (the default) or `fahrenheit`, which also gives rain and snow in inches instead of millimetres.
- *Wind speed in*: km/h (the default), m/s, mph or knots.
- *Minutes between updates*: default 15, at least 5. Open-Meteo's weather now changes every 15 minutes.
- *Hours ahead*: how many coming hours the widgets show, default 24, up to 384.
- *Days ahead*: how many coming days, default 7, up to 16.
- *Weather map*: `off` (the default), `region` or `world`: the grid the *Weather map* widget draws (see *The weather
  map* below).
- *Map grid points*: about how many points the map's grid has, default 60, up to 1000.
- *Hours between map updates*: default 1, up to 24.

**Widgets**

- *Weather*: the weather now, with a symbol and words (by day or at night: ☀️ Sunny, 🌙 Clear), what it feels like,
  wind and humidity, and a table of the coming days with their sky, high, low and chance of rain. *Show* in Edit picks
  the parts, and can add a chart of the coming hours.
- *Weather now*: the weather now, large, and the figures *Show* picks: feels like, humidity, wind (and where it
  comes from), gusts, chance of rain, rain and snow, cloud cover, pressure, dew point, UV index, today's high and low,
  sunrise and sunset. A switch adds the temperature over the dashboard's time range. It grows and shrinks with its
  card.
- *Coming hours*: charts of the temperature (with what it feels like, or without), the chance of rain, how much
  rain and snow, and wind, picked in Edit; or a table of the hours.
- *Coming days*: a table (with sunrise and sunset), a list, or charts of the high and low and the chance of rain.
- *Weather history*: how the weather was over the dashboard's time range: temperature, feels like, dew point,
  humidity, wind, gusts, pressure, rain and snow, cloud cover and UV index. Edit picks what it starts with, and each
  viewer can pick others in its corner menu.
- *Weather places*: the places, with their names, what each was found as, and their coordinates; *New place*, and
  *Edit* and *Delete* in each row's menu.
- *Weather map*: a map of the weather around the first place, or of the whole world, as the *Weather map* setting
  says: temperature, rain and snow, cloud cover, pressure (with isobars), wind or waves in colors, with a legend in
  the source's units. The wind moves over it as particles; on the waves layer the waves do, at sea. A slider goes
  through the coming 12 hours, and hovering shows the weather at that spot. Edit picks the layer it starts with, and
  each viewer can pick another at its top. The wheel or a pinch zooms, and ⌂ goes back to the place. For those who
  ask their system for less motion, the particles stay still as short streaks, and they stop while the map is off
  screen. Reports draw the layer with arrows where the wind blows. Until the setting is on, it says so; when Open-Meteo
  can't be reached, it shows the last map and says how old it is and why.

**The weather map** comes from Open-Meteo's forecast and marine APIs, whatever the source: a grid of points over
the area, each with its temperature, rain and snow, cloud cover, pressure, wind and waves for the coming 12 hours.
`region` is 16° of latitude around the first place (about 1,800 km) and half again as wide; `world` goes from 84°N to
60°S, all the way round. The grid's points are spread about evenly both ways, so 60 points make a region about 10 by
6, and the world's default 500 about 32 by 16.

Open-Meteo counts every point as a call, of its 10,000 free ones a day, so the map is off until you turn it on. Each
update asks for every point's weather, and for waves at sea only: the first update asks at every point once, and
keeps those that had waves. Each update asks for the hours until the next one as well, at no extra cost, so the map
always has the coming 12. A day costs points × 24 ÷ *Hours between map updates* for the weather, and as many again at
most for the waves:

| Weather map | Points | Every | Calls a day, at most |
|---|---|---|---|
| region | 60 (the default) | 1 hour (the default) | 2,880 |
| region | 150 | 2 hours | 3,600 |
| world | 500 (the default) | 6 hours (the default) | 4,000 |
| world | 200 | 3 hours | 3,200 |
| world | 1000 | 12 hours | 4,000 |

The world's defaults are coarser in time than a region's because the global models it comes from update every 6
hours.

Add the source's own forecasts (96 a day for each place from Open-Meteo, at 15 minutes), and keep the total of every source on the server
well under 10,000. The map is kept in the state folder, so a restart doesn't ask again before it's due. When an
update fails it keeps the last map, and the widget says *Showing the map from 2h 1m ago: can't reach Open-Meteo: no
such host*; it tries again after 15 minutes, then 30, then an hour and so on, up to the hours between updates, so a
long outage costs no more calls than the updates would. Each message carries the coming 12 hours of the map: about
half a kilobyte per point (30 KB with 60 points, 250 KB with the world's 500), well under the server's 4 MB limit.
It isn't kept in the history.

**When the source can't be reached**, each place shows the last forecast it had, from the present on (the hours and
days gone are left out), and says how old it is and why: *Showing the forecast from 2h 5m ago: can't reach
Open-Meteo: no such host*. It asks again after 30 seconds, then 1, 2, 4 minutes and so on, up to the time between
updates. It keeps the last forecasts in its state folder, so a restart without a network (a Raspberry Pi starting
before its Wi-Fi) still shows them. With no forecast at all for any place it tries three times in a minute and a
half, then stops with the error, and UniDash starts it again five minutes later, or when you press the widget's
refresh button. A key or a request the source refuses stops it at once, with the source's reason, when no place has a
forecast to show. A place without a position, or with one off the earth, says why on that place, and the others go
on.

**What it sends**: one message per update.

- `source` (its name), the units the figures are in: `unit` (`°C` or `°F`), `windUnit`, `rainUnit` (`mm` or `in`);
  `places`, each place's `id` and `name` in order, for the widgets' *Place*; and `note`, when something is wrong with
  the places as a whole (there are none yet, they can't be read, the old settings can't move into them).
- `at`, each place's forecast by its id (`at.p0`):
  - `place` (its name), `lat`, `lon`, `elevation` (m), `timezone`.
  - The weather now: `temp`, `feels`, `humidity` (%), `dew` (dew point), `wind`, `gusts`, `windDir` (degrees, where
    it comes from) and `windFrom` (`N`, `NE`…), `pressure` (hPa at sea level), `precip` (rain and snow: in the
    last 15 minutes from Open-Meteo, in an hour from the others), `clouds` (%), `uv`, `isDay`, `code` (the WMO
    weather code), `sky` (in words) and `symbol`.
  - `hours`: the coming hours, from the one under way, each with `time` (`Now`, then `15:00`, in the place's time),
    `t` (Unix seconds), `temp`, `feels`, `chance` (of rain, %), `precip`, `wind`, `code`, `sky` and `symbol`.
  - `days`: the coming days, from today, each with `day` (`Today`, then `Mon`), `date`, `high`, `low`, `chance`,
    `precip`, `wind` (the strongest), `uv` (the highest), `sunrise`, `sunset` (`07:51`), `daylight` (seconds),
    `code`, `sky` and `symbol`.
  - `updated` (Unix seconds) is when the forecast was fetched, and `age` how many seconds before the message. The
    last forecast, when a new one couldn't be had, also has `stale: true` and `error`; a place without any has
    `failed: true` and `error`.
- `now`, a row for each place this update got the weather now of, for the history: its `id`, its name as `place`, and
  the weather now's figures.
- `map`, with the *Weather map* setting on: `lat` (the grid's rows, north to south) and `lon` (its columns, west to
  east), `times` (each hour's Unix seconds, from the one under way), `units`, `place` (`name`, `lat`, `lon`), and
  for each of `temp`, `precip`, `clouds` (%), `pressure` (hPa), `wind`, `windDir`, `wave` (height, m or ft),
  `waveDir` and `wavePeriod` (s) a list for each hour of the points' values, row by row (`null` where there's none,
  like waves on land). Directions are where it comes from, in degrees. When the last update failed, `stale` has its
  `error` and the map's `age` (seconds); with no map to show, `map` is only `failed`, with the `error`.
The history saves the `now` rows, by the place's `id`: `place` and the weather now's `temp`, `feels`, `humidity`,
`dew`, `wind`, `gusts`, `windDir`, `pressure`, `precip`, `clouds`, `uv`, `code` and `isDay`. A place's charts follow
its id, so renaming it keeps them; a forecast shown again while the source can't be reached adds nothing. Version 1 passed on Open-Meteo's answer as it came
(`forecast.current.temperature_2m`…); its history stays under those names, and the new charts start afresh.

**Symbols** are emoji, which every browser draws in colour. Reports draw them from a font installed on the server
that has them (Noto Emoji, Symbola); without one they show as boxes, and the words are still there.

**Building**: `run` starts the collector built for the machine from `bin/` (x86-64, 64-bit ARM, and 32-bit ARM from
ARMv6, the older Raspberry Pis). After changing the code in `collector/`, run its tests (`cd collector && go test
./...`) and `./build.sh`, which needs Go and builds all three. It uses Go's standard library only.
