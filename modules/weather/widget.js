import { addStyle } from '/static/app.js';
import * as ui from '/static/ui.js';

addStyle('w-weather .ui-grid { text-align: center; }');

// WMO weather codes, as Open-Meteo reports them.
function sky(c) {
  if (c === 0) return ['Clear', '☀️'];
  if (c <= 2) return ['Partly cloudy', '⛅'];
  if (c === 3) return ['Overcast', '☁️'];
  if (c <= 48) return ['Fog', '🌫️'];
  if (c <= 57) return ['Drizzle', '🌦️'];
  if (c <= 67) return ['Rain', '🌧️'];
  if (c <= 77) return ['Snow', '🌨️'];
  if (c <= 82) return ['Showers', '🌦️'];
  if (c <= 86) return ['Snow showers', '🌨️'];
  return ['Thunderstorm', '⛈️'];
}

// The weather now, with the place, and the next days' forecast.
export default class extends HTMLElement {
  push(d) {
    const f = d.forecast, now = f.current, day = f.daily, unit = f.current_units.temperature_2m;
    const [label, icon] = sky(now.weather_code);
    const symbol = ui.text(icon, { size: 'xl' });
    symbol.setAttribute('aria-hidden', 'true');
    this.replaceChildren(ui.col(
      ui.row(symbol, ui.stat(Math.round(now.temperature_2m), { unit, digits: 0, size: 'lg',
        sub: `${label} · feels ${Math.round(now.apparent_temperature)}° · wind ${Math.round(now.wind_speed_10m)} km/h · ${now.relative_humidity_2m}%` })),
      d.place && ui.text(d.place, { muted: true, size: 'sm' }),
      day && ui.grid(day.time.length, ...day.time.map((t, i) => { // a message refilled from the history has no forecast
        const [dl, di] = sky(day.weather_code[i]), mark = ui.text(di);
        mark.setAttribute('role', 'img');
        mark.setAttribute('aria-label', dl);
        return ui.col(ui.text(new Date(t + 'T12:00').toLocaleDateString(undefined, { weekday: 'short' }), { muted: true, size: 'sm' }), mark,
          ui.text(`${Math.round(day.temperature_2m_max[i])}° / ${Math.round(day.temperature_2m_min[i])}°`, { size: 'sm' }));
      }))));
  }
}
