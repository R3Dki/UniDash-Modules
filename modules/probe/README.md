# Probe

Synthetic checks on a schedule, from the server or any agent: HTTP (with its timing phases: DNS, connect, TLS and
first byte), several HTTP requests in a row with values carried from one answer to the next, TCP, ping, DNS and
certificate expiry. It runs `unidash probe`, so it needs no other programs.

Write the checks in the *Checks* setting, one per line:

```
site: https://example.com/health
nas: tcp nas.lan:445
gateway: ping 192.168.1.1
mail: dns example.com MX @1.1.1.1
shop: cert shop.example.com
```

or as a JSON list with every option (methods, headers, bodies, expected status and text, redirects, steps, expected
DNS answers, days left). Tokens and passwords go in *Secrets* as `name=value` lines, used as `${name}`.

Every run is saved with `up`, `duration` and its phases, `status`, `days_left` and the reason it failed, so charts,
alerts and SLOs use them like any feed: `min_over_time({module="probe"} | unwrap up [3m]) by (agent, check)`.
The widget shows each check's status, latest time, a sparkline and days left; on a `*/probe` card, every agent with
the module is a column, to compare the same checks from several places.

Ping needs ICMP: allowed without root where `net.ipv4.ping_group_range` includes the service's group. Elsewhere it
connects to a TCP port instead (80 by default) and says so.

UniDash's [docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md) describes every
option, what each run reports, and examples of alerts and SLOs.
