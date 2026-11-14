import * as ui from '/static/ui.js';

const TYPES = { ntfy: 'ntfy', telegram: 'Telegram', discord: 'Discord', slack: 'Slack', gotify: 'Gotify', matrix: 'Matrix', pushover: 'Pushover', smtp: 'Email', smtps: 'Email', webhook: 'Webhook' };

// The channels by name and type (the run script never sends their URLs), the last message's results, and Send test.
export default class extends HTMLElement {
  connectedCallback() {
    if (this.channels) return; // it can be moved, and so connected again
    this.channels = ui.list([], { empty: "No channels yet: add them in this source's settings" });
    this.when = ui.text('Nothing sent yet', { muted: true, size: 'sm' });
    this.results = ui.list([], { empty: '' });
    this.append(ui.col(ui.label('Channels', 'bell'), this.channels, ui.label('Last sent', 'clock'), this.when, this.results,
      ui.actions(this))); // Send test, for viewers who may press it
  }

  push(d) {
    this.channels.set([
      ...(d.channels || []).map(c => ({ label: c.name, sub: TYPES[c.type] || c.type })),
      ...(d.errors || []).map(e => ({ label: 'Not used', sub: e, tone: 'bad' })),
    ]);
    const last = d.last;
    this.when.set(last ? `${last.title} · ${new Date(last.time).toLocaleString()}` : 'Nothing sent yet');
    this.results.set((last?.results || []).map(r => ({ label: r.channel, sub: r.ok ? 'Sent' : r.detail, tone: r.ok ? 'good' : 'bad' })));
  }
}
