# Load test

Load tests from the server or any agent, as k6 does: virtual users in stages (ramp up, hold, ramp down) making HTTP
requests in order, with checks, think time and values carried from one answer into later requests, and thresholds
(p95 under a time, errors under a share, checks passed) that make a run pass or fail. The tests run inside the
`unidash` binary (`unidash load`), so it needs no other programs.

Install it where the requests should come from (`sudo unidash module install ./load`), add it as a server source or
configure it for an agent, put its widget on a dashboard and add a scenario with *New scenario*. Only test servers
you run or may test: to its target, a load test is a small denial-of-service.

## Scenarios

Each scenario is a row of the module's `scenarios` [records](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/modules.md#records),
edited in the widget's form, each source and agent with its own. *Start* reads the scenario as it starts, so a
change counts from the next run, without restarting anything. A scenario has:

- **Name**, and a **note** to say what it tests.
- **Users**: *the same number all along*, for some seconds, or *in stages*: up to 20, each moving the users evenly
  from where the last one left them to its number, over its seconds. The same number twice holds it; 0 ramps down.
- **Requests**: up to 50, which each user makes in order, again and again, with its own cookies and values, as a
  person in a browser would. Each has a URL, method, headers and body; the status codes that pass (200 to 399 by
  default; others count as errors); its checks: text the answer must contain, a regular expression it must match,
  and values it takes from the answer (`json:data.token`, `regex:name="csrf" value="([^"]+)"` or `header:Location`)
  for later requests as `${name}`; and how long the user waits after it.
- **Think time**: seconds each user waits after each request (1 by default; 0 sends them back to back).
- **Timeout** (10 seconds) and whether to skip checking certificates.
- **It passes when**: thresholds, all of which must hold. The time 95%, 99%, 90% or half of the requests take at
  most, the average or the slowest, in seconds; the share of failed requests at most (0.01 is 1%); the share of
  checks passed at least; requests a second over the run at least. Without any, a run with requests passes.

The form's *JSON* button shows a row as it's kept: a scenario as UniDash's
[docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md) describes it, with a `note`.

**Who may change what**, by the module's buttons in *Server settings → Users*:

| Button | Lets them |
|---|---|
| *Edit scenarios* (`edit-scenarios`) | add, change and delete scenarios |
| *Start*, *Stop* (`start`, `stop`) | start a scenario and stop the run going |

**Secrets**: tokens and passwords go in the *Secrets* setting, as `name=value` lines, and scenarios use them as
`${name}`; their values show as `***` in errors. Records, which anyone who may see the module can read, hold only
their names. Whoever may edit scenarios can send a secret wherever a request goes, so give *Edit scenarios* only to
people you'd trust with the secrets.

**Moving from the old setting**: a source or agent made with version 1 kept its scenario in the *Scenario* setting.
The engine moves it into the records the first time it starts with this version (as the row `s1`) and takes the
setting away. One that isn't JSON stays as it was, and the widget says so; add it again with *New scenario*.

## Starting and stopping

- **The widget**: *Start* on a scenario's row (it asks first), *Stop* while one runs. One run at a time per machine.
- **A rule**: a scheduler step pressing the source's *Start*, with `"args": {"scenario": "shop"}` (its name or key;
  without one, the only scenario there is), like a nightly test before the office opens. A scenario given there as
  JSON instead (up to 4 KB) runs too, but without the secrets: anyone who may press *Start* can write one.
- **The API**: `POST /api/feeds/office/load/actions/start` with `{"args": {"scenario": "shop"}}`.

*Most users* (50) and *Longest run* (600 seconds) keep a small machine from flattening itself: a scenario past them is
refused before it starts, saying which. Raise them where the machine can take more. Saving the module's settings
restarts it, which ends a run.

**Restricted sources**: as a server source of an organization other than the main one, requests may not reach the
server itself, loopback or link-local addresses (cloud metadata), unless a server admin allows it for the source.
Every address is checked as it's connected to, after names are looked up and redirects followed.

## Settings

- *Secrets*: `name=value` lines, used as `${name}` in the scenarios. Changing the other settings keeps them.
- *Most users*: 50 by default, the most virtual users a run may have on this machine.
- *Longest run*: 600 seconds by default.

## The widget

At the top: the state (*Idle*, *Running*, *Passed*, *Failed* or *Stopped*), the scenario, the last error, *Stop*
while it runs, and its progress. Under it:

- **The run**, going or the last one: users, requests a second, p95 and errors, and charts of the run from its start:
  requests a second, errors and users, and latency (which percentiles, viewers pick in the corner menu).
- **Its thresholds**: each with its limit, its value (so far, while it runs) and whether it passes.
- **Scenarios**: each with *Start*, and in its ⋯ menu *Edit*, *Duplicate* and *Delete*; *New scenario* adds one.
- **Past runs**: the last 50, the newest first: when, which scenario, how it came out, how long, users, requests,
  requests a second, p95 and the share of errors.
- **Charts over the time range**: requests a second, users and errors, from the module's history.

Options, in the card's *Edit* dialog: *Show* picks the parts (all but the charts over the time range by default), and
*Buttons to add, edit and delete scenarios* (on by default) shows them to viewers who may edit. Reports draw the same.

## What it sends

`{"state": "idle", "users": 0, "rps": 0, "errors": 0}` as it starts (with `problem` when something's wrong with its
scenarios), then while a run goes, every second:

```json
{"state": "running", "run": 1763200000000, "scenario": "shop", "scenario_id": "s1", "elapsed": 12, "planned": 165,
 "progress": 7.3, "users": 8, "rps": 7.9, "errors": 0, "p50": 0.021, "p95": 0.06, "p99": 0.09, "checks": 1,
 "thresholds": [{"name": "p95", "must": "at most", "limit": 0.5, "value": 0.06, "ok": true}],
 "timeline": [{"t": 1, "users": 1, "rps": 0.9, "p50": 0.02, "p95": 0.05, "p99": 0.05, "errors": 0}, ...]}
```

`run` is when it started (Unix milliseconds), `rps` and `errors` that second's, `last_error` the last failure's
reason, `thresholds` how they stand so far, and `timeline` the run's seconds for the charts (up to 120 points: in a
long run each holds a few seconds, the slowest p95 and p99, the most users, the errors added up). When it ends, a
summary of the whole run, saved in the module's `runs` table and kept in its `results` records:

```json
{"table": "runs", "state": "passed", "run": 1763200000000, "scenario": "shop", "scenario_id": "s1", "duration": 165,
 "users": 20, "requests": 2490, "errors": 3, "error_share": 0.0012, "rps": 15.1, "avg": 0.03, "p50": 0.021,
 "p90": 0.05, "p95": 0.06, "p99": 0.09, "max": 0.4, "checks": 0.998, "passed": true, "thresholds": [...], "timeline": [...]}
```

`state` is `passed` or `failed` by the thresholds, or `stopped` when it was stopped early; `users` is the most there
were at once. Times are seconds, shares 0 to 1. The seconds and the summaries chart like any history:
`max_over_time({feed="office/load"} | scenario="shop" | unwrap p95 [1m])`, or
`last_over_time({feed="office/load"} | unwrap runs_rps [1d]) by (runs_scenario)`.

## Running it by hand

```bash
unidash load -run shop.json    # exits 0 if the run passed, 1 if not: usable in a deploy script
```

Secrets come from `$SETTING_SECRETS`, and the limits from `$SETTING_MAX_USERS` and `$SETTING_MAX_DURATION`.
