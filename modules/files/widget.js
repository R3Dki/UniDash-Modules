import { h, addStyle } from '/static/app.js';

addStyle(`
w-files { display: flex; flex-direction: column; height: 100%; gap: 0.4rem; }
w-files .bar { display: flex; gap: 0.4rem; }
w-files input, w-files select { padding: 0.2rem 0.5rem; font-size: 0.85rem; min-width: 0; }
w-files input { flex: 1; }
w-files select[hidden] { display: none; }
w-files ol { flex: 1; overflow: auto; margin: 0; padding: 0; list-style: none; font: 0.78rem/1.35 ui-monospace, monospace; }
w-files li { white-space: pre-wrap; overflow-wrap: anywhere; }
w-files time { opacity: 0.5; margin-right: 0.5em; }
w-files b { color: var(--accent); font-weight: 500; margin-right: 0.5em; }
w-files .src { opacity: 0.7; }
w-files .p2, w-files .p3 { color: #ff8a7a; }
w-files .p4 { color: #ffd27a; }
w-files .p7 { opacity: 0.6; }
`);

const MAX = 500;

// A filterable list of the lines of the files the source follows, by text, file and machine.
export default class extends HTMLElement {
  connectedCallback() {
    if (this.list) return;
    this.lines = [];
    this.seen = new Set(); // lines already shown, so a reconnect doesn't repeat them
    this.filter = h('input', { type: 'search', placeholder: 'Filter', 'aria-label': 'Filter log lines', oninput: () => this.draw() });
    this.host = h('select', { 'aria-label': 'Only this machine', hidden: true, onchange: () => this.draw() });
    this.src = h('select', { 'aria-label': 'Only this file', onchange: () => this.draw() });
    this.list = h('ol', {});
    this.append(h('div', { class: 'bar' }, this.filter, this.host, this.src), this.list);
  }

  push(d, feed) {
    this.connectedCallback();
    // UniDash sends every line as { ts, line, level, labels, fields }.
    const cursor = feed + d.ts + d.line;
    if (this.seen.has(cursor)) return;
    this.seen.add(cursor);
    this.lines.push({
      cursor,
      host: this.feed.startsWith('*/') ? feed.split('/')[0] : '',
      time: d.ts ? new Date(d.ts) : new Date(),
      pri: { critical: 2, error: 3, warn: 4, debug: 7, trace: 7 }[d.level] ?? 6,
      src: d.labels?.file || '',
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
    this.options(this.src, 'All files', this.lines.map(l => l.src));
    this.options(this.host, 'All machines', this.lines.map(l => l.host));
    this.host.hidden = !this.feed.startsWith('*/');
    const q = this.filter.value.toLowerCase(), host = this.host.value, src = this.src.value;
    const atBottom = this.list.scrollHeight - this.list.scrollTop - this.list.clientHeight < 40;
    this.list.replaceChildren(...this.lines
      .filter(l => (!host || l.host === host) && (!src || l.src === src) && (!q || `${l.host} ${l.src} ${l.msg}`.toLowerCase().includes(q)))
      .map(l => h('li', { class: 'p' + l.pri, title: l.src },
        h('time', {}, l.time.toLocaleTimeString()), l.host && h('b', {}, l.host),
        !src && l.src && h('span', { class: 'src' }, l.src.split(/[\\/]/).pop() + ': '), l.msg)));
    if (atBottom) this.list.scrollTop = this.list.scrollHeight;
  }
}
