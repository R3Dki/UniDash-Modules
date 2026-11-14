#!/usr/bin/env python3
"""Any JSON API for UniDash: GETs a URL and picks values out of the answer with paths.

  source.py poll    prints each path's value as log lines
  source.py query   fetches for the range ARG_FROM to ARG_TO and prints the paths in ARG_Q (or the paths setting) as
                    series in the shape of UniDash's /api/query: {"kind": "series", ...}, or {"error": "..."}

A path is keys and indexes: status.temp, items[0].value, items[-1] (the last), ["key with.dots"], load.0, and [*] for
every item. "items[*].value @ items[*].time" pairs each item's value with its time, so the query gives a series.
"""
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


# ---- JSON API ----

ALL = object()  # [*]
PART = re.compile(r'\.?([^.\[\]\s"]+)|\[(\*|-?\d+|"(?:[^"\\]|\\.)*")\]')


def parse_path(p):
    p = p.strip()
    p = p[1:] if p.startswith('$') else p  # JSONPath's root
    parts, i = [], 0
    while i < len(p):
        m = PART.match(p, i)
        if not m:
            raise Fail(f'can\'t read the path at "{p[i:]}"')
        key, index = m.groups()
        parts.append(key if key is not None else ALL if index == '*' else json.loads(index) if index[0] == '"' else int(index))
        i = m.end()
    return parts


def spec(text):
    """A paths line's "values-path [@ times-path]"."""
    values, *times = re.split(r'\s+@\s+', text, maxsplit=1)
    return parse_path(values), parse_path(times[0]) if times else None


def walk(data, parts):
    """Every value at the path ([*] can give several)."""
    vals = [data]
    for k in parts:
        nxt = []
        for v in vals:
            if k is ALL:
                nxt += v if isinstance(v, list) else list(v.values()) if isinstance(v, dict) else []
            elif isinstance(v, dict) and isinstance(k, str):
                if k in v:
                    nxt.append(v[k])
            elif isinstance(v, list) and (isinstance(k, int) or re.fullmatch(r'-?\d+', k)):
                if -len(v) <= int(k) < len(v):
                    nxt.append(v[int(k)])
        vals = nxt
    return vals


def pairs(data, vp, tp):
    """(time in ns, value) for each item the paths' last shared [*] goes through."""
    cut = max((i + 1 for i, k in enumerate(vp) if k is ALL), default=0)
    if tp[:cut] != vp[:cut]:
        raise Fail('the time path must start like the value path, up to its last [*]')
    out = []
    for item in walk(data, vp[:cut]):
        v, t = walk(item, vp[cut:]), walk(item, tp[cut:])
        if v and t and (tn := ns(t[0])) is not None:
            out.append((tn, v[0]))
    return out


def pick(data, vp, tp):
    """The latest value: the newest by time, else the last one found."""
    if tp:
        found = pairs(data, vp, tp)
        v = max(found, key=lambda p: p[0])[1] if found else None
    else:
        found = walk(data, vp)
        v = found[-1] if found else None
    if not found:
        raise Fail('not found in the answer')
    n = number(v)
    if n is not None:
        return n
    if isinstance(v, str):
        return v[:200]
    raise Fail('not a number or text: ' + json.dumps(v)[:60])


def url():
    u = setting('url')
    if not re.match(r'https?://[^/]', u):
        raise Fail('set the URL, like https://api.example.com/status')
    return u


def headers():
    out = {'Accept': 'application/json'}
    for n, line in enumerate(setting('headers').splitlines(), 1):
        line = line.strip()
        if line and not line.startswith('#'):
            k, colon, v = line.partition(':')
            if not colon or not re.fullmatch(r"[!#$%&'*+.^_`|~0-9A-Za-z-]+", k.strip()):
                raise Fail(f'headers, line {n}: write it as Name: value')  # never the value: it's secret
            out[k.strip()] = v.strip()
    return out


def fetch(frm, to):
    body = http(url().replace('$__from', f'{frm:.0f}').replace('$__to', f'{to:.0f}'), None, headers())
    try:
        return json.loads(body)
    except ValueError:
        raise Fail('the answer is not JSON') from None


def specs(text):
    return [(name, spec(rest)) for name, rest in named(text, 'path')]


def poll():
    url(), headers()  # bad settings stop it, so the card says so
    paths = specs(setting('paths'))
    if not paths:
        return []
    interval = int(setting('interval', '60'))
    try:
        data = fetch(time.time() - interval, time.time())
    except Fail as e:
        return [error_line(name, e) for name, _ in paths]
    return each(paths, lambda name, s: [value_line(name, pick(data, *s))])


def query(frm, to, step):
    q = os.environ.get('ARG_Q', '').strip()
    paths = specs(q or setting('paths')) if not q or re.match(r'[A-Za-z_][\w.-]{0,63}\s*:', q) else [('value', spec(q))]
    if not paths:
        raise Fail('give a path in q, or set paths')
    data, now = fetch(frm, to), time.time_ns()
    series = []
    for name, (vp, tp) in paths:
        if tp:
            points = sorted(({'t': t, 'v': n} for t, v in pairs(data, vp, tp) if (n := number(v)) is not None), key=lambda p: p['t'])
        else:
            found = walk(data, vp)
            n = number(found[-1]) if found else None
            points = [] if n is None else [{'t': now, 'v': n}]
        series.append({'labels': {'name': name}, 'points': points})
    return {'kind': 'series', 'series': series}


if __name__ == '__main__':
    main()
