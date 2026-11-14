# InfluxDB

Flux, InfluxQL or SQL from InfluxDB 1.x, 2.x or 3.x. It does two things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows their latest values in its widget, a row
  per series with a sparkline. The values also go to UniDash's log store, so they can be charted and alerted on later
  with LogQL.
- **Answers queries over a time range** for UniDash's query panel and for widgets, through its hidden `query` action.

Add it under *Server settings → Server sources*. It needs `python3` on the UniDash server.

## Settings

| Setting | |
|---|---|
| URL | `http://localhost:8086` (1.x and 2.x), `http://host:8181` (3.x Core and Enterprise) |
| Token | An API token that can read (InfluxDB 1.x: `user:password`). Sent as `Authorization: Token …` (`Bearer …` to 3.x's SQL API). Secret: never shown again |
| Query language | `flux` (2.x), `influxql` (1.x; 2.x with a [database mapping](https://docs.influxdata.com/influxdb/v2/query-data/influxql/dbrp/); 3.x) or `sql` (3.x) |
| Organization | Flux only: the organization's name or 16-digit ID |
| Bucket or database | InfluxQL and SQL: the database (or the mapped bucket). Flux names its bucket in each query |
| Queries | One per line, `name: query`. Lines starting with `#` are skipped |
| Seconds between polls | Default 60, at least 5 |

Flux, each table's last value, labeled by its group key (`_measurement`, `_field`, tags):

```
temp: from(bucket: "home") |> range(start: -15m) |> filter(fn: (r) => r._measurement == "climate" and r._field == "temp") |> last()
cpu: from(bucket: "telegraf") |> range(start: v.timeRangeStart) |> filter(fn: (r) => r._measurement == "cpu" and r._field == "usage_user") |> mean()
```

InfluxQL, each series' last row, its first number, labeled by its tags:

```
cpu: SELECT last(usage_user) FROM cpu WHERE cpu = 'cpu-total' GROUP BY host
```

SQL, the first number in the first row:

```
rows: SELECT count(*) FROM cpu WHERE time > now() - INTERVAL '5 minutes'
```

Grafana's time macros work in polls (the range being the last poll interval) and in the query action:
`v.timeRangeStart`, `v.timeRangeStop` and `v.windowPeriod` (Flux); `$timeFilter` or `$__timeFilter` (InfluxQL and
SQL: `time >= … AND time <= …`); `$__interval` (the step, like `60s`); `$__from` and `$__to` (unix seconds).

## History

Each poll prints its values as log lines, one per series: the query's name as the label `name`, the series' labels as
labels (those with capitals stay fields), and the value as the field `value`. For a source named `influx`:

```
avg_over_time({feed="server/influx", name="temp", host="kitchen"} | unwrap value [10m])
```

They're kept like other log lines (*Keep log lines for*, 30 days by default; *History → Exceptions* can keep this feed
longer). Lines of queries that failed have no `name` label, so these queries only see values. Why log lines and not a
history table: query names are yours, and a table's compression averages each column after a week, mixing queries.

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
  with `field` naming the column); other rows are a table.

```json
{"kind": "series", "series": [{"labels": {"_measurement": "climate", "_field": "temp", "room": "kitchen"}, "points": [{"t": 1763100000000000000, "v": 21.5}]}]}
{"kind": "table", "columns": ["name", "id"], "rows": [["home", "0123456789abcdef"]]}
```

On failure it prints `{"error": "…"}` with InfluxDB's own message and exits non-zero. Arguments are at most 1024 bytes
and one line each: Flux works on one line (`|>` needs no line break); keep longer logic in a Flux task or a
continuous query.

## Security

- Make a token that can only read the buckets it needs (InfluxDB 2.x: *Load Data → API Tokens → Custom API Token*,
  read access; 3.x: a database token with read permission; 1.x: a user with `GRANT READ`). Flux can write with `to()`
  when the token may, and the token alone stops it.
- InfluxQL goes as a GET request, which InfluxDB 1.x answers only for reads; SQL on 3.x only reads.
- The token is a secret setting: it never goes back to the browser, and it's sent in a header. Redirects aren't
  followed, so it can't be handed to another host.
- Anyone allowed to press this source's `query` action can run any query with its token. Allow or deny it per user
  under *Server settings → Users*.
- Answers over 16 MB are refused, so a huge result can't take the server's memory.

## Testing

`sh test.sh` runs the script against a fake InfluxDB (Flux's annotated CSV, InfluxQL's JSON and 3.x's SQL API) on
127.0.0.1, inside a network namespace of its own when it can, so nothing reaches a real service.
