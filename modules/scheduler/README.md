# Scheduler

Rules that run by themselves. Each rule is **when** (a trigger), **if** (optional conditions) and **do** (actions, in order). Build them in the widget's forms; the engine is built into the `unidash` binary (`unidash schedule`, with the full format at the top of UniDash's `schedule.go`), and `run` only starts it.

- **When**: a date and time, each day of a period, a repeating schedule, a weekly plan, whenever a feed's data changes, or a **log query** (below).
- **If**: live values, a feed that has gone quiet, the time of day, days and dates, grouped as *All of* / *Any of*, nested, and *Not*.
- **Do**: press buttons of other server sources, wait, and notify: a notice in the widget, a message through a `notify` source, or a page of an on-call escalation chain (through a [route](#paging-on-call)); and open an [incident](#incident-steps) on UniDash.

Set the source's *Runs as* to a user with only the buttons (and feeds) it needs: it presses, queries and sends as that user.

## Where rules are kept

Rules, routes, silences and quiet hours are rows of the module's [records](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/modules.md#records), each source with its own: tables `rules`, `routes`, `silences` and `quiet`, one row each. The engine reads them as it starts and again as soon as one changes, without restarting: a rule nobody changed carries on as it was, and a changed one keeps its state (when it last ran, a pause, its alerts). Every change by a person is in the audit log.

A source made with an older version kept them in its *Rules* setting: the server moves that into the records the first time the source starts with this version, and takes the setting away. A setting that isn't valid JSON stays where it is, and the widget shows what's wrong with it, as it did before (such a setting couldn't run then either).

Who may change what is by the module's buttons, in *Server settings → Users*:

| Button | Lets them |
|---|---|
| *Edit rules* (`edit-rules`) | add, change and delete rules |
| *Edit routes and quiet hours* (`edit-alerting`) | add, change and delete routes and quiet hours |
| *Silence alerts* (`silence`) | add, change and end silences, so whoever is on call can silence without editing rules |
| *Run now*, *Pause*, *Resume*, *Skip the next run* | press them on a rule |
| *Open an incident* | open an incident from a firing alert |

Whoever may edit rules may make the scheduler press whatever *Runs as* may: give it only to those who may press those buttons themselves.

The columns are named as in the rules format, with `catch_up` for `catchUp`, `group_by` for `groupBy`, `group_wait` and `group_interval`; `when`, `if` and `do` are JSON. Rules and routes also have `order`: routes are tried from the lowest, and rows without one come last, by key. A script (or `"$UNIDASH_BIN" api` from another module) can write them through the records API:

```sh
unidash api PUT /api/feeds/server/home-rules/records/rules/lights '{"name": "Lights off", "when": {"week": {"mon": ["23:30"]}}, "do": [{"press": "server/lights", "button": "off"}]}'
```

## The widget

The *Scheduler* widget has four tabs:

- **Rules**: each rule with its state, when it runs next and how its last run went (or what's wrong with it). *Run now*, and in its ⋯ menu *Pause* or *Resume*, *Skip the next run*, *Edit*, *Duplicate* (switched off) and *Delete*. *New rule* opens the form: the kind of trigger and its times, the conditions (groups nest), the actions in order, and a *JSON* button for the rule as the engine reads it. Rules an [SLO](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/slo.md) adds show here too, but belong to the SLO, so they have no *Edit*.
- **History**: each run, why it ran and how it went; firing and resolved alerts too.
- **Notices**: what rules showed in the widget.
- **Alerting**: routes, silences and quiet hours, each with *New*, *Edit* and *Delete* (*End it* for a silence), and how many notifications quiet hours hold.

Each button shows only to those who may press it.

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

Log query rules are made in the form, or written as JSON.

## The Alerts widget

The module's second widget, *Alerts*, lists every query rule's alerts: firing first, then pending, then resolved (kept an hour), the most severe first. Each shows its rule's name, its value (or "no data"), how long it has been so, its severity (the tone of the rule's first notify step: `bad` → critical, `warn` → warning, else info) and its labels as chips. A firing or pending alert has **Silence**, which opens a silence of its labels and rule for an hour (*+1h*, *+4h*, *+1d*, *+1w* change that), and a firing one **Incident**, which opens an [incident](#incident-steps) with it, or joins the open one it's in. In the messages each rule in `rules` has its `alerts`, and `alerts` (and `firing`, the firing ones) lists them all, each with `rule`, `name`, `id`, `state`, `since`, `value`, `labels`, `severity`, `match` (its labels and `rule`), and `silenced` or `held` when a silence or quiet hours keep it quiet.

Its options, in the card's *Edit* dialog:

- **Group by**: a label, like `unit`, puts the alerts under a heading per value, with how many fire; `rule` groups them by rule.
- **Show**: every alert, or only firing ones.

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

In the form it's the action *Open an incident*: a title, a severity and, with UniDash's on-call set up, the chain to page. A firing alert in the *Alerts* widget also has an **Incident** button (*Open an incident*): it opens an incident with that alert, or joins the open one it's in, and says which; the incident is on UniDash's *Incidents* page.

[SLOs](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/slo.md) add their burn-rate alerts to the scheduler source they name, as rules `slo-<id>-fast`, `slo-<id>-medium` and `slo-<id>-slow`: they show and fire like the others, but belong to the SLO and aren't in the records, so the widget doesn't change them.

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

A route with `chain` instead of `send` pages that escalation chain of UniDash's on-call (its `docs/oncall.md`): the chain notifies whoever is on call, then the next people, until someone acknowledges. In the form: *Sends them to → An escalation chain*.

- Each alert pages on its own, keyed by the rule and the alert's labels, so the same alert again (a rule's `again`, a route's `repeat`) joins its open page instead of paging again.
- With `"resolved": true` on the rule, the alert's end resolves its page. Rules that aren't query rules have one page at a time, resolved by hand.
- Quiet hours don't hold pages: the chain's schedules say who's awake. Silences still keep them in.
- Grouping only delays pages; each alert is still its own page.
- The scheduler's *Runs as* user needs *On-call → Page an escalation chain* (*Server settings → Users*); without *Runs as* it may page.

## Silences

```json
"silences": [{ "id": "s1", "match": { "unit": "nginx.service" }, "until": "2026-11-20T08:00", "comment": "upgrading", "by": "tony" }]
```

Until then, the notices a silence matches are kept in, widget notices too. Its alerts still move through pending, firing and resolved, and presses still happen. The *Alerts* widget marks them *silenced*. A silence needs at least one matcher. From an alert, *Silence* opens one prefilled with its labels and rule, for an hour. The *Alerting* tab lists silences and ends them, and the engine deletes those that ended over a week ago.

## Quiet hours

```json
"quiet": [{ "from": "22:00", "to": "07:00", "days": ["mon", "tue", "wed", "thu", "fri"], "except": { "severity": "critical" } }]
```

During quiet hours, notifications to notify sources are held, except those matching `except`. When the quiet hours end, what was held goes out as one summary per source and channels, titled "(held during quiet hours)". An alert that was resolved while its firing notice was held is **dropped**: neither notice goes out. Widget notices aren't held. Past midnight, quiet hours belong to the day they started on, and without `days` they apply every day. The widget marks held alerts *held*, and the *Alerting* tab shows how many notifications are waiting.

Groups waiting, repeats and held notifications are kept with the engine's state, in the source's own folder, so they survive the engine and the server restarting.
