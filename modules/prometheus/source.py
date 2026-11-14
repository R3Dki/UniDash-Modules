#!/usr/bin/env python3
"""Prometheus for UniDash (and VictoriaMetrics, Mimir, Thanos, Cortex: anything with Prometheus's HTTP API).

  source.py poll    prints each query's current value as log lines, one per series
  source.py query   runs the PromQL in ARG_Q from ARG_FROM to ARG_TO every ARG_STEP seconds and prints it in the shape
                    of UniDash's /api/query: {"kind": "series", "series": [...]}, or {"error": "..."}
"""
import base64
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


# ---- Prometheus ----

def base():
    url = setting('url')
    if not re.match(r'https?://[^/]', url):
        raise Fail('set the URL, like http://localhost:9090')
    return url.rstrip('/')


def api(path, params):
    headers = {'Content-Type': 'application/x-www-form-urlencoded'}
    auth = setting('auth')
    if ' ' in auth:
        headers['Authorization'] = auth  # "Bearer …" or "Basic …" as it is
    elif ':' in auth:
        headers['Authorization'] = 'Basic ' + base64.b64encode(auth.encode()).decode()
    elif auth:
        headers['Authorization'] = 'Bearer ' + auth
    if setting('tenant'):
        headers['X-Scope-OrgID'] = setting('tenant')
    # POST, so long queries fit and stay out of proxies' logs.
    body = http(base() + path, urllib.parse.urlencode(params).encode(), headers)
    try:
        d = json.loads(body)
    except ValueError:
        raise Fail('the answer is not JSON: is the URL a Prometheus API?') from None
    if not isinstance(d, dict) or d.get('status') != 'success':
        raise Fail(d.get('error') if isinstance(d, dict) and d.get('error') else 'unexpected answer')
    return d.get('data') or {}


def poll():
    base()  # a missing URL stops it, so the card says so
    interval = setting('interval', '60')
    return each(named(setting('queries'), 'PromQL'), lambda name, q: poll_one(name, q.replace('$__interval', interval + 's')))


def poll_one(name, q):
    d = api('/api/v1/query', {'query': q})
    kind, result = d.get('resultType'), d.get('result') or []
    if kind in ('scalar', 'string'):
        samples = [({}, result[1])]
    elif kind == 'matrix':  # a range selector, like up[5m]: its newest value
        samples = [(s.get('metric', {}), s['values'][-1][1]) for s in result if s.get('values')]
    else:
        samples = [(s.get('metric', {}), s['value'][1]) for s in result]
    lines = []
    for metric, raw in samples:
        v = number(raw)
        if v is not None:  # NaN and ±Inf have no place in JSON
            lines.append(value_line(name, v, {k: x for k, x in metric.items() if k != '__name__'}))
    return lines


def query(frm, to, step):
    q = os.environ.get('ARG_Q', '').strip()
    if not q:
        raise Fail('give a PromQL query in q')
    q = q.replace('$__interval', f'{step:g}s')
    d = api('/api/v1/query_range', {'query': q, 'start': f'{frm:.3f}', 'end': f'{to:.3f}', 'step': f'{step:g}'})
    series = []
    for s in d.get('result') or []:
        points = [{'t': ns(t), 'v': v} for t, raw in s.get('values') or [] if (v := number(raw)) is not None]
        series.append({'labels': s.get('metric', {}), 'points': points})
    return {'kind': 'series', 'series': series}


if __name__ == '__main__':
    main()
