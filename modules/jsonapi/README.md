# JSON API

Any HTTP API that answers JSON: a router's status page, a solar inverter, a home automation hub, a SaaS metrics
endpoint. It GETs a URL and picks values out of the answer with paths. It does two things:

- **Polls** the URL every minute (or *Seconds between polls*) and shows the values in its widget with sparklines.
  They also go to UniDash's log store, so they can be charted and alerted on later with LogQL.
- **Answers queries** for UniDash's query panel and for widgets, through its hidden `query` action: values at "now",
  or whole series when the answer holds a list of items with times.

Add it under *Server settings → Server sources*, once per URL. It needs `python3` on the UniDash server.

## Settings

| Setting | |
|---|---|
| URL | The URL to GET. `$__from` and `$__to` become the time range in unix seconds (the last poll interval when polling), like `https://api.example.com/history?start=$__from&end=$__to` |
| Headers | Secret: never shown again. One per line, `Name: value`, like `Authorization: Bearer abc123` or `X-Api-Key: …` |
| Paths | One per line, `name: path`. Lines starting with `#` are skipped |
| Seconds between polls | Default 60, at least 5 |

## Paths

A path is keys and indexes, from the top of the answer (a leading `$` or `$.` is allowed, as in JSONPath):

| Path | |
|---|---|
| `status.temp` | a key in a key |
| `items[0].value`, `load.0` | the first item of a list |
| `items[-1].value` | the last item |
| `["key.with dots"]` | a key with dots, spaces or brackets in it |
| `list[*]` | every item: the poll takes the last one |
| `items[*].value @ items[*].time` | each item's value with its time: the poll takes the newest, the query gives a series |

```
temp: sensors[0].temperature
power: inverter["AC Power"]
online: status.online
history: data.points[*].watts @ data.points[*].ts
```

Numbers (and text that is plainly a number, like `"17"`) are values; `true` and `false` are 1 and 0; other text is
kept as text (up to 200 characters), shown in the widget but not charted. Objects, lists and missing keys say so in the
widget. In `name: a[*].v @ a[*].t`, both paths go through the same `[*]`, so each value meets the time of its own
item; times are unix seconds, milliseconds, microseconds or nanoseconds (told apart by size), or ISO 8601 text
(`2026-11-14T10:00:00Z`; UTC when it has no zone).

## History

Each poll prints its values as log lines: the path's name as the label `name`, the value as the field `value`. For a
source named `inverter`:

```
avg_over_time({feed="server/inverter", name="power"} | unwrap value [5m])
```

They're kept like other log lines (*Keep log lines for*, 30 days by default; *History → Exceptions* can keep this feed
longer). Lines of paths that failed have no `name` label, so these queries only see values. Why log lines and not a
history table: path names are yours, and a table's compression averages each column after a week, mixing them.

## The query action

`run query` fetches the URL for a time range and returns the paths as series. It's hidden (no button): the query
panel and widgets call it, a widget with `await this.act('query', { q, from, to })`, other modules through the actions
API.

| Argument | |
|---|---|
| `q` | One `name: path`, or a bare path (named `value`). Empty means every line of *Paths* |
| `from`, `to` | Unix seconds, for `$__from` and `$__to` in the URL; default the last hour |

A path with `@` gives a point per item, in time order; one without gives one point at now. Text values give no
points.

```json
{"kind": "series", "series": [{"labels": {"name": "history"}, "points": [{"t": 1763100000000000000, "v": 1520}]}]}
```

On failure it prints `{"error": "…"}` (like `HTTP 401: invalid key`) and exits non-zero. Arguments are at most 1024
bytes and one line each.

## Security

- Put keys in *Headers*, which is secret, rather than in the URL, which admins can see in the settings. If an API only
  takes its key in the URL, anyone who can edit this source sees it.
- Give it a key that can only read.
- Redirects aren't followed, so headers can't be handed to another host; point the URL at where the redirect goes.
- Anyone allowed to press this source's `query` action can make it fetch its URL. Allow or deny it per user under
  *Server settings → Users*.
- Answers over 16 MB are refused, so a huge answer can't take the server's memory.

## Testing

`sh test.sh` runs the script against a fake JSON API on 127.0.0.1, inside a network namespace of its own when it can,
so nothing reaches a real service.
