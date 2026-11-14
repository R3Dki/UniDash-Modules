#!/usr/bin/env python3
"""SQL databases for UniDash, through their own command-line clients: psql (PostgreSQL), mysql or mariadb (MySQL and
MariaDB) and sqlite3 (SQLite). Read-only: only SELECT, WITH, SHOW and EXPLAIN, one statement at a time, in a read-only
session.

  source.py poll    prints each query's value (the first number in its first row) as log lines
  source.py query   runs the SQL in ARG_Q for the range ARG_FROM to ARG_TO and prints it in the shape of UniDash's
                    /api/query: {"kind": "series", ...} with a time column, else {"kind": "table", ...}; or {"error"}
"""
import csv
import io
import json
import math
import os
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from calendar import timegm

# ---- the same in every data-source module (prometheus, influxdb, sql, jsonapi) ----

LIMIT = 16 << 20  # the largest answer read, so a huge result can't take all the memory


class Fail(Exception):
    pass


def setting(key, default=''):
    return os.environ.get('SETTING_' + key.upper(), '').strip() or default


def named(text, what):
    """Reads "name: rest" lines, skipping empty ones and # comments."""
    out = []
    for n, line in enumerate(text.splitlines(), 1):
        line = line.strip()
        if not line or line.startswith('#'):
            continue
        name, colon, rest = line.partition(':')
        name, rest = name.strip(), rest.strip()
        if not colon or not rest or not re.fullmatch(r'[A-Za-z_][\w.-]{0,63}', name):
            raise Fail(f'line {n}: write it as name: {what}, the name made of letters, digits, _, . and -')
        out.append((name, rest))
    return out


NUM = re.compile(r'-?(0|[1-9]\d*)(\.\d+)?([eE][-+]?\d+)?')


def number(v):
    """v as a finite number (true is 1), or None. Text counts when it's plainly a number ("007" isn't)."""
    if isinstance(v, bool):
        return int(v)
    if isinstance(v, str):
        v = v.strip()
        if not NUM.fullmatch(v):
            return None
        v = float(v) if re.search(r'[.eE]', v) else int(v)
    if isinstance(v, int) or isinstance(v, float) and math.isfinite(v):
        return v
    return None


ISO = re.compile(r'(\d{4})-(\d\d)-(\d\d)(?:[Tt ](\d\d):(\d\d)(?::(\d\d)(?:[.,](\d+))?)?)?\s*(Z|[+-]\d\d(?::?\d\d)?)?', re.I)


def ns(v):
    """A time as nanoseconds since 1970: seconds, milliseconds, microseconds or nanoseconds (told apart by size), or
    ISO 8601 text (UTC when it has no offset). None when it's neither."""
    n = None if isinstance(v, bool) else number(v)
    if n is not None:
        a = abs(n)
        scale = 10**9 if a < 1e11 else 10**6 if a < 1e14 else 10**3 if a < 1e17 else 1
        if isinstance(n, int):
            return n * scale
        return round(n * scale / 1000) * 1000 if scale > 1 else round(n)  # to the microsecond: all a float holds
    m = ISO.fullmatch(v.strip()) if isinstance(v, str) else None
    if not m:
        return None
    y, mo, d, h, mi, s, frac, tz = m.groups()
    t = timegm((int(y), int(mo), int(d), int(h or 0), int(mi or 0), int(s or 0)))
    if tz and tz.upper() != 'Z':
        off = int(tz[1:3]) * 3600 + (int(tz[-2:]) * 60 if len(tz) > 3 else 0)
        t -= off if tz[0] == '+' else -off
    return t * 10**9 + int((frac or '0')[:9].ljust(9, '0'))


def window():
    """The on-demand query's range and step in seconds, from ARG_FROM, ARG_TO and ARG_STEP: by default the last hour,
    in about 300 steps."""
    def arg(key):
        v = os.environ.get('ARG_' + key.upper(), '').strip()
        try:
            f = float(v) if v else None
        except ValueError:
            f = -1.0
        if f is not None and not (math.isfinite(f) and f >= 0):
            raise Fail(f'{key} must be a number of seconds')
        return f
    to = arg('to') or time.time()
    frm = arg('from')
    frm = to - 3600 if frm is None else frm
    if frm >= to:
        raise Fail('from must be before to')
    step = arg('step') or max(1, round((to - frm) / 300))
    if (to - frm) / step > 11000:
        raise Fail('that is over 11,000 steps: give a larger step')
    return frm, to, step


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None  # following it could hand the credentials to another host


_open = urllib.request.build_opener(_NoRedirect).open


def http(url, data=None, headers=None, timeout=25):
    """The body of the answer, or Fail with the server's own message."""
    try:
        with _open(urllib.request.Request(url, data, headers or {}), timeout=timeout) as r:
            body = r.read(LIMIT + 1)
    except urllib.error.HTTPError as e:
        if 300 <= e.code < 400:
            raise Fail(f'HTTP {e.code}: it redirects to {e.headers.get("Location")}; set that URL instead') from None
        text = e.read(4096).decode('utf-8', 'replace').strip()
        try:
            d = json.loads(text)
        except ValueError:
            d = None
        msg = d.get('error') or d.get('message') if isinstance(d, dict) else None
        raise Fail(f'HTTP {e.code}: {msg or text[:300] or e.reason}') from None
    except (urllib.error.URLError, OSError, ValueError) as e:
        raise Fail(str(getattr(e, 'reason', e))) from None
    if len(body) > LIMIT:
        raise Fail('the answer is over 16 MB: narrow the query, or give a larger step')
    return body


def value_line(name, value, labels=None):
    """A polled value as a log line: labeled with its query's name and the series' own labels, the value as a field."""
    labels = {('exported_name' if k == 'name' else k): str(v) for k, v in (labels or {}).items()}
    show = name + ('{' + ','.join(f'{k}="{v}"' for k, v in labels.items()) + '}' if labels else '')
    return {'line': f'{show} {value}', 'level': 'info', 'labels': {'name': name, **labels}, 'fields': {'value': value}}


def error_line(name, err, level='error'):
    # No name label, so {feed="…", name="cpu"} | unwrap value only ever finds values.
    return {'line': f'{name}: {err}', 'level': level, 'fields': {'query': name}}


def each(items, fn):
    """The lines of every (name, query): fn's, or one saying why it gave none."""
    lines = []
    for name, q in items:
        try:
            lines += fn(name, q) or [error_line(name, 'no data', 'warn')]
        except Fail as e:
            lines.append(error_line(name, e))
    return lines


def emit(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False, separators=(',', ':')) + '\n')


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ''
    try:
        if mode == 'poll':
            lines = poll()
            for i in range(0, len(lines), 500):  # messages stay well under UniDash's largest
                emit({'lines': lines[i:i + 500]})
        elif mode == 'query':
            emit(query(*window()))
        else:
            raise Fail(f'no action "{mode}"')
    except Fail as e:
        if mode == 'query':
            emit({'error': str(e)})
        else:
            print(e, file=sys.stderr)
        sys.exit(1)


# ---- SQL ----

CLIENTS = {'postgres': ['psql'], 'mysql': ['mariadb', 'mysql'], 'sqlite': ['sqlite3']}
TIMEOUT = 50  # seconds a query may take: actions must answer within a minute


def isnum(v):
    return isinstance(v, (int, float)) and not isinstance(v, bool)


def driver():
    d = setting('driver', 'postgres')
    if d not in CLIENTS:
        raise Fail('the driver is postgres, mysql or sqlite')
    return d


def macros(q, frm, to):
    """Grafana's time macros: $__from and $__to (unix seconds) and $__timeFilter(column) (the range, as a condition on
    that column; for SQLite, a column of unix seconds)."""
    f, t = f'{frm:.0f}', f'{to:.0f}'
    cond = {'postgres': f'BETWEEN to_timestamp({f}) AND to_timestamp({t})', 'mysql': f'BETWEEN FROM_UNIXTIME({f}) AND FROM_UNIXTIME({t})',
            'sqlite': f'BETWEEN {f} AND {t}'}[driver()]
    q = re.sub(r'\$__timeFilter\(([^()]*)\)', lambda m: f'{m.group(1).strip()} {cond}', q)
    return q.replace('$__from', f).replace('$__to', t)


DOLLAR = re.compile(r'\$([A-Za-z_]\w*)?\$')


def readonly(q, drv):
    """q without its comments, when it's one SELECT, WITH, SHOW or EXPLAIN statement; Fail otherwise. A first guard
    only: the session is read-only too, and a database user that may only read is the one that counts."""
    my = drv == 'mysql'
    out, bare, i, n = [], [], 0, len(q)  # bare has literals blanked, to look at the words
    while i < n:
        c = q[i]
        if q.startswith('--', i) or my and c == '#':
            j = q.find('\n', i)
            i = n if j < 0 else j
            out.append(' '), bare.append(' ')
            continue
        if q.startswith('/*', i):  # MySQL runs /*! … */ as code: leaving comments out leaves that out too
            j = q.find('*/', i + 2)
            if j < 0:
                raise Fail('a /* comment is not closed')
            i = j + 2
            out.append(' '), bare.append(' ')
            continue
        end = None
        if c in '\'"`' or c == '[' and drv == 'sqlite':
            close = ']' if c == '[' else c
            esc = my or drv == 'postgres' and c == "'" and i > 0 and q[i - 1] in 'eE' and not (i > 1 and (q[i - 2].isalnum() or q[i - 2] == '_'))
            j = i + 1
            while j < n:
                if esc and q[j] == '\\':
                    j += 2
                elif q[j] == close and close != ']' and q.startswith(close * 2, j):
                    j += 2
                elif q[j] == close:
                    break
                else:
                    j += 1
            end = j + 1
        elif c == '$' and drv == 'postgres' and (m := DOLLAR.match(q, i)):
            j = q.find(m.group(0), m.end())
            end = j + len(m.group(0)) if j >= 0 else n + 1
        if end is not None:
            if end > n:
                raise Fail('a quote is not closed')
            out.append(q[i:end]), bare.append(' ')
            i = end
            continue
        if my and c == '\\':
            raise Fail('a backslash outside quotes is refused: the mysql client takes it as one of its own commands')
        if my and c in '\r\n':
            c = ' '  # the mysql client also takes words like "system" at the start of a line as its commands
        out.append(c), bare.append(c)
        i += 1
    sql, words = re.sub(r'[\s;]+$', '', ''.join(out)).strip(), re.sub(r'[\s;]+$', '', ''.join(bare))
    first = re.match(r'[\s(]*([A-Za-z]+)', words)
    if not first:
        raise Fail('the query is empty')
    if ';' in words:
        raise Fail('give one statement per query')
    if first.group(1).upper() not in ('SELECT', 'WITH', 'SHOW', 'EXPLAIN'):
        raise Fail('only SELECT, WITH, SHOW and EXPLAIN are allowed: this source only reads')
    if re.search(r'\binto\b', words, re.I):
        raise Fail('SELECT … INTO writes, so it is refused')
    return sql


def client(drv):
    for name in CLIENTS[drv]:
        if path := shutil.which(name):
            return path
    raise Fail(f'{" or ".join(CLIENTS[drv])} is not installed here; install the {drv} client to use this driver')


def execute(cmd, env=None):
    """The client's output, at most LIMIT bytes and TIMEOUT seconds of it."""
    with tempfile.TemporaryFile() as err:
        p = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=err, env=env)
        late = []
        timer = threading.Timer(TIMEOUT, lambda: (late.append(True), p.kill()))
        timer.start()
        out = p.stdout.read(LIMIT + 1)
        if len(out) > LIMIT:
            p.kill()
        p.stdout.close()
        rc = p.wait()
        timer.cancel()
        if len(out) > LIMIT:
            raise Fail('the answer is over 16 MB: narrow the query')
        if late:
            raise Fail(f'the query took over {TIMEOUT} seconds')
        if rc:
            err.seek(0)
            text = [l.strip() for l in err.read(8192).decode('utf-8', 'replace').splitlines() if l.strip() and 'Deprecated program name' not in l]
            raise Fail(' '.join(text)[:400] or f'{os.path.basename(cmd[0])} failed ({rc})')
    return out.decode('utf-8', 'replace')


def cell(v):
    """A text cell as a number when it's plainly one ("007" stays text), empty as null."""
    n = number(v)
    return n if n is not None else None if v == '' else v


def run_sql(q):
    """Runs q (checked first), returning its columns and rows."""
    drv, dsn = driver(), setting('dsn')
    q = readonly(q, drv)
    if not dsn:
        raise Fail('set the DSN' + (': the database file' if drv == 'sqlite' else ''))
    exe = client(drv)
    if drv == 'sqlite':
        if not os.path.isfile(dsn):
            raise Fail(f'there is no database file at {dsn}')
        try:
            out = execute([exe, '-readonly', '-safe', '-json', '-bail', os.path.abspath(dsn), q])
        except Fail as e:
            if 'unknown option' in str(e):
                raise Fail('sqlite3 is too old: version 3.37 or newer is needed, for its safe mode') from None
            raise
        rows = json.loads(out) if out.strip() else []
        cols = list(rows[0]) if rows else []
        return cols, [[r.get(c) for c in cols] for r in rows]
    if drv == 'postgres':
        return postgres(exe, dsn, q)
    return mysql(exe, dsn, q)


def postgres(exe, dsn, q):
    env = {**os.environ, 'PGCONNECT_TIMEOUT': '10', 'PGAPPNAME': 'unidash',
           'PGOPTIONS': f'-c default_transaction_read_only=on -c statement_timeout={TIMEOUT - 5}s -c standard_conforming_strings=on'}
    # The password goes in PGPASSWORD, so it's not on the command line for anyone to see.
    if re.match(r'postgres(ql)?://', dsn):
        u = urllib.parse.urlsplit(dsn)
        userinfo, at, hostport = u.netloc.rpartition('@')
        if ':' in userinfo:
            user, _, pw = userinfo.partition(':')
            env['PGPASSWORD'] = urllib.parse.unquote(pw)
            dsn = urllib.parse.urlunsplit(u._replace(netloc=f'{user}@{hostport}'))
    elif m := re.search(r"(?:^|\s)password\s*=\s*('(?:[^'\\]|\\.)*'|\S+)", dsn):
        pw = m.group(1)
        env['PGPASSWORD'] = re.sub(r'\\(.)', r'\1', pw[1:-1]) if pw.startswith("'") else pw
        dsn = (dsn[:m.start()] + dsn[m.end():]).strip()
    rows = list(csv.reader(io.StringIO(execute([exe, '-X', '-q', '-w', '--csv', '-v', 'ON_ERROR_STOP=1', '-d', dsn, '-c', q], env))))
    return (rows[0] if rows else []), [[cell(v) for v in r] for r in rows[1:]]


def mysql(exe, dsn, q):
    try:
        u = urllib.parse.urlsplit(dsn)
        port = u.port
    except ValueError:
        u = None
    if not u or u.scheme not in ('mysql', 'mariadb'):
        raise Fail('write the DSN like mysql://user:password@host:3306/database')
    opts = {'user': u.username, 'password': u.password, 'host': u.hostname, 'port': port, 'database': u.path.lstrip('/'),
            'socket': dict(urllib.parse.parse_qsl(u.query)).get('socket')}
    # The password goes in an option file only this user can read, so it's not on the command line.
    with tempfile.NamedTemporaryFile('w', prefix='unidash-', suffix='.cnf') as f:
        f.write('[client]\n')
        for k, v in opts.items():
            if v:
                v = urllib.parse.unquote(str(v))
                quote = next((x for x in '"\'' if x not in v), None)
                if quote is None:
                    raise Fail(f'the {k} has both \' and ", which an option file can\'t hold')
                v = v.replace('\\', '\\\\').replace('\n', '\\n').replace('\r', '\\r').replace('\t', '\\t')
                f.write(f'{k}={quote}{v}{quote}\n')
        f.flush()
        out = execute([exe, f'--defaults-extra-file={f.name}', '--batch', '--connect-timeout=10',
                       '--init-command=SET SESSION TRANSACTION READ ONLY', '-e', q])
    unescape = {'n': '\n', 't': '\t', 'r': '\r', '0': '\0', 'b': '\b', 'Z': '\x1a', '\\': '\\'}
    rows = [[re.sub(r'\\(.)', lambda m: unescape.get(m.group(1), m.group(1)), v) for v in line.split('\t')] for line in out.split('\n') if line]
    return (rows[0] if rows else []), [[None if v == 'NULL' else cell(v) for v in r] for r in rows[1:]]


def tabulate(cols, rows):
    """Rows as series when there's a time column (time or t) and number columns: one series per number column and set
    of the text columns' values (as labels, with field naming the column); else as a table."""
    ti = next((i for i, c in enumerate(cols) if c.lower() in ('time', 't')), None)
    if ti is not None and rows and all(ns(r[ti]) is not None for r in rows):
        nums = [i for i in range(len(cols)) if i != ti and all(isnum(r[i]) or r[i] is None for r in rows) and any(isnum(r[i]) for r in rows)]
        series = {}
        for r in rows:
            labels = {cols[i]: str(r[i]) for i in range(len(cols)) if i != ti and i not in nums and r[i] is not None}
            for i in nums:
                if r[i] is not None:
                    l = {**labels, 'field': cols[i]}
                    series.setdefault(json.dumps(l, sort_keys=True), {'labels': l, 'points': []})['points'].append({'t': ns(r[ti]), 'v': r[i]})
        if series:
            for s in series.values():
                s['points'].sort(key=lambda p: p['t'])
            return {'kind': 'series', 'series': list(series.values())}
    return {'kind': 'table', 'columns': cols, 'rows': rows}


def poll():
    driver()  # a bad driver stops it, so the card says so
    interval = int(setting('interval', '60'))
    return each(named(setting('queries'), 'SQL'), lambda name, q: poll_one(name, macros(q, time.time() - interval, time.time())))


def poll_one(name, q):
    cols, rows = run_sql(q)
    if not rows:
        return []
    v = next((x for x in rows[0] if isnum(x)), None)
    if v is None:
        raise Fail('no number in the first row')
    return [value_line(name, v)]


def query(frm, to, step):
    q = os.environ.get('ARG_Q', '').strip()
    if not q:
        raise Fail('give a query in q')
    return tabulate(*run_sql(macros(q, frm, to)))


if __name__ == '__main__':
    main()
