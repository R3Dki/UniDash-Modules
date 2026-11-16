import * as ui from '/static/ui.js';

// The load test's widget: Start and Stop, the run's state, live requests a second, users and p95 latency as they
// come, and at the end the summary with each threshold passed or failed. One machine per card: start and stop act
// on its feed.

const ms = s => ui.format(s == null ? null : s * 1000, { digits: s < 0.01 ? 1 : 0, unit: 'ms' });
const pct = v => ui.format(v == null ? null : v * 100, { digits: v > 0 && v < 0.01 ? 2 : 1, unit: '%' });
const LIMITS = { // how each threshold reads: name, the limit and the value
  avg: ['Average', '≤', ms], p50: ['p50', '≤', ms], p90: ['p90', '≤', ms], p95: ['p95', '≤', ms], p99: ['p99', '≤', ms],
  max: ['Slowest', '≤', ms], errors: ['Errors', '≤', pct], checks: ['Checks passed', '≥', pct], rps: ['Requests a second', '≥', v => ui.format(v)],
};
const STATES = { idle: ['Idle', 'neutral'], running: ['Running', 'accent'], passed: ['Passed', 'good'], failed: ['Failed', 'bad'], stopped: ['Stopped', 'warn'] };

export default class extends HTMLElement {
  connectedCallback() {
    if (this.chart) return; // it can be moved, and so connected again
    this.state = ui.badge('Idle', 'neutral');
    this.detail = ui.text('', { size: 'sm', muted: true });
    this.stats = {
      users: ui.stat(null, { label: 'Users', size: 'md' }),
      rps: ui.stat(null, { label: 'Requests/s', size: 'md' }),
      p95: ui.stat(null, { label: 'p95', unit: 'ms', size: 'md' }),
      errors: ui.stat(null, { label: 'Errors', size: 'md', bad: 1 }),
    };
    this.chart = ui.chart([], {
      x: 't', series: [{ key: 'rps', label: 'Requests/s' }, { key: 'users', label: 'Users' }, { key: 'p95', label: 'p95', axis: 'right' }],
      right: { min: 0, unit: 'ms' }, min: 0, curve: 'smooth', height: 'fill', keep: 3600, label: 'Load test',
    });
    this.summary = ui.table([
      { key: 'label', label: 'Threshold' }, { key: 'limit', label: 'Limit' }, { key: 'value', label: 'Value' },
      { key: 'ok', label: 'Result', type: 'check', yes: 'Pass', no: 'Fail' },
    ], []);
    this.summary.hidden = true;
    const buttons = this.feed.startsWith('*/') ? null : ui.actions(this, { small: true });
    this.append(ui.col(ui.spread(ui.row(this.state, this.detail), buttons), ui.grid(4, ...Object.values(this.stats)), this.chart, this.summary));
  }

  push(d) {
    const [word, tone] = STATES[d.state] || [d.state, 'neutral'];
    this.state.set(word, tone);
    if (d.state === 'idle') return this.detail.set('');
    if (d.run !== this.run) { // a new run: a new chart
      this.run = d.run;
      this.chart.set([]);
    }
    if (d.state === 'running') {
      this.summary.hidden = true;
      this.detail.set(`${d.scenario ? d.scenario + ' · ' : ''}${Math.round(d.elapsed)} of ${Math.round(d.planned)} s` + (d.last_error ? ` · ${d.last_error}` : ''));
      this.chart.push({ t: new Date(d.run + d.elapsed * 1000), rps: d.rps, users: d.users, p95: d.p95 * 1000 });
      this.show(d.users, d.rps, d.p95, d.errors);
      return;
    }
    // the summary: totals of the whole run
    this.detail.set(`${d.scenario ? d.scenario + ' · ' : ''}${ui.format(d.requests)} requests in ${Math.round(d.duration)} s` + (d.last_error ? ` · last error: ${d.last_error}` : ''));
    this.show(d.users, d.rps, d.p95, d.errors);
    const rows = (d.thresholds || []).map(t => {
      const [label, op, fmt] = LIMITS[t.name] || [t.name, '', v => ui.format(v)];
      return { label, limit: `${op} ${fmt(t.limit)}`, value: fmt(t.value), ok: t.ok };
    });
    this.summary.set(rows);
    this.summary.hidden = !rows.length;
  }

  show(users, rps, p95, errors) {
    this.stats.users.set(users);
    this.stats.rps.set(rps);
    this.stats.p95.set(p95 == null ? null : Math.round(p95 * 1000));
    this.stats.errors.set(errors);
  }
}
