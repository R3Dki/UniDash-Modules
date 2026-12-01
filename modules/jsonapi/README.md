# JSON API

Any HTTP API that answers JSON: a router's status page, a solar inverter, a home automation hub, a SaaS metrics
endpoint. It GETs a URL and picks values out of the answer with paths. It does two things:

- **Polls** the URL every minute (or *Seconds between polls*) and shows the values in its widgets: a table of every
  path, a number, gauge, bar or chart of one path, a chart of the values you pick, and how polling goes. Every value
  is kept in the module's history, so it can be charted over any time range and alerted on with LogQL.
- **Answers queries** for UniDash's query panel and for widgets, through its hidden `query` action: values at "now",
  or whole series when the answer holds a list of items with times.

Add it under *Server settings → Server sources*, once per URL. It's a small program built for Linux on x86-64, ARM64
and ARMv6 and up (Raspberry Pis), so it needs nothing installed.

## Settings

| Setting | |
|---|---|
| URL | The URL to GET. `$__from` and `$__to` become the time range in unix seconds (the last poll interval when polling), like `https://api.example.com/history?start=$__from&end=$__to`. Nothing is polled without it: the widgets say so |
| Headers | Secret: never shown again. One per line, `Name: value`, like `Authorization: Bearer abc123` or `X-Api-Key: …` |
| Seconds between polls | Default 60, at least 5 |

## Paths

The paths are the source's records, a row each, so they're edited on the dashboard: *Values* widget → *Paths* →
*New path*, and each row's ⋯ menu to *Edit*, *Duplicate* or *Delete* it. Whoever may press the source's hidden
*Edit paths* action may change them (*Server settings → Users*); everyone who may see the source sees them. A change
is polled at once, without the source starting again. Each poll GETs the URL once, for all of them.

| Field | |
|---|---|
| Name | What its value is called in the widgets and its history: letters, digits, `_` and `-`, starting with a letter, and not another path's |
| Path | Where the value is in the answer (below) |
| Time path | For a list of items with times: each item's time, through the same `[*]` as the path, like `items[*].time` for `items[*].value`. The poll then takes the newest value, and the query action gives a series |
| Unit | Shown after its value: `%` and `°C` right after it, others after a space. `B` writes bytes as KB, MB and GB |
| Warning at, Critical at | Thresholds: the value turns yellow, then red, from there. Higher is worse, unless *Critical* is below *Warning*, like a battery's charge. Empty for none |
| On | Off keeps the path without reading it |

A path is keys and indexes, from the top of the answer (a leading `$` or `$.` is allowed, as in JSONPath):

| Path | |
|---|---|
| `status.temp` | a key in a key |
| `items[0].value`, `load.0` | the first item of a list |
| `items[-1].value` | the last item |
| `["key.with dots"]` | a key with dots, spaces or brackets in it |
| `list[*]` | every item: the poll takes the last one (over an object, its values in key order) |

```
temp      sensors[0].temperature        unit °C, warning 60, critical 75
power     inverter["AC Power"]          unit W
online    status.online
history   data.points[*].watts          time path data.points[*].ts
```

Numbers (and text that is plainly a number, like `"17"`) are values; `true` and `false` are 1 and 0; other text is
kept as text (up to 200 characters), shown in the widgets but not charted. Objects, lists and missing keys say so.
Times are unix seconds, milliseconds, microseconds or nanoseconds (told apart by size), or ISO 8601 text
(`2026-11-14T10:00:00Z`; UTC when it has no zone).

**From version 1**: the old *Paths* setting (`name: path` lines, `name: values-path @ times-path` for a list with
times) moves into the records by itself the first time the source runs, as rows `p001`, `p002`… in its order, and
the setting goes away. A dot in a name becomes `_`; a line put aside with `#` that reads as a path becomes a path
that's off; other comments are dropped; a line without a name keeps all of it as its path, named `path3` and so on,
to fix in its form. If the records can't be written, the setting stays and its paths are read as before; the
widgets say why.

## Widgets

- *Values* (the first, as the old widget was): every path's value and state, as a table or a list (set in *Edit*),
  and the *Paths* page with *New path* and each row's menu. *Pages* in *Edit* picks which pages it has; a report
  draws each one, one after the other. A line under it says when it last polled, how long that took, and how many
  paths are failing.
- *One value*: one path (picked in *Edit*) as a number, a number with its history, a gauge, a bar or a chart of its
  history over the dashboard's time range, in its state's colour. *Lowest* and *Highest* set where gauges and bars
  start and end (0 and 100).
- *Chart*: every path that's a number over the dashboard's time range, a line each (up to 32), or with *Every path*
  off in its corner menu, the path each viewer picks there. Clicking a path's name hides or shows it. *Draw as* in
  *Edit*: lines, areas or bars.
- *Health*: whether the API answers, each path's state and what failed, how long the request takes; a chart of how
  long each path took, or the whole poll (*Chart* in *Edit*).

## What it sends

A message per poll, which UniDash keeps in the module's history:

| Key | |
|---|---|
| `connected` | whether the API answered (`false` when the URL or the headers are wrong, or it got no answer at all) |
| `ms` | how long the poll took, in milliseconds |
| `failing` | how many paths failed |
| `count`, `values`, `off`, `every` | the paths that are on, the values they gave, the paths that are off, the seconds between polls |
| `error` | what stops every path, like a missing URL or a header line that doesn't read |
| `problem` | why it can't read its paths, or move the old setting into them |
| `results` | a row per path that's on: `name`, `value` (a number) or `text`, `ms`, and for the widgets `series` (its name), `shown` (the value written out, with its unit), `state`; a path that failed has its `note` |
| `queries` | a row per path: `id`, `name`, `state`, `shown`, `ms`, `error` |
| `q` | each path by its name: `name`, `title` (with its unit), `value`, `shown`, `unit`, `state`, `is` (`{"<state>": true}`), `ms`, `error` |
| `time` | when it polled, in unix seconds |

A `state` is `good`, `warn` or `bad` against the path's thresholds, `plain` without any (and for text), `failed` or
`off`.

## History

The main table keeps `connected`, `ms` and `failing`; the table `path` has a row per path, with its `name`, `value`
(numbers), `text` (other values) and `ms`, and keeps each name's points apart as history is averaged. For a source
named `inverter`:

```
avg_over_time({feed="server/inverter"} | path_name="power" | unwrap path_value [5m])
min_over_time({feed="server/inverter"} | unwrap connected [5m]) < 1
```

Version 1 kept values as log lines instead (`{feed="server/inverter", name="power"} | unwrap value`): rules and panels
written for that need the new form. Those log lines stay in the log store until they age out.

## The query action

`run query` fetches the URL for a time range and returns paths as series. It's hidden (no button): the query panel
and widgets call it, a widget with `await this.act('query', { q, from, to })`, other modules through the actions
API.

| Argument | |
|---|---|
| `q` | One `name: path`, `name: path @ time path`, or a bare path (named `value`). Empty means every path of the source that's on |
| `from`, `to` | Unix seconds, for `$__from` and `$__to` in the URL; default the last hour |

A path with a time path gives a point per item, in time order; one without gives one point at now. Text values give
no points.

```json
{"kind": "series", "series": [{"labels": {"name": "history"}, "points": [{"t": 1763100000000000000, "v": 1520}]}]}
```

On failure it prints `{"error": "…"}` (like `HTTP 401: invalid key`) and exits non-zero.

## Security

- Put keys in *Headers*, which is secret, rather than in the URL, which admins can see in the settings. If an API only
  takes its key in the URL, anyone who can edit this source sees it.
- Give it a key that can only read.
- Redirects aren't followed, so headers can't be handed to another host; point the URL at where the redirect goes.
- Anyone allowed to press this source's `query` action can make it fetch its URL. Allow or deny it per user under
  *Server settings → Users*. The paths themselves are readable by anyone who may see the source.
- A source of an organization other than the main one can't reach the server itself, loopback or link-local addresses
  (`UNIDASH_OUTBOUND=restricted`), unless a server admin allows internal addresses for it; the address is checked
  after DNS, as each connection is made.
- Answers over 16 MB are refused, so a huge answer can't take the server's memory.

## Building and testing

`collector/` is the program, in Go with only its standard library; `sh build.sh` builds it into `bin/` for each
machine `run` picks it for. `go test ./...` in `collector/` tests it against a fake JSON API and a fake UniDash;
`unidash module test .` runs `test.json`.
