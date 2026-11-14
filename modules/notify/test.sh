#!/bin/sh
# Tests the run script against fake servers on 127.0.0.1 only: HTTP (18080), HTTPS (18443, where curl is pointed for
# every https host on port 443) and SMTP (18025). When it can, it runs in a network namespace of its own, so nothing
# can reach a real service. Needs python3 and openssl. Run: sh test.sh
set -eu
cd "$(dirname "$0")"
if [ -z "${NOTIFY_TEST_NETNS:-}" ] && unshare -rn true 2> /dev/null; then
	export NOTIFY_TEST_NETNS=1
	exec unshare -rn sh "$0" "$@"
fi
if [ -n "${NOTIFY_TEST_NETNS:-}" ]; then ip link set lo up; else echo "note: no network namespace; relying on curl's connect-to"; fi

tmp=$(mktemp -d)
pid=
trap '[ -z "$pid" ] || kill "$pid" 2> /dev/null; rm -rf "$tmp"' EXIT
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj /CN=fake \
	-addext 'subjectAltName=DNS:api.telegram.org,DNS:discord.com,DNS:hooks.slack.com,DNS:ntfy.example,DNS:matrix.example,DNS:api.pushover.net' \
	-keyout "$tmp/key.pem" -out "$tmp/cert.pem" 2> /dev/null
cat > "$tmp/.curlrc" << EOF
connect-to = ":443:127.0.0.1:18443"
cacert = "$tmp/cert.pem"
noproxy = "*"
EOF
export CURL_HOME="$tmp"

cat > "$tmp/fake.py" << 'EOF'
import base64, json, socketserver, ssl, sys, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
log, cert, key, ready = sys.argv[1:5]
lock = threading.Lock()
def record(d):
    with lock, open(log, "a") as f: f.write(json.dumps(d) + "\n")

class HTTP(BaseHTTPRequestHandler):
    def answer(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        record({"method": self.command, "proto": "https" if isinstance(self.connection, ssl.SSLSocket) else "http", "path": self.path,
                "headers": {k.lower(): v.encode("latin-1").decode("utf-8") for k, v in self.headers.items()},
                "body": body.decode("utf-8")})
        if "/fail401/" in self.path: code, out = 401, ("no access to " + self.path).encode()
        elif "/directory/room/" in self.path: code, out = 200, b'{"room_id": "!resolved:example.org", "servers": ["example.org"]}'
        elif self.path.startswith("/api/webhooks/"): code, out = 204, b""
        else: code, out = 200, b'{"ok":true}'
        self.send_response(code); self.send_header("Content-Length", str(len(out))); self.end_headers(); self.wfile.write(out)
    do_GET = do_POST = do_PUT = answer
    def log_message(self, *a): pass

class SMTP(socketserver.StreamRequestHandler):
    def handle(self):
        rec = {"smtp": True, "rcpt": []}
        say = lambda s: self.wfile.write(s.encode() + b"\r\n")
        say("220 fake ESMTP")
        while line := self.rfile.readline():
            cmd = line.decode().rstrip("\r\n"); u = cmd.upper()
            if u.startswith("EHLO"): self.wfile.write(b"250-fake\r\n250-AUTH PLAIN\r\n250 8BITMIME\r\n")
            elif u.startswith("AUTH PLAIN"):
                parts = cmd.split()
                if len(parts) < 3: say("334 "); parts.append(self.rfile.readline().decode().strip())
                rec["auth"] = base64.b64decode(parts[2]).decode(); say("235 ok")
            elif u.startswith("MAIL FROM:"): rec["from"] = cmd[10:]; say("250 ok")
            elif u.startswith("RCPT TO:"): rec["rcpt"].append(cmd[8:]); say("250 ok")
            elif u == "DATA":
                say("354 go"); raw = []
                while (l := self.rfile.readline()) and l != b".\r\n": raw.append(l)
                rec["maxline"] = max(len(l) - 2 for l in raw)
                rec["utf8"] = all("\ufffd" not in l.decode("utf-8", "replace") for l in raw)
                rec["crlf"] = all(l.endswith(b"\r\n") and b"\r" not in l[:-2] and b"\n" not in l[:-2] for l in raw)
                rec["data"] = b"".join(l[1:] if l.startswith(b"..") else l for l in raw).decode()
                say("250 queued")
            elif u == "QUIT": say("221 bye"); break
            else: say("502 no")
        record(rec)

class TSMTP(socketserver.ThreadingTCPServer): allow_reuse_address = True
http = ThreadingHTTPServer(("127.0.0.1", 18080), HTTP)
https = ThreadingHTTPServer(("127.0.0.1", 18443), HTTP)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); ctx.load_cert_chain(cert, key)
https.socket = ctx.wrap_socket(https.socket, server_side=True)
smtp = TSMTP(("127.0.0.1", 18025), SMTP)
for s in (http, https, smtp): threading.Thread(target=s.serve_forever, daemon=True).start()
open(ready, "w").close()
threading.Event().wait()
EOF
python3 "$tmp/fake.py" "$tmp/log" "$tmp/cert.pem" "$tmp/key.pem" "$tmp/ready" &
pid=$!
i=0
until [ -e "$tmp/ready" ]; do
	i=$((i + 1))
	[ $i -lt 100 ] || { echo "fake servers didn't start"; exit 1; }
	sleep 0.1
done

fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
expect() { # expect <what> <file> <text>: the file has that line
	if grep -qxF -- "$3" "$2"; then ok "$1"; else bad "$1: no line \"$3\" in:"; sed 's/^/     /' "$2"; fi
}

ctl=$(printf '\001')
export ARG_TITLE="Disk \"sda\" ✓ 99% full \\ C:\\new — üüüüüüüüüüüüüüüüüüüüüüüüüüüüüü end"
export ARG_TEXT="He said \"hi\" \\ and \\n is no newline
second line	tab, ünïcødé ✓ 🚀 <b>&amp;</b> @everyone x${ctl}y
.
last line"
export ARG_SEVERITY=critical ARG_LINK='https://example.com/a?b=1&c=2'
export UNIDASH_STATE="$tmp/state"
mkdir "$tmp/state"
CHANNELS="# a comment
phone: ntfy+http://u:p%40ss@127.0.0.1:18080/alerts
ntfy://ntfy.example/topic2
tg: telegram://123456:ABC-def_ghi@-100123
dc: discord://111/tok-en
sl: slack://T0/B0/XYZ
go: gotify+http://127.0.0.1:18080/gotify/AppTok3n
mail: smtp+plain://me%40x.org:p%40ss%3Aw%2Frd@127.0.0.1:18025/?to=a%40b.org,c@d.org
hook: webhook+http://hu:hp@127.0.0.1:18080/hook/path?k=v
mx: matrix+http://bot:syt_SeCrEt@127.0.0.1:18080/#room:example.org
mx2: matrix://syt_tok2@matrix.example/!abc:matrix.example
po: pushover://uQiRzpo4DXghDmr9QzzfQu27cmVRsG@azGDORePK8gMaC0QOYAMyEEuzJnyUi"

echo "== send to every channel"
SETTING_CHANNELS=$CHANNELS ./run send > "$tmp/out" 2>&1 && ok "exit 0" || bad "exit $?"
for c in phone ntfy tg dc sl go mail hook mx mx2 po; do expect "$c sent" "$tmp/out" "$c: sent"; done
[ "$(wc -l < "$tmp/out")" -eq 11 ] && ok "11 result lines" || bad "not 11 result lines"
python3 - "$tmp/log" << 'EOF' && ok "requests are right" || bad "requests"
import base64, email, email.policy, json, os, re, sys
recs = [json.loads(l) for l in open(sys.argv[1])]
title, text, link = os.environ["ARG_TITLE"], os.environ["ARG_TEXT"], os.environ["ARG_LINK"]
msg = "🚨 " + title + "\n" + text + "\n" + link
def find(pred):
    m = [r for r in recs if pred(r)]
    assert len(m) == 1, m
    return m[0]
def basic(u, p): return "Basic " + base64.b64encode(f"{u}:{p}".encode()).decode()

r = find(lambda r: r.get("path") == "/alerts")
h = r["headers"]
assert r["proto"] == "http" and r["body"] == text, r
assert h["title"] == title and h["priority"] == "5" and h["tags"] == "rotating_light" and h["click"] == link, h
assert h["authorization"] == basic("u", "p@ss"), h

r = find(lambda r: r.get("path") == "/topic2")
assert r["proto"] == "https" and r["headers"]["host"] == "ntfy.example" and "authorization" not in r["headers"], r

r = find(lambda r: r.get("path") == "/bot123456:ABC-def_ghi/sendMessage")
assert r["proto"] == "https" and r["headers"]["host"] == "api.telegram.org", r
assert json.loads(r["body"]) == {"chat_id": "-100123", "text": msg}, r["body"]

r = find(lambda r: r.get("path") == "/api/webhooks/111/tok-en")
assert r["headers"]["host"] == "discord.com", r
assert json.loads(r["body"]) == {"content": msg, "allowed_mentions": {"parse": []}}, r["body"]

r = find(lambda r: r.get("path") == "/services/T0/B0/XYZ")
assert r["headers"]["host"] == "hooks.slack.com", r
slack = msg.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
assert json.loads(r["body"]) == {"text": slack}, r["body"]

r = find(lambda r: r.get("path") == "/gotify/message")
assert r["headers"]["x-gotify-key"] == "AppTok3n", r
assert json.loads(r["body"]) == {"title": title, "message": text + "\n" + link, "priority": 10}, r["body"]

r = find(lambda r: r.get("path") == "/hook/path?k=v")
assert r["headers"]["authorization"] == basic("hu", "hp") and r["headers"]["content-type"] == "application/json", r
b = json.loads(r["body"])
assert re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ", b.pop("time")), b
assert b == {"title": title, "text": text, "severity": "critical", "link": link, "source": "UniDash"}, b

r = find(lambda r: r.get("smtp"))
assert r["auth"] == "\0me@x.org\0p@ss:w/rd" and r["from"] == "<me@x.org>" and r["rcpt"] == ["<a@b.org>", "<c@d.org>"], r
assert r["crlf"], "every line ends in CRLF"
m = email.message_from_bytes(r["data"].encode(), policy=email.policy.default)
assert m["subject"] == "🚨 " + title, m["subject"]
assert m["from"] == "UniDash <me@x.org>" and m["to"] == "a@b.org, c@d.org" and m["date"].datetime, (m["from"], m["to"])
assert m.get_content_type() == "text/plain" and m.get_content_charset() == "utf-8"
assert m.get_content().replace("\r\n", "\n") == text + "\n\n" + link + "\n", repr(m.get_content())
assert all(len(l) <= 78 for l in r["data"].split("\r\n\r\n")[0].split("\r\n")), "header lines fit 78 characters"

def esc(s): return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;").replace('"', "&quot;").replace("\n", "<br>")
g = find(lambda r: r.get("method") == "GET")
assert g["path"] == "/_matrix/client/v3/directory/room/%23room%3Aexample.org" and g["headers"]["authorization"] == "Bearer syt_SeCrEt", g
r = find(lambda r: r.get("method") == "PUT" and r["proto"] == "http")
assert re.fullmatch(r"/_matrix/client/v3/rooms/%21resolved%3Aexample\.org/send/m\.room\.message/unidash-[0-9-]+", r["path"]), r["path"]
assert r["headers"]["authorization"] == "Bearer syt_SeCrEt" and r["headers"]["content-type"] == "application/json", r
assert json.loads(r["body"]) == {"msgtype": "m.text", "body": msg, "format": "org.matrix.custom.html",
    "formatted_body": "<b>" + esc("🚨 " + title) + "</b><br>" + esc(text) + "<br>" + esc(link)}, r["body"]
r2 = find(lambda r: r.get("method") == "PUT" and r["proto"] == "https")
assert r2["headers"]["host"] == "matrix.example" and r2["headers"]["authorization"] == "Bearer syt_tok2", r2
assert r2["path"].startswith("/_matrix/client/v3/rooms/%21abc%3Amatrix.example/send/m.room.message/unidash-"), r2["path"]
assert r["path"].rsplit("/", 1)[1] != r2["path"].rsplit("/", 1)[1], "transaction ids differ"

r = find(lambda r: r.get("path") == "/1/messages.json")
assert r["proto"] == "https" and r["headers"]["host"] == "api.pushover.net", r
assert json.loads(r["body"]) == {"token": "azGDORePK8gMaC0QOYAMyEEuzJnyUi", "user": "uQiRzpo4DXghDmr9QzzfQu27cmVRsG",
    "title": title, "message": text, "priority": 1, "url": link}, r["body"]
EOF

echo "== limits: Discord's 2000 characters, email lines of 998 bytes"
: > "$tmp/log"
long=$(python3 -c 'print("a" * 1001 + "🚀" * 600)')
ARG_TEXT="short line
$long
.$long" ARG_CHANNELS=dc,mail SETTING_CHANNELS=$CHANNELS ./run send > "$tmp/out" 2>&1 && ok "long text sent" || bad "long text: $(cat "$tmp/out")"
ARG_TEXT="short line
$long
.$long" python3 - "$tmp/log" << 'EOF' && ok "cut and wrapped" || bad "limits"
import email, email.policy, json, os, sys
recs = [json.loads(l) for l in open(sys.argv[1])]
title, text, link = os.environ["ARG_TITLE"], os.environ["ARG_TEXT"], os.environ["ARG_LINK"]
full = "🚨 " + title + "\n" + text + "\n" + link
d = json.loads(next(r for r in recs if r.get("path", "").startswith("/api/webhooks/"))["body"])["content"]
units = len(d.encode("utf-16-le")) // 2  # how Discord counts
assert d.endswith("…") and 1998 <= units <= 2000 and full.startswith(d[:-1]), (units, d[-5:])
r = next(r for r in recs if r.get("smtp"))
assert r["maxline"] <= 998 and r["utf8"] and r["crlf"], (r["maxline"], r["utf8"])
body = email.message_from_bytes(r["data"].encode(), policy=email.policy.default).get_content().replace("\r\n", "\n")
assert len(body.split("\n")) > len(text.split("\n")) + 3, "long lines were wrapped"
assert body.replace("\n", "") == (text + link).replace("\n", ""), "nothing lost in wrapping"
EOF

echo "== failures"
: > "$tmp/log"
SETTING_CHANNELS="bad401: webhook+http://127.0.0.1:18080/fail401/SECRETTOKEN123
refused: ntfy+http://u:SECRETPASS@127.0.0.1:18099/topic
tls: smtp://me:SECRETPASS@127.0.0.1:18025/?from=a@b.org
oops: ftp://example.com
not a url" ./run send > "$tmp/out" 2>&1 && bad "exit 0 though all failed" || ok "exit non-zero"
grep -q '^bad401: failed: HTTP 401: no access to /\*\*\*$' "$tmp/out" && ok "HTTP error shown, token redacted" || bad "HTTP error"
grep -q '^refused: failed: (7) ' "$tmp/out" && ok "connection error shown" || bad "connection error"
grep -q '^tls: failed: ' "$tmp/out" && ok "smtp:// refuses a server without STARTTLS" || bad "STARTTLS"
expect "unknown type" "$tmp/out" "oops: failed: unknown channel type: ftp"
expect "bad line" "$tmp/out" "line 5: failed: not a channel URL: write it like ntfy://ntfy.sh/topic"
grep -q SECRET "$tmp/out" "$tmp/state/last.json" && bad "a secret was printed" || ok "no secrets printed"
grep -q '"auth"' "$tmp/log" && bad "password sent without TLS" || ok "no password sent without TLS"

echo "== choosing channels"
: > "$tmp/log"
SETTING_CHANNELS=$CHANNELS SETTING_DEFAULT=phone ./run send > "$tmp/out" 2>&1 || bad "exit $?"
[ "$(cat "$tmp/out")" = "phone: sent" ] && ok "default channels" || bad "default: $(cat "$tmp/out")"
SETTING_CHANNELS=$CHANNELS SETTING_DEFAULT=phone ARG_CHANNELS='dc, nosuch' ./run send > "$tmp/out" 2>&1 && ok "exit 0 when one is sent" || bad "exit $?"
expect "named channel" "$tmp/out" "dc: sent"
expect "unknown name" "$tmp/out" "nosuch: failed: no such channel"
[ "$(wc -l < "$tmp/out")" -eq 2 ] && ok "only those" || bad "more than asked: $(cat "$tmp/out")"
ARG_SEVERITY=bogus SETTING_CHANNELS=$CHANNELS ./run send > "$tmp/out" 2>&1 && bad "bad severity accepted" || ok "bad severity refused"
ARG_LINK='javascript:alert(1)' SETTING_CHANNELS=$CHANNELS ./run send > "$tmp/out" 2>&1 && bad "bad link accepted" || ok "bad link refused"
[ "$(wc -l < "$tmp/log")" -eq 2 ] && ok "nothing else was sent" || bad "unexpected requests"

echo "== test action and status"
: > "$tmp/log"
SETTING_CHANNELS=$CHANNELS ./run test > "$tmp/out" 2>&1 && ok "test exits 0" || bad "test exit $?"
[ "$(grep -c ': sent$' "$tmp/out")" -eq 11 ] && ok "test reaches all 11" || bad "test: $(cat "$tmp/out")"
grep -q '"title": "UniDash test notification"' "$tmp/log" && ok "test title" || bad "test title"
SETTING_CHANNELS="$CHANNELS
oops: ftp://x" timeout 2 ./run > "$tmp/status" || :
python3 - "$tmp/status" << 'EOF' && ok "status message" || bad "status: $(cat "$tmp/status")"
import json, sys
lines = open(sys.argv[1]).read().splitlines()
assert len(lines) == 1, lines
s = json.loads(lines[0])
assert [(c["name"], c["type"]) for c in s["channels"]] == [("phone", "ntfy"), ("ntfy", "ntfy"), ("tg", "telegram"),
    ("dc", "discord"), ("sl", "slack"), ("go", "gotify"), ("mail", "smtp"), ("hook", "webhook"), ("mx", "matrix"),
    ("mx2", "matrix"), ("po", "pushover")], s["channels"]
assert s["errors"] == ["line 13: unknown channel type: ftp"], s["errors"]
assert s["last"]["title"] == "UniDash test notification" and len(s["last"]["results"]) == 11 and all(r["ok"] for r in s["last"]["results"])
for secret in ("p%40ss", "AppTok3n", "tok-en", "ABC-def", "T0/B0", "hu:hp", "alerts", "127.0.0.1", "syt_", "uQiRz", "azGDO", "room"):
    assert secret not in lines[0], secret
EOF

echo
[ "$fails" -eq 0 ] && echo "all passed" || { echo "$fails failed"; exit 1; }
