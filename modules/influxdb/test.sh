#!/bin/sh
# Tests the run script against a fake InfluxDB (Flux, InfluxQL and SQL APIs) on 127.0.0.1, on a port the system
# picks. When it can, it runs in a network namespace of its own, so nothing can reach a real service. Needs python3.
# Run: sh test.sh
set -eu
if [ -z "${DS_TEST_NETNS:-}" ] && unshare -rn true 2> /dev/null; then
	export DS_TEST_NETNS=1
	exec unshare -rn sh "$0" "$@"
fi
cd "$(dirname "$0")"
if [ -n "${DS_TEST_NETNS:-}" ]; then ip link set lo up; else echo "note: no network namespace; the fake is on 127.0.0.1"; fi

tmp=$(mktemp -d)
pid=
trap '[ -z "$pid" ] || kill "$pid" 2> /dev/null; rm -rf "$tmp"' EXIT

cat > "$tmp/fake.py" << 'EOF'
import json, os, sys, urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
log, portfile = sys.argv[1:3]
CRLF = lambda s: s.strip("\n").replace("\n", "\r\n").encode() + b"\r\n\r\n"
LAST = CRLF("""
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string
#group,false,false,true,true,false,false,true,true,true
,result,table,_start,_stop,_time,_value,_field,_measurement,host
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:12:20Z,21.5,temp,room,a
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20.5Z,22,temp,room,a
,_result,1,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20Z,19.25,temp,room,"b,c"

#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,long,string,string
#group,false,false,true,true,false,false,true,true
,result,table,_start,_stop,_time,_value,_field,_measurement
,_result,2,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,2023-11-14T22:13:20Z,512,used,mem
""")
MEAN = CRLF("""
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,double,string
#group,false,false,true,true,false,true
,result,table,_start,_stop,_value,_field
,_result,0,2023-11-14T22:00:00Z,2023-11-14T22:13:20Z,20.75,temp
""")
BUCKETS = CRLF("""
#datatype,string,long,string,string
#group,false,false,false,false
,result,table,name,id
,_result,0,home,0123456789abcdef
,_result,0,_monitoring,fedcba9876543210
""")
MIDWAY = CRLF("""
#datatype,string,string
#group,true,true
#default,,
,error,reference
,panic: runtime error: index out of range,
""")
QL = {
    "SELECT last(usage) FROM cpu GROUP BY host": [{"name": "cpu", "tags": {"host": "a"}, "columns": ["time", "last"], "values": [[1700000000000, "x"], [1700000060000, 42]]}],
    "SHOW MEASUREMENTS": [{"name": "measurements", "columns": ["name"], "values": [["cpu"], ["mem"]]}],
}
def ql_range(q): return [{"name": "cpu", "tags": {"host": h}, "columns": ["time", "mean", "max"], "values": [[1700000000000, 1.5, 3], [1700000060000, None, 4]]} for h in "ab"]
SQL = {
    "SELECT count(*) FROM cpu": [{"count(*)": 7}],
    "SELECT name FROM tables": [{"name": "cpu"}, {"name": "mem", "extra": True}],
}
class H(BaseHTTPRequestHandler):
    def answer(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        u = urllib.parse.urlsplit(self.path)
        args = dict(urllib.parse.parse_qsl(u.query))
        with open(log, "a") as f:
            f.write(json.dumps({"method": self.command, "path": u.path, "args": args, "body": body, "auth": self.headers.get("Authorization"),
                                "type": self.headers.get("Content-Type"), "accept": self.headers.get("Accept")}) + "\n")
        ctype, code = "application/json", 200
        if u.path == "/api/v2/query":
            q = json.loads(body)["query"]
            ctype = "text/csv; charset=utf-8"
            out = LAST if "last()" in q else MEAN if "mean()" in q else BUCKETS if "buckets()" in q else MIDWAY if "midway" in q else None
            if out is None:
                code, ctype, out = 400, "application/json", json.dumps({"code": "invalid", "message": "compilation failed: error @1:1-1:4: undefined identifier bad"}).encode()
        elif u.path == "/query":
            q = args["q"]
            series = QL.get(q) or (ql_range(q) if "GROUP BY time" in q else None)
            res = {"statement_id": 0, "series": series} if series else {"statement_id": 0, "error": "error parsing query: found " + q}
            out = json.dumps({"results": [res]}).encode()
        elif u.path == "/api/v3/query_sql":
            q = json.loads(body)["q"]
            if q.startswith("SELECT time"):
                rows = [{"time": "2023-11-14T22:13:20", "host": "a", "usage": 1.5}, {"time": "2023-11-14T22:14:20", "host": "a", "usage": 2}, {"time": "2023-11-14T22:13:20", "host": "b", "usage": 0.5}]
            else:
                rows = SQL.get(q)
            if rows is None:
                code, out = 400, json.dumps({"error": "SQL error: Schema error: No field named nope"}).encode()
            else:
                out = json.dumps(rows).encode()
        else:
            code, out = 404, b"404 page not found"
        self.send_response(code); self.send_header("Content-Type", ctype); self.send_header("Content-Length", str(len(out))); self.end_headers(); self.wfile.write(out)
    do_GET = do_POST = answer
    def log_message(self, *a): pass
s = ThreadingHTTPServer(("127.0.0.1", 0), H)
open(portfile + ".tmp", "w").write(str(s.server_address[1]))
os.rename(portfile + ".tmp", portfile)
s.serve_forever()
EOF
python3 "$tmp/fake.py" "$tmp/log" "$tmp/port" &
pid=$!
i=0
until [ -e "$tmp/port" ]; do
	i=$((i + 1))
	[ $i -lt 100 ] || { echo "the fake didn't start"; exit 1; }
	sleep 0.1
done
url=http://127.0.0.1:$(cat "$tmp/port")

fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
check() { # check <what> <python asserts, given text (the output), log (requests) and rc>
	if python3 - "$tmp/out" "$tmp/log" "$rc" "$2" << 'EOF'; then ok "$1"; else bad "$1"; sed 's/^/     /' "$tmp/out"; fi
import json, os, sys
text = open(sys.argv[1]).read()
log = [json.loads(l) for l in open(sys.argv[2])] if os.path.exists(sys.argv[2]) else []
rc = int(sys.argv[3])
def msgs(): return [json.loads(l) for l in text.splitlines()]
def lines(): return [l for m in msgs() for l in m["lines"]]
def named(n): return [l for l in lines() if l.get("labels", {}).get("name") == n]
def failed(): return {l["fields"]["query"]: l for l in lines() if "query" in l.get("fields", {})}
def T(s): return int(s) * 10**9
exec(sys.argv[4])
EOF
}
go() { rc=0; : > "$tmp/log"; "$@" > "$tmp/out" 2>&1 || rc=$?; }

export SETTING_URL="$url" SETTING_TOKEN=s3cret SETTING_ORG=home SETTING_BUCKET=telegraf

echo "== Flux"
SETTING_QUERIES='temp: from(bucket: "home") |> range(start: -v.windowPeriod) |> last()
avg: from(bucket: "home") |> range(start: v.timeRangeStart) |> mean()
broken: bad
midway: midway' go python3 source.py poll
check "polls each table's last value, labeled by its group key" '
assert rc == 0, rc
t = named("temp")
assert [(l["labels"], l["fields"]["value"]) for l in t] == [
  ({"name": "temp", "_field": "temp", "_measurement": "room", "host": "a"}, 22),
  ({"name": "temp", "_field": "temp", "_measurement": "room", "host": "b,c"}, 19.25),
  ({"name": "temp", "_field": "used", "_measurement": "mem"}, 512)], t
assert [(l["labels"], l["fields"]["value"]) for l in named("avg")] == [({"name": "avg", "_field": "temp"}, 20.75)], named("avg")
'
check "a Flux error and an error in the answer say why" '
f = failed()
assert "HTTP 400: compilation failed" in f["broken"]["line"] and f["midway"]["line"] == "midway: panic: runtime error: index out of range", f
'
check "POSTs JSON with annotations to /api/v2/query, with the token and org" '
r = log[0]
assert r["method"] == "POST" and r["path"] == "/api/v2/query" and r["args"] == {"org": "home"} and r["auth"] == "Token s3cret", r
b = json.loads(r["body"])
assert b["type"] == "flux" and b["dialect"]["annotations"] == ["datatype", "group"] and "range(start: -60s)" in b["query"], b
assert "range(start: 20" in json.loads(log[1]["body"])["query"], log[1]
'
ARG_Q='from(bucket: "home") |> range(start: v.timeRangeStart, stop: v.timeRangeStop) |> aggregateWindow(every: v.windowPeriod, fn: last) |> last()' \
	ARG_FROM=1700000000 ARG_TO=1700003600 ARG_STEP=60 go ./run query
check "query: tables with _time are series" '
assert rc == 0, rc
d = json.loads(text)
assert d["kind"] == "series" and len(d["series"]) == 3, d
assert d["series"][0] == {"labels": {"_field": "temp", "_measurement": "room", "host": "a"}, "points": [{"t": T(1700000000) - 60 * 10**9, "v": 21.5}, {"t": T(1700000000) + 500000000, "v": 22}]}, d["series"][0]
q = json.loads(log[0]["body"])["query"]
assert "range(start: 2023-11-14T22:13:20Z, stop: 2023-11-14T23:13:20Z)" in q and "every: 60s" in q, q
'
ARG_Q='buckets()' go ./run query
check "query: other tables are tables" '
assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["name", "id"], "rows": [["home", "0123456789abcdef"], ["_monitoring", "fedcba9876543210"]]}, text
'
ARG_Q='bad' go ./run query
check "query: an error is {error} and exit 1" 'assert rc == 1 and json.loads(text)["error"].startswith("HTTP 400: compilation failed"), text'
SETTING_ORG= ARG_Q='buckets()' go ./run query
check "Flux needs the org" 'assert rc == 1 and "organization" in json.loads(text)["error"], text'
SETTING_ORG=0123456789abcdef ARG_Q='buckets()' go ./run query
check "an org ID goes as orgID" 'assert rc == 0 and log[0]["args"] == {"orgID": "0123456789abcdef"}, log'

echo "== InfluxQL"
export SETTING_LANGUAGE=influxql
SETTING_QUERIES='usage: SELECT last(usage) FROM cpu GROUP BY host
broken: SELEKT' go python3 source.py poll
check "polls each series' last row" '
assert rc == 0 and [(l["labels"], l["fields"]) for l in named("usage")] == [({"name": "usage", "host": "a"}, {"value": 42})], text
assert failed()["broken"]["line"] == "broken: error parsing query: found SELEKT", failed()
r = log[0]
assert r["method"] == "GET" and r["path"] == "/query" and r["args"] == {"db": "telegraf", "q": "SELECT last(usage) FROM cpu GROUP BY host", "epoch": "ms"} and r["auth"] == "Token s3cret", r
'
ARG_Q='SELECT mean(usage), max(usage) FROM cpu WHERE $timeFilter GROUP BY time($__interval), host' ARG_FROM=1700000000 ARG_TO=1700003600 ARG_STEP=60 go ./run query
check "query: series per tag set and column, nulls left out, macros filled in" '
d = json.loads(text)
assert rc == 0 and d["kind"] == "series" and len(d["series"]) == 4, d
assert d["series"][0] == {"labels": {"measurement": "cpu", "host": "a", "field": "mean"}, "points": [{"t": T(1700000000), "v": 1.5}]}, d["series"][0]
assert d["series"][1]["labels"]["field"] == "max" and len(d["series"][1]["points"]) == 2
assert log[0]["args"]["q"] == "SELECT mean(usage), max(usage) FROM cpu WHERE time >= 1700000000s AND time <= 1700003600s GROUP BY time(60s), host", log
'
ARG_Q='SHOW MEASUREMENTS' go ./run query
check "query: SHOW is a table" 'assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["name"], "rows": [["cpu"], ["mem"]]}, text'
SETTING_BUCKET= ARG_Q='SHOW MEASUREMENTS' go ./run query
check "InfluxQL needs the database" 'assert rc == 1 and "database" in json.loads(text)["error"], text'

echo "== SQL"
export SETTING_LANGUAGE=sql
SETTING_QUERIES='rows: SELECT count(*) FROM cpu
broken: SELECT nope FROM cpu' go python3 source.py poll
check "polls the first number of the first row" '
assert rc == 0 and [(l["labels"], l["fields"]) for l in named("rows")] == [({"name": "rows"}, {"value": 7})], text
assert "No field named nope" in failed()["broken"]["line"], failed()
r = log[0]
assert r["path"] == "/api/v3/query_sql" and json.loads(r["body"]) == {"db": "telegraf", "q": "SELECT count(*) FROM cpu", "format": "json"} and r["auth"] == "Bearer s3cret", r
'
ARG_Q='SELECT time, host, usage FROM cpu WHERE $__timeFilter' ARG_FROM=1700000000 ARG_TO=1700003600 go ./run query
check "query: a time column makes series, text columns labels" '
d = json.loads(text)
assert rc == 0 and d == {"kind": "series", "series": [
  {"labels": {"host": "a", "field": "usage"}, "points": [{"t": T(1700000000), "v": 1.5}, {"t": T(1700000060), "v": 2}]},
  {"labels": {"host": "b", "field": "usage"}, "points": [{"t": T(1700000000), "v": 0.5}]}]}, d
assert json.loads(log[0]["body"])["q"] == "SELECT time, host, usage FROM cpu WHERE time >= to_timestamp(1700000000) AND time <= to_timestamp(1700003600)", log
'
ARG_Q='SELECT name FROM tables' go ./run query
check "query: no time column is a table" 'assert rc == 0 and json.loads(text) == {"kind": "table", "columns": ["name", "extra"], "rows": [["cpu", None], ["mem", True]]}, text'

echo "== settings"
SETTING_LANGUAGE=pig SETTING_QUERIES='a: b' go python3 source.py poll
check "a bad language stops it" 'assert rc == 1 and "flux, influxql or sql" in text, text'
SETTING_URL=localhost:8086 go python3 source.py poll
check "a URL without http:// stops it" 'assert rc == 1 and "set the URL" in text, text'
SETTING_URL="$url/nothing" SETTING_LANGUAGE=influxql SETTING_QUERIES='a: SHOW MEASUREMENTS' go python3 source.py poll
check "a wrong URL says so" 'assert rc == 0 and failed()["a"]["line"] == "a: HTTP 404: 404 page not found", text'
SETTING_INTERVAL=30 SETTING_QUERIES='rows: SELECT count(*) FROM cpu' go timeout 2 ./run
check "the run loop polls at once, then waits" 'assert rc == 124 and len(msgs()) == 1, (rc, text)'

echo
if [ "$fails" -eq 0 ]; then echo "all passed"; else echo "$fails failed"; exit 1; fi
