# SQL

Read-only queries on PostgreSQL, MySQL, MariaDB or SQLite, through each database's own command-line client. It does
two things:

- **Polls** your queries every minute (or *Seconds between polls*) and shows their values in its widget with
  sparklines. The values also go to UniDash's log store, so they can be charted and alerted on later with LogQL.
- **Answers queries** for UniDash's query panel and for widgets, through its hidden `query` action: rows as a table,
  or as series when they have a time column.

Add it under *Server settings → Server sources*. It needs `python3` on the UniDash server, and the client for your
database: `psql` (12 or newer; `apt install postgresql-client`), `mysql` or `mariadb` (`apt install mariadb-client`),
or `sqlite3` (3.37 or newer, for its safe mode; `apt install sqlite3`). A missing client is named in the widget.

## Settings

| Setting | |
|---|---|
| Database | `postgres`, `mysql` (also MariaDB) or `sqlite` |
| DSN | Secret: never shown again. PostgreSQL: `postgres://reader:password@db:5432/shop?sslmode=require`, or `host=db dbname=shop user=reader password=…`. MySQL: `mysql://reader:password@db:3306/shop`, `?socket=/run/mysqld/mysqld.sock` for a socket; percent-encode special characters in the password (`@` as `%40`). SQLite: the database file's full path |
| Queries | One per line, `name: SQL`. The value is the first number in the first row. Lines starting with `#` are skipped |
| Seconds between polls | Default 60, at least 5 |

```
orders: SELECT count(*) FROM orders WHERE $__timeFilter(created_at)
queue: SELECT count(*) FROM jobs WHERE state = 'waiting'
size_mb: SELECT pg_database_size(current_database()) / 1e6
```

Grafana's time macros work in polls (the range being the last poll interval) and in the query action: `$__from` and
`$__to` (unix seconds) and `$__timeFilter(column)`, which becomes `column BETWEEN to_timestamp(…) AND to_timestamp(…)`
(PostgreSQL), `BETWEEN FROM_UNIXTIME(…) AND FROM_UNIXTIME(…)` (MySQL) or `BETWEEN … AND …` (SQLite, for a column of
unix seconds; for text times write `col >= datetime($__from, 'unixepoch')`).

## Read-only

Three layers, the last one the one that counts:

1. **The statement**: comments are taken out, and only one `SELECT`, `WITH`, `SHOW` or `EXPLAIN` statement runs;
   `SELECT … INTO` is refused. For MySQL, backslashes outside quotes are refused and line breaks become spaces, since
   the mysql client would run `\!` or `system` as its own commands.
2. **The session**: PostgreSQL runs with `default_transaction_read_only=on` (and a 45-second `statement_timeout`),
   MySQL with `SET SESSION TRANSACTION READ ONLY`, SQLite with `-readonly -safe` (no `readfile()`, `writefile()`,
   `load_extension()` or `ATTACH`).
3. **The user**: give it a database user that may only read, and only what the dashboards need. A read-only session
   still lets a `SELECT` call functions with side effects (`pg_terminate_backend()`, `pg_read_file()` for superusers),
   and MySQL's `FILE` privilege can read files on the database server.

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

For SQLite, the file only needs to be readable by the user UniDash runs as.

## History

Each poll prints its values as log lines: the query's name as the label `name`, the value as the field `value`. For
a source named `shop`:

```
max_over_time({feed="server/shop", name="queue"} | unwrap value [15m])
```

They're kept like other log lines (*Keep log lines for*, 30 days by default; *History → Exceptions* can keep this feed
longer). Lines of queries that failed have no `name` label, so these queries only see values. Why log lines and not a
history table: query names are yours, and a table's compression averages each column after a week, mixing queries.

## The query action

`run query` runs `q`. It's hidden (no button): the query panel and widgets call it, a widget with
`await this.act('query', { q, from, to })`, other modules through the actions API.

| Argument | |
|---|---|
| `q` | One read-only statement, with the macros above |
| `from`, `to` | Unix seconds, for the macros; default the last hour |

Rows with a column named `time` or `t` (unix seconds, milliseconds or nanoseconds, or a timestamp; times without a
zone are UTC) and number columns are series: one per number column and set of text-column values, labeled by those
values and `field` (the column). Anything else is a table:

```sql
SELECT date_trunc('hour', created_at) AS time, status, count(*) AS orders FROM orders WHERE $__timeFilter(created_at) GROUP BY 1, 2 ORDER BY 1
```

```json
{"kind": "series", "series": [{"labels": {"status": "paid", "field": "orders"}, "points": [{"t": 1763100000000000000, "v": 12}]}]}
{"kind": "table", "columns": ["name", "zip"], "rows": [["x", "007"]]}
```

PostgreSQL and MySQL clients print text, so a cell becomes a number when it plainly is one (`007` stays text).
MySQL `DATETIME`s are taken as UTC: select `UNIX_TIMESTAMP(col) AS time` if the server isn't on UTC.

On failure it prints `{"error": "…"}` with the database's message and exits non-zero. Arguments are at most 1024
bytes and one line each; keep longer queries in a view.

## Security

- The DSN is a secret setting: it never goes back to the browser. The password never goes on a command line, where
  other users could see it: it's in `PGPASSWORD` for psql, and in an option file only UniDash's user can read for
  mysql, deleted after each query.
- Anyone allowed to press this source's `query` action can run any read-only statement as its user. Allow or deny it
  per user under *Server settings → Users*.
- Queries stop after 50 seconds, and answers over 16 MB are refused.

## Testing

`sh test.sh` checks the read-only rules, runs queries on a temporary SQLite file (skipped without `sqlite3`), and runs
PostgreSQL and MySQL through fake `psql` and `mysql` clients that record how they were called; with a real `mysql` or
`mariadb` client installed it also checks the option file it reads. Nothing connects anywhere.
