# SQL

Read-only queries on PostgreSQL, MySQL, MariaDB or SQLite. The database clients are built into UniDash (`unidash
sql`), so nothing else needs installing. It does two things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows each one's value, text or rows in its
  widgets, with how the database is doing. Every poll goes to the module's history, so the values can be charted
  and alerted on later.
- **Answers queries** for UniDash's query panel and for other modules, through its hidden `query` action: rows as a
  table, or as series when they have a time column.

Add it under *Server settings → Server sources*, then add queries with the *New query* button of its *Queries*
widget.

## Settings

| Setting | |
|---|---|
| Database | `postgres` for PostgreSQL, `mysql` for MySQL and MariaDB, `sqlite` for SQLite |
| DSN | Secret: never shown again. See below. Empty means nothing connects, and the widgets say so |
| Seconds between polls | Default 60, at least 5 |

The DSN for each:

- **PostgreSQL**: `postgres://reader:password@db:5432/shop?sslmode=require`, or `host=db dbname=shop user=reader
  password=… sslmode=require`. Everything PostgreSQL's own clients take works (`sslmode`, `sslrootcert`,
  `connect_timeout`, several hosts, a socket folder as the host).
- **MySQL and MariaDB**: `mysql://reader:password@db:3306/shop`. Percent-encode special characters in the user and
  password (`@` as `%40`, `/` as `%2F`). After a `?`:
  - `tls=preferred` (the default): TLS when the server offers it, without checking its certificate, as the `mysql`
    client does. `tls=true` requires TLS and checks the certificate against the system's authorities, `ca=/path/ca.pem`
    against your own, `tls=skip-verify` requires TLS without checking, and `tls=false` never uses it.
  - `socket=/run/mysqld/mysqld.sock` connects through the server's socket instead of TCP.
- **SQLite**: the database file's full path, like `/var/lib/app/app.db`. The UniDash server's user must be able to
  read it. `:memory:` is an empty database, to try queries with.

MySQL and MariaDB users may log in with `mysql_native_password` or `caching_sha2_password` (MySQL 8's default). Over
TLS or a socket, or once the server has the password cached, that's all; otherwise UniDash asks the server for its
public key and sends the password encrypted with it.

## Queries

Each query is a row of the module's records, edited with the *Query* form from the *Queries* widget (*New query*,
and *Edit*, *Duplicate* and *Delete* in each row's ⋯ menu). Who may edit them is who may press the hidden *Edit
queries* action (*Server settings → Users*). Changes take effect at once: the source reads them again and polls.

| Field | |
|---|---|
| Name | Letters, digits, `_` and `-`, up to 64. Its history goes by it (see *History*). Two queries that are on can't share one |
| Label | What the widgets call it; the name when empty |
| SQL | One read-only statement, up to 8 KB |
| Unit | Shown after its value, like `orders` or `MB` |
| On | Off keeps it without running it |

What a poll takes from each query:

- **The value**: the first number in the first row. That's what the stats, charts and history show.
- **The text**: the first row's first cell, shown when there's no number (like `SELECT version()`).
- **The rows**: the first 50, for tables; the count of all of them.

```sql
SELECT count(*) FROM orders WHERE $__timeFilter(created_at)
SELECT count(*) FROM jobs WHERE state = 'waiting'
SELECT pg_database_size(current_database()) / 1e6
SELECT status, count(*) AS orders FROM orders GROUP BY status ORDER BY 2 DESC LIMIT 10
```

Grafana's time macros work, in polls (the range being the time since the last poll) and in the query action:
`$__from` and `$__to` (unix seconds) and `$__timeFilter(column)`, which becomes `column BETWEEN to_timestamp(…) AND
to_timestamp(…)` (PostgreSQL), `BETWEEN FROM_UNIXTIME(…) AND FROM_UNIXTIME(…)` (MySQL) or `BETWEEN … AND …`
(SQLite, for a column of unix seconds; for text times write `col >= datetime($__from, 'unixepoch')`).

A query stops after 45 seconds (the database is told so too, where it can be), and a result over 16 MB is refused.

**From version 1**: the old *Queries* setting (`name: SQL` lines) moves into the records by itself the first time
the source runs, as rows `q1`, `q2`… in its order, and the setting goes. A dot in a name becomes `_` (`size.mb` is
`size_mb`), and a line without a name keeps all of it as its SQL, named `query3` and so on, to fix in the form. If
the records can't be written, the setting stays and its queries run as before; the widgets say why.

## Widgets

- **Queries**: the database's state and every query: its state, value (or why it failed), how long it took and how
  many rows it gave, with *New query* and each row's menu. *Show how long each took and its rows* (in *Edit*) leaves
  out those two columns when off.
- **A query**: one query, picked in *Edit*, shown as *Its value, with a sparkline*, *A chart over time* (of its
  history, over the dashboard's time range) or *Its rows as a table*.
- **Database**: whether UniDash reaches the database, its version, since when it's connected (or down), the time a
  ping and the last poll took, how many queries are on and failing, each failing one with why, and a chart: *How
  long each query takes* (the default), *The ping and the whole poll*, or none.
- **Chart**: every query's value over the dashboard's time range, a line each, drawn as lines, areas or bars.

Tables show a query's columns in alphabetical order of their names.

## Read-only

Three layers, the last one the one that counts:

1. **The statement**: comments are taken out, and only one `SELECT`, `WITH`, `SHOW` or `EXPLAIN` statement runs;
   `SELECT … INTO` is refused. PostgreSQL and MySQL are also never asked to run several statements at once.
2. **The session**: PostgreSQL runs each query in a read-only transaction, in a session whose default is read-only
   (and with a 45-second `statement_timeout`). MySQL and MariaDB run with `SET SESSION TRANSACTION READ ONLY` (and
   `max_execution_time` or `max_statement_time`); a server that asks for a file from UniDash (`LOAD DATA LOCAL`) is
   refused. SQLite opens the file read-only with `query_only` on.
3. **The user**: give it a database user that may only read, and only what the dashboards need. A read-only
   session still lets a `SELECT` call functions with side effects (`pg_terminate_backend()`, `pg_read_file()` for
   superusers), and MySQL's `FILE` privilege can read files on the database server.

```sql
-- PostgreSQL
CREATE ROLE unidash LOGIN PASSWORD '…';
GRANT CONNECT ON DATABASE shop TO unidash;
GRANT USAGE ON SCHEMA public TO unidash;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO unidash;
-- MySQL and MariaDB
CREATE USER 'unidash'@'%' IDENTIFIED BY '…';
GRANT SELECT ON shop.* TO 'unidash'@'%';
```

## History

Each poll is saved: the main table has `connected`, `ping` and `ms` (the whole poll, in milliseconds) and `failing`;
the table `query` has a row for each query that ran, with its `name`, `value`, `ms` and `rows`, and keeps each
name's points apart as history is averaged. For a source named `shop`:

```
max_over_time({feed="server/shop"} | query_name="queue" | unwrap query_value [15m])
avg_over_time({feed="server/shop"} | unwrap ping [5m])
min_over_time({feed="server/shop"} | unwrap connected [5m]) < 1
```

Version 1 kept values as log lines instead (`{feed="server/shop", name="queue"} | unwrap value`): rules and panels
written for that need the new form.

## The query action

`run query` runs `q`. It's hidden (no button): the query panel and other modules call it through the actions API.

| Argument | |
|---|---|
| `q` | One read-only statement, with the macros above |
| `from`, `to` | Unix seconds, for the macros; default the last hour |
| `step` | Seconds; only checked, since SQL does its own grouping |

Rows with a column named `time` or `t` (a timestamp, or unix seconds, milliseconds or nanoseconds, or text in ISO
8601; times without a zone are UTC) and number columns are series: one per number column and set of the other
columns' values, labeled by those values and `field` (the column). Anything else is a table:

```sql
SELECT date_trunc('hour', created_at) AS time, status, count(*) AS orders FROM orders WHERE $__timeFilter(created_at) GROUP BY 1, 2 ORDER BY 1
```

```json
{"kind": "series", "series": [{"labels": {"status": "paid", "field": "orders"}, "points": [{"t": 1763100000000000000, "v": 12}]}]}
{"kind": "table", "columns": ["name", "zip"], "rows": [["x", "007"]]}
```

Numbers stay numbers and text stays text (`007` too); timestamps in tables are RFC 3339 in UTC, bytes that aren't
text are hex. MySQL `DATETIME`s are taken as UTC: select `UNIX_TIMESTAMP(col) AS time` if the server isn't on UTC.

On failure it prints `{"error": "…"}` with the database's message and exits non-zero.

## What it sends

One message per poll:

| Key | |
|---|---|
| `driver`, `server` | the setting, and the database and version it answers with, like `PostgreSQL 16.4` or `MariaDB 10.11.6` |
| `connected`, `since`, `error` | whether it reached the database, since when that's so (unix seconds), and why not |
| `ping`, `ms` | milliseconds a ping and the whole poll took |
| `total`, `count`, `failing` | queries in all, those on, and those on that failed |
| `queries` | every query in order: `id`, `name`, `title`, `enabled`, `state` (`ok`, `empty`, `error` or `off`), `value`, `shown` (the value with its unit, its text, or why it failed), `unit`, `ms`, `rows`, `error` |
| `results` | each query that ran: `name`, `value`, `ms`, `rows` (the history's `query` table) |
| `q` | each query by name: `title`, `kind` (`number`, `text`, `empty`, `error` or `off`), `value`, `text`, `unit`, `ms`, `rows`, `columns`, `table` (its rows as objects, up to 50, cells cut at 256 bytes), `more` (rows left out), `error` |
| `failed` | the queries that failed: `name`, `title`, `error` |
| `problem` | what's wrong with its records, when something is |

## Security

- The DSN is a secret setting: it never goes back to the browser, and errors never quote it.
- Anyone allowed to press this source's `query` action can run any read-only statement as its user. Allow or deny it
  per user under *Server settings → Users*. Everyone who may see the source sees its queries' SQL and results.
- A source of an organization other than the main one may not reach the server itself: no SQLite files, no sockets,
  and no loopback, link-local or cloud metadata addresses, unless a server admin allows internal addresses for it.

## Testing

`unidash module test .` runs the cases in `test.json` on SQLite in memory: polling records, moving the old setting,
refusing writes, the query action, and databases that aren't there. UniDash's own tests (`src/sqlsource_test.go`,
`src/mysqlproto_test.go`) cover the read-only check, the macros and series, SQLite files, and MySQL's protocol
against a fake server: each login (native, caching_sha2 fast and full, with the RSA key and over TLS, switching
plugins), result types, errors, timeouts and refusing `LOCAL INFILE`.
