# Scheduler

Rules that run by themselves. Each rule is **when** (a trigger), **if** (optional conditions) and **do** (actions, in order). Build them in the widget's editor; they're saved as JSON in the source's *Rules* setting, and the full format is described at the top of UniDash's `schedule.go`. The engine is built into the `unidash` binary (`unidash schedule`); `run` only starts it.

- **When**: a date and time, each day of a period, a repeating schedule, a weekly plan, whenever a feed's data changes, or a **log query** (below).
- **If**: live values, a feed that has gone quiet, the time of day, days and dates, grouped as *all of* / *any of*, nested, and *not*.
- **Do**: press buttons of other server sources, wait, and notify: a notice in the widget, or a message through a `notify` source.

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

## Notify steps

`{"notify": "text", "tone": "warn"}` shows a notice in the widget. With `"send": "server/<source>"` (a source of the `notify` module), it calls that source's hidden `send` action instead, with:

| Argument | From |
|---|---|
| `title` | `title`, or the rule's name |
| `text` | `notify` |
| `severity` | `tone`: `bad` → `critical`, `warn` → `warning`, anything else → `info` |
| `link` | for query rules, the server's `/explore` page with the query |
| `channels` | `channels`, like `phone,mail` (empty: the source's default) |

The text, the title and press `args` are Go templates with `.labels` (a map, so `{{.labels.unit}}`; a missing label is empty), `.value`, `.rule` (its name), `.state` (`firing` or `resolved`; empty for rules that aren't query rules), `.query` and `.noData`. What they give is put on one line, up to 1024 characters.
