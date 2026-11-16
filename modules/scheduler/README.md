# Scheduler

Rules that run by themselves. Each rule is **when** (a trigger), **if** (optional conditions) and **do** (actions, in order). Build them in the widget's editor; they're saved as JSON in the source's *Rules* setting (a list of rules, or `{"rules": [...], "routes": [...], "silences": [...], "quiet": [...]}` once there are routes, silences or quiet hours), and the full format is described at the top of UniDash's `schedule.go`. The engine is built into the `unidash` binary (`unidash schedule`); `run` only starts it.

- **When**: a date and time, each day of a period, a repeating schedule, a weekly plan, whenever a feed's data changes, or a **log query** (below).
- **If**: live values, a feed that has gone quiet, the time of day, days and dates, grouped as *all of* / *any of*, nested, and *not*.
- **Do**: press buttons of other server sources, wait, and notify: a notice in the widget, a message through a `notify` source, or a page of an on-call escalation chain (through a [route](#paging-on-call)); and open an [incident](#incident-steps) on UniDash.

Set the source's *Runs as* to a user with only the buttons (and feeds) it needs: it presses, queries and sends as that user.

## Alerts on log queries

```json
{ "id": "errors", "name": "Errors by unit",
  "when": { "query": "sum by (unit) (rate({module=\"logs\"} | level=\"error\" [5m]))",
            "op": ">", "value": 0.1, "for": "5m", "every": "1m", "again": "1h", "resolved": true },
  "do": [ { "notify": "Errors on {{.labels.unit}}: {{printf \"%.2f\" .value}}/s", "tone": "bad",
            "send": "server/alerts", "channels": "phone,mail", "title": "{{.rule}}" } ] }
```

- Every `every` (default `1m`, at least `15s`) it runs the metric query over the last 5 minutes and takes each series' last value.
- Each series (by its labels, here each `unit`) is an alert of its own: **pending** while `value op value` holds (`>`, `>=`, `<`, `<=`, `==`, `!=`), **firing** once it has held for `for` (at once without it), **resolved** when it stops holding or the series goes away.
- The actions run once for each series that starts firing, again every `again` while it fires, and with `"resolved": true` when it's resolved.
- `"noData": "10m"` fires when the query returns no series for that long, like a feed gone silent: pair it with `count_over_time({feed="desk/app"}[10m])`. Without `op` and `value`, that's all it watches.
- A query that fails shows as the rule's problem and is tried again next time; it never fires.
- The widget shows each rule's firing series with their labels and value, and pending ones dimmed. Firing and resolved alerts go in the history. *Pause* keeps tracking alerts but runs nothing; *Skip* leaves out the next time it fires.

Log query rules aren't available in the old one-rule-per-line format: use JSON or the editor.

## The Alerts widget

The module has two widgets: *Scheduler* (the rules, history, notices and alerting) and *Alerts*, a list of every query rule's alerts, firing first, then pending, then resolved (kept an hour), the most severe first. Each shows its rule's name, its value (or "no data"), how long it has been so, the severity of the rule's first notify step (`bad` → critical, `warn` → warning, else info) and its labels as chips, with `silenced` or `held` for alerts a silence or quiet hours keep quiet, and an [Incident](#incident-steps) button on firing ones. They come from the same messages: each rule in `rules` has `alerts`, each `{ labels, state, since, value, noData, silenced, held }`.

Its options, in the card's *Edit* dialog:

- **Group by**: a label, like `unit`, puts the alerts under a heading per value, with how many fire; `rule` groups them by rule.
- **Only firing alerts** leaves out pending and resolved ones.

## Notify steps

`{"notify": "text", "tone": "warn"}` shows a notice in the widget. With `"send": "server/<source>"` (a source of the `notify` module), it calls that source's hidden `send` action instead, with:

| Argument | From |
|---|---|
| `title` | `title`, or the rule's name |
| `text` | `notify` |
| `severity` | `tone`: `bad` → `critical`, `warn` → `warning`, anything else → `info` |
| `link` | for query rules, the server's `/explore` page with the query, at its public address when it has one (*Server settings → Login*) |
| `channels` | `channels`, like `phone,mail` (empty: the source's default) |

With `"send": "route"`, it goes through the routes instead (below), which choose the source and channels.

The text, the title and press `args` are Go templates with `.labels` (a map, so `{{.labels.unit}}`; a missing label is empty), `.value`, `.rule` (its name), `.state` (`firing` or `resolved`; empty for rules that aren't query rules), `.query` and `.noData`. The title they give is put on one line, up to 1024 characters; the text and args keep their line breaks (spaces around them go), up to 4096 characters.

## Incident steps

```json
{ "incident": { "title": "Errors on {{.labels.unit}}", "severity": "critical", "page": "platform" } }
```

opens an [incident](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/incidents.md) on UniDash, with the alert on its timeline. `title` is a template like a notice's (default the rule's name), `severity` is `critical` (the default), `major` or `minor`, and `page` (optional) is an on-call escalation chain the incident pages. While that incident is open, the same alert (the rule and the series' labels) firing again joins it instead of opening another, and its later firings and resolutions go on its timeline by themselves; a resolution opens nothing. The step's result in the history says `opened incident 7` or `joined incident 7`. The scheduler's *Runs as* user (if any) needs *On-call → Page an escalation chain* for `page`.

In the editor it's the action *Open an incident*: a title, a severity and, with UniDash's on-call set up, the chain to page. A firing alert in both widgets also has an **Incident** button, for anyone logged in: it opens an incident with that alert, or the open one it's in, and goes to its page.

[SLOs](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/slo.md) add their burn-rate alerts to the scheduler source they name, as rules `slo-<id>-fast`, `slo-<id>-medium` and `slo-<id>-slow`: they show and fire like the others, but belong to the SLO and aren't in the *Rules* setting, so the editor doesn't change them.

## Routes

```json
"routes": [
  { "match": { "severity": "critical", "unit": "=~nginx.*" }, "send": "server/pager", "channels": "phone", "continue": true },
  { "send": "server/alerts", "groupBy": ["unit"], "groupWait": "30s", "groupInterval": "5m", "repeat": "4h" }
]
```

A notice sent `"through the routes"` goes to the first route whose `match` fits, and on to the next matching ones while a route says `"continue": true`. When none matches, the step fails, which shows in the history. A route without `match` takes everything.

Routes, silences and quiet hours match labels: the alert's series labels, plus `rule` (the rule's id) and `severity` (from the step's tone: `critical`, `warning` or `info`). Each matcher is `"value"` (or `"=value"`), `"!=value"`, `"=~regexp"` or `"!~regexp"`. As in LogQL, a regexp must match the whole value, and a missing label counts as empty.

- **Grouping**: `groupBy` or `groupWait` turn it on. Notices with the same `groupBy` labels go out together `groupWait` (default 30s) after the first, as one notification. Without `groupBy`, a route has one group. The title is "3 alerts: <titles>", the text lists each one on its own line, and the severity is the highest. Once a group has gone out, later ones wait for the next batch, `groupInterval` (default 5m) after.
- **Repeat**: `repeat` sends a firing alert again that often while it fires, titled "(still firing)". A rule's own `again` still runs its other actions, but doesn't send through that route.

### Paging on-call

```json
{ "match": { "severity": "critical" }, "chain": "platform" }
```

A route with `chain` instead of `send` pages that escalation chain of UniDash's on-call (its `docs/oncall.md`): the chain notifies whoever is on call, then the next people, until someone acknowledges. In the widget: *Send to → Escalation chain platform*.

- Each alert pages on its own, keyed by the rule and the alert's labels, so the same alert again (a rule's `again`, a route's `repeat`) joins its open page instead of paging again.
- With `"resolved": true` on the rule, the alert's end resolves its page. Rules that aren't query rules have one page at a time, resolved by hand.
- Quiet hours don't hold pages: the chain's schedules say who's awake. Silences still keep them in.
- Grouping only delays pages; each alert is still its own page.
- The scheduler's *Runs as* user needs *On-call → Page an escalation chain* (*Server settings → Users*); without *Runs as* it may page.

## Silences

```json
"silences": [{ "id": "s1", "match": { "unit": "nginx.service" }, "until": "2026-11-20T08:00", "comment": "upgrading", "by": "tony" }]
```

Until then, the notices a silence matches are kept in, widget notices too. Its alerts still move through pending, firing and resolved, and presses still happen. The widget marks them *silenced*. A silence needs at least one matcher. From a firing alert, *Silence* opens one prefilled with its labels and rule, for 1 hour, 4 hours, 1 day, 1 week or until a time. The *Alerting* tab lists silences and ends them. Silences are saved with the rules (saving restarts the engine, which keeps its alerts), and the widget drops ones that ended over a week ago.

## Quiet hours

```json
"quiet": [{ "from": "22:00", "to": "07:00", "days": ["mon", "tue", "wed", "thu", "fri"], "except": { "severity": "critical" } }]
```

During quiet hours, notifications to notify sources are held, except those matching `except`. When the quiet hours end, what was held goes out as one summary per source and channels, titled "(held during quiet hours)". An alert that was resolved while its firing notice was held is **dropped**: neither notice goes out. Widget notices aren't held. Past midnight, quiet hours belong to the day they started on, and without `days` they apply every day. The widget marks held alerts *held*, and the *Alerting* tab shows how many notifications are waiting.

Groups waiting, repeats and held notifications are kept with the engine's state, in the source's own folder, so they survive the engine restarting (when rules are saved) and the server restarting.

Only admins edit routes, silences and quiet hours, since they're part of the source's settings.
