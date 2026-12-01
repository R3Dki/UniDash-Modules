# Pyroscope

Takes profiles into UniDash's log store, from Pyroscope's SDKs (Go, Python, Ruby, .NET, Rust…) and Grafana Alloy,
as a Pyroscope server would. Add it under *Server settings → Server sources*. It runs `unidash receive pyroscope`.
UniDash merges them into flame graphs (*Explore → Profiles*) and answers Grafana's Pyroscope data source; its
`docs/profiles.md` has the rest.

- `POST /ingest` on `:4040` by default, as Pyroscope's SDKs send: a pprof (gzipped or not), a multipart body
  (`profile`, `prev_profile`, `sample_type_config`), folded stacks (`main;work;spin 120` a line), or a Java Flight
  Recorder recording (`format=jfr`, as the Java agent sends it, with its `labels`): CPU or wall clock samples,
  allocations, live objects, monitor waits, parking and slow socket and file I/O each become a profile.
- `push.v1.PusherService/Push`, as Grafana Alloy's `pyroscope.write` sends: Connect with protobuf or JSON, or gRPC.
- **Push key**: when set, senders send `Authorization: Bearer KEY`, or basic auth with the key as password (the
  SDKs' `BasicAuthPassword`, Alloy's `basic_auth`). Without one, anyone who can reach the port can push.
- What goes where: `/ingest`'s `name` is `app.cpu{env=prod,region=eu}`: the app is the `service_name`, a known ending
  (`.cpu`, `.alloc_space`, `.inuse_objects`, `.goroutines`, `.mutex_count`, `.block_duration`…) names the profile,
  and the braces hold labels. Alloy's labels come as they are, `service_name` and `__name__` among them. A profile
  with several sample types is kept as one per type (`process_cpu:cpu:nanoseconds:cpu:nanoseconds`,
  `memory:inuse_space:bytes:space:bytes`…). Of the other labels, `env`, `region`, `namespace` and `instance` label
  its stream; keep the list short, with few values each (edit `profiles.labels` in `module.json` to change it).
- Profiles Alloy sends whole (`__delta__="false"`: Go's allocations, mutex and block profiles, counted since the
  program started) are kept as the difference from the one before of the same series; the first of each only starts
  the count, as does the first after more than an hour without one. The last one of each series is saved in the
  module's state folder, so a restart carries on.

## Settings

- **Listen on**: the address and port, `:4040` by default.
- **Push key** (secret): when set, senders must send it as a bearer token (`Authorization: Bearer KEY`) or a basic
  auth password. Empty: anyone who can reach its ports can push.

## Its widgets

*Add widget* offers one card with everything in tabs, and a card for each part on its own. The tabbed card is
for dashboards: its *Show* option (in the card's *Edit* dialog) picks its tabs, and whether the link to Explore
shows under them. A report draws a card's tabs one after another inside the card, so for reports add the cards
of the parts you want instead: each one is sized for what it shows.

- **What comes in**: how many profiles come a second (or a minute, when fewer than one a second come), and the
  requests it refused, with the latest reason; under them, the last hour by minute.
- **Over time**: a chart over the dashboard's time range, picked in its *Edit* dialog: what comes in a minute,
  or by service profiles a minute (a line for each, up to 32). The tabbed card's *Over time* tab shows both.
- **Services**: each service that sent something in the last day: profiles in the last minute and their kinds; and
  when it was last seen. A chart above compares them.
- **Hottest functions**: for each service and kind of profile (CPU, memory in use, allocations…), the 10
  functions it spends most in lately, as a share: in the function itself (self), and with all it calls
  (total).
- **Flame graph**: where a service's profiles of one kind (both picked in its *Edit* dialog) spend their time
  lately, as a flame graph hanging from the top: its biggest functions, as many as fit.
- **Refused requests**: the 20 latest pushes it refused: when, from which address, over what (HTTP, gRPC), the
  request, the status it answered, and why: no push key or the wrong one, a path it doesn't take (a sender pointed at
  the wrong place, or sending metrics), a body it couldn't read.

*Lately* means the last few minutes, the latest counting most: those figures fade by half every 5 minutes.
*In the last minute* is exact. Flame graphs of the profiles are in *Explore → Profiles*.

## What it keeps for its widgets

While it runs as a server source, the receiver writes what it took in into its own records every 15 seconds
(see *Records* in UniDash's `docs/modules.md`), so its widgets show it on dashboards and in reports, and it
carries on from them after a restart. Only the module writes them, and whoever may see the source may read
them, through the widgets or the API (`/api/feeds/server/<source>/records/<table>`). Times are Unix
milliseconds, durations milliseconds.

| Table | Its rows |
|---|---|
| `intake` | one for each kind of thing that comes in, keyed `4-profiles` and `5-refused`, in that order: `label`, `value` and `sub` (the texts the widget shows), `tone`, `rate` (a second, over the last minute), `minute` (how many in the last minute), `total` (since it started) and `last` (when the latest came). |
| `services` | one for each service seen in the last day, keyed by its name: `profiles` (in the last minute), `kinds`, `first` and `last` (seen) |
| `minutes` | one for each minute of the last hour since it started, keyed by its start in Unix seconds: `t`, `profiles`, `refused` |
| `flames` | one for each service and kind of profile, keyed `<service> · <kind>`, written once a minute: `service`, `profile` (its kind) and `tree`, its merged call tree lately as UniDash's `/api/profiles/merge` gives a flame graph (`names`, `nodes`, `total` and `unit`), cut to its biggest functions to fit 8 KB, names to 120 bytes |
| `functions` | up to 50, keyed `001`…, by service and kind, hottest first: `service`, `profile` (its kind), `function`, `self` and `total` (shares, %) |
| `refused` | the 20 latest, keyed `01`… newest first: `t`, `from`, `via`, `what` (method and path), `status`, `why` and `client` (the sender's User-Agent) |

The functions, flames and refused tables keep the latest they had while nothing new comes: the latest traces of a
receiver nobody sends to any more are still its latest. It follows up to 500 services (past them, new ones count as
*(other services)*) and 2,000 functions for each service and kind of profile (in its call tree too: past them, new
ones go into *other*).

## What it keeps over time

Once a minute (the first time 15 seconds after it starts) it prints what came in that minute, which UniDash
saves in the module's history tables (see *History tables* in UniDash's `docs/modules.md`) for the *Over time*
charts, for as long as *Server settings → History* keeps history:

| Table | Its rows |
|---|---|
| `services` | one for each service seen in the last day: `service`, `profiles` (in the minute) |
| `intake` | one: how many `profiles` and `refused` requests came |

Each service keeps its own history as it's compressed (the key `services/service`), so charts draw a line for
each (`{ "key": "services/profiles", "each": "service" }`) and queries pick one
(`avg_over_time({feed="server/<source>"} | services_service="shop" | unwrap services_profiles [5m])`). That's
a row a minute for each service, up to 500 and *(other services)*.

## What it prints

What it takes in, for UniDash's log store: profiles as `{"profiles": [{"ts", "labels", "pprof"}]}`. Once a minute
its figures, as `{"table": "services", "services": […], "intake": […]}` (up to 256 services a message), which
UniDash saves without showing them. Dashboards get only how many came in each. In its log (the *Server sources*
page, and its card when it fails) it says when a port can't be used, and when its records can't be written, at most
once a minute.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key.

Go (`github.com/grafana/pyroscope-go`):

```go
pyroscope.Start(pyroscope.Config{
	ApplicationName:   "checkout",
	ServerAddress:     "http://192.168.1.10:4040",
	BasicAuthUser:     "unidash",
	BasicAuthPassword: "KEY",
	Tags:              map[string]string{"env": "prod"},
})
```

Python (`pip install pyroscope-io`):

```python
import pyroscope
pyroscope.configure(application_name="checkout", server_address="http://192.168.1.10:4040",
                    basic_auth_username="unidash", basic_auth_password="KEY", tags={"env": "prod"})
```

Java, with Pyroscope's agent:

```bash
PYROSCOPE_SERVER_ADDRESS=http://192.168.1.10:4040 PYROSCOPE_APPLICATION_NAME=checkout \
PYROSCOPE_BASIC_AUTH_USER=unidash PYROSCOPE_BASIC_AUTH_PASSWORD=KEY \
  java -javaagent:pyroscope.jar -jar checkout.jar
```

Grafana Alloy, scraping a Go program's `net/http/pprof` endpoints:

```
pyroscope.scrape "apps" {
  targets    = [{"__address__" = "localhost:6060", "service_name" = "checkout"}]
  forward_to = [pyroscope.write.unidash.receiver]
}

pyroscope.write "unidash" {
  endpoint {
    url = "http://192.168.1.10:4040"
    basic_auth {
      username = "unidash"
      password = "KEY"
    }
  }
}
```

Any Linux program, with Alloy's eBPF profiler:

```
discovery.process "all" { }

pyroscope.ebpf "all" {
  targets    = discovery.process.all.targets
  forward_to = [pyroscope.write.unidash.receiver]
}
```

By hand, a pprof from `go tool pprof` or `curl …/debug/pprof/profile`:

```bash
curl -H 'Authorization: Bearer KEY' --data-binary @cpu.pb.gz 'http://192.168.1.10:4040/ingest?name=checkout.cpu&format=pprof'
```
