# Load test

Load tests from the server or any agent, as k6 does: virtual users in stages (ramp up, hold, ramp down) making HTTP
requests in order, with checks, think time and values carried from one answer into later requests, and thresholds
(p95 under a time, errors under a share, checks passed) that make a run pass or fail. It runs `unidash load`, so it
needs no other programs.

Write the scenario in the *Scenario* setting:

```json
{"name": "home page", "stages": [{"duration": 30, "target": 20}, {"duration": 60, "target": 20}, {"duration": 10, "target": 0}],
 "requests": [{"url": "https://example.com/", "match": "Welcome"}], "think": 1,
 "thresholds": {"p95": 0.5, "errors": 0.01}}
```

Press *Start* on its widget (or from a rule, or the API, with a `scenario` argument to run another one) and watch
requests a second, users and p95 latency live; *Stop* ends it early. At the end the widget shows the summary, each
threshold passed or failed. The seconds and the summaries are saved, to chart later.

*Most users* (50) and *Longest run* (600 seconds) keep a small machine from flattening itself; raise them where the
machine can take it. Only test servers you run or may test.

UniDash's [docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md) describes scenarios,
thresholds and what each run reports.
