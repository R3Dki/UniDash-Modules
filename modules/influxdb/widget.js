import * as ui from '/static/ui.js';

// The same widget in every data-source module (prometheus, influxdb, sql, jsonapi). Polled values arrive as log
// lines: { labels: { name, ...the series' labels }, fields: { value } }, or, for a query that failed or found nothing,
// { level, line, fields: { query } } with no name label.

const OWN = new Set(['name', 'feed', 'module', 'agent', 'level']); // labels that don't tell a query's series apart

// show gives numbers about four significant digits.
const show = v => typeof v !== 'number' ? String(v ?? '—')
  : ui.format(v, { digits: Number.isInteger(v) ? 0 : Math.max(0, Math.min(4, 3 - Math.floor(Math.log10(Math.abs(v)) || 0))) });

// The latest value of each polled query, a row per series, with a sparkline of its recent values. A query that fails
// or finds nothing says why until it has a value again.
export default class extends HTMLElement {
  connectedCallback() {
    if (this.table) return; // it can be moved, and so connected again
    this.rows = new Map(); // series → { name, query, spark, value, error, tone }
    this.table = ui.table([
      { key: 'name', label: 'Query' },
      { key: 'spark', label: 'Recent', format: v => v },
      { key: 'value', label: 'Value', align: 'right', format: (v, r) => r.error ? ui.text(r.error, { tone: r.tone, size: 'sm' }) : show(v) },
    ], [], { empty: "No values yet: add queries in this source's settings", sort: true });
    this.append(this.table);
  }

  row(key, query) {
    let r = this.rows.get(key);
    if (!r) this.rows.set(key, r = { name: key, query, spark: ui.sparkline([], { height: 24 }) });
    return r;
  }

  push(d) {
    this.connectedCallback();
    const labels = d.labels || {}, fields = d.fields || {}, query = labels.name;
    if (query == null) {
      const q = String(fields.query ?? '?'), error = String(d.line ?? '').replace(q + ': ', '');
      const mine = [...this.rows.values()].filter(r => r.query === q);
      for (const r of mine.length ? mine : [this.row(q, q)]) Object.assign(r, { error, tone: d.level === 'warn' ? 'warn' : 'bad' });
    } else {
      const own = Object.entries(labels).filter(([k]) => !OWN.has(k)).map(([k, v]) => `${k}="${v}"`);
      const key = own.length ? `${query}{${own.join(',')}}` : query;
      if (key !== query && this.rows.get(query)?.value === undefined) this.rows.delete(query); // its error placeholder
      const r = this.row(key, query);
      Object.assign(r, { value: fields.value, error: '' });
      if (typeof fields.value === 'number') r.spark.push(fields.value);
    }
    if (!this.pending) {
      this.pending = true;
      requestAnimationFrame(() => { this.pending = false; this.table.set([...this.rows.values()]); });
    }
  }
}
