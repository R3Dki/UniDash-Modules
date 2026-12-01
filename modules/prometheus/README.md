# Prometheus

PromQL from Prometheus, or anything with its HTTP API: VictoriaMetrics, Grafana Mimir, Thanos, Cortex. It does two
things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows their values in its widgets: a table of
  every series, a number, gauge, bar or chart of one query, a chart of the series you pick, and how polling goes.
  Every value is kept in the module's history, so it can be charted over any time range and alerted on with LogQL.
- **Answers range queries** for UniDash's query panel and for widgets, through its hidden `query` action.

Add it under *Server settings → Server sources*, as many times as you have servers. It's a small program built for
Linux on x86-64, ARM64 and ARMv6 and up (Raspberry Pis), so it needs nothing installed.

## Settings

| Setting | |
|---|---|
| URL | The API's base URL: `http://localhost:9090` (Prometheus), `http://host:8428` (VictoriaMetrics single node), `http://host:8481/select/0/prometheus` (VictoriaMetrics cluster), `http://host:8080/prometheus` (Mimir), `http://host:10902` (Thanos Query). Nothing is polled without it: the widgets say so |
| Authorization | `Bearer <token>`, or `user:password` for basic auth (a bare token is sent as a bearer token). Secret: never shown again |
| Tenant | Sent as `X-Scope-OrgID`, for Mimir, Cortex or Thanos with tenants |
| Seconds between polls | Default 60, at least 5 |

## Queries

The queries are the source's records, a row each, so they're edited on the dashboard: *Values* widget → *Queries* →
*New query*, and each row's ⋯ menu to *Edit*, *Duplicate* or *Delete* it. Whoever may press the source's hidden
*Edit queries* action may change them (*Server settings → Users*); everyone who may see the source sees them. A
change is polled at once, without the source starting again.

| Field | |
|---|---|
| Name | What its values are called in the widgets and their history: letters, digits, `_` and `-`, starting with a letter, and not another query's |
| PromQL | Asked for its value now, every poll. `$__interval` becomes the poll interval (`60s`), as in Grafana |
| Unit | Shown after its values: `%` and `°C` right after them, others after a space. `B` writes bytes as KB, MB and GB |
| Warning at, Critical at | Thresholds: values turn yellow, then red, from there. Higher is worse, unless *Critical* is below *Warning*, like free space. Empty for none |
| On | Off keeps the query without asking it |

```
cpu    100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m])))      unit %, warning 80, critical 95
mem    1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes
up     up{job="node"}                                                      warning 0.5, critical 0
disk   max by (instance) (node_filesystem_avail_bytes{mountpoint="/"})     unit B
```

A query that gives several series (`up` above) gives a value for each, named by its labels:
`up{instance="pi:9100",job="node"}`. A query that fails or finds nothing says why until it has a value again; NaN
and infinite values are left out.

**From version 1**: the old *Queries* setting (`name: PromQL` lines) moves into the records by itself the first time
the source runs, as rows `q001`, `q002`… in its order, and the setting goes away. A dot in a name becomes `_`
(`disk.root` is `disk_root`); a line put aside with `#` that reads as a query becomes a query that's off; other
comments are dropped; a line without a name keeps all of it as its query, named `query3` and so on, to fix in its
form. If the records can't be written, the setting stays and its queries run as before; the widgets say why.

## Widgets

- *Values* (the first, as the old widget was): every series' value and state, as a table or a list (set in *Edit*),
  and the *Queries* page with *New query* and each row's menu. *Pages* in *Edit* picks which pages it has; a report
  draws each one, one after the other. A line under it says when it last polled, how long that took, and how many
  queries are failing.
- *One value*: one query (picked in *Edit*) as a number, a number with its history, a gauge, a bar or a chart of its
  history over the dashboard's time range, in its state's colour. *Lowest* and *Highest* set where gauges and bars
  start and end (0 and 100). A query of several series shows its first in the big number, and every series under it.
- *Chart*: every series over the dashboard's time range, a line each (up to 32), or with *Every query* off in its
  corner menu, the series of the query each viewer picks there. Clicking a series' name hides or shows it. *Draw as*
  in *Edit*: lines, areas or bars.
- *Health*: whether Prometheus answers, each query's state, how many series it gave and how long it took, and what
  failed; a chart of how long each query takes, or the whole poll (*Chart* in *Edit*).

## What it sends

A message per poll, which UniDash keeps in the module's history:

| Key | |
|---|---|
| `connected` | whether Prometheus answered (`false` when the URL is missing, or every query got no answer at all) |
| `ms` | how long the poll took, in milliseconds |
| `failing` | how many queries failed or found nothing |
| `count`, `values`, `off`, `every` | the queries that are on, the values they gave, the queries that are off, the seconds between polls |
| `error` | what stops every query, like a missing URL |
| `problem` | why it can't read its queries, or move the old setting into them |
| `results` | a row per value: `name`, `series` (`up{instance="pi:9100",job="node"}`, the name alone without labels), `value`, `ms` (on a query's first series), and for the widgets `labels`, `shown` (the value written out, with its unit), `state`; a query that failed or found nothing has a row with its `note` |
| `queries` | a row per query: `id`, `name`, `state`, `shown` (its first value), `n` (series), `ms`, `error` |
| `q` | each query by its name: `name`, `title` (with its unit), `value`, `shown`, `unit`, `state`, `is` (`{"<state>": true}`), `ms`, `n`, `error`, `rows` (its series, when it has several, up to 10) |
| `time` | when it polled, in unix seconds |

A `state` is `good`, `warn` or `bad` against the query's thresholds, `plain` without any, `failed`, `empty` (no data)
or `off`. A poll of more than 256 values sends those past the first 256 first, in messages of their own with only
`results`, so every value is kept; the last message lists the first 256.

## History

The main table keeps `connected`, `ms` and `failing`; the table `query` has a row per value, with its `name`, `series`,
`value` and `ms`, and keeps each name's and series' points apart as history is averaged. For a source named `prom`:

```
avg_over_time({feed="server/prom"} | query_name="cpu" | unwrap query_value [5m])
max by (query_series) (max_over_time({feed="server/prom"} | query_name="disk" | unwrap query_value [1h]))
min_over_time({feed="server/prom"} | unwrap connected [5m]) < 1
```

Version 1 kept values as log lines instead (`{feed="server/prom", name="cpu"} | unwrap value`): rules and panels
written for that need the new form. Those log lines stay in the log store until they age out.

For longer ranges or finer detail, ask Prometheus itself with the `query` action: it keeps its own history.

## The query action

`run query` runs PromQL over a time range with `/api/v1/query_range`. It's hidden (no button): UniDash's query panel
and widgets call it, a widget with `await this.act('query', { q, from, to, step })`, and other modules through the
actions API:

```sh
"$UNIDASH_BIN" api POST /api/feeds/server/prom/actions/query \
  '{"args": {"q": "rate(node_network_receive_bytes_total[5m])", "from": "1763100000", "to": "1763103600", "step": "60"}}'
```

| Argument | |
|---|---|
| `q` | PromQL. `$__interval` becomes the step, like `60s` |
| `from`, `to` | Unix seconds; default the last hour |
| `step` | Seconds; default the range in about 300 steps. Over 11,000 steps is refused, as Prometheus does |

It prints the same shape as UniDash's own `/api/query`, times in nanoseconds:

```json
{"kind": "series", "series": [{"labels": {"__name__": "up", "job": "node"}, "points": [{"t": 1763100000000000000, "v": 1}]}]}
```

or `{"error": "HTTP 400: 1:5: parse error: unexpected end of input"}` with a non-zero exit.

## Security

- Use a token or user that can only read. Prometheus itself has no write API on these paths, but Mimir and
  VictoriaMetrics take writes on others with the same credentials.
- The authorization is a secret setting: it never goes back to the browser, and it's sent in a header, never in the
  URL. Redirects aren't followed, so the credentials can't be handed to another host; point the URL at where the
  redirect goes instead.
- Queries are POSTed, so long ones fit and stay out of proxies' access logs.
- Anyone allowed to press this source's `query` action can run any PromQL with its credentials. Allow or deny it per
  user under *Server settings → Users*. The queries themselves are readable by anyone who may see the source.
- A source of an organization other than the main one can't reach the server itself, loopback or link-local addresses
  (`UNIDASH_OUTBOUND=restricted`), unless a server admin allows internal addresses for it; the address is checked
  after DNS, as each connection is made.
- Answers over 16 MB are refused, so a huge result can't take the server's memory.

## Building and testing

`collector/` is the program, in Go with only its standard library; `sh build.sh` builds it into `bin/` for each
machine `run` picks it for. `go test ./...` in `collector/` tests it against a fake Prometheus and a fake UniDash;
`unidash module test .` runs `test.json`.
