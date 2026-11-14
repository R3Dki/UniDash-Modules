#!/bin/sh
# Tests the run script against a fake JSON API on 127.0.0.1, on a port the system picks. When it can, it runs in a
# network namespace of its own, so nothing can reach a real service. Needs python3. Run: sh test.sh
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
DATA = {
    "status": {"temp": 21.5, "state": "ok", "up": True, "count": "17", "zip": "007", "nested": {"a.b": [1, 2, 3]}},
    "items": [{"time": 1700000000, "value": 1.5}, {"time": "2023-11-14T22:14:20Z", "value": 2},
              {"time": 1700000030000, "note": "no value"}, {"value": 9}, {"time": 1699999990, "value": "n/a"}],
    "list": [10, 20, 30],
}
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        u = urllib.parse.urlsplit(self.path)
        with open(log, "a") as f:
            f.write(json.dumps({"path": u.path, "args": dict(urllib.parse.parse_qsl(u.query)), "headers": {k.lower(): v for k, v in self.headers.items()}}) + "\n")
        code, out = 200, json.dumps(DATA).encode()
        if u.path == "/text": out = b"<html>hello</html>"
        elif u.path == "/fail": code, out = 500, b'{"message": "database is down"}'
        self.send_response(code); self.send_header("Content-Length", str(len(out))); self.end_headers(); self.wfile.write(out)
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
import json, os, sys, time
text = open(sys.argv[1]).read()
log = [json.loads(l) for l in open(sys.argv[2])] if os.path.exists(sys.argv[2]) else []
rc = int(sys.argv[3])
def msgs(): return [json.loads(l) for l in text.splitlines()]
def lines(): return [l for m in msgs() for l in m["lines"]]
def values(): return {l["labels"]["name"]: l["fields"]["value"] for l in lines() if "labels" in l}
def failed(): return {l["fields"]["query"]: l["line"].split(": ", 1)[1] for l in lines() if "query" in l.get("fields", {})}
def T(s): return int(s) * 10**9
exec(sys.argv[4])
EOF
}
go() { rc=0; : > "$tmp/log"; "$@" > "$tmp/out" 2>&1 || rc=$?; }

echo "== polling"
export SETTING_URL="$url/data?from=\$__from&to=\$__to" SETTING_HEADERS='Authorization: Bearer xyz
# a comment
X-Api-Key:  k3y '
export SETTING_PATHS='temp: status.temp
state: $.status.state
up: status.up
count: status["count"]
zip: status.zip
deep: status.nested["a.b"][-1]
latest: items[*].value @ items[*].time
last: list[*]
second: list.1
missing: status.nope
object: status.nested'
go python3 source.py poll
check "picks each path's value from one request" '
assert rc == 0 and len(log) == 1, (rc, log)
assert values() == {"temp": 21.5, "state": "ok", "up": 1, "count": 17, "zip": "007", "deep": 3, "latest": 2, "last": 30, "second": 20}, values()
f = failed()
assert f == {"missing": "not found in the answer", "object": "not a number or text: {\"a.b\": [1, 2, 3]}"}, f
'
check "sends the headers, fills in \$__from and \$__to" '
r = log[0]
assert r["headers"]["authorization"] == "Bearer xyz" and r["headers"]["x-api-key"] == "k3y" and r["headers"]["accept"] == "application/json", r
a = r["args"]
assert int(a["to"]) - int(a["from"]) == 60 and abs(int(a["to"]) - time.time()) < 10, a
'
SETTING_URL="$url/text" go python3 source.py poll
check "an answer that isn't JSON fails every path" 'assert rc == 0 and set(failed().values()) == {"the answer is not JSON"} and len(failed()) == 11, text'
SETTING_URL="$url/fail" SETTING_PATHS='a: b' go python3 source.py poll
check "an HTTP error says why" 'assert rc == 0 and failed() == {"a": "HTTP 500: database is down"}, text'
SETTING_PATHS='bad: items[' go python3 source.py poll
check "a bad path stops it" 'assert rc == 1 and "can'"'"'t read the path at \"[\"" in text, text'
SETTING_PATHS='t: items[*].value @ other[*].time' go python3 source.py poll
check "a time path off the value path says so" 'assert rc == 0 and "must start like the value path" in failed()["t"], text'
SETTING_HEADERS='Bad Header: secret-value' go python3 source.py poll
check "a bad header line stops it, without showing the value" 'assert rc == 1 and "headers, line 1" in text and "secret-value" not in text, text'
SETTING_URL=ftp://x go python3 source.py poll
check "a URL that isn't http stops it" 'assert rc == 1 and "set the URL" in text, text'
SETTING_INTERVAL=30 go timeout 2 ./run
check "the run loop polls at once, then waits" 'assert rc == 124 and len(msgs()) == 1, (rc, text)'

echo "== the query action"
ARG_Q='latest: items[*].value @ items[*].time' ARG_FROM=1700000000 ARG_TO=1700003600 go ./run query
check "a path with times is a series" '
assert rc == 0 and json.loads(text) == {"kind": "series", "series": [{"labels": {"name": "latest"}, "points": [{"t": T(1700000000), "v": 1.5}, {"t": T(1700000060), "v": 2}]}]}, text
assert log[0]["args"] == {"from": "1700000000", "to": "1700003600"}, log
'
ARG_Q='status.temp' go ./run query
check "a bare path is one point at now" '
d = json.loads(text)
assert rc == 0 and d["series"][0]["labels"] == {"name": "value"} and d["series"][0]["points"][0]["v"] == 21.5, d
assert abs(d["series"][0]["points"][0]["t"] - time.time_ns()) < 10 * 10**9, d
'
SETTING_PATHS='temp: status.temp
state: status.state' ARG_Q= go ./run query
check "no q queries every path; text has no points" '
d = json.loads(text)
assert rc == 0 and [s["labels"]["name"] for s in d["series"]] == ["temp", "state"] and d["series"][1]["points"] == [], d
'
SETTING_URL="$url/fail" ARG_Q='status.temp' go ./run query
check "a failure is {error} and exit 1" 'assert rc == 1 and json.loads(text) == {"error": "HTTP 500: database is down"}, text'

echo
if [ "$fails" -eq 0 ]; then echo "all passed"; else echo "$fails failed"; exit 1; fi
