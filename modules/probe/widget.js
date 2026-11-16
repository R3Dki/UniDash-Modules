import { addStyle } from '/static/app.js';
import * as ui from '/static/ui.js';

// The probe's widget: a row per check, with each place's status, latest time and a sparkline of recent runs, the days
// its certificate has left, and why it fails. On a */probe card, every machine running the module is a place, side by
// side, so the same checks from several agents compare at a glance.

addStyle(`w-probe .ui-sparkline { min-width: 72px; }`);

const KEEP = 60; // runs per check and place in a sparkline
const placeOf = feed => {
  const [src, name] = feed.split('/');
  return src === 'server' ? name : src;
};
const ms = s => s == null ? '—' : ui.format(s * 1000, { digits: s < 0.01 ? 1 : 0, unit: 'ms' });
const days = d => d == null ? '' : ui.badge(ui.format(Math.floor(d), { unit: 'd' }), d < 7 ? 'bad' : d < 21 ? 'warn' : 'good');

function cell(p) {
  if (!p) return '';
  const light = ui.indicator(p.up ? 'good' : 'bad', { label: ms(p.last) });
  if (p.error || p.note) ui.tooltip(light, p.error || p.note);
  return ui.col({ gap: 2 }, light, ui.sparkline(p.times, { height: 18, keep: KEEP, tone: p.up ? undefined : 'bad' }),
    p.error && ui.text(p.error.length > 90 ? p.error.slice(0, 90) + '…' : p.error, { size: 'sm', tone: 'bad' }));
}

export default class extends HTMLElement {
  connectedCallback() {
    if (this.checks) return; // it can be moved, and so connected again
    this.checks = new Map(); // name → { type, target, days, at: Map(place → { up, last, times, error, note }) }
    this.places = [];
    this.note = '';
    this.head = ui.text('', { size: 'sm', muted: true });
    this.body = ui.col();
    this.append(ui.col(this.head, this.body));
    this.draw();
  }

  push(d, feed) {
    const at = placeOf(feed || this.feed);
    if (!this.places.includes(at)) this.places = [...this.places, at].sort();
    if (d.checks) {
      for (const [name, c] of this.checks) {
        if (name in d.checks) continue;
        c.at.delete(at); // no longer in that place's settings
        if (!c.at.size) this.checks.delete(name);
      }
    }
    if (d.check) {
      let c = this.checks.get(d.check);
      if (!c) this.checks.set(d.check, c = { at: new Map() });
      c.type = d.type;
      c.target = d.target ?? c.target;
      if (d.days_left != null) c.days = d.days_left;
      const p = c.at.get(at) || { times: [] };
      Object.assign(p, { up: d.up, last: d.duration, error: d.error, note: d.note, times: [...p.times, d.duration].slice(-KEEP) });
      c.at.set(at, p);
    }
    this.note = d.check ? '' : d.note || this.note;
    this.pending ||= requestAnimationFrame(() => {
      this.pending = 0;
      this.draw();
    });
  }

  draw() {
    const rows = [...this.checks].sort(([a], [b]) => a.localeCompare(b)).map(([name, c]) => ({ name, ...c }));
    if (!rows.length) {
      this.head.set('');
      return this.body.replaceChildren(ui.empty(this.note || 'No results yet'));
    }
    const up = rows.filter(r => [...r.at.values()].every(p => p.up)).length;
    this.head.set(`${up} of ${rows.length} up` + (this.places.length > 1 ? ` · from ${this.places.join(', ')}` : ''), up < rows.length ? 'bad' : undefined);
    const cols = [
      { key: 'name', label: 'Check', format: (v, r) => ui.col({ gap: 2 }, ui.text(v, { weight: 600 }), ui.text(r.target || r.type, { size: 'sm', muted: true })) },
      ...this.places.map(at => ({ key: at, label: this.places.length === 1 ? 'Status' : at, format: (_, r) => cell(r.at.get(at)) })),
    ];
    if (rows.some(r => r.days != null)) cols.push({ key: 'days', label: 'Days left', format: days });
    this.body.replaceChildren(ui.table(cols, rows, { striped: true }));
  }
}
