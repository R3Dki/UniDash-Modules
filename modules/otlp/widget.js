import { h, addStyle } from '/static/app.js';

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
`);

const MAX = 500;
const SRC = ['service_name', 'job', 'app', 'container']; // labels naming where a line came from, first found wins
const SRC_ALL = 'All services';

export default class extends HTMLElement {
  connectedCallback() {
    if (this.list) return;
    this.lines = [];
    this.seen = new Set(); // lines already shown, so a reconnect doesn't repeat them
    this.filter = h('input', { type: 'search', placeholder: 'Filter', 'aria-label': 'Filter log lines', oninput: () => this.draw() });
    this.host = h('select', { 'aria-label': 'Only this host', onchange: () => this.draw() });
    this.src = h('select', { 'aria-label': 'Only this source', onchange: () => this.draw() });
    this.list = h('ol', {});
    this.append(h('div', { class: 'bar' }, this.filter, this.host, this.src), this.list);
  }

  push(d, feed) {
    this.connectedCallback();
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
