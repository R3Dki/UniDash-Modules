#!/usr/bin/env python3
"""InfluxDB for UniDash: Flux (2.x, through /api/v2/query), InfluxQL (1.x, or 2.x and 3.x through /query) and SQL
(3.x, through /api/v3/query_sql).

  source.py poll    prints each query's latest values as log lines, one per series
  source.py query   runs the query in ARG_Q from ARG_FROM to ARG_TO (step ARG_STEP) and prints it in the shape of
                    UniDash's /api/query: {"kind": "series", ...} or {"kind": "table", ...}, or {"error": "..."}
"""
import csv
import io
import json
import math
import os
import re
import sys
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


# ---- InfluxDB ----

def base():
    url = setting('url')
    if not re.match(r'https?://[^/]', url):
        raise Fail('set the URL, like http://localhost:8086')
    return url.rstrip('/')


def headers(scheme):
    token = setting('token')  # InfluxDB 1.x takes user:password here
    return {'Authorization': f'{scheme} {token}'} if token else {}


def need(key, what):
    v = setting(key)
    if not v:
        raise Fail(f'set the {what}')
    return v


def isnum(v):
    return isinstance(v, (int, float)) and not isinstance(v, bool)


def macros(q, frm, to, step):
    """Grafana's time macros: v.timeRangeStart, v.timeRangeStop and v.windowPeriod (Flux); $timeFilter or
    $__timeFilter (InfluxQL and SQL: the range as a condition on time); $__interval (the step, like 60s); $__from and
    $__to (unix seconds)."""
    iso = lambda t: time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(t))
    cond = (f'time >= to_timestamp({frm:.0f}) AND time <= to_timestamp({to:.0f})' if setting('language') == 'sql'
            else f'time >= {frm:.0f}s AND time <= {to:.0f}s')
    for k, v in (('v.timeRangeStart', iso(frm)), ('v.timeRangeStop', iso(to)), ('v.windowPeriod', f'{step:.0f}s'),
                 ('$__timeFilter', cond), ('$timeFilter', cond), ('$__interval', f'{step:.0f}s'),
                 ('$__from', f'{frm:.0f}'), ('$__to', f'{to:.0f}')):
        q = q.replace(k, v)
    return q


# Flux

SKIP = {'result', 'table', '_start', '_stop'}  # columns that aren't data


def flux(q):
    """Runs Flux, returning its tables: [{'cols', 'key' (which columns are its group key), 'rows'}]."""
    org = need('org', 'organization (org), which Flux needs')
    body = json.dumps({'query': q, 'type': 'flux', 'dialect': {'header': True, 'annotations': ['datatype', 'group']}})
    text = http(base() + '/api/v2/query?' + urllib.parse.urlencode({'orgID' if re.fullmatch(r'[0-9a-f]{16}', org) else 'org': org}),
                body.encode(), {**headers('Token'), 'Content-Type': 'application/json', 'Accept': 'application/csv'})
    tables, types, key, cols = {}, [], [], None
    for rec in csv.reader(io.StringIO(text.decode('utf-8', 'replace'))):
        if not any(rec):  # a blank line ends a block; the next one brings its own annotations
            types, key, cols = [], [], None
        elif rec[0] == '#datatype':
            types, cols = rec[1:], None
        elif rec[0] == '#group':
            key = [g == 'true' for g in rec[1:]]
        elif rec[0].startswith('#'):
            continue
        elif cols is None:
            cols = rec[1:]
        else:
            row = rec[1:]
            if 'error' in cols and 'table' not in cols:  # the query failed after the answer began
                raise Fail(row[cols.index('error')] or 'the query failed')
            vals = [convert(v, types[i] if i < len(types) else '') for i, v in enumerate(row)]
            ident = (row[cols.index('result')] if 'result' in cols else '', row[cols.index('table')] if 'table' in cols else '', tuple(cols))
            tables.setdefault(ident, {'cols': cols, 'key': key + [False] * len(cols), 'rows': []})['rows'].append(vals)
    return list(tables.values())


def convert(v, typ):
    if v == '':
        return None
    if typ in ('double', 'long', 'unsignedLong'):
        return number(v)
    if typ == 'boolean':
        return v == 'true'
    return v  # times stay RFC 3339 text: tables show them as they are


def flux_series(t):
    """A Flux table as series: labels from its group key, one series per number column outside it (labeled _field
    when it isn't _value). Points have t None when the table has no _time, like after mean()."""
    cols, rows, key = t['cols'], t['rows'], t['key']
    ti = cols.index('_time') if '_time' in cols else None
    labels = {c: str(rows[0][i]) for i, c in enumerate(cols) if key[i] and c not in SKIP and rows[0][i] is not None}
    out = []
    for i, c in enumerate(cols):
        if i != ti and not key[i] and c not in SKIP and any(isnum(r[i]) for r in rows):
            out.append({'labels': labels if c == '_value' else {**labels, '_field': c},
                        'points': [{'t': None if ti is None else ns(r[ti]), 'v': r[i]} for r in rows if isnum(r[i])]})
    return out


def flux_table(tables):
    cols = []
    for t in tables:
        cols += [c for c in t['cols'] if c not in ('result', 'table') and c not in cols]
    return {'kind': 'table', 'columns': cols, 'rows': [[dict(zip(t['cols'], r)).get(c) for c in cols] for t in tables for r in t['rows']]}


# InfluxQL

def influxql(q):
    """Runs InfluxQL, returning its series: [{name, tags, columns, values}], times in milliseconds."""
    params = {'db': need('bucket', 'bucket (the database, for InfluxQL)'), 'q': q, 'epoch': 'ms'}
    # GET, where InfluxDB 1.x refuses anything but reads.
    try:
        d = json.loads(http(base() + '/query?' + urllib.parse.urlencode(params), None, headers('Token')))
    except ValueError:
        raise Fail('the answer is not JSON: is the URL an InfluxDB API?') from None
    if d.get('error'):
        raise Fail(d['error'])
    out = []
    for r in d.get('results') or []:
        if r.get('error'):
            raise Fail(r['error'])
        out += r.get('series') or []
    return out


def ql_series(s):
    """An InfluxQL series as UniDash series, one per number column; None when it has no time column (SHOW …)."""
    cols, rows = s.get('columns') or [], s.get('values') or []
    if not cols or cols[0] != 'time':
        return None
    labels = {'measurement': s.get('name', ''), **(s.get('tags') or {})}
    return [{'labels': {**labels, 'field': c}, 'points': [{'t': r[0] * 10**6, 'v': r[i]} for r in rows if isnum(r[i])]}
            for i, c in enumerate(cols) if i and any(isnum(r[i]) for r in rows)]


def ql_table(ss):
    many = len(ss) > 1  # like SHOW TAG KEYS: a series per measurement
    cols = (['name'] if many else []) + ((ss[0].get('columns') or []) if ss else [])
    return {'kind': 'table', 'columns': cols, 'rows': [([s.get('name')] if many else []) + r for s in ss for r in s.get('values') or []]}


# SQL (InfluxDB 3)

def influx_sql(q):
    """Runs SQL, returning its columns and rows."""
    body = json.dumps({'db': need('bucket', 'bucket (the database)'), 'q': q, 'format': 'json'}).encode()
    try:
        rows = json.loads(http(base() + '/api/v3/query_sql', body, {**headers('Bearer'), 'Content-Type': 'application/json'}))
    except ValueError:
        raise Fail('the answer is not JSON: is the URL an InfluxDB 3 API?') from None
    if not isinstance(rows, list):
        raise Fail('unexpected answer')
    cols = []
    for r in rows:
        cols += [c for c in r if c not in cols]
    return cols, [[r.get(c) for c in cols] for r in rows]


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


# poll and query

def language():
    lang = setting('language', 'flux')
    if lang not in ('flux', 'influxql', 'sql'):
        raise Fail('the language is flux, influxql or sql')
    return lang


def poll():
    base()  # a missing URL or a bad language stops it, so the card says so
    language()
    interval = int(setting('interval', '60'))
    return each(named(setting('queries'), 'query'), lambda name, q: poll_one(name, macros(q, time.time() - interval, time.time(), interval)))


def poll_one(name, q):
    lang = language()
    if lang == 'flux':
        pairs = [(s['labels'], s['points'][-1]['v']) for t in flux(q) for s in flux_series(t)]
    elif lang == 'influxql':  # each series' last row, its first number
        pairs = [(s.get('tags') or {}, v) for s in influxql(q) for v in [next((x for x in (s.get('values') or [[]])[-1][1:] if isnum(x)), None)] if v is not None]
    else:  # the first number in the first row
        cols, rows = influx_sql(q)
        pairs = [({}, v) for v in [next((x for x in (rows or [[]])[0] if isnum(x)), None)] if v is not None]
    return [value_line(name, v, labels) for labels, v in pairs]


def query(frm, to, step):
    q = os.environ.get('ARG_Q', '').strip()
    if not q:
        raise Fail('give a query in q')
    q, lang = macros(q, frm, to, step), language()
    if lang == 'flux':
        tables = flux(q)
        series = [s for t in tables for s in flux_series(t)]
        if series and all('_time' in t['cols'] for t in tables):
            return {'kind': 'series', 'series': series}
        return flux_table(tables)
    if lang == 'influxql':
        ss = influxql(q)
        conv = [ql_series(s) for s in ss]
        if ss and None not in conv:
            return {'kind': 'series', 'series': [x for c in conv for x in c]}
        return ql_table(ss)
    return tabulate(*influx_sql(q))


if __name__ == '__main__':
    main()
