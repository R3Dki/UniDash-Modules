# Prometheus

PromQL from Prometheus, or anything with its HTTP API: VictoriaMetrics, Grafana Mimir, Thanos, Cortex. It does two
things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows their current values in its widget, a
  row per series with a sparkline. The values also go to UniDash's log store, so they can be charted and alerted on
  later with LogQL.
- **Answers range queries** for UniDash's query panel and for widgets, through its hidden `query` action.

Add it under *Server settings → Server sources*, as many times as you have servers. It needs `python3` on the
UniDash server (the Raspberry Pi OS, Debian and Ubuntu images have it).

## Settings

| Setting | |
|---|---|
| URL | The API's base URL: `http://localhost:9090` (Prometheus), `http://host:8428` (VictoriaMetrics single node), `http://host:8481/select/0/prometheus` (VictoriaMetrics cluster), `http://host:8080/prometheus` (Mimir), `http://host:10902` (Thanos Query) |
| Authorization | `Bearer <token>`, or `user:password` for basic auth (a bare token is sent as a bearer token). Secret: never shown again |
| Tenant | Sent as `X-Scope-OrgID`, for Mimir, Cortex or Thanos with tenants |
| Queries | One per line, `name: PromQL`. Lines starting with `#` are skipped |
| Seconds between polls | Default 60, at least 5 |

```
cpu: 1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m]))
mem: 1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes
up: up{job="node"}
disk: max by (instance) (1 - node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes{mountpoint="/"})
```

A query that gives several series (`up` above) gives a row for each, named by its labels: `up{instance="pi:9100"}`.
`$__interval` becomes the poll interval (`60s`), as in Grafana. A query that fails or finds nothing says so in its row
until it has a value again; NaN and infinite values are left out.

## History

Each poll prints its values as log lines, one per series: the query's name as the label `name`, the series' own
labels as labels (a series label called `name` becomes `exported_name`; labels with capitals stay fields), and the
value as the field `value`:

```json
{"lines": [{"line": "cpu 0.42", "level": "info", "labels": {"name": "cpu"}, "fields": {"value": 0.42}}]}
```

So for a source named `prom`, chart a polled value in Explore or a dashboard with:

```
avg_over_time({feed="server/prom", name="cpu"} | unwrap value [5m])
max by (instance) (max_over_time({feed="server/prom", name="disk"} | unwrap value [1h]))
```

They're kept like other log lines (*Keep log lines for*, 30 days by default; *History → Exceptions* can keep this feed
longer). Lines of queries that failed have no `name` label, so these queries only ever see values; find the failures
with `{feed="server/prom", level=~"error|warn"}`.

Why log lines and not a history table: a table's columns are fixed in `module.json`, but query names are yours, and
the table's compression averages each number column after a week, which would mix different queries together.

For longer ranges or finer detail, ask Prometheus itself with the `query` action: it keeps its own history.

## The query action

`run query` runs PromQL over a time range with `/api/v1/query_range`. It's hidden (no button): UniDash's query panel
and widgets call it, a widget with `await this.act('query', { q, from, to, step })`, and other modules through the
actions API:

```sh
curl -X POST -H "Authorization: Bearer $UNIDASH_TOKEN" -H 'Content-Type: application/json' \
  -d '{"args": {"q": "rate(node_network_receive_bytes_total[5m])", "from": "1763100000", "to": "1763103600", "step": "60"}}' \
  "$UNIDASH_URL/api/feeds/server/prom/actions/query"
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

or `{"error": "HTTP 400: 1:5: parse error: unexpected end of input"}` with a non-zero exit. Arguments are at most 1024
bytes and one line each, so keep long queries in recording rules on the Prometheus side.

## Security

- Use a token or user that can only read. Prometheus itself has no write API on these paths, but Mimir and
  VictoriaMetrics take writes on others with the same credentials.
- The authorization is a secret setting: it never goes back to the browser, and it's sent in a header, never in the
  URL. Redirects aren't followed, so the credentials can't be handed to another host; point the URL at where the
  redirect goes instead.
- Queries are POSTed, so long ones fit and stay out of proxies' access logs.
- Anyone allowed to press this source's `query` action can run any PromQL with its credentials. Allow or deny it per
  user under *Server settings → Users*.
- Answers over 16 MB are refused, so a huge result can't take the server's memory.

## Testing

`sh test.sh` runs the script against a fake Prometheus API on 127.0.0.1, inside a network namespace of its own when it
can, so nothing reaches a real service.
