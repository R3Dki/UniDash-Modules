import { addStyle } from '/static/app.js';
import * as ui from '/static/ui.js';

addStyle(`
w-loki { display: flex; flex-direction: column; height: 100%; gap: 0.4rem; }
w-loki .ui-row > select { flex: 1; min-width: 0; }
`);

const MAX = 500;
const SRC = ['service_name', 'job', 'app', 'container']; // labels naming where a line came from, first found wins

// A filterable list of the lines pushed in, by text, level, service and machine.
export default class extends HTMLElement {
  connectedCallback() {
    if (this.view) return; // it can be moved, and so connected again
    this.lines = [];
    this.seen = new Set(); // lines already shown, so a reconnect doesn't repeat them
    this.pick = { host: '', src: '' };
    this.bar = ui.row();
    this.view = ui.logs([], { height: 'fill', label: this.feed }); // its own search, level filters and following
    this.append(this.bar, this.view);
  }

  push(d, feed) {
    this.connectedCallback();
    // UniDash sends every line as { ts, line, level, labels, fields }.
    const cursor = feed + d.ts + d.line;
    if (this.seen.has(cursor)) return;
    this.seen.add(cursor);
    const msg = String(d.line ?? JSON.stringify(d));
    const l = { cursor, host: this.feed.startsWith('*/') ? feed.split('/')[0] : '', time: d.ts ? new Date(d.ts) : new Date(), level: d.level, src: SRC.map(k => d.labels?.[k]).find(Boolean) || '', msg };
    this.lines.push(l);
    if (this.lines.length > MAX) {
      for (const x of this.lines.splice(0, this.lines.length - MAX)) this.seen.delete(x.cursor);
    }
    if (this.passes(l)) this.view.push(this.entry(l));
    if (!this.pending) {
      this.pending = true;
      requestAnimationFrame(() => { this.pending = false; this.menus(); });
    }
  }

  passes(l) {
    return (!this.pick.host || l.host === this.pick.host) && (!this.pick.src || l.src === this.pick.src);
  }

  entry(l) {
    return { time: l.time, level: l.level, source: [l.host, !this.pick.src && l.src].filter(Boolean).join(' '), text: l.msg };
  }

  draw() {
    this.view.set(this.lines.filter(l => this.passes(l)).map(l => this.entry(l)));
  }

  // menus keeps a choice of machine (for every machine's feed) and of service, the values seen with "all" first.
  menus() {
    const make = (key, all, label) => {
      const values = [...new Set(this.lines.map(l => l[key]).filter(Boolean))].sort();
      return values.length ? ui.select([['', all], ...values], this.pick[key], v => { this.pick[key] = v ?? ''; this.draw(); }, { label }) : null;
    };
    const sig = JSON.stringify([...new Set(this.lines.map(l => l.host + '\n' + l.src))].sort());
    if (sig === this.sig) return;
    this.sig = sig;
    this.bar.replaceChildren(...[this.feed.startsWith('*/') && make('host', 'All machines', 'Only this machine'), make('src', 'All services', 'Only this service')].filter(Boolean));
  }
}
