import { h, addStyle, api } from '/static/app.js';
import * as ui from '/static/ui.js';

addStyle(`
w-otlp { display: flex; flex-direction: column; height: 100%; gap: 0.4rem; }
w-otlp .bar { display: flex; gap: 0.4rem; }
w-otlp input, w-otlp select { padding: 0.2rem 0.5rem; font-size: 0.85rem; min-width: 0; }
w-otlp input { flex: 1; }
w-otlp ol { flex: 1; overflow: auto; margin: 0; padding: 0; list-style: none; font: 0.78rem/1.35 ui-monospace, monospace; }
w-otlp li { white-space: pre-wrap; overflow-wrap: anywhere; }
w-otlp time { opacity: 0.5; margin-right: 0.5em; }
w-otlp b { color: var(--accent); font-weight: 500; margin-right: 0.5em; }
w-otlp .src { opacity: 0.7; }
w-otlp .p0, w-otlp .p1, w-otlp .p2, w-otlp .p3 { color: #ff8a7a; }
w-otlp .p4 { color: #ffd27a; }
w-otlp .p7 { opacity: 0.6; }
w-otlp .traces { max-height: 45%; overflow: auto; flex: none; }
w-otlp .rate { margin: 0; font-size: 0.8rem; opacity: 0.75; }
`);

const MAX = 500;
const SRC = ['service_name', 'job', 'app', 'container']; // labels naming where a line came from, first found wins
const SRC_ALL = 'All services';
const TRACES_EVERY = 60e3; // ms between looks for the latest traces

// dur shows nanoseconds as ms or s.
const dur = ns => ns >= 1e9 ? ui.format(ns / 1e9, { digits: 2, unit: 's' }) : ui.format(ns / 1e6, { digits: ns < 1e7 ? 1 : 0, unit: 'ms' });

// Log lines as they come, and above them the latest traces of this source (spans aren't sent to the widget, so it
// asks the span API, which it may when the viewer may search; it hides the list otherwise, or when there are none),
// and how many spans and profiles came in the last minute (the feed sends a count for each batch: {"spans": n, "t"}).
export default class extends HTMLElement {
  connectedCallback() {
    this.setup();
    if (!this.poll) {
      this.poll = setInterval(() => this.loadTraces(), TRACES_EVERY);
      this.loadTraces();
    }
  }

  disconnectedCallback() {
    clearInterval(this.poll);
    this.poll = null;
  }

  async loadTraces() {
    this.count({}); // the last minute moves on even when nothing comes
    if (document.hidden) return;
    const to = new Date(), from = new Date(to - 15 * 60e3);
    try {
      const r = await api('/spans/search?' + new URLSearchParams({ q: '{}', from: from.toISOString(), to: to.toISOString(), limit: '5', feed: this.feed }));
      const list = (r.traces || []).map(t => ({
        id: t.traceId, name: [t.rootService, t.rootName].filter(Boolean).join(': ') || t.traceId, dur: +t.duration || 0,
        err: Object.values(t.services || {}).some(s => s.errors > 0),
      }));
      this.traces.set(list);
      this.tracesBox.hidden = !list.length;
    } catch {
      this.tracesBox.hidden = true; // no log store, may not search, or an older server
    }
  }

  setup() {
    if (this.list) return;
    this.lines = [];
    this.counts = []; // { t, spans, profiles } of the last minute
    this.seen = new Set(); // lines already shown, so a reconnect doesn't repeat them
    this.filter = h('input', { type: 'search', placeholder: 'Filter', 'aria-label': 'Filter log lines', oninput: () => this.draw() });
    this.host = h('select', { 'aria-label': 'Only this host', onchange: () => this.draw() });
    this.src = h('select', { 'aria-label': 'Only this source', onchange: () => this.draw() });
    this.list = h('ol', {});
    this.traces = ui.table([
      { key: 'name', label: 'Latest traces', href: t => '/explore?' + new URLSearchParams({ kind: 'traces', trace: t.id }),
        format: (v, t) => t.err ? h('span', {}, ui.indicator('bad', { label: 'Has errors' }), ' ', v) : v },
      { key: 'dur', label: 'Took', align: 'right', format: dur },
    ], []);
    this.tracesBox = h('div', { class: 'traces', hidden: true }, this.traces);
    this.rate = h('p', { class: 'rate', hidden: true, 'aria-live': 'polite' });
    this.append(h('div', { class: 'bar' }, this.filter, this.host, this.src), this.rate, this.tracesBox, this.list);
  }

  push(d, feed) {
    this.setup();
    if (typeof d.spans === 'number' || typeof d.profiles === 'number') return this.count(d);
    // UniDash sends every line as { ts, line, level, labels, fields }.
    const cursor = feed + d.ts + d.line;
    if (this.seen.has(cursor)) return;
    this.seen.add(cursor);
    const get = k => d.labels?.[k] || d.fields?.[k] || ''; // a label left out of Labels is a field
    this.lines.push({
      cursor,
      time: d.ts ? new Date(d.ts) : new Date(),
      pri: { critical: 2, error: 3, warn: 4, debug: 7, trace: 7 }[d.level] ?? 6,
      host: String(get('host')),
      src: String(SRC.map(get).find(Boolean) || ''),
      msg: String(d.line ?? JSON.stringify(d)),
    });
    if (this.lines.length > MAX) {
      for (const l of this.lines.splice(0, this.lines.length - MAX)) this.seen.delete(l.cursor);
    }
    if (!this.pending) {
      this.pending = true;
      requestAnimationFrame(() => { this.pending = false; this.draw(); });
    }
  }

  // count adds a batch's count; those older than a minute go, also those of an earlier visit sent again.
  count(d) {
    const now = Date.now();
    this.counts = this.counts.filter(c => now - c.t < 60e3);
    if (now - (d.t || now) < 60e3) this.counts.push({ t: d.t || now, spans: d.spans || 0, profiles: d.profiles || 0 });
    const sum = k => this.counts.reduce((n, c) => n + c[k], 0), spans = sum('spans'), profiles = sum('profiles');
    this.rate.textContent = [spans && `${ui.format(spans)} spans`, profiles && `${ui.format(profiles)} profiles`].filter(Boolean).join(' and ') + ' in the last minute';
    this.rate.hidden = !spans && !profiles;
  }

  // options keeps a select's choices to the values seen, with "all" first, keeping the current choice.
  options(sel, all, values) {
    const want = [...new Set(values.filter(Boolean))].sort();
    const have = [...sel.options].slice(1).map(o => o.value);
    if (want.join('\n') === have.join('\n')) return;
    const v = sel.value;
    sel.replaceChildren(h('option', { value: '' }, all), ...want.map(x => h('option', { value: x, selected: x === v }, x)));
  }

  draw() {
    this.options(this.src, SRC_ALL, this.lines.map(l => l.src));
    this.options(this.host, 'All hosts', this.lines.map(l => l.host));
    const q = this.filter.value.toLowerCase(), host = this.host.value, src = this.src.value;
    const atBottom = this.list.scrollHeight - this.list.scrollTop - this.list.clientHeight < 40;
    this.list.replaceChildren(...this.lines
      .filter(l => (!host || l.host === host) && (!src || l.src === src) && (!q || `${l.host} ${l.src} ${l.msg}`.toLowerCase().includes(q)))
      .map(l => h('li', { class: 'p' + l.pri },
        h('time', {}, l.time.toLocaleTimeString()), l.host && h('b', {}, l.host), l.src && h('span', { class: 'src' }, l.src + ': '), l.msg)));
    if (atBottom) this.list.scrollTop = this.list.scrollHeight;
  }
}
