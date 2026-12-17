# UniDash-Modules

UniDash Modules Repository

Modules for [UniDash](http://192.168.1.51:3000/tony/UniDash). Each folder in `modules/` is one module, ready to develop or install. The folder name is the module's id.

```
modules/
  docker/      Docker and Podman containers: logs, events, state, stats; start, update, compose, exec and a shell
  firewall/    a firewall's traffic on the world map, by port and place, and its rules edited with roll-back: Linux, OPNsense, pfSense, MikroTik, OpenWrt, syslog
  files/       log files, through rotation, with multi-line entries
  influxdb/    InfluxDB queries: Flux, InfluxQL and SQL
  jaeger/      Jaeger spans: Thrift over UDP and HTTP, and gRPC
  jsonapi/     any JSON API, with paths to pick values out
  kubernetes/  a Kubernetes cluster: nodes, pods, workloads, events and logs; restart, scale, cordon, exec and a shell
  load/        load tests: virtual users in stages, checks and thresholds
  logs/        the systemd journal
  loki/        logs pushed with Loki's API (Promtail, Alloy, Fluent Bit, Vector, Docker's Loki driver)
  netmap/      a map of the network, found by itself (agents, SNMP, subnet scans, the ISP) and edited by hand
  notify/      notifications: ntfy, Telegram, email, Discord, Slack, Matrix, Pushover, Gotify, webhooks; on-call's channel
  otlp/        OpenTelemetry logs, traces and profiles, over HTTP and gRPC
  power/       Wake-on-LAN, shut down, restart, suspend and hibernate, and a panel of every PC
  probe/       synthetic checks: HTTP, steps, TCP, ping, DNS and certificate expiry
  prometheus/  PromQL from Prometheus, VictoriaMetrics, Mimir or Thanos
  pyroscope/   profiles pushed with Pyroscope's API: Pyroscope's SDKs and Grafana Alloy
  scheduler/   rules that press buttons and alert on log queries: once, on a schedule, on a weekly plan or when data changes
  solarofthings/  a solar inverter from the Solar of Things cloud: power, battery, load and every field, with its past data loaded on request
  sql/         read-only queries on PostgreSQL, MySQL, MariaDB or SQLite
  syslog/      syslog from routers, NAS boxes, firewalls (RFC 5424 and BSD, UDP and TCP)
  system/      everything about a machine: CPUs and cores, memory, drives, network, GPUs, sensors, what it is
  weather/     the weather now, the coming hours and the coming days
  zipkin/      Zipkin spans: v2 JSON and protobuf, v1 JSON
```

Every module is on UniDash's module format 1 (`"api": 1`): its widgets are JSON layouts, which draw it live on
dashboards and in PDF and PNG reports alike, with card options the dashboard's editor sets and choices each viewer
picks; lists people edit (rules, checks, queries, channels, scenarios) are records with forms in the widget; and a
`test.json` that `unidash module test` runs. See *Layouts*, *Records* and *Forms* in UniDash's docs/modules.md.
Modules with a program of their own (`system`, `netmap`, `weather`, `notify`, `logs`, `prometheus`, `influxdb`,
`jsonapi`) keep its Go source in `collector/`, standard library only, and ship it built for amd64, arm64 and armv7
(`build.sh`). `solarofthings`' program is in Rust (`collector/`, `cargo`); its `build.sh` builds amd64, and arm64 and
armv7 where cross-compiling tools are installed.

| Module | Runs on | Can | Needs |
|---|---|---|---|
| `docker` | server and agents | control, shell | a Docker or Podman socket; compose for its compose actions |
| `files` | server and agents | read | |
| `firewall` | server and agents | control, network | Linux: root, or rights to run nft, iptables or ufw; else a device's API or its syslog |
| `influxdb` | server | network | |
| `jaeger` | server | network | |
| `jsonapi` | server | network | |
| `kubernetes` | server and agents | control, shell, network | a kubeconfig, or a pod's service account (see its README) |
| `load` | server and agents | network | |
| `logs` | server and agents | read | `journalctl` |
| `loki` | server | network | |
| `netmap` | server and agents | network | |
| `notify` | server | network | |
| `otlp` | server | network | |
| `power` | server and agents | power, network | |
| `probe` | server and agents | network | |
| `prometheus` | server | network | |
| `pyroscope` | server | network | |
| `scheduler` | server | control | |
| `solarofthings` | server and agents | network | a Solar of Things account and the inverter's device ID |
| `sql` | server | network | |
| `syslog` | server | network | |
| `system` | server and agents | read | |
| `weather` | server and agents | network | |
| `zipkin` | server | network | |

The log modules (`docker`, `files`, `logs`, `loki`, `otlp`, `syslog`) send their lines to UniDash's log store, to search with LogQL in *Explore logs*; each folder's README.md says how to set it up. The trace modules (`otlp`, `zipkin`, `jaeger`) keep spans there too, to search with TraceQL in *Explore → Traces*. The profile modules (`otlp`, `pyroscope`) keep profiles there, to see as flame graphs in *Explore → Profiles* and from Grafana's Pyroscope data source.

The data-source modules (`prometheus`, `influxdb`, `sql`, `jsonapi`) keep their queries (jsonapi: paths) as records edited with forms in their widgets, with warning and critical thresholds each, and poll them into history tables keyed by query, so each query charts on its own and LogQL reads them (`avg_over_time({feed="server/prom"} | query_name="cpu" | unwrap query_value [5m])`; jsonapi's are `path_name` and `path_value`). They answer queries over a time range through their hidden `query` action, in the shape of UniDash's `/api/query`. Credentials stay secret settings. Version 1 polled values into the log store as log lines; those stay until they age out.

The `probe` and `load` modules test services from the outside, as Grafana's synthetic monitoring and k6 do: `probe` runs checks on a schedule (HTTP with timing phases, several requests in a row, TCP, ping, DNS, certificate expiry) and saves every run, for charts, alerts and SLOs; `load` runs load tests with virtual users and thresholds, started and stopped from its widget. UniDash's [docs/checks.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/checks.md) describes both.

## Installing

UniDash only comes with the agent's built-in `agent` module. Install the modules you want on each machine that should run them (the server or an agent) from a checkout of this repository:

```bash
sudo unidash module install modules/system modules/logs
```

It shows what each module can do and needs, then asks. It installs and approves the module, and restarts UniDash on that machine. To install modules along with UniDash itself, put their folders in a `modules` folder next to UniDash's `install.sh` before running it.

A module that needs another module on the same machine lists it in `depends` in its `module.json`. If that module is neither installed nor in the same command, nothing is installed.

### As a catalog

This repository is also a UniDash **catalog**: `catalog.json` names its publisher and public key, and the modules are in `modules/`. Add it under *Server settings → Modules* (its git URL, with the publisher key pinned), install modules on the server from there, and roll them out to agents from the *Fleet* page. Machines run them without approving each one once root trusts the publisher's key there:

```bash
sudo unidash policy trust -publisher Tony <the key from catalog.json>
```

UniDash's [docs/catalog.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/catalog.md) has the details.

### Signing (for the publisher)

Each module carries `module.sig`, the publisher's ed25519 signature over its name, version and files. `catalog.json` holds a **placeholder** key until the publisher makes one, so nothing here is signed yet. Once, outside this repository:

```bash
unidash catalog keygen -out ~/unidash-publisher.key
```

Keep that private key secret and backed up, and never commit it. Put the public key it prints into `catalog.json`. Then, after changing a module (and bumping its `version`), from a clean checkout:

```bash
unidash catalog sign -key ~/unidash-publisher.key .
git add -A && git commit -m "Sign modules"
```

It signs every module in `modules/` and refuses if `catalog.json` names another key. Only UniDash is needed.

## Developing

A module is a `module.json` (its settings, actions, records, forms and widgets' layouts), an executable `run` that prints one JSON message per line, a `README.md` and a `test.json`. UniDash's [docs/modules.md](http://192.168.1.51:3000/tony/UniDash/src/branch/main/docs/modules.md) describes the whole format.

To try changes, point a local server at this folder. Without a local policy file, modules aren't checked:

```bash
echo 'a-password' | unidash passwd -data ./data
```

```bash
unidash serve -data ./data -modules ../UniDash-Modules/modules -policy ./no-policy.json -tls=false
```

UniDash's tests also check these modules when this repository is checked out next to UniDash, or when `UNIDASH_MODULES` points at its `modules` folder. Check and test one with `unidash module check modules/<name>` and `unidash module test modules/<name>` (it draws its widgets into `preview.png`, as a report would).

## Scheduler

Add a server source with the `scheduler` module and put its widget on a dashboard. Rules are built in the widget's forms; each rule says **when** it runs, optionally **if** it should, and what it **does**:

- **When**: once (a date and time, or each day of a period at set times), repeating (every N minutes, hours, days, weeks, months or years, at times of day, on chosen days or days of the month, until a date, for a while or a number of times), a weekly plan (each day with its own times), or whenever a feed sends data (optionally only after the condition held for a while or for N readings, and again every so often while it holds).
- **If**: value checks (above, below, between, is, changed), "no data for a while", a time window, days of the week and dates, grouped as *all of*, *any of* and *not*, nested as deep as needed.
- **Do**: press another server source's button (with arguments and retries), wait, show a notice in the widget, send it through a `notify` source, or page one of UniDash's on-call escalation chains (through a route with `"chain"`, see `scheduler/README.md`).

Each rule shows with its state, next run and how its last run went; the History tab says what ran, why, and how it went. The module's second widget, *Alerts*, lists the alerts of rules on log queries (firing, pending and resolved), grouped by a label if you like. Anyone who may use the source's buttons can run a rule now, pause it or skip its next run (the module's `run`, `pause`, `resume` and `skip` actions, with the rule's id). Times follow the server's clock, daylight saving included. `cooldown` limits a rule to once in a while, and `catchUp` makes up a run missed while the scheduler was stopped.

- It only presses buttons of server sources: the power source passes a shutdown on to the PC's agent itself.
- Set the source's *Runs as* to a user, and the scheduler can only read and press what that user may; a dedicated user with only *Power: Shut down* is a good choice. Everything it presses shows in *Settings → Audit* and in the target's *Logs* as that user "through source scheduler".

Rules, routes, silences and quiet hours are the module's records, one row each, and the engine reads a change as soon as it's saved, without restarting. Who may edit rules, routing and silences are buttons of their own (*Server settings → Users*). A source made with version 1 kept its rules in its *Rules* setting (JSON, or the old one-rule-per-line format); the server moves them into the records the first time the source starts with version 3. The format is described at the top of UniDash's `schedule.go`.

The rules engine is built into UniDash (`unidash schedule`); this module runs it.

## Power: turning a PC on and off

1. Enable Wake-on-LAN in the PC's BIOS and network settings. It works over a cable; over Wi-Fi it almost never does.
2. Install an agent on the PC, and the `power` module on it.
3. Install the `power` module on the server too, and add a source with it: the PC's MAC address and its agent name.
4. Add a widget for that source.

*Turn on* sends the Wake-on-LAN packet from the server when the PC is on the server's network. When it isn't, the server asks every agent with the power module whether the PC is on theirs, and the one that is sends it. The server works out the PC's network from its IP: the *Hostname or IP* setting, or what the PC's agent last reported. If nobody can tell, the packet goes out from everywhere, which is harmless because only the PC with that MAC address wakes. Set *Other networks* to *off* to always send from the server.

*Shut down* and *Restart* go through the PC's agent. UniDash's agent installer lets the agent shut down and restart the machine through sudo for this, and nothing else.

## System, logs, weather and notify

- **system** reads `/proc` and `/sys` directly (every 2 seconds, or *Seconds between updates*). It has two widgets: *Overview* (meters that zoom with their card) and *CPU and memory* (a live chart that fills its card, starting from the last ten minutes of history). For temperatures it keeps the hottest sensor of each kind, by driver: `temps.cpu`, `temps.gpu` and `temps.disk`. Machines without sensors leave them empty.
- **logs** follows the systemd journal, optionally of some services (*Only these systemd units*), into UniDash's log store, labeled by unit and program, with the journal's levels. It remembers where it stopped, so restarts neither repeat nor miss entries, and while the server is away the agent keeps the lines on disk. Its widget is the log view the other log modules share: counts by level over the range, the lines, and filters by level, text and unit, for one machine or all of them. UniDash puts its users in the `systemd-journal` group so they can read the whole journal. It's a complete example of a log module (`"logs"` in `module.json`).
- **weather** asks Open-Meteo every 15 minutes, with no account or key, for a city or a latitude and longitude. Its widgets show the weather now, the coming hours and days, and its history. When Open-Meteo can't be reached it keeps showing the last forecast and says how old it is.
- **notify** sends through ntfy, Telegram, email, Discord, Slack, Matrix, Pushover, Gotify and webhooks. Its channels are made in its widget, each with a *Test* button; passwords and tokens go in its secret *Secrets* setting, and channels refer to them by name. The scheduler, on-call and reports send through it.

System and weather declare tables, so UniDash saves their history and charts their numbers.
