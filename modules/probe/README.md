# Probe

Synthetic checks on a schedule, from the server or any agent: HTTP (with its timing phases: DNS, connect, TLS and
first byte), several HTTP requests in a row with values carried from one answer to the next, TCP, ping, DNS and
certificate expiry. The checks run inside the `unidash` binary (`unidash probe`), so it needs no other programs.

Install it where the checks should run from (`sudo unidash module install ./probe`), then add it as a server source,
or configure it for an agent. Put its widget on a dashboard and add checks with *New check*.

## Checks

Each check is a row of the module's `checks` [records](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/modules.md#records),
edited in the widget's form, each source and agent with its own. The probe reads them as it starts and again as
soon as one changes, without restarting: a check nobody changed carries on, a changed one starts again, and a deleted
one stops. Every change by a person is in the audit log.

A check has:

- **Name**: letters, digits, `_` and `-`. Rules reach it by it, as `checks.<name>`, so two checks can't share one.
- **Group**: optional, like `web` or `office`. The widget lists checks by group, and a viewer can show one group.
- **On**: a check that's off stays in the list, but doesn't run.
- **What it checks**, one of:
  - *A web page or API* (HTTP): the URL; the method, headers and body; the status codes that pass (like `200`,
    `200-299,301` or `2xx`; 200 to 399 by default); text the answer must contain, or a regular expression it must
    match; how many redirects to follow (10 by default; 0 takes a redirect as the answer); and whether to skip
    checking the certificate.
  - *Several requests in a row*: up to 20 steps, each a request with the options above, in order, with cookies
    carried from one to the next as a browser does. *Takes from the answer* names values a step takes (`json:data.token`,
    `regex:id=(\d+)` or `header:Location`), which later steps use as `${token}` in their URL, headers, body and text
    to find. It fails at the first step that fails, saying which.
  - *A TCP port*: `host:port`, text to send once connected, and text the answer must contain.
  - *Ping*: the host and how many pings (3). Where the machine allows no ICMP for the service's user, it connects to
    a TCP port instead (80, or the one you give), and says so. To allow pings:
    `echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/90-ping.conf && sudo sysctl --system`.
  - *A DNS name*: the record (A, AAAA, CNAME, MX, TXT, NS or SRV), the resolver to ask (the machine's own by
    default), and answers it must have.
  - *A certificate's expiry*: the host (port 443 by default), and how many days left are too few (7). HTTPS checks
    report their certificate's days left too.
- **Seconds between runs** (the module's setting, 60, by default) and **seconds a run may take** (10, at most 120).

The form's *JSON* button shows a row as it's kept: the kind's options are an object in that kind's column, `http`,
`steps`, `tcp`, `ping`, `dns` or `cert`, written as UniDash's [docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md)
describes them. A script can write rows through the records API too:

```sh
unidash api PUT /api/feeds/server/probe/records/checks/site '{"name": "site", "group": "web", "http": {"url": "https://example.com/health", "match": "ok"}}'
```

A row that's wrong (a host without its port, a bad regular expression) shows in the list as *Can't run*, saying why.

**Who may change what**, by the module's buttons in *Server settings → Users*:

| Button | Lets them |
|---|---|
| *Edit checks* (`edit-checks`) | add, change and delete checks |
| *Run now* (`run`) | run a check, or all of them, at once |

**Secrets**: tokens and passwords go in the *Secrets* setting, as `name=value` lines, and checks use them as
`${name}`. Their values never show in what the probe prints (`***` instead, for values of 4 characters or more), and
records, which anyone who may see the module can read, hold only their names. Whoever may edit checks can send a
secret wherever a check goes, so give *Edit checks* only to people you'd trust with the secrets.

**Moving from the old setting**: a source or agent made with version 1 kept its checks in the *Checks* setting. The
probe moves them into the records the first time it starts with this version (as rows `c1`, `c2`… in their order)
and takes the setting away. A setting it can't read stays as it was, and the widget says what's wrong with it; add
those checks again with *New check*.

**Restricted sources**: as a server source of an organization other than the main one, checks may not reach the
server itself, loopback or link-local addresses (cloud metadata), unless a server admin allows it for the source: such
a check fails with "… is internal to the server". Every address is checked as it's connected to, after names are
looked up and redirects followed.

## Settings

- *Secrets*: `name=value` lines, used as `${name}` in the checks. Changing the other settings keeps them.
- *Seconds between runs*: 60 by default, for checks that don't say.

## The widget

At the top: how many checks are up, how many fail, *Run all* and *New check*. Under it, the checks, then charts.
Viewers pick in its bar which checks to list: all of them or those in one state (*Down*, *Can't run*, *Up*,
*Waiting*, *Off*), and of all groups or one.

- **The checks**: each one's state (*Up*, *Down*, *Waiting* for its first run, *Off*, or *Can't run*), name, group,
  target (a link, for a web page or API), latest time, its certificate's days left, since when it's up or down, its
  last error and when that was.
  *Run now* runs it at once and says how it went; its ⋯ menu has *Edit*, *Duplicate* and *Delete*.
- **Latency**: each check's time over the dashboard's time range.
- **Uptime**: each check's share of runs that passed, over the time range, with a table of each one's *Mean*: its
  uptime over the whole range.
- **Uptime of one check, as a grid**: cells over the time range, amber below 99.9% and red below 99%.
- **HTTP phases of one check**: DNS, connect, TLS, first byte and the whole time.
- **Certificates**: the checks with one, the soonest to expire first, amber under 21 days and red under 7.

The one check is picked in the corner menu. Options, in the card's *Edit* dialog:

- *Checks as*: a table, a short table (state, name, latency and error), a list, or not shown.
- *Show*: which of the charts and lists below the checks; latency and uptime by default.
- *Buttons to add, edit and delete checks*: on by default, for viewers who may edit them.

Reports draw the same, with the options of the card and the choices' defaults.

## What it sends

One message per run of a check, saved in the module's history:

```json
{"check": "site", "type": "http", "target": "https://example.com/health", "up": 1, "uptime": 100, "duration": 0.231,
 "dns": 0.012, "connect": 0.02, "tls": 0.045, "ttfb": 0.18, "status": 200, "days_left": 63.2,
 "down": 0, "checks": {"site": 1, "nas": 1}, "total": 2, "passing": 2, "list": [...], ...}
```

- `check`, `type`, `target`: which check, its kind, and what it checks.
- `up`: 1 if it passed, 0 if not; `uptime` is the same as 100 or 0, so its average over a while is the uptime in %.
- `duration` (for ping, the average round trip), `dns`, `connect`, `tls` and `ttfb` (from the start, of the last
  answer): seconds. `status`: the HTTP status. `days_left`: days until the first certificate expires. `loss`: for
  ping, the share of pings with no answer. `answers`: for DNS, what came back. `steps`: for several requests, each
  one's `name`, `status`, `duration` and `error`.
- `error`: why it failed, in words; `note`: what it did instead, like a TCP connection for a ping.
- `down`: how many checks fail now; `checks`: each one's latest `up`, so a rule can watch one (`desk/probe checks.site`).
- For the widget, not saved: `total` and `passing`; `list`, every check by group and name (`id`, `name`, `group`,
  `type`, `target`, `state`, `took`, `days`, `error`, `last_error`, `failed_at`, `since`, `at`; times in Unix
  seconds); `certs`, by days left; and `problem`, when the checks can't be read or the old setting couldn't move.

When the checks change without a run, it sends a message with only those.

Every run is a row of the feed's history, kept apart by check, so LogQL charts, alerts and SLOs use them:
`min_over_time({module="probe"} | unwrap up [3m]) by (agent, check)`, or `avg_over_time({feed="desk/probe"} |
check="site" | unwrap uptime [30d])` for a month's uptime. UniDash's
[docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md) has more examples.

## From several places

Install the probe on several agents and each one is a feed of its own (`home/probe`, `office/probe`), with its own
checks: a card each shows how things look from there. A card of `*/probe` compares them: a row per machine, with
whether all its checks are up, how many are, how many it has, and its problem if it has one. Queries tell them apart
by `agent`.

## Running it by hand

```bash
unidash probe -once -checks 'site: https://example.com
gw: ping 192.168.1.1'
```

`-checks` takes checks as the old setting did, one per line as `name: target` or a JSON list; `-once` runs each once
and exits.
