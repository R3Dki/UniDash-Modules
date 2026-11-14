#!/bin/sh
# Tests the run script against a fake Prometheus API on 127.0.0.1, on a port the system picks. When it can, it runs in
# a network namespace of its own, so nothing can reach a real service. Needs python3. Run: sh test.sh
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
import json, sys, urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
log, portfile = sys.argv[1:3]
VEC = lambda *s: {"resultType": "vector", "result": [{"metric": m, "value": [1700000000.5, v]} for m, v in s]}
ANSWERS = {
    "up": VEC(({"__name__": "up", "job": "node", "instance": "a:9100"}, "1"), ({"__name__": "up", "job": "prom", "instance": "b:9090"}, "0")),
    "2*3.5": {"resultType": "scalar", "result": [1700000000.5, "7"]},
    "empty": VEC(),
    "nan": VEC(({}, "NaN"), ({"x": "1"}, "+Inf")),
    "named": VEC(({"name": "theirs", "job": "j"}, "0.25")),
    "rate(x[5m])": {"resultType": "matrix", "result": [
        {"metric": {"job": "a"}, "values": [[1700000000, "1.5"], [1700000060, "NaN"], [1700000120, "2"]]},
        {"metric": {"job": "b"}, "values": [[1700000000.25, "3e2"]]}]},
}
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        form = dict(urllib.parse.parse_qsl(self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()))
        with open(log, "a") as f:
            f.write(json.dumps({"path": self.path, "form": form, "auth": self.headers.get("Authorization"), "tenant": self.headers.get("X-Scope-OrgID")}) + "\n")
        if self.path.startswith("/redirect"):
            self.send_response(302); self.send_header("Location", "http://127.0.0.2:9/stolen"); self.end_headers(); return
        q = form.get("query", "")
        if q in ANSWERS:
            code, out = 200, {"status": "success", "data": ANSWERS[q]}
        else:
            code, out = 400, {"status": "error", "errorType": "bad_data", "error": "1:5: parse error: unexpected end of input"}
        body = json.dumps(out).encode()
        self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
s = ThreadingHTTPServer(("127.0.0.1", 0), H)
open(portfile + ".tmp", "w").write(str(s.server_address[1]))
__import__("os").rename(portfile + ".tmp", portfile)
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
check() { # check <what> <python asserts, given out (stdout), log (requests) and rc>
	if python3 - "$tmp/out" "$tmp/log" "$rc" "$2" << 'EOF'; then ok "$1"; else bad "$1"; sed 's/^/     /' "$tmp/out"; fi
import json, sys
text = open(sys.argv[1]).read()
log = [json.loads(l) for l in open(sys.argv[2])] if __import__("os").path.exists(sys.argv[2]) else []
rc = int(sys.argv[3])
def msgs(): return [json.loads(l) for l in text.splitlines()]
def lines(): return [l for m in msgs() for l in m["lines"]]
exec(sys.argv[4])
EOF
}
go() { rc=0; "$@" > "$tmp/out" 2>&1 || rc=$?; }

echo "== polling"
export SETTING_URL="$url/" SETTING_AUTH='user:pa:ss' SETTING_TENANT=team1
export SETTING_QUERIES='# a comment
up: up
calc: 2*3.5

empty: empty
nan: nan
broken: rate(x[
named: named'
go python3 source.py poll
check "prints one message of log lines" '
assert rc == 0 and len(msgs()) == 1, rc
L = lines()
up = [l for l in L if l.get("labels", {}).get("name") == "up"]
assert [l["labels"] for l in up] == [{"name": "up", "job": "node", "instance": "a:9100"}, {"name": "up", "job": "prom", "instance": "b:9090"}], up
assert [l["fields"] for l in up] == [{"value": 1}, {"value": 0}] and up[0]["line"] == "up{job=\"node\",instance=\"a:9100\"} 1", up
assert all(l["level"] == "info" for l in up)
calc = [l for l in L if l.get("labels", {}).get("name") == "calc"]
assert calc == [{"line": "calc 7", "level": "info", "labels": {"name": "calc"}, "fields": {"value": 7}}], calc
named = [l for l in L if l.get("labels", {}).get("name") == "named"]
assert named[0]["labels"] == {"name": "named", "exported_name": "theirs", "job": "j"} and named[0]["fields"]["value"] == 0.25, named
'
check "failed and empty queries say why, without a name label" '
L = {l["fields"]["query"]: l for l in lines() if "query" in l.get("fields", {})}
assert set(L) == {"empty", "nan", "broken"}, L
assert L["empty"]["level"] == "warn" and L["empty"]["line"] == "empty: no data" and "labels" not in L["empty"]
assert L["nan"]["level"] == "warn", L["nan"]
assert L["broken"]["level"] == "error" and "HTTP 400: 1:5: parse error" in L["broken"]["line"], L["broken"]
'
check "POSTs instant queries with basic auth and the tenant" '
import base64
q = [r for r in log if r["path"] == "/api/v1/query"]
assert len(q) == 6 and q[0]["form"] == {"query": "up"}, q
assert all(r["auth"] == "Basic " + base64.b64encode(b"user:pa:ss").decode() and r["tenant"] == "team1" for r in q), q[0]
'
: > "$tmp/log"
SETTING_AUTH='Bearer abc.def' SETTING_QUERIES='u: up' go python3 source.py poll
check "sends Bearer as it is" 'assert log[0]["auth"] == "Bearer abc.def", log'
: > "$tmp/log"
SETTING_AUTH='tok123' SETTING_TENANT= SETTING_QUERIES='u: up' go python3 source.py poll
check "a bare token is a bearer token" 'assert log[0]["auth"] == "Bearer tok123" and log[0]["tenant"] is None, log'
SETTING_QUERIES='no colon here' go python3 source.py poll
check "a bad queries line stops it, saying which" 'assert rc == 1 and "line 1: write it as name: PromQL" in text, text'
SETTING_URL= go python3 source.py poll
check "no URL stops it" 'assert rc == 1 and "set the URL" in text, text'
SETTING_URL="$url/redirect" SETTING_QUERIES='u: up' go python3 source.py poll
check "doesn't follow redirects" 'assert rc == 0 and "redirects to http://127.0.0.2:9/stolen" in lines()[0]["line"] and len(log) and not any("stolen" in r["path"] for r in log), text'

echo "== the run loop"
SETTING_INTERVAL=30 go timeout 2 ./run
check "polls at once, then waits" 'assert rc == 124 and len(msgs()) == 1, (rc, text)'
SETTING_INTERVAL=soon go ./run
check "a bad interval stops it" 'assert rc == 1 and "whole number" in text, text'

echo "== the query action"
: > "$tmp/log"
ARG_Q='rate(x[5m])' ARG_FROM=1700000000 ARG_TO=1700000120 ARG_STEP=60 go ./run query
check "range query as series, NaN left out" '
assert rc == 0, rc
d = json.loads(text)
assert d == {"kind": "series", "series": [
  {"labels": {"job": "a"}, "points": [{"t": 1700000000000000000, "v": 1.5}, {"t": 1700000120000000000, "v": 2}]},
  {"labels": {"job": "b"}, "points": [{"t": 1700000000250000000, "v": 300.0}]}]}, d
assert log[0]["path"] == "/api/v1/query_range" and log[0]["form"] == {"query": "rate(x[5m])", "start": "1700000000.000", "end": "1700000120.000", "step": "60"}, log
'
: > "$tmp/log"
ARG_Q='rate(x[$__interval])' ARG_FROM=1700000000 ARG_TO=1700003600 go ./run query
check "default step about 300 points, \$__interval filled in" 'assert log[0]["form"]["step"] == "12" and log[0]["form"]["query"] == "rate(x[12s])", log'
ARG_Q='bad(' go ./run query
check "a failed query is {error} and exit 1" 'assert rc == 1 and json.loads(text) == {"error": "HTTP 400: 1:5: parse error: unexpected end of input"}, text'
ARG_Q=up ARG_FROM=200 ARG_TO=100 go ./run query
check "from after to is refused" 'assert rc == 1 and json.loads(text) == {"error": "from must be before to"}, text'
ARG_Q=up ARG_FROM=0 ARG_TO=1700000000 ARG_STEP=1 go ./run query
check "too many steps are refused" 'assert rc == 1 and "11,000 steps" in json.loads(text)["error"], text'
ARG_Q= go ./run query
check "no query is refused" 'assert rc == 1 and json.loads(text) == {"error": "give a PromQL query in q"}, text'

echo
if [ "$fails" -eq 0 ]; then echo "all passed"; else echo "$fails failed"; exit 1; fi
