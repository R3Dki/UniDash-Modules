#!/bin/sh
# Tests the run script: the read-only check, SQLite against a temporary database file (skipped without sqlite3), and
# PostgreSQL and MySQL through fake psql and mysql clients that record how they were called (with a real mysql or
# mariadb client, it also checks the option file it reads). Nothing connects anywhere. Needs python3. Run: sh test.sh
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
py=$(command -v python3)
realmy=$(command -v mariadb || command -v mysql || true)

fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
check() { # check <what> <python asserts, given text (the output), log (what the fake clients saw) and rc>
	if python3 - "$tmp/out" "$tmp/log" "$rc" "$2" << 'EOF'; then ok "$1"; else bad "$1"; sed 's/^/     /' "$tmp/out"; fi
import json, os, sys
text = open(sys.argv[1]).read()
log = [json.loads(l) for l in open(sys.argv[2])] if os.path.exists(sys.argv[2]) else []
rc = int(sys.argv[3])
def msgs(): return [json.loads(l) for l in text.splitlines()]
def lines(): return [l for m in msgs() for l in m["lines"]]
def value(n): return [l["fields"]["value"] for l in lines() if l.get("labels", {}).get("name") == n]
def failed(): return {l["fields"]["query"]: l["line"].split(": ", 1)[1] for l in lines() if "query" in l.get("fields", {})}
def T(s): return int(s) * 10**9
exec(sys.argv[4])
EOF
}
go() { rc=0; : > "$tmp/log"; "$@" > "$tmp/out" 2>&1 || rc=$?; }

echo "== the read-only check"
if python3 - << 'EOF'; then ok "allows reads, refuses the rest"; else bad "the read-only check"; fi
import source
allow = [
    ("postgres", "SELECT 1", "SELECT 1"),
    ("postgres", "  -- why\n  select x from t;  ", "select x from t"),
    ("postgres", "WITH a AS (SELECT 1) SELECT * FROM a;;", "WITH a AS (SELECT 1) SELECT * FROM a"),
    ("postgres", "(SELECT 1) UNION (SELECT 2)", "(SELECT 1) UNION (SELECT 2)"),
    ("postgres", "SELECT ';', 'it''s', $$a;b$$, $q$x;$q$ /* ; */", "SELECT ';', 'it''s', $$a;b$$, $q$x;$q$"),
    ("postgres", "SELECT E'\\';', \"into\" FROM t", "SELECT E'\\';', \"into\" FROM t"),
    ("mysql", "SHOW TABLES", "SHOW TABLES"),
    ("mysql", "SELECT 'a\\';b' # note", "SELECT 'a\\';b'"),
    ("mysql", "SELECT 1\nFROM t\nWHERE x = 'line\nbreak'", "SELECT 1 FROM t WHERE x = 'line\nbreak'"),
    ("sqlite", "EXPLAIN QUERY PLAN SELECT [a;b] FROM t", "EXPLAIN QUERY PLAN SELECT [a;b] FROM t"),
]
for drv, q, want in allow:
    got = source.readonly(q, drv)
    assert got == want, (drv, q, got)
refuse = [
    ("postgres", "DELETE FROM t", "only SELECT"),
    ("postgres", "SELECT 1; DROP TABLE t", "one statement"),
    ("postgres", "SELECT E'\\'', 'x'; DROP TABLE t; --'", "one statement"),
    ("postgres", "SELECT * INTO new FROM t", "INTO"),
    ("postgres", "/* x */ UPDATE t SET a = 1", "only SELECT"),
    ("postgres", "SELECT 'oops", "not closed"),
    ("postgres", "SELECT 1 /* oops", "not closed"),
    ("postgres", "-- nothing", "empty"),
    ("mysql", "SELECT 1 \\! touch /tmp/x", "backslash"),
    ("mysql", "SELECT 1 INTO OUTFILE '/tmp/x'", "INTO"),
    ("mysql", "/*!50000 DROP TABLE t */ SELECT 1; SELECT 2", "one statement"),
    ("mysql", "SELECT 'a\\'; DROP TABLE t", "not closed"),
    ("sqlite", "SELECT [x']; ATTACH 'y' AS z", "one statement"),
    ("sqlite", "PRAGMA writable_schema = 1", "only SELECT"),
]
for drv, q, why in refuse:
    try:
        source.readonly(q, drv)
    except source.Fail as e:
        assert why in str(e), (q, str(e))
    else:
        raise AssertionError("allowed: " + q)
EOF

echo "== SQLite"
if ! command -v sqlite3 > /dev/null; then
	echo "skip SQLite: sqlite3 isn't installed"
else
	db=$tmp/test.db
	now=$(date +%s)
	sqlite3 "$db" "CREATE TABLE m (time INTEGER, host TEXT, cpu REAL, mem INTEGER);
		INSERT INTO m VALUES (1700000000, 'a', 0.5, 100), (1700000060, 'a', 0.75, NULL), (1700000000, 'b', 1.5, 300), ($now, 'c', 9, 9);
		CREATE TABLE names (name TEXT, zip TEXT); INSERT INTO names VALUES ('x', '007');"
	export SETTING_DRIVER=sqlite SETTING_DSN=$db
	SETTING_QUERIES='rows: SELECT count(*) FROM m
latest: SELECT host, cpu FROM m ORDER BY time DESC LIMIT 1
recent: SELECT count(*) FROM m WHERE $__timeFilter(time)
none: SELECT cpu FROM m WHERE 0
text: SELECT host FROM m
write: DELETE FROM m
two: SELECT 1; DROP TABLE m
file: SELECT readfile('"'/etc/hostname'"')
broken: SELECT nope FROM m' go python3 source.py poll
	check "polls the first number of the first row" '
assert rc == 0, rc
assert value("rows") == [4] and value("latest") == [9] and value("recent") == [1], text
f = failed()
assert f["none"] == "no data" and f["text"] == "no number in the first row", f
assert "only SELECT" in f["write"] and "one statement" in f["two"] and "safe mode" in f["file"] and "no such column: nope" in f["broken"], f
'
	ARG_Q='SELECT time, host, cpu, mem FROM m WHERE time BETWEEN $__from AND $__to ORDER BY time' ARG_FROM=1700000000 ARG_TO=1700003600 go ./run query
	check "query: a time column makes series, text columns labels" '
assert rc == 0, rc
d = json.loads(text)
assert d == {"kind": "series", "series": [
  {"labels": {"host": "a", "field": "cpu"}, "points": [{"t": T(1700000000), "v": 0.5}, {"t": T(1700000060), "v": 0.75}]},
  {"labels": {"host": "a", "field": "mem"}, "points": [{"t": T(1700000000), "v": 100}]},
  {"labels": {"host": "b", "field": "cpu"}, "points": [{"t": T(1700000000), "v": 1.5}]},
  {"labels": {"host": "b", "field": "mem"}, "points": [{"t": T(1700000000), "v": 300}]}]}, d
'
	ARG_Q='SELECT name, zip FROM names' go ./run query
	check "query: other results are tables" 'assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["name", "zip"], "rows": [["x", "007"]]}, text'
	ARG_Q='SELECT * FROM m WHERE 0' go ./run query
	check "query: no rows is an empty table" 'assert rc == 0 and json.loads(text) == {"kind": "table", "columns": [], "rows": []}, text'
	ARG_Q='DROP TABLE m' go ./run query
	check "query: writes are {error} and exit 1" 'assert rc == 1 and "only SELECT" in json.loads(text)["error"], text'
	ARG_Q="WITH x AS (SELECT 1) SELECT writefile('$tmp/x', 'y')" go ./run query
	check "query: safe mode stops file writes" 'assert rc == 1 and "safe mode" in json.loads(text)["error"], text'
	[ ! -e "$tmp/x" ] && [ "$(sqlite3 "$db" 'SELECT count(*) FROM m')" = 4 ] && ok "the database is as it was" || bad "the database changed"
	SETTING_DSN=$tmp/missing.db ARG_Q='SELECT 1' go ./run query
	check "a missing file says so" 'assert rc == 1 and json.loads(text)["error"].startswith("there is no database file at"), text'
	SETTING_INTERVAL=30 SETTING_QUERIES='rows: SELECT count(*) FROM m' go timeout 2 ./run
	check "the run loop polls at once, then waits" 'assert rc == 124 and len(msgs()) == 1, (rc, text)'
	unset SETTING_DRIVER SETTING_DSN
fi

echo "== PostgreSQL, through a fake psql"
mkdir "$tmp/bin" "$tmp/empty"
cat > "$tmp/bin/psql" << EOF
#!$py
import json, os, sys
open("$tmp/log", "a").write(json.dumps({"argv": sys.argv[1:], "password": os.environ.get("PGPASSWORD"), "options": os.environ.get("PGOPTIONS")}) + "\n")
q = sys.argv[-1]
if "fail" in q:
    sys.stderr.write('ERROR:  relation "fail" does not exist\nLINE 1: SELECT * FROM fail\n'); sys.exit(1)
if "count" in q:
    print("count\n42")
elif "time" in q:
    print('time,host,v\n2023-11-14 22:13:20+00,a,1.5\n2023-11-14 23:13:20.5+01,a,2\n2023-11-14 22:13:20+00,"b,c",')
else:
    print('id,zip,note\n1,007,"two\nlines"\n2,,')
EOF
chmod +x "$tmp/bin/psql"
export SETTING_DRIVER=postgres
SETTING_DSN='postgresql://reader:p%40ss:w@db.example:5432/shop?sslmode=require' SETTING_QUERIES='n: SELECT count(*) FROM orders' \
	go env PATH="$tmp/bin:$PATH" python3 source.py poll
check "polls through psql: password in PGPASSWORD, session read-only" '
assert rc == 0 and value("n") == [42], text
a = log[0]
assert a["password"] == "p@ss:w" and "p%40ss" not in " ".join(a["argv"]), a
assert a["argv"] == ["-X", "-q", "-w", "--csv", "-v", "ON_ERROR_STOP=1", "-d", "postgresql://reader@db.example:5432/shop?sslmode=require", "-c", "SELECT count(*) FROM orders"], a["argv"]
assert "-c default_transaction_read_only=on" in a["options"] and "statement_timeout=45s" in a["options"], a
'
SETTING_DSN="host=db dbname=shop user=reader password='it\\'s secret' sslmode=require" ARG_Q='SELECT time, host, v FROM t WHERE $__timeFilter(time)' \
	ARG_FROM=1700000000 ARG_TO=1700003600 go env PATH="$tmp/bin:$PATH" ./run query
check "query: key=value DSN, times with offsets, series" '
assert rc == 0, rc
assert log[0]["password"] == "it'"'"'s secret" and log[0]["argv"][7] == "host=db dbname=shop user=reader sslmode=require", log
assert log[0]["argv"][-1] == "SELECT time, host, v FROM t WHERE time BETWEEN to_timestamp(1700000000) AND to_timestamp(1700003600)", log
assert json.loads(text) == {"kind": "series", "series": [
  {"labels": {"host": "a", "field": "v"}, "points": [{"t": T(1700000000), "v": 1.5}, {"t": T(1700000000) + 500000000, "v": 2}]}]}, text
'
SETTING_DSN=postgres://localhost/shop ARG_Q='SELECT id, zip, note FROM t' go env PATH="$tmp/bin:$PATH" ./run query
check "query: CSV cells as numbers, text and nulls" '
assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["id", "zip", "note"], "rows": [[1, "007", "two\nlines"], [2, None, None]]}, text
assert log[0]["password"] is None, log
'
SETTING_DSN=postgres://localhost/shop ARG_Q='SELECT * FROM fail' go env PATH="$tmp/bin:$PATH" ./run query
check "query: psql errors come back" 'assert rc == 1 and json.loads(text)["error"].startswith("ERROR:  relation \"fail\" does not exist"), text'
SETTING_DSN=postgres://localhost/shop SETTING_QUERIES='n: SELECT 1' go env PATH="$tmp/empty" "$py" source.py poll
check "a missing client is named" '
assert rc == 0 and failed()["n"] == "psql is not installed here; install the postgres client to use this driver", text'

echo "== MySQL, through a fake mysql"
cat > "$tmp/bin/mysql" << EOF
#!$py
import json, subprocess, sys
cnf = sys.argv[1].split("=", 1)[1]
seen = subprocess.run(["$realmy", sys.argv[1], "--print-defaults"], capture_output=True, text=True).stdout if "$realmy" else ""
open("$tmp/log", "a").write(json.dumps({"argv": sys.argv[1:], "cnf": open(cnf).read(), "defaults": seen}) + "\n")
q = sys.argv[-1]
if "count" in q.lower():
    print("COUNT(*)\n5")
else:
    print("id\tname\tnote\n1\ta\\\\tb\tNULL\n2\tline\\\\nbreak\t007")
EOF
chmod +x "$tmp/bin/mysql"
ln -s mysql "$tmp/bin/mariadb"
export SETTING_DRIVER=mysql
SETTING_DSN='mysql://re%27ader:p%22a%23s%5Cw%20d@db.example:3307/shop' SETTING_QUERIES='n: SELECT COUNT(*) FROM t' \
	go env PATH="$tmp/bin:$(dirname "$py")" "$py" source.py poll
check "polls through mysql: password in an option file, session read-only" '
assert rc == 0 and value("n") == [5], text
a = log[0]
assert a["argv"][0].startswith("--defaults-extra-file=") and "--init-command=SET SESSION TRANSACTION READ ONLY" in a["argv"] and a["argv"][-1] == "SELECT COUNT(*) FROM t", a
assert "p\"a#s" not in " ".join(a["argv"]), a
assert a["cnf"] == "[client]\nuser=\"re'"'"'ader\"\npassword='"'"'p\"a#s\\\\w d'"'"'\nhost=\"db.example\"\nport=\"3307\"\ndatabase=\"shop\"\n", a["cnf"]
if a["defaults"]:
    assert "--user=re'"'"'ader --password=p\"a#s\\w d --host=db.example --port=3307 --database=shop" in a["defaults"], a["defaults"]
    print("     (checked with the real client)")
'
SETTING_DSN='mysql://u:p@db/shop' ARG_Q="SELECT id, name, note
FROM t -- tabs and nulls" go env PATH="$tmp/bin:$(dirname "$py")" ./run query
check "query: batch output unescaped, one line" '
assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["id", "name", "note"], "rows": [[1, "a\tb", None], [2, "line\nbreak", "007"]]}, text
assert log[0]["argv"][-1] == "SELECT id, name, note FROM t", log
'
SETTING_DSN='postgres://u:p@db/shop' ARG_Q='SELECT 1' go env PATH="$tmp/bin:$PATH" ./run query
check "a DSN of the wrong kind says how to write it" 'assert rc == 1 and json.loads(text) == {"error": "write the DSN like mysql://user:password@host:3306/database"}, text'
SETTING_DRIVER=oracle go python3 source.py poll
check "a bad driver stops it" 'assert rc == 1 and "postgres, mysql or sqlite" in text, text'

echo
if [ "$fails" -eq 0 ]; then echo "all passed"; else echo "$fails failed"; exit 1; fi
