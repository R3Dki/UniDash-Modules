# InfluxDB

Flux, InfluxQL or SQL from InfluxDB 1.x, 2.x or 3.x. It does two things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows their latest values in its widgets: a
  table of every series, a number, gauge, bar or chart of one query, a chart of the series you pick, and how polling
  goes. Every value is kept in the module's history, so it can be charted over any time range and alerted on with
  LogQL.
- **Answers queries over a time range** for UniDash's query panel and for widgets, through its hidden `query` action.

Add it under *Server settings → Server sources*. It's a small program built for Linux on x86-64, ARM64 and ARMv6 and
up (Raspberry Pis), so it needs nothing installed.

## Settings

| Setting | |
|---|---|
| URL | `http://localhost:8086` (1.x and 2.x), `http://host:8181` (3.x Core and Enterprise). Nothing is polled without it: the widgets say so |
| Token | An API token that can read (InfluxDB 1.x: `user:password`). Sent as `Authorization: Token …` (`Bearer …` to 3.x's SQL API). Secret: never shown again |
| Query language | `flux` (2.x), `influxql` (1.x; 2.x with a [database mapping](https://docs.influxdata.com/influxdb/v2/query-data/influxql/dbrp/); 3.x) or `sql` (3.x) |
| Organization | Flux only: the organization's name or 16-digit ID |
| Bucket or database | InfluxQL and SQL: the database (or the mapped bucket). Flux names its bucket in each query |
| Seconds between polls | Default 60, at least 5 |

## Queries

The queries are the source's records, a row each, so they're edited on the dashboard: *Values* widget → *Queries* →
*New query*, and each row's ⋯ menu to *Edit*, *Duplicate* or *Delete* it. Whoever may press the source's hidden
*Edit queries* action may change them (*Server settings → Users*); everyone who may see the source sees them. A
change is polled at once, without the source starting again.

| Field | |
|---|---|
| Name | What its values are called in the widgets and their history: letters, digits, `_` and `-`, starting with a letter, and not another query's |
| Query | In the source's language, with the time macros below |
| Unit | Shown after its values: `%` and `°C` right after them, others after a space. `B` writes bytes as KB, MB and GB |
| Warning at, Critical at | Thresholds: values turn yellow, then red, from there. Higher is worse, unless *Critical* is below *Warning*, like a battery's charge. Empty for none |
| On | Off keeps the query without asking it |

What a poll takes from each answer:

- Flux: each table's last value, labeled by its group key (`_measurement`, `_field`, tags):
  `from(bucket: "home") |> range(start: -15m) |> filter(fn: (r) => r._measurement == "climate" and r._field == "temp") |> last()`
- InfluxQL: each series' last row, its first number, labeled by its tags:
  `SELECT last(usage_user) FROM cpu WHERE cpu = 'cpu-total' GROUP BY host`
- SQL: the first number in the first row: `SELECT count(*) FROM cpu WHERE time > now() - INTERVAL '5 minutes'`

Grafana's time macros work in polls (the range being the last poll interval) and in the query action:
`v.timeRangeStart`, `v.timeRangeStop` and `v.windowPeriod` (Flux); `$timeFilter` or `$__timeFilter` (InfluxQL and
SQL: `time >= … AND time <= …`); `$__interval` (the step, like `60s`); `$__from` and `$__to` (unix seconds).

A query that fails or finds nothing says why until it has a value again.

**From version 1**: the old *Queries* setting (`name: query` lines) moves into the records by itself the first time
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
- *Health*: whether InfluxDB answers, each query's state, how many series it gave and how long it took, and what
  failed; a chart of how long each query takes, or the whole poll (*Chart* in *Edit*).

## What it sends

A message per poll, which UniDash keeps in the module's history:

| Key | |
|---|---|
| `connected` | whether InfluxDB answered (`false` when the URL is missing, or every query got no answer at all) |
| `ms` | how long the poll took, in milliseconds |
| `failing` | how many queries failed or found nothing |
| `count`, `values`, `off`, `every` | the queries that are on, the values they gave, the queries that are off, the seconds between polls |
| `error` | what stops every query, like a missing URL |
| `problem` | why it can't read its queries, or move the old setting into them |
| `results` | a row per value: `name`, `series` (`temp{_field="temp",host="kitchen"}`, the name alone without labels), `value`, `ms` (on a query's first series), and for the widgets `labels`, `shown` (the value written out, with its unit), `state`; a query that failed or found nothing has a row with its `note` |
| `queries` | a row per query: `id`, `name`, `state`, `shown` (its first value), `n` (series), `ms`, `error` |
| `q` | each query by its name: `name`, `title` (with its unit), `value`, `shown`, `unit`, `state`, `is` (`{"<state>": true}`), `ms`, `n`, `error`, `rows` (its series, when it has several, up to 10) |
| `time` | when it polled, in unix seconds |

A `state` is `good`, `warn` or `bad` against the query's thresholds, `plain` without any, `failed`, `empty` (no data)
or `off`. A poll of more than 256 values sends those past the first 256 first, in messages of their own with only
`results`, so every value is kept; the last message lists the first 256.

## History

The main table keeps `connected`, `ms` and `failing`; the table `query` has a row per value, with its `name`, `series`,
`value` and `ms`, and keeps each name's and series' points apart as history is averaged. For a source named `influx`:

```
avg_over_time({feed="server/influx"} | query_name="temp" | unwrap query_value [10m])
max by (query_series) (max_over_time({feed="server/influx"} | query_name="power" | unwrap query_value [1h]))
min_over_time({feed="server/influx"} | unwrap connected [5m]) < 1
```

Version 1 kept values as log lines instead (`{feed="server/influx", name="temp"} | unwrap value`): rules and panels
written for that need the new form. Those log lines stay in the log store until they age out.

For longer ranges or finer detail, ask InfluxDB itself with the `query` action: it keeps its own history.

## The query action

`run query` runs `q` in the source's language. It's hidden (no button): the query panel and widgets call it, a widget
with `await this.act('query', { q, from, to, step })`, other modules through the actions API.

| Argument | |
|---|---|
| `q` | Flux, InfluxQL or SQL, with the macros above |
| `from`, `to` | Unix seconds; default the last hour |
| `step` | Seconds, for `v.windowPeriod` and `$__interval`; default the range in about 300 steps |

It prints UniDash's `/api/query` shape, times in nanoseconds:

- Flux tables with `_time` are series: one per table and number column, labeled by the group key (and `_field` when
  the column isn't `_value`, as after `pivot()`); other results (`buckets()`, `mean()` without a window) are a table.
- InfluxQL series are series, one per tag set and column, labeled `measurement`, the tags and `field`; `SHOW …` is a
  table.
- SQL rows with a `time` (or `t`) column are series, one per number column and set of text-column values (as labels,
  with `field` naming the column); other rows are a table, its columns in the order the rows have them.

```json
{"kind": "series", "series": [{"labels": {"_measurement": "climate", "_field": "temp", "room": "kitchen"}, "points": [{"t": 1763100000000000000, "v": 21.5}]}]}
{"kind": "table", "columns": ["name", "id"], "rows": [["home", "0123456789abcdef"]]}
```

On failure it prints `{"error": "…"}` with InfluxDB's own message and exits non-zero.

## Security

- Make a token that can only read the buckets it needs (InfluxDB 2.x: *Load Data → API Tokens → Custom API Token*,
  read access; 3.x: a database token with read permission; 1.x: a user with `GRANT READ`). Flux can write with `to()`
  when the token may, and the token alone stops it.
- InfluxQL goes as a GET request, which InfluxDB 1.x answers only for reads; SQL on 3.x only reads.
- The token is a secret setting: it never goes back to the browser, and it's sent in a header. Redirects aren't
  followed, so it can't be handed to another host.
- Anyone allowed to press this source's `query` action can run any query with its token. Allow or deny it per user
  under *Server settings → Users*. The queries themselves are readable by anyone who may see the source.
- A source of an organization other than the main one can't reach the server itself, loopback or link-local addresses
  (`UNIDASH_OUTBOUND=restricted`), unless a server admin allows internal addresses for it; the address is checked
  after DNS, as each connection is made.
- Answers over 16 MB are refused, so a huge result can't take the server's memory.

## Building and testing

`collector/` is the program, in Go with only its standard library; `sh build.sh` builds it into `bin/` for each
machine `run` picks it for. `go test ./...` in `collector/` tests it against a fake InfluxDB (Flux's annotated CSV,
InfluxQL's JSON and 3.x's SQL API) and a fake UniDash; `unidash module test .` runs `test.json`.
