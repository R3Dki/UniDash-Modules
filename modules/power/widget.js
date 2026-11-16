import * as ui from '/static/ui.js';

// Whether the PC is on, and its buttons (Turn on, Shut down, Restart) for viewers who may press them.
export default class extends HTMLElement {
  connectedCallback() {
    if (this.state) return; // it can be moved, and so connected again
    this.state = ui.indicator(null, { label: 'Unknown', size: 14 });
    this.append(ui.col(ui.text(this.state, { size: 'lg', weight: 600 }), ui.actions(this)));
  }

  push(d) {
    this.connectedCallback();
    this.state.set(d.online === true ? 'good' : d.online === false ? 'bad' : 'off', { true: 'On', false: 'Off' }[d.online] || 'Unknown');
  }
}
