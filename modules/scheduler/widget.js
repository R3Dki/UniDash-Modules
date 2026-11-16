// The scheduler's widget: each rule as a sentence with its state, when it runs next and how its last run went,
// the history of runs, the notices rules show, and the alerts of rules on log queries (each series firing or pending).
// The Alerting tab lists routes, silences and quiet hours, which admins edit there; a firing alert can be silenced
// from its rule. Routes, silences and quiet hours are saved with the rules, in an object {rules, routes, silences,
// quiet} instead of the plain list. Admins add and change rules in an editor, which saves them as
// JSON in the source's rules setting; whoever may use the source's buttons can run a rule now, pause it or skip its
// next run. The rule format is described at the top of UniDash's schedule.go. The second widget, alerts
// (at the end), lists the query rules' alerts.
import * as ui from '/static/ui.js';
import { api } from '/static/app.js';

const { h } = ui;

ui.addStyle(`
w-scheduler { display: block; height: 100%; overflow: auto; }
w-scheduler .rules { list-style: none; margin: 0; padding: 0; display: grid; gap: 12px; }
w-scheduler .rule { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; gap: 2px 10px; align-items: start; }
w-scheduler .rule .check { margin-top: 2px; }
w-scheduler .rule .txt { display: grid; gap: 2px; min-width: 0; }
w-scheduler .rule .txt b { font-weight: 600; overflow-wrap: anywhere; }
w-scheduler .rule .txt small { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
w-scheduler .rule .txt small.bad { color: var(--bad); }
w-scheduler .rule .side { display: flex; align-items: center; gap: 4px; }
w-scheduler .rule.off .txt b { color: var(--muted); }
w-scheduler .alerts { display: grid; gap: 2px; font-size: 12px; }
w-scheduler .alerts > span { display: flex; flex-wrap: wrap; align-items: center; gap: 0 6px; min-width: 0; }
w-scheduler .alerts code { overflow-wrap: anywhere; }
w-scheduler .alerts .pending { opacity: .6; }
dialog.modal.sched-editor { width: min(44rem, calc(100% - 2rem)); }
.sched-editor .times { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.sched-editor .times > span { display: inline-flex; align-items: center; gap: 2px; }
.sched-editor .plan { display: grid; grid-template-columns: 3rem 1fr; gap: 8px; align-items: center; }
.sched-editor .ui-row:has(> .ui-field + .ui-field) { align-items: start; } /* labels line up when one field has a hint under it */
.sched-editor .cond, .sched-editor .act { display: grid; gap: 8px; padding: 10px; border: 1px solid var(--line); border-radius: var(--radius-sm, 8px); }
.sched-editor .cond.group { border-style: dashed; }
.sched-editor .cond .ui-spread > span, .sched-editor .act .ui-spread > span { font-size: 13px; color: var(--muted); }
.sched-editor .cond .check, .sched-editor .act .check { display: inline-flex; }
.sched-editor .ui-row > .ui-field { flex: 1 1 9rem; min-width: 0; }
.sched-editor textarea { min-height: 18rem; }
.sched-editor .query textarea { min-height: 5rem; }
.sched-editor .match { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 9rem) minmax(0, 1fr) auto; gap: 6px; align-items: center; }
.sched-editor .match > * { min-width: 0; width: 100%; }
`);

// ---- small helpers

const DAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
const DAY_NAMES = { mon: 'Mon', tue: 'Tue', wed: 'Wed', thu: 'Thu', fri: 'Fri', sat: 'Sat', sun: 'Sun' };
const pad = n => String(n).padStart(2, '0');
const isoDay = d => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const inDays = n => isoDay(new Date(Date.now() + n * 864e5));
const hint = text => ui.text(text, { muted: true, size: 'sm' });
const tone = t => !t || t === 'info' ? 'accent' : t; // a notice's tone as a UI tone
const STATES = {
  waiting: ['Waiting', 'neutral'], watching: ['Watching', 'neutral'], met: ['Condition met', 'warn'], running: ['Running', 'accent'],
  paused: ['Paused', 'off'], disabled: ['Off', 'off'], done: ['Finished', 'off'], broken: ['Broken', 'bad'],
  firing: ['Firing', 'bad'], pending: ['Pending', 'warn'],
};
// labels is a series' labels the way LogQL writes them: {unit="ssh.service"}.
const labels = l => '{' + Object.entries(l || {}).sort(([a], [b]) => a < b ? -1 : 1).map(([k, v]) => `${k}=${JSON.stringify(v)}`).join(', ') + '}';
const num = v => typeof v === 'number' ? +v.toPrecision(4) : v;

// when is a time said the short way: today 23:30, tomorrow 07:00, Fri 07:00, 3 Mar 07:00.
function when(t) {
  if (!t) return '';
  const d = new Date(t), now = new Date();
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  const days = Math.round((new Date(d).setHours(0, 0, 0, 0) - new Date(now).setHours(0, 0, 0, 0)) / 864e5);
  if (days === 0) return 'today ' + time;
  if (days === 1) return 'tomorrow ' + time;
  if (days === -1) return 'yesterday ' + time;
  if (Math.abs(days) < 7) return d.toLocaleDateString([], { weekday: 'short' }) + ' ' + time;
  return d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' }) + ' ' + time;
}

// newId is an id no rule in the list has.
function newId(list) {
  let id;
  do id = 'r' + Math.random().toString(36).slice(2, 8); while (list.some(r => r?.id === id));
  return id;
}

// set puts a value on an object, or takes the key away when the value is empty.
function set(o, key, v) {
  if (v == null || v === '' || Array.isArray(v) && !v.length) delete o[key];
  else o[key] = v;
}

const me = api('/me').catch(() => ({}));

// openIncident opens an incident on UniDash with a rule's alert (or the open one it's in already) and goes to its page.
async function openIncident(feed, rule, name, labels, value, state) {
  try {
    const { id } = await api('/incidents', { method: 'POST', body: { alert: { source: feed.split('/')[1], rule, name: name.slice(0, 150), labels, value, state } } });
    history.pushState(null, '', '/incidents/' + id);
    dispatchEvent(new PopStateEvent('popstate'));
  } catch (e) {
    ui.toast(e.message, { tone: 'bad' });
  }
}

// oncallChains are the escalation chains (UniDash's on-call), for an incident step to page; none without on-call.
let chainList;
const oncallChains = () => chainList ||= api('/oncall').then(v => (v.chains || []).map(c => c.name), () => []);
const localTime = ms => { const d = new Date(ms); return `${isoDay(d)}T${pad(d.getHours())}:${pad(d.getMinutes())}`; };
// matchText is label matchers the short way: unit=~nginx.*, severity=critical.
const matchText = m => Object.entries(m || {}).map(([k, v]) => /^(=~|!~|!=|=)/.test(v) ? k + v : `${k}=${v}`).join(', ') || 'everything';

// ---- the widget

export default class extends HTMLElement {
  connectedCallback() {
    if (this.tabs) return;
    this.notice = h('div');
    this.rulesBox = ui.col();
    this.historyBox = ui.list([], { empty: 'Nothing has run yet' });
    this.noticesBox = ui.list([], { empty: 'No notices' });
    this.alertingBox = ui.col();
    this.tabs = ui.tabs([
      { label: 'Rules', content: this.rulesBox },
      { label: 'History', content: this.historyBox },
      { label: 'Notices', content: this.noticesBox },
      { label: 'Alerting', content: this.alertingBox },
    ], { label: 'Scheduler' });
    this.replaceChildren(ui.col(this.notice, this.tabs));
    me.then(m => {
      this.admin = !!m.admin;
      this.user = m.user || '';
      this.draw();
    });
    this.draw();
  }

  push(d) {
    this.data = d && typeof d === 'object' ? d : {};
    if (!this.tabs) this.connectedCallback();
    this.draw();
  }

  draw() {
    const d = this.data || {};
    const rules = Array.isArray(d.rules) ? d.rules : [];
    this.rulesBox.replaceChildren(...[
      d.problem && ui.alert(d.problem, { tone: 'bad', title: 'The rules have a problem' }),
      this.admin && ui.row(ui.button('Add a rule', () => this.edit(), { icon: 'plus', small: true, kind: 'soft' })),
      this.data && (rules.length ? h('ul', { class: 'rules' }, rules.map(r => this.row(r))) : ui.empty(this.admin ? 'No rules yet. Add one.' : 'No rules yet.')),
    ].filter(Boolean));
    this.historyBox.set((d.history || []).map(x => ({
      label: x.name || x.rule, tone: x.ok ? 'good' : x.steps?.length ? 'bad' : 'off', value: when(x.t),
      sub: [x.why, ...(x.steps || []).map(s => `${s.ok ? '✓' : '✗'} ${s.step}${s.result ? ': ' + s.result : ''}`)].join(' · '),
    })));
    const notices = d.notices || [];
    this.noticesBox.set(notices.map(n => ({ label: n.text, sub: n.name, value: when(n.t), tone: tone(n.tone) })));
    // The newest notice of the last 12 hours stays on top until it's closed.
    const n = notices[0];
    const fresh = n && Date.now() - new Date(n.t) < 12 * 3600e3 && n.t !== this.closed;
    this.notice.replaceChildren(...(fresh ? [ui.alert(n.text, { tone: tone(n.tone), title: n.name, onclose: () => (this.closed = n.t) })] : []));
    this.alertingBox.replaceChildren(...this.alerting(d));
  }

  // alerting lists the routes, silences and quiet hours, with what admins can do to them.
  alerting(d) {
    const tools = items => this.admin ? ui.menu('', items.filter(Boolean), { small: true, title: 'Actions' }) : null;
    const del = (key, i, done = 'Deleted') => ({ label: key === 'silences' ? 'End' : 'Delete', icon: 'trash', danger: true,
      onclick: () => this.change((list, set) => {
        if (key !== 'silences') this.same(set, key);
        const at = key === 'silences' ? set.silences.findIndex(x => x.id === i) : i;
        if (at < 0) throw new Error('It isn\'t in the saved setting any more');
        set[key].splice(at, 1);
      }, done) });
    const routes = d.routes || [], silences = d.silences || [], quiet = d.quiet || [];
    const add = (label, fn) => this.admin && ui.row(ui.button(label, fn, { icon: 'plus', small: true, kind: 'soft' }));
    return [
      h('h3', {}, 'Routes'),
      hint('Notices sent “through the routes” go to the first route that matches, and on to the next ones while a route says so.'),
      ui.list(routes.map((rt, i) => ({
        label: `${matchText(rt.match)} → ${rt.chain ? 'pages escalation chain ' + rt.chain : rt.send}${rt.channels ? ` (${rt.channels})` : ''}`,
        sub: [rt.continue && 'then the next ones too', (rt.groupBy || rt.groupWait) && `grouped${rt.groupBy?.length ? ' by ' + rt.groupBy.join(', ') : ''} after ${rt.groupWait || '30s'}, then at most every ${rt.groupInterval || '5m'}`,
          rt.repeat && `again every ${rt.repeat} while firing`].filter(Boolean).join(' · ') || null,
        value: tools([{ label: 'Edit', icon: 'pencil', onclick: () => this.editRoute(i) },
          i > 0 && { label: 'Earlier', icon: 'arrow-up', onclick: () => this.change((l, set) => (this.same(set, 'routes'), set.routes.splice(i - 1, 0, set.routes.splice(i, 1)[0]))) },
          del('routes', i)]),
      })), { empty: 'No routes' }),
      add('Add a route', () => this.editRoute()),
      h('h3', {}, 'Silences'),
      ui.list(silences.map(x => ({
        label: matchText(x.match), tone: x.active ? 'warn' : 'off',
        sub: [`${x.active ? 'until' : 'ended'} ${when(x.ends)}`, x.comment, x.by && 'by ' + x.by].filter(Boolean).join(' · '),
        value: tools([del('silences', x.id, x.active ? 'Ended' : 'Removed')]),
      })), { empty: 'No silences' }),
      add('Add a silence', () => this.editSilence({})),
      h('h3', {}, 'Quiet hours'),
      d.held > 0 && ui.alert(`${d.held} notification${d.held === 1 ? '' : 's'} held until quiet hours end`, { tone: 'warn' }),
      ui.list(quiet.map((q, i) => ({
        label: `${q.from}–${q.to}${q.days?.length ? ' on ' + q.days.map(x => DAY_NAMES[x] || x).join(', ') : ''}`,
        sub: q.except ? 'except ' + matchText(q.except) : 'nothing goes out',
        value: tools([{ label: 'Edit', icon: 'pencil', onclick: () => this.editQuiet(i) }, del('quiet', i)]),
      })), { empty: 'No quiet hours' }),
      add('Add quiet hours', () => this.editQuiet()),
    ].filter(Boolean);
  }

  // same checks the setting's list is the one shown: the scheduler leaves out entries that are wrong.
  same(set, key) {
    if (set[key].length !== (this.data?.[key] || []).length) throw new Error(`Some ${key === 'quiet' ? 'quiet hours' : key} have problems: fix them in the source's settings first`);
  }

  // row is one rule: its switch, sentence, times, last result and a menu.
  row(r) {
    const [state, tone] = STATES[r.state] || [r.state, 'neutral'];
    const on = ui.toggle(h('span', { class: 'ui-sr' }, 'Enabled'), r.enabled, v => this.change(list => {
      const x = list.find(x => x.id === r.id);
      if (!x) throw new Error("This rule isn't in the saved rules any more");
      x.enabled = v;
    }), { disabled: !this.admin || !r.def && r.state === 'broken' });
    ui.tooltip(on, r.enabled ? 'On' : 'Off');
    const times = [r.next && 'Next ' + when(r.next), r.skip && 'skipping ' + when(r.skip), r.last && 'Last ' + when(r.last)].filter(Boolean).join(' · ');
    const items = this.menuItems(r);
    return h('li', { class: 'rule' + (r.enabled ? '' : ' off') }, on,
      h('div', { class: 'txt' },
        h('b', {}, r.name || r.sentence),
        r.name && r.sentence !== r.name && h('small', {}, r.sentence),
        times && h('small', {}, times),
        r.result && r.state !== 'running' && h('small', { class: r.ok ? null : 'bad' }, r.result),
        r.problem && h('small', { class: 'bad' }, r.problem),
        this.alerts(r)),
      h('div', { class: 'side' }, ui.badge(state, tone), items.length ? ui.menu('', items, { small: true, title: 'Rule actions' }) : null));
  }

  // alerts are a query rule's series that fire, then those that wait for "for" to pass, dimmed.
  alerts(r) {
    const list = (r.alerts || []).filter(a => a.state !== 'resolved');
    if (!list.length) return null;
    return h('div', { class: 'alerts' }, list.map(a => h('span', { class: a.state },
      ui.indicator(a.state === 'firing' ? 'bad' : 'warn'),
      h('code', {}, a.noData ? 'no data' : labels(a.labels)),
      h('span', {}, `${a.noData ? '' : num(a.value) + ' · '}${a.state} since ${when(a.since)}`),
      a.silenced && ui.badge('silenced', 'off'), a.held && ui.badge('held', 'warn'),
      this.admin && a.state === 'firing' && !a.silenced && ui.button('Silence', () => this.editSilence({ ...a.labels, rule: r.id }), { small: true, kind: 'ghost' }),
      this.user && a.state === 'firing' && ui.button('Incident', () => this.incident(r, a), { small: true, kind: 'ghost', title: 'Open an incident with this alert, or the open one it\'s in' }))));
  }

  incident(r, a) { return openIncident(this.feed, r.id, r.name || r.sentence, a.labels, a.value, a.state); }

  menuItems(r) {
    const can = name => this.canControl && r.state !== 'broken' && this.manifest?.actions?.some(a => a.name === name);
    const run = [
      can('run') && { label: 'Run now', icon: 'play', onclick: () => this.control('run', r) },
      r.paused ? can('resume') && { label: 'Resume', icon: 'play', onclick: () => this.control('resume', r) }
        : can('pause') && { label: 'Pause', icon: 'pause', onclick: () => this.control('pause', r) },
      can('skip') && (r.kind === 'data' || r.kind === 'query' ? { label: 'Skip the next time it fires', onclick: () => this.control('skip', r) }
        : { label: 'Skip the next run', disabled: !r.next || !!r.skip, onclick: () => this.control('skip', r) }),
      r.skip && can('resume') && { label: 'Undo the skip', onclick: () => this.control('resume', r) },
    ].filter(Boolean);
    const admin = this.admin ? [
      { label: 'Edit', icon: 'pencil', onclick: () => this.edit(r.id) },
      { label: 'Duplicate', icon: 'copy', onclick: () => this.change(list => {
        const i = list.findIndex(x => x.id === r.id);
        if (i < 0) throw new Error("This rule isn't in the saved rules any more");
        const copy = structuredClone(list[i]);
        Object.assign(copy, { id: newId(list), name: (copy.name || r.sentence).slice(0, 90) + ' (copy)', enabled: false });
        list.splice(i + 1, 0, copy);
      }, 'Duplicated, switched off') },
      { label: 'Delete', icon: 'trash', danger: true, onclick: () => confirm(`Delete “${r.name || r.sentence}”?`) && this.change(list => {
        const i = list.findIndex(x => x.id === r.id);
        if (i < 0) throw new Error("This rule isn't in the saved rules any more");
        list.splice(i, 1);
      }, 'Deleted') },
    ] : [];
    return run.length && admin.length ? [...run, '-', ...admin] : [...run, ...admin];
  }

  // control runs one of the module's actions for a rule; the running engine answers. It goes through the
  // dashboard (this.act), so guests may use it where the dashboard's buttons are open to them; it shows the answer.
  control(cmd, r) { return this.act(cmd, { rule: r.id }); }

  // load reads the saved rules from the source's settings, as a list to change and save back.
  async load() {
    const name = this.feed.split('/')[1];
    const inst = (await api('/instances')).find(i => i.name === name);
    if (!inst) throw new Error(`There's no source ${name} any more`);
    const text = (inst.settings.rules || '').trim();
    let list = [], lost = [];
    const set = { routes: [], silences: [], quiet: [] };
    if (text.startsWith('{')) {
      let o;
      try {
        o = JSON.parse(text);
      } catch {
        throw new Error("The saved rules aren't valid JSON: fix them in the source's settings first");
      }
      list = Array.isArray(o.rules) ? o.rules : [];
      for (const k of Object.keys(set)) if (Array.isArray(o[k])) set[k] = o[k];
      list.forEach((r, i) => r && typeof r === 'object' && (r.id ||= 'r' + (i + 1)));
    } else if (text.startsWith('[')) {
      try {
        list = JSON.parse(text);
      } catch {
        throw new Error("The saved rules aren't valid JSON: fix them in the source's settings first");
      }
      if (!Array.isArray(list)) throw new Error("The saved rules aren't a list: fix them in the source's settings first");
      list.forEach((r, i) => r && typeof r === 'object' && (r.id ||= 'r' + (i + 1))); // the ids the engine gave them
    } else if (text) {
      // The old format, one rule per line: the engine read each line into JSON, and saving keeps them as JSON.
      const rules = this.data?.rules || [];
      list = rules.filter(r => r.def).map(r => structuredClone(r.def));
      lost = rules.filter(r => !r.def).map(r => r.sentence);
    }
    return { name, inst, list, lost, set };
  }

  // save writes the rules as a list, or as an object when there are routes, silences or quiet hours too.
  async save({ name, inst, set }, list) {
    const lines = (a, ind) => a.length ? `[\n${a.map(r => ind + '  ' + JSON.stringify(r)).join(',\n')}\n${ind}]` : '[]';
    const extra = Object.entries(set || {}).filter(([, a]) => a.length);
    const rules = extra.length ? `{\n  "rules": ${lines(list, '  ')}${extra.map(([k, a]) => `,\n  "${k}": ${lines(a, '  ')}`).join('')}\n}` : lines(list, '');
    await api('/instances/' + encodeURIComponent(name), { method: 'PUT', body: { module: inst.module, settings: { ...inst.settings, rules }, runAs: inst.runAs } });
  }

  // change loads the saved rules, lets fn change the list and saves it back.
  async change(fn, done = 'Saved') {
    try {
      const saved = await this.load();
      if (saved.lost.length && !confirm(`Saving turns the rules into JSON, and these lines, which don't read, are left out:\n\n${saved.lost.join('\n')}`)) return this.draw();
      fn(saved.list, saved.set);
      await this.save(saved, saved.list);
      ui.toast(done, { tone: 'good' });
    } catch (e) {
      ui.toast(e.message, { tone: 'bad' });
      this.draw(); // puts a switch back
    }
  }

  // edit opens the editor on a rule, or on a new one without an id.
  async edit(id) {
    let saved, feeds;
    try {
      [saved, feeds] = await Promise.all([this.load(), api('/feeds').catch(() => [])]);
    } catch (e) {
      return ui.toast(e.message, { tone: 'bad' });
    }
    const i = id ? saved.list.findIndex(r => r?.id === id) : -1;
    if (id && i < 0) return ui.toast("This rule isn't in the saved rules: fix it in the source's settings", { tone: 'bad' });
    const rule = i >= 0 ? structuredClone(saved.list[i]) : {
      id: newId(saved.list), name: '', enabled: true,
      when: { every: { n: 1, unit: 'day', at: ['08:00'], from: inDays(0) } }, do: [],
    };
    const broken = i >= 0 && this.data?.rules?.find(r => r.id === id)?.state === 'broken';
    editor(rule, { feeds: feeds.filter(f => !f.id.startsWith('*/')), self: this.feed, json: broken, title: i >= 0 ? 'Edit rule' : 'New rule' }, async out => {
      if (saved.lost.length && !confirm(`Saving turns the rules into JSON, and these lines, which don't read, are left out:\n\n${saved.lost.join('\n')}`)) return false;
      if (i >= 0) saved.list[i] = out;
      else saved.list.push(out);
      await this.save(saved, saved.list);
      ui.toast('Saved. The scheduler starts again with the new rules.', { tone: 'good' });
    });
  }

  // editRoute opens the editor on route i, or on a new one.
  async editRoute(i) {
    let saved, feeds, chains;
    try {
      [saved, feeds, chains] = await Promise.all([this.load(), api('/feeds').catch(() => []), api('/oncall').then(v => v.chains.map(c => c.name), () => [])]);
      this.same(saved.set, 'routes');
    } catch (e) {
      return ui.toast(e.message, { tone: 'bad' });
    }
    const rt = i == null ? { send: '' } : structuredClone(saved.set.routes[i]);
    rt.match ||= {};
    const body = h('div', { class: 'ui-col' });
    const draw = () => {
      const grouped = !!(rt.groupBy || rt.groupWait);
      body.replaceChildren(...[
        ui.field('Notices that match', matchers(rt.match), 'The alert\'s labels, rule (the rule\'s id) and severity (critical, warning or info). None: every notice.'),
        ui.row(
          ui.field('Send to', notifySelect(feeds, rt.chain ? 'chain:' + rt.chain : rt.send, v => {
            if (v.startsWith('chain:')) [rt.chain, rt.send, rt.channels] = [v.slice(6)];
            else [rt.send, rt.chain] = [v];
            draw();
          }, chains)),
          !rt.chain && ui.field('Channels', ui.input(rt.channels || '', v => set(rt, 'channels', v.replace(/\s+/g, '')), { placeholder: 'like phone,mail; empty: its default', live: true }))),
        rt.chain && hint('Each alert pages the chain (UniDash\'s on-call): the same alert again joins its open page, and with “Also run the actions when it’s resolved” on the rule its end resolves the page. Quiet hours don\'t hold pages.'),
        ui.checkbox('Then the next routes that match too', !!rt.continue, v => set(rt, 'continue', v || null)),
        ui.checkbox('Group notices that come together', grouped, v => {
          if (v) rt.groupWait = '30s';
          else for (const k of ['groupBy', 'groupWait', 'groupInterval']) delete rt[k];
          draw();
        }),
        grouped && ui.row(
          ui.field('Group by', ui.input((rt.groupBy || []).join(', '), v => set(rt, 'groupBy', v.split(/[\s,]+/).filter(Boolean)), { placeholder: 'labels, like unit; empty: one group', live: true })),
          ui.field('Wait', duration(rt.groupWait, v => set(rt, 'groupWait', v), 'like 30s (the default)')),
          ui.field('Then at most every', duration(rt.groupInterval, v => set(rt, 'groupInterval', v), 'like 5m (the default)'))),
        ui.field('Send again while it fires, every', duration(rt.repeat, v => set(rt, 'repeat', v), "like 4h; empty: don't"),
          "A rule's own “again” then doesn't send through this route."),
      ].filter(Boolean));
    };
    draw();
    modal(i == null ? 'New route' : 'Edit route', body, async () => {
      if (!rt.send && !rt.chain) throw new Error('Pick the notify source to send to, or an escalation chain');
      for (const k of ['send', 'chain', 'channels']) if (!rt[k]) delete rt[k];
      if (!Object.keys(rt.match).length) delete rt.match;
      if (i == null) saved.set.routes.push(rt);
      else saved.set.routes[i] = rt;
      await this.save(saved, saved.list);
      ui.toast('Saved. The scheduler starts again with it.', { tone: 'good' });
    });
  }

  // editSilence opens a new silence on these labels, like a firing alert's.
  async editSilence(match) {
    let saved;
    try {
      saved = await this.load();
    } catch (e) {
      return ui.toast(e.message, { tone: 'bad' });
    }
    const sl = { id: newId(saved.set.silences), match: { ...match }, until: localTime(Date.now() + 3600e3) };
    if (this.user) sl.by = this.user;
    const body = h('div', { class: 'ui-col' });
    const draw = () => body.replaceChildren(
      ui.field('Silence notices that match', matchers(sl.match)),
      ui.field('For', ui.segmented([['1h', '1 hour'], ['4h', '4 hours'], ['1d', '1 day'], ['1w', '1 week']], null, v => {
        sl.until = localTime(Date.now() + { '1h': 3600e3, '4h': 4 * 3600e3, '1d': 864e5, '1w': 7 * 864e5 }[v]);
        draw();
      }, { label: 'For' })),
      ui.row(
        ui.field('Until', ui.datePicker(sl.until.slice(0, 10), v => v && (sl.until = v + sl.until.slice(10)))),
        ui.field('At', ui.timePicker(sl.until.slice(11), v => (sl.until = sl.until.slice(0, 11) + v), { step: 5 }))),
      ui.field('Comment', ui.input(sl.comment || '', v => set(sl, 'comment', v.trim()), { placeholder: 'optional, like upgrading nginx', live: true })),
      hint('Its alerts still fire and show here, and presses still happen: only its notices are kept in.'));
    draw();
    modal('New silence', body, async () => {
      if (!Object.keys(sl.match).length) throw new Error('Add a label to match, or it would silence everything');
      saved.set.silences = saved.set.silences.filter(x => !(Date.parse(x.until) < Date.now() - 7 * 864e5)); // ended over a week ago
      saved.set.silences.push(sl);
      await this.save(saved, saved.list);
      ui.toast('Silenced. The scheduler starts again with it.', { tone: 'good' });
    });
  }

  // editQuiet opens the editor on quiet hours i, or on new ones.
  async editQuiet(i) {
    let saved;
    try {
      saved = await this.load();
      this.same(saved.set, 'quiet');
    } catch (e) {
      return ui.toast(e.message, { tone: 'bad' });
    }
    const q = i == null ? { from: '22:00', to: '07:00', except: { severity: 'critical' } } : structuredClone(saved.set.quiet[i]);
    q.except ||= {};
    modal(i == null ? 'New quiet hours' : 'Edit quiet hours', h('div', { class: 'ui-col' },
      ui.row(
        ui.field('From', ui.timePicker(q.from, v => (q.from = v), { step: 5 })),
        ui.field('To', ui.timePicker(q.to, v => (q.to = v), { step: 5 }))),
      ui.field('On', ui.weekdays(q.days || [], v => set(q, 'days', v)), 'None: every day. Past midnight, they belong to the day they start.'),
      ui.field('Except notices that match', matchers(q.except), 'Like severity is critical: those still go out.'),
      hint("Notices to notify sources wait until quiet hours end, then go out as one summary. One whose alert was resolved meanwhile is dropped. Widget notices don't wait.")),
    async () => {
      if (q.from === q.to) throw new Error('From and to need to differ');
      if (!Object.keys(q.except).length) delete q.except;
      if (i == null) saved.set.quiet.push(q);
      else saved.set.quiet[i] = q;
      await this.save(saved, saved.list);
      ui.toast('Saved. The scheduler starts again with it.', { tone: 'good' });
    });
  }
}

// modal opens a small editor in a dialog; save throws to say what's wrong and stay open.
function modal(title, body, save) {
  const d = h('dialog', { class: 'modal sched-editor', 'aria-label': title, onclose: () => ui.leave(d) },
    h('h2', {}, title), body, h('div', { class: 'buttons' }, ui.button('Cancel', () => d.close()), ui.button('Save', async () => {
      try {
        await save();
        d.close();
      } catch (e) {
        ui.toast(e.message, { tone: 'bad' });
      }
    }, { kind: 'primary' })));
  document.body.append(d);
  d.showModal();
}

const MATCH_OPS = [['=', 'is'], ['!=', 'is not'], ['=~', 'matches'], ['!~', "doesn't match"]];

// matchers edits label matchers in place, like {"unit": "=~nginx.*", "severity": "critical"}.
function matchers(obj) {
  const rows = Object.entries(obj).map(([k, v]) => {
    const op = /^(=~|!~|!=|=)/.exec(v)?.[1];
    return { k, op: op || '=', v: op ? v.slice(op.length) : v };
  });
  const write = () => {
    for (const k of Object.keys(obj)) delete obj[k];
    for (const r of rows) if (r.k.trim()) obj[r.k.trim()] = (r.op === '=' && !/^[=!]/.test(r.v) ? '' : r.op) + r.v;
  };
  const box = h('div', { class: 'ui-col' });
  const draw = () => box.replaceChildren(...rows.map((r, i) => h('div', { class: 'match' },
    ui.input(r.k, v => ((r.k = v), write()), { placeholder: 'label, like unit', label: 'Label', suggestions: ['severity', 'rule', 'unit', 'agent', 'feed'], live: true }),
    ui.select(MATCH_OPS, r.op, v => ((r.op = v), write()), { label: 'Comparison' }),
    ui.input(r.v, v => ((r.v = v), write()), { placeholder: r.op.includes('~') ? 'a regular expression' : 'value', label: 'Value', live: true }),
    ui.button('', () => (rows.splice(i, 1), write(), draw()), { icon: 'x', title: 'Remove', small: true, kind: 'ghost' }))),
  ui.button('Add a label', () => (rows.push({ k: '', op: '=', v: '' }), draw()), { icon: 'plus', small: true, kind: 'ghost' }));
  draw();
  return box;
}

// notifySelect picks a server source of the notify module.
function notifySelect(feeds, value, cb, chains = []) {
  const opts = [...feeds.filter(f => f.id.startsWith('server/') && f.module === 'notify').map(f => [f.id, `${f.label} (${f.id})`]),
    ...chains.map(c => ['chain:' + c, `Escalation chain ${c} (on-call)`])];
  if (value && !opts.some(([id]) => id === value)) opts.unshift([value, value]);
  return ui.select(opts, value, cb, { placeholder: opts.length ? 'Pick a notify source' : 'Add a notify source first', label: 'Send to' });
}

// ---- the editor

const UNITS = [['minute', 'minutes'], ['hour', 'hours'], ['day', 'days'], ['week', 'weeks'], ['month', 'months'], ['year', 'years']];
const MODES = [['once', 'One-off'], ['every', 'Repeat'], ['week', 'Weekly plan'], ['data', 'When data changes'], ['query', 'Query']];
const OPS = [['>', 'is above'], ['>=', 'is at least'], ['<', 'is below'], ['<=', 'is at most'], ['==', 'is'], ['!=', 'is not'], ['', 'only no data']];
const COMPARE = [['above', 'is above'], ['atLeast', 'is at least'], ['below', 'is below'], ['atMost', 'is at most'], ['between', 'is between'],
  ['is', 'is'], ['isNot', 'is not'], ['changed', 'changed']];
const CONDS = [['value', 'A value'], ['stale', 'No data for a while'], ['time', 'A time of day'], ['days', 'Days of the week'], ['dates', 'Dates'], ['group', 'A group']];
const modeOf = w => w && 'query' in w ? 'query' : MODES.find(([m]) => w && m in w)?.[0]; // a query's every is a time
const condKind = c => c.all || c.any ? 'group' : CONDS.find(([k]) => k in c)?.[0];
const duration = (value, cb, placeholder = 'like 30s, 15m, 2h or 1d') => ui.input(value || '', v => cb(v.trim()), { placeholder, live: true });

// editor edits a copy of a rule in a dialog. save gets the finished rule; it returns false to stay open.
function editor(r, { feeds, self, json, title }, save) {
  const before = {}; // each mode's trigger as it was, to come back to
  const fields = {}; // feed → the fields of its latest message, once loaded
  const body = h('div', { class: 'ui-col' });
  let d, asJSON = json, text;

  const draw = () => {
    if (asJSON) {
      text = ui.textarea(JSON.stringify(r, null, 2), null, { mono: true, rows: 18, label: 'The rule as JSON' });
      return body.replaceChildren(hint('The rule as JSON, as the scheduler reads it.'), text,
        ui.button('Back to the form', () => readJSON() && ((asJSON = false), draw()), { kind: 'ghost', small: true }));
    }
    const mode = modeOf(r.when);
    body.replaceChildren(...[
      ui.row(ui.field('Name', ui.input(r.name || '', v => set(r, 'name', v.trim()), { placeholder: 'Optional, like Desk off at night', live: true })),
        ui.toggle('On', r.enabled !== false, v => (r.enabled = v))),
      h('h3', {}, 'When'),
      ui.segmented(MODES, mode, m => {
        before[mode] = r.when;
        r.when = before[m] || {
          once: { once: inDays(1) + 'T08:00' },
          every: { every: { n: 1, unit: 'day', at: ['08:00'], from: inDays(0) } },
          week: { week: { mon: ['07:00'] } },
          data: { data: '' },
          query: { query: '', op: '>', value: 0, for: '5m' },
        }[m];
        if (m === 'data' || m === 'query') delete r.catchUp;
        draw();
      }, { label: 'Kind of rule' }),
      h('section', {}, mode === 'once' ? onceForm(r.when, draw) : mode === 'every' ? everyForm(r.when.every, draw)
        : mode === 'week' ? weekForm(r.when.week) : mode === 'data' ? dataForm(r.when, feeds, draw)
        : mode === 'query' ? queryForm(r.when, draw) : hint("This trigger isn't one the form knows: edit it as JSON.")),
      h('h3', {}, mode === 'data' ? 'If (checked on each message)' : mode === 'query' ? 'If (optional, checked when it fires)' : 'If (optional)'),
      condForm(r, { feeds, fields, redraw: draw }),
      h('h3', {}, 'Do'),
      doForm(r.do ||= [], {
        sources: feeds.filter(f => f.id.startsWith('server/') && f.id !== self && f.manifest?.actions?.some(a => !a.hidden)),
        notifiers: feeds.filter(f => f.id.startsWith('server/') && f.module === 'notify'),
        query: mode === 'query',
      }, draw),
      h('h3', {}, 'Limits'),
      ui.row(
        ui.field('At most once every', duration(r.cooldown, v => set(r, 'cooldown', v), 'like 1h; empty: no limit')),
        mode !== 'data' && mode !== 'query' && ui.field('Make up a missed run within', duration(r.catchUp, v => set(r, 'catchUp', v), "like 1h; empty: don't"))),
      mode !== 'data' && mode !== 'query' && hint("Making up a run: when the scheduler wasn't running at the time, it runs once when it starts again, if that's within the time given."),
      ui.button('Edit as JSON', () => ((asJSON = true), draw()), { kind: 'ghost', small: true }),
    ].filter(Boolean));
  };

  // readJSON takes the JSON box's rule, or says what's wrong with it.
  const readJSON = () => {
    try {
      const x = JSON.parse(text.value);
      if (!x || typeof x !== 'object' || Array.isArray(x)) throw new Error('a rule is one { … } object');
      for (const k of Object.keys(r)) delete r[k];
      Object.assign(r, x);
      return true;
    } catch (e) {
      ui.toast('The JSON doesn\'t read: ' + e.message, { tone: 'bad' });
      return false;
    }
  };

  const done = async () => {
    if (asJSON && !readJSON()) return;
    const problem = asJSON ? '' : check(r);
    if (problem) return ui.toast(problem, { tone: 'bad' });
    try {
      if (await save(tidy(r)) !== false) d.close();
    } catch (e) {
      ui.toast(e.message, { tone: 'bad' });
    }
  };
  draw();
  d = h('dialog', { class: 'modal sched-editor', 'aria-label': title, onclose: () => ui.leave(d) },
    h('h2', {}, title), body, h('div', { class: 'buttons' }, ui.button('Cancel', () => d.close()), ui.button('Save', done, { kind: 'primary' })));
  document.body.append(d);
  d.showModal(); // ui.js opens its menus and pickers inside the dialog, so they still work
}

// times edits a list of times of day in place.
function times(list) {
  const box = h('div', { class: 'times' });
  const draw = () => box.replaceChildren(
    ...list.map((t, i) => h('span', {}, ui.timePicker(t, v => (list[i] = v), { step: 5 }),
      ui.button('', () => (list.splice(i, 1), draw()), { icon: 'x', title: 'Remove this time', small: true, kind: 'ghost' }))),
    ui.button('Add a time', () => (list.push(list.at(-1) || '08:00'), draw()), { icon: 'plus', small: true, kind: 'ghost' }));
  draw();
  return box;
}

function onceForm(w, redraw) {
  const o = w.once, one = typeof o === 'string';
  const pick = ui.segmented([['one', 'A date and time'], ['period', 'Each day of a period']], one ? 'one' : 'period', v => {
    w.once = v === 'one' ? inDays(1) + 'T08:00' : { from: inDays(1), to: inDays(7), at: ['08:00'] };
    redraw();
  }, { label: 'One-off' });
  if (one) {
    const [day, time = '08:00'] = o.split('T');
    return [pick, ui.row(
      ui.field('Date', ui.datePicker(day, v => v && (w.once = v + 'T' + w.once.split('T')[1]))),
      ui.field('Time', ui.timePicker(time, v => (w.once = w.once.split('T')[0] + 'T' + v), { step: 5 })))];
  }
  return [pick,
    ui.field('Period', ui.datePicker({ from: o.from, to: o.to }, v => v?.from && v?.to && Object.assign(o, { from: v.from, to: v.to }), { range: true })),
    ui.field('At these times each day', times(o.at ||= ['08:00'])),
    hint('After the last day it never runs again.')];
}

function everyForm(e, redraw) {
  const short = e.unit === 'minute' || e.unit === 'hour';
  const end = e.until ? 'until' : e.for ? 'for' : e.count ? 'count' : 'never';
  const day = (e.from || '').slice(0, 10);
  const minutes = list => h('div', { class: 'times' }, ...list.map((m, i) => h('span', {},
    ui.select(Array.from({ length: 60 }, (_, n) => [':' + pad(n), ':' + pad(n)]), m, v => (list[i] = v), { label: 'Minutes past the hour' }),
    list.length > 1 && ui.button('', () => (list.splice(i, 1), redraw()), { icon: 'x', title: 'Remove', small: true, kind: 'ghost' }))),
  ui.button('Add', () => (list.push(':30'), redraw()), { icon: 'plus', small: true, kind: 'ghost' }));
  return [
    ui.row(
      ui.field('Every', ui.stepper(e.n || 1, v => (e.n = v), { min: 1, max: e.unit === 'year' ? 100 : 1000 })),
      ui.field('Unit', ui.select(UNITS, e.unit, v => {
        e.unit = v;
        if (v === 'minute') delete e.at;
        else if (v === 'hour') e.at = e.at?.filter(a => a.startsWith(':')).length ? e.at.filter(a => a.startsWith(':')) : [':00'];
        else e.at = e.at?.filter(a => !a.startsWith(':')).length ? e.at.filter(a => !a.startsWith(':')) : ['08:00'];
        if (v !== 'month') delete e.monthDays;
        if (v === 'year') e.from ||= inDays(0);
        redraw();
      }, { label: 'Unit' }))),
    e.unit === 'hour' && ui.field('At minutes past the hour', minutes(e.at ||= [':00'])),
    !short && ui.field('At', times(e.at ||= ['08:00'])),
    e.unit === 'month' && ui.field('On days of the month', ui.monthDays(e.monthDays || [], v => set(e, 'monthDays', v)), 'None: the day of the month it starts on.'),
    e.unit !== 'year' && ui.field(e.unit === 'week' ? 'On' : 'Only on', ui.weekdays(e.days || [], v => set(e, 'days', v)),
      e.unit === 'week' ? 'None: the weekday it starts on.' : 'None: every day.'),
    ui.field(e.unit === 'year' ? 'On this date, from this year' : 'Starting', ui.datePicker(day, v => v && (e.from = v + (e.from || '').slice(10))),
      e.unit === 'year' ? null : 'What every counts from: every 2 weeks is that week, then every other one.'),
    ui.row(
      ui.field('Ends', ui.select([['never', 'Never'], ['until', 'On a date'], ['for', 'After a while'], ['count', 'After a number of runs']], end, v => {
        delete e.until;
        delete e.for;
        delete e.count;
        if (v === 'until') e.until = inDays(30);
        if (v === 'for') e.for = { n: 1, unit: 'year' };
        if (v === 'count') e.count = 10;
        if (v === 'for' || v === 'count') e.from ||= inDays(0);
        redraw();
      }, { label: 'Ends' })),
      end === 'until' && ui.field('Last day', ui.datePicker(e.until.slice(0, 10), v => v && (e.until = v))),
      end === 'for' && ui.field('For', ui.stepper(e.for.n, v => (e.for.n = v), { min: 1, max: 1000 })),
      end === 'for' && ui.field('Unit', ui.select(UNITS, e.for.unit, v => (e.for.unit = v), { label: 'For how long' })),
      end === 'count' && ui.field('Runs', ui.stepper(e.count, v => (e.count = v), { min: 1, max: 10000 }))),
  ].filter(Boolean);
}

function weekForm(w) {
  return [hint('Each day has its own times; a day without times has no run.'),
    ...DAYS.map(day => h('div', { class: 'plan' }, h('b', {}, DAY_NAMES[day]), times(w[day] ||= [])))];
}

function feedSelect(feeds, value, cb) {
  const opts = feeds.map(f => [f.id, `${f.label} (${f.id})`]);
  if (value && !opts.some(([id]) => id === value)) opts.unshift([value, value]);
  return ui.select(opts, value, cb, { placeholder: 'Pick a feed', label: 'Feed' });
}

function dataForm(w, feeds, redraw) {
  const hold = !w.for ? 'no' : typeof w.for === 'string' ? 'time' : 'readings';
  return [
    ui.field('Feed', feedSelect(feeds, w.data, v => (w.data = v))),
    ui.field('Fires', ui.segmented([['no', 'Right away'], ['time', 'Once it held for a while'], ['readings', 'Once it held for some readings']], hold, v => {
      set(w, 'for', v === 'time' ? '5m' : v === 'readings' ? { readings: 3 } : null);
      redraw();
    }, { label: 'Fires' })),
    ui.row(
      hold === 'time' && ui.field('Held for', duration(w.for, v => (w.for = v || '5m'))),
      hold === 'readings' && ui.field('Readings in a row', ui.stepper(w.for.readings, v => (w.for.readings = v), { min: 1, max: 1000 })),
      ui.field('Again while it lasts, every', duration(w.again, v => set(w, 'again', v), "like 15m; empty: once until it's over"))),
    hint('It runs when the condition below becomes true, then again only after it was false in between, unless it repeats. Without a condition it runs on every message.'),
  ].filter(Boolean);
}

// queryForm edits an alert on a LogQL metric query: each series it returns fires on its own.
function queryForm(w, redraw) {
  const op = w.op || '';
  const query = ui.field('Query', ui.textarea(w.query, v => (w.query = v.trim()), { mono: true, rows: 3, live: true, label: 'LogQL metric query',
    placeholder: 'sum by (unit) (rate({module="logs"} | level="error" [5m]))' }),
  'A metric query, run over the last 5 minutes. Each series it returns (each unit here) is an alert of its own, on its last value.');
  query.classList.add('query');
  return [
    query,
    ui.row(
      ui.field('Fires when the value', ui.select(OPS, op, v => {
        if (v) Object.assign(w, { op: v, value: w.value ?? 0 });
        else {
          delete w.op;
          delete w.value;
          delete w.for;
          w.noData ||= '10m';
        }
        redraw();
      }, { label: 'Comparison' })),
      op && ui.field('Value', ui.input(w.value ?? '', v => (w.value = v ?? 0), { type: 'number', placeholder: 'number', live: true })),
      op && ui.field('For', duration(w.for, v => set(w, 'for', v), 'like 5m; empty: at once'))),
    ui.row(
      ui.field('Checked every', duration(w.every, v => set(w, 'every', v), 'like 1m (the default); at least 15s')),
      ui.field('Or no data for', duration(w.noData, v => set(w, 'noData', v), op ? "like 10m; empty: don't" : 'like 10m'))),
    ui.field('Again while it fires, every', duration(w.again, v => set(w, 'again', v), "like 1h; empty: once until it's resolved")),
    ui.checkbox('Also run the actions when it\'s resolved', !!w.resolved, v => set(w, 'resolved', v || null)),
    hint('Pending while the value holds for less than "For", then firing; resolved once it no longer holds. No data fires when the query returns nothing for that long, like a feed gone silent: count it, like count_over_time({feed="desk/app"}[10m]).'),
  ].filter(Boolean);
}

// condForm edits the rule's condition: a group (all or any) of rows, which can be groups themselves.
function condForm(r, ctx) {
  if (!r.if) return ui.button('Add a condition', () => ((r.if = { all: [] }), ctx.redraw()), { icon: 'plus', small: true, kind: 'ghost' });
  if (!r.if.all && !r.if.any) r.if = { all: [r.if] }; // one condition: shown inside a group
  return condGroup(r.if, ctx, 0, () => {
    delete r.if;
    ctx.redraw();
  });
}

function condGroup(g, ctx, depth, remove, not) {
  const key = g.any ? 'any' : 'all', list = g[key];
  const add = kind => () => {
    list.push({ value: { value: '', above: 0 }, stale: { stale: '', for: '5m' }, time: { time: { from: '22:00', to: '06:00' } },
      days: { days: ['sat', 'sun'] }, dates: { dates: { from: inDays(0), to: inDays(7) } }, group: { any: [] } }[kind]);
    ctx.redraw();
  };
  return h('div', { class: 'cond group' },
    ui.spread(ui.segmented([['all', 'All of these'], ['any', 'Any of these']], key, v => {
      g[v] = g[key];
      delete g[key];
      ctx.redraw();
    }, { label: 'Group' }), ui.row({ gap: 4 }, not, ui.button('', remove, { icon: 'trash', title: depth ? 'Remove this group' : 'Remove the condition', small: true, kind: 'ghost' }))),
    ...list.map((item, i) => condRow(list, i, ctx, depth)),
    ui.menu('Add', CONDS.filter(([k]) => k !== 'group' || depth < 3).map(([k, label]) => ({ label, onclick: add(k) })), { icon: 'plus', small: true, kind: 'ghost' }));
}

// condRow is one condition of a group; Not turns it around.
function condRow(list, i, ctx, depth) {
  const neg = !!list[i].not, c = neg ? list[i].not : list[i], kind = condKind(c);
  const remove = () => (list.splice(i, 1), ctx.redraw());
  const not = ui.checkbox('Not', neg, v => ((list[i] = v ? { not: c } : c), ctx.redraw()));
  if (kind === 'group') return condGroup(c, ctx, depth + 1, remove, not);
  const head = ui.spread(h('span', {}, CONDS.find(([k]) => k === kind)?.[1] || 'Written by hand'),
    ui.row({ gap: 4 }, not, ui.button('', remove, { icon: 'trash', title: 'Remove', small: true, kind: 'ghost' })));
  let parts;
  if (kind === 'value') parts = valueRow(c, ctx);
  else if (kind === 'stale') {
    parts = ui.row(ui.field('Feed', feedSelect(ctx.feeds, c.stale, v => (c.stale = v))), ui.field('Has sent nothing for', duration(c.for, v => (c.for = v || '5m'))));
  } else if (kind === 'time') {
    parts = [ui.row(ui.field('From', ui.timePicker(c.time.from, v => (c.time.from = v), { step: 5 })),
      ui.field('To', ui.timePicker(c.time.to, v => (c.time.to = v), { step: 5 }))), hint('It may go past midnight, like 22:00 to 06:00.')];
  } else if (kind === 'days') parts = ui.weekdays(c.days, v => (c.days = v));
  else if (kind === 'dates') {
    parts = ui.datePicker({ from: c.dates.from, to: c.dates.to }, v => v?.from && v?.to && (c.dates = { from: v.from, to: v.to }), { range: true });
  } else parts = h('code', {}, JSON.stringify(c));
  return h('div', { class: 'cond' }, head, parts);
}

// valueRow compares a field of a feed's latest message, offering the fields that message has.
function valueRow(c, ctx) {
  const at = (c.value || '').indexOf(' ');
  const feed = at < 0 ? c.value || '' : c.value.slice(0, at), path = at < 0 ? '' : c.value.slice(at + 1);
  const put = (f, p) => (c.value = (f + ' ' + p).trim());
  const known = ctx.fields[feed];
  if (feed && !known) {
    ctx.fields[feed] = { paths: [], sample: {} }; // asked once
    api('/feeds/' + feed).then(x => {
      const msg = x.data?.at(-1);
      const out = ctx.fields[feed];
      (function walk(v, pre, depth) {
        if (v && typeof v === 'object' && depth < 4) {
          for (const [k, x] of Object.entries(v).slice(0, 60)) walk(x, pre ? pre + '.' + k : k, depth + 1);
        } else if (pre) {
          out.paths.push(pre);
          out.sample[pre] = v;
        }
      })(msg, '', 0);
      if (out.paths.length) ctx.redraw();
    }).catch(() => {});
  }
  const cmp = COMPARE.find(([k]) => k in c)?.[0] || 'above';
  const now = known?.sample[path];
  const num = (v, cb) => ui.input(v ?? '', cb, { type: 'number', placeholder: 'number', live: true });
  // is and isNot take text, true or false, or a number
  const typed = s => s === 'true' ? true : s === 'false' ? false : s.trim() !== '' && !isNaN(+s) ? +s : s;
  return [
    ui.row(
      ui.field('Feed', feedSelect(ctx.feeds, feed, v => (put(v, path), ctx.redraw()))),
      ui.field('Field', ui.input(path, v => put(feed, v.trim()), { placeholder: 'like temps.cpu', suggestions: known?.paths, live: true }),
        now !== undefined ? `Now: ${typeof now === 'object' ? JSON.stringify(now) : now}` : null)),
    ui.row(
      ui.field('Compare', ui.select(COMPARE, cmp, v => {
        const old = c[cmp]; // a number carries over to the next comparison
        for (const [k] of COMPARE) delete c[k];
        c[v] = v === 'between' ? [0, 100] : v === 'changed' ? true : v === 'is' || v === 'isNot' ? old ?? '' : typeof old === 'number' ? old : 0;
        ctx.redraw();
      }, { label: 'Compare' })),
      cmp === 'between' && ui.field('From', num(c.between[0], v => (c.between[0] = v ?? 0))),
      cmp === 'between' && ui.field('To', num(c.between[1], v => (c.between[1] = v ?? 0))),
      ['above', 'atLeast', 'below', 'atMost'].includes(cmp) && ui.field('Value', num(c[cmp], v => (c[cmp] = v ?? 0))),
      (cmp === 'is' || cmp === 'isNot') && ui.field('Value', ui.input(String(c[cmp] ?? ''), v => (c[cmp] = typed(v)), { placeholder: 'text, a number, true or false', live: true }))),
  ];
}

// doForm edits the actions, which run in order.
function doForm(list, ctx, redraw) {
  const add = step => () => (list.push(step), redraw());
  return ui.col(
    ...list.map((s, i) => actionRow(list, i, ctx, redraw)),
    !list.length && hint('Nothing yet: add what the rule does.'),
    ui.menu('Add an action', [
      { label: 'Press a button', icon: 'power', onclick: add({ press: '', button: '' }) },
      { label: 'Wait', icon: 'clock', onclick: add({ wait: '30s' }) },
      { label: 'Show a notice', icon: 'bell', onclick: add({ notify: '', tone: 'info' }) },
      { label: 'Open an incident', icon: 'alert', onclick: add({ incident: { severity: 'critical' } }) },
    ], { icon: 'plus', small: true, kind: 'ghost' }));
}

function actionRow(list, i, { sources, notifiers, query }, redraw) {
  const s = list[i];
  const move = by => () => (list.splice(i + by, 0, list.splice(i, 1)[0]), redraw());
  const tools = ui.row({ gap: 2 },
    i > 0 && ui.button('', move(-1), { icon: 'arrow-up', title: 'Earlier', small: true, kind: 'ghost' }),
    i < list.length - 1 && ui.button('', move(1), { icon: 'arrow-down', title: 'Later', small: true, kind: 'ghost' }),
    ui.button('', () => (list.splice(i, 1), redraw()), { icon: 'trash', title: 'Remove', small: true, kind: 'ghost' }));
  let label, parts;
  if ('press' in s) {
    label = 'Press a button';
    const src = sources.find(f => f.id === s.press);
    const opts = sources.map(f => [f.id, `${f.label} (${f.id})`]);
    if (s.press && !src) opts.unshift([s.press, s.press]);
    const buttons = (src?.manifest.actions || []).filter(a => !a.hidden).map(a => [a.name, a.label || a.name]);
    if (s.button && !buttons.some(([n]) => n === s.button)) buttons.unshift([s.button, s.button]);
    parts = [
      ui.row(
        ui.field('Source', ui.select(opts, s.press, v => ((s.press = v), (s.button = ''), redraw()), { placeholder: 'Pick a server source', label: 'Source' })),
        ui.field('Button', ui.select(buttons, s.button, v => (s.button = v), { placeholder: s.press ? 'Pick a button' : 'Pick a source first', label: 'Button' }))),
      ui.row(
        ui.field('Send with it', ui.input(Object.entries(s.args || {}).map(([k, v]) => `${k}=${v}`).join(' '), v => {
          const args = Object.fromEntries(v.split(/\s+/).filter(Boolean).map(kv => [kv.split('=')[0], kv.split('=').slice(1).join('=')]));
          set(s, 'args', Object.keys(args).length ? args : null);
        }, { placeholder: 'optional, like mode=soft', live: true })),
        ui.field('Try again if it fails', ui.stepper(s.retry || 0, v => set(s, 'retry', v || null), { min: 0, max: 5, unit: ' times' }))),
    ];
  } else if ('wait' in s) {
    label = 'Wait';
    parts = ui.field('For', duration(s.wait, v => (s.wait = v)));
  } else if ('incident' in s) {
    label = 'Open an incident';
    const inc = s.incident ||= {};
    const page = h('span', {});
    const pick = list => page.replaceChildren(ui.select([['', 'Nobody'], ...[...new Set([...list, inc.page].filter(Boolean))].map(c => [c, c])], inc.page || '',
      v => set(inc, 'page', v), { label: 'Page' }));
    pick([]);
    oncallChains().then(pick);
    parts = [
      ui.row(
        ui.field('Title', ui.input(inc.title || '', v => set(inc, 'title', v.trim()), { placeholder: "empty: the rule's name", live: true })),
        ui.field('Severity', ui.segmented([['critical', 'Critical'], ['major', 'Major'], ['minor', 'Minor']], inc.severity || 'critical', v => (inc.severity = v), { label: 'Severity' }))),
      ui.field('Page', page, 'Optional: an on-call escalation chain the incident pages'),
      hint(`Opens an incident on UniDash with the alert on its timeline. While it's open, the same alert firing again joins it instead, and a resolution opens nothing.${query ? ' The title can use {{.labels.unit}}, {{.value}} and {{.rule}}.' : ''}`),
    ];
  } else {
    label = 'Show a notice';
    const to = [['', 'This widget'], ['route', 'Through the routes'], ...notifiers.map(f => [f.id, `${f.label} (${f.id})`])];
    if (s.send && !to.some(([id]) => id === s.send)) to.push([s.send, s.send]);
    parts = [
      ui.row(ui.field('Text', ui.input(s.notify, v => (s.notify = v), { placeholder: query ? 'like Errors on {{.labels.unit}}: {{.value}}/s' : 'like Desk shut down', live: true })),
        ui.field('Tone', ui.segmented([['info', 'Info'], ['good', 'Good'], ['warn', 'Warning'], ['bad', 'Bad']], s.tone || 'info', v => (s.tone = v), { label: 'Tone' }))),
      ui.row(
        ui.field('Send to', ui.select(to, s.send || '', v => {
          set(s, 'send', v);
          if (v === 'route') delete s.channels;
          if (!v) {
            delete s.channels;
            delete s.title;
          }
          redraw();
        }, { label: 'Send to' }), notifiers.length ? null : 'Add a server source with the notify module to send to phones, mail or chat.'),
        s.send && s.send !== 'route' && ui.field('Channels', ui.input(s.channels || '', v => set(s, 'channels', v.replace(/\s+/g, '')), { placeholder: 'like phone,mail; empty: its default', live: true })),
        s.send && ui.field('Title', ui.input(s.title || '', v => set(s, 'title', v.trim()), { placeholder: "empty: the rule's name", live: true }))),
      (query || /{{/.test(s.notify + (s.title || ''))) && hint('Text and title can use {{.labels.unit}} (any label), {{.value}} or {{printf "%.2f" .value}}, {{.rule}}, {{.state}} (firing or resolved) and {{.query}}.'),
    ];
  }
  return h('div', { class: 'act' }, ui.spread(h('span', {}, `${i + 1}. ${label}`), tools), parts);
}

// check says what's missing before saving; the scheduler checks the rest and shows it on the rule.
function check(r) {
  const w = r.when || {}, mode = modeOf(w);
  if (mode === 'once' && typeof w.once === 'string' && !/^\d{4}-\d\d-\d\dT\d\d:\d\d$/.test(w.once)) return 'Pick a date and a time';
  if (mode === 'once' && typeof w.once === 'object' && !w.once.at?.length) return 'Add a time for each day of the period';
  if (mode === 'every' && !['minute', 'hour'].includes(w.every.unit) && !w.every.at?.length) return 'Add a time of day';
  if (mode === 'week' && !Object.values(w.week).some(t => t.length)) return 'Add a time on at least one day';
  if (mode === 'data' && !w.data) return 'Pick the feed to watch';
  if (mode === 'query' && !w.query?.trim()) return 'Write the query';
  if (mode === 'query' && !w.op && !w.noData) return 'Pick a comparison, or how long without data';
  const conds = c => !c ? [] : [c, ...(c.all || c.any || []).flatMap(conds), ...conds(c.not)];
  for (const c of conds(r.if)) {
    if ('value' in c && (!c.value.includes(' ') || !c.value.split(' ')[1])) return 'Pick a feed and a field for each value';
    if ('stale' in c && !c.stale) return 'Pick a feed for each "no data" condition';
  }
  if (!r.do?.length) return 'Add an action';
  for (const s of r.do) {
    if ('press' in s && (!s.press || !s.button)) return 'Pick a source and a button to press';
    if ('wait' in s && !s.wait) return 'Say how long to wait';
    if ('notify' in s && !s.notify.trim()) return 'Write the notice';
  }
  return '';
}

// tidy leaves out what's empty: groups without conditions, days without times, a condition of one.
function tidy(r) {
  const clean = c => {
    if (c.not) return (c.not = clean(c.not)) ? c : null;
    const key = c.all ? 'all' : c.any ? 'any' : null;
    if (!key) return c;
    c[key] = c[key].map(clean).filter(Boolean);
    return c[key].length ? c : null;
  };
  if (r.if) r.if = clean(r.if);
  if (r.if?.all?.length === 1) r.if = r.if.all[0];
  if (!r.if) delete r.if;
  if (r.when?.week) for (const d of Object.keys(r.when.week)) if (!r.when.week[d].length) delete r.when.week[d];
  r.enabled = r.enabled !== false;
  return r;
}

// ---- the alerts widget: the alerts of rules on log queries, from the same messages as the rules widget, in
// ui.alertList. Options: group (a label to group them by, or rule) and firing (only firing ones).

const SEVERITY = { bad: 'critical', warn: 'warning' }; // a notice's tone, as the scheduler names it for routes and silences

export class alerts extends HTMLElement {
  static editor(options) {
    const o = { ...options };
    const el = ui.col(
      ui.field('Group by', ui.input(o.group, v => (o.group = v.trim()), { live: true, label: 'Group by', placeholder: 'A label, like unit, or rule' })),
      ui.checkbox('Only firing alerts', !!o.firing, v => (o.firing = v)));
    return Object.defineProperty(el, 'value', { get: () => ({ ...o.group && { group: o.group }, ...o.firing && { firing: true } }) });
  }

  // list is the alerts in the scheduler's message d, as ui.alertList takes them. Silenced and held ones say so in a label.
  static list(d, o = {}) {
    return (Array.isArray(d?.rules) ? d.rules : []).flatMap(r => {
      const step = r.def?.do?.find(s => s.notify), name = r.name || r.sentence;
      return (r.alerts || []).filter(a => !o.firing || a.state === 'firing').map(a => ({
        rule: r.id, alert: a, // for its Incident button
        name, state: a.state, since: a.since, value: a.noData ? 'no data' : num(a.value), severity: step && (SEVERITY[step.tone] || 'info'),
        labels: { ...a.labels, ...o.group === 'rule' && { rule: name }, ...a.silenced && { silenced: a.silenced }, ...a.held && { held: 'quiet hours' } },
      }));
    });
  }

  connectedCallback() {
    me.then(m => {
      this.user = m.user || '';
      this.draw();
    });
    this.draw();
  }
  push(d) {
    this.data = d;
    this.draw();
  }
  options() {
    this.box = null; // its grouping is set when it's made
    this.draw();
  }
  draw() {
    const o = typeof this.options === 'object' ? this.options : {};
    // Anyone logged in opens an incident from a firing alert, or the open one it's in.
    const action = a => this.user && a.state === 'firing' && { label: 'Incident', onclick: () => openIncident(this.feed, a.rule, a.name, a.alert.labels, a.alert.value, a.state) };
    if (!this.box) this.replaceChildren(this.box = ui.alertList([], { group: o.group, empty: 'No alerts', action }));
    this.box.set(alerts.list(this.data, o));
  }
}
