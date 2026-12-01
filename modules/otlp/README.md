# OpenTelemetry

Takes OpenTelemetry logs, traces and profiles (OTLP) over HTTP and gRPC from collectors, Grafana Alloy and SDKs
into UniDash's log store. Add it under *Server settings → Server sources*. It runs `unidash receive otlp`.

- **OTLP over HTTP** on `:4318` by default: `POST /v1/logs`, `POST /v1/traces` and `POST /v1development/profiles`
  (or `/v1/profiles`), protobuf or JSON, gzipped (exporters' default), snappy or plain; not zstd or deflate.
- **OTLP over gRPC** on `:4317` by default (*gRPC on*; `off` turns it off): the logs, traces and profiles services,
  messages gzipped or not (not zstd). Both ports take both, so an exporter set to the wrong one still gets through.
  If `:4317` is taken (by a collector on the same machine, say), the module says so in its log and goes on without
  gRPC: set *gRPC on* to `off` or to a free port.
- **Push key**: when set, clients send `Authorization: Bearer KEY` (over gRPC, the `authorization` header), or
  basic auth with the key as password. Without one, anyone who can reach the ports can push. TLS is there with
  `-tls-cert` and `-tls-key` when run by hand, for HTTP and gRPC; otherwise put it behind a reverse proxy.
- **Log lines**: the body is the line (structured bodies as JSON); `timeUnixNano`, else `observedTimeUnixNano`, the
  time; the severity the level. `service.name` becomes the label `service_name`, `host.name` `host`,
  `container.name` `container`, `k8s.namespace.name` `namespace`, and any attribute named in *Labels* (dots as `_`)
  a label too. Every other resource, scope and log attribute is a field (nested ones as `a.b`), and so are the
  scope's name and version (`scope_name`, `scope_version`) and the trace and span ids (`trace_id`, `span_id`).
- **Spans** are kept whole: ids, trace state and flags, times, name, kind, status, the scope and its attributes, the
  span's and the resource's attributes, events and links, in span streams by `service_name` (see *Explore →
  Traces*). A span with a bad id or no start is left out, and a huge one cut to fit (values over 32 KB, past 128
  attributes, events or links); the reply's partial success says how many, as OTLP has it, and the rest are kept.
- **Profiles** (OTLP 1.8's `v1development` profiles) are kept as pprof, by `service_name` and profile type (see
  *Explore → Profiles*, and UniDash's `docs/profiles.md`): each profile becomes one of its sample type, one per
  `service.name` its samples carry (as the eBPF profiler's processes do), labelled with the resource's, scope's and
  profile's text attributes; the samples' attributes stay on the samples. A profile carrying its original pprof is
  kept as that. Collectors send profiles only with `--feature-gates=service.profilesSupport`, in a `profiles`
  pipeline to either exporter.

## Settings

- **Listen on**: OTLP over HTTP, `:4318` by default.
- **gRPC on**: OTLP over gRPC, `:4317` by default; `off` for none.
- **Push key** (secret): when set, senders must send it as a bearer token (`Authorization: Bearer KEY`) or a basic
  auth password. Empty: anyone who can reach its ports can push.
- **Labels**: which attributes of log lines become labels (the rest are fields); see *Log lines* above.

## Its widgets

*Add widget* offers one card with everything in tabs, and a card for each part on its own. The tabbed card is
for dashboards: its *Show* option (in the card's *Edit* dialog) picks its tabs, and whether the link to Explore
shows under them. A report draws a card's tabs one after another inside the card, so for reports add the cards
of the parts you want instead: each one is sized for what it shows.

- **What comes in**: how many spans, log lines and profiles come a second (or a minute, when fewer than one a second
  come), how many spans had errors, and the requests it refused, with the latest reason; under them, the last hour by
  minute.
- **Over time**: a chart over the dashboard's time range, picked in its *Edit* dialog: what comes in a minute,
  or by service spans a second, the error rate, p95, log lines a second or profiles a minute (a line for each, up to 32). The tabbed card's *Over time* tab shows them all but p95.
- **Services**: each service that sent something in the last day: spans a second, errors and the error rate in the
  last minute, how long its requests take (p95: 95% of its roots, server and consumer spans took less); log lines a
  second; profiles in the last minute and their kinds; and when it was last seen. A chart above compares them.
- **Slowest operations**: operations (a service's span name) by their p95 lately, how often they're called a
  minute, and the slowest one's time and trace id.
- **Failing operations**: the operations that failed most lately: errors a minute, the error rate, the latest
  error and its trace id.
- **Latest traces**: the 20 latest traces to start, by their root span: when, which service, how long it took,
  whether it failed, and its trace id.
- **Hottest functions**: for each service and kind of profile (CPU, memory in use, allocations…), the 10
  functions it spends most in lately, as a share: in the function itself (self), and with all it calls
  (total).
- **Flame graph**: where a service's profiles of one kind (both picked in its *Edit* dialog) spend their time
  lately, as a flame graph hanging from the top: its biggest functions, as many as fit.
- **Log lines**: the latest 500 lines as they come, with their level and service, to filter and search.
- **Refused requests**: the 20 latest pushes it refused: when, from which address, over what (HTTP, gRPC), the
  request, the status it answered, and why: no push key or the wrong one, a path it doesn't take (a sender pointed at
  the wrong place, or sending metrics), a body it couldn't read.

*Lately* means the last few minutes, the latest counting most: those figures fade by half every 5 minutes.
*In the last minute* is exact. A trace id in the tables opens that trace in *Explore → Traces*, and a service opens its traces there. Flame
graphs of the profiles are in *Explore → Profiles*.

## What it keeps for its widgets

While it runs as a server source, the receiver writes what it took in into its own records every 15 seconds
(see *Records* in UniDash's `docs/modules.md`), so its widgets show it on dashboards and in reports, and it
carries on from them after a restart. Only the module writes them, and whoever may see the source may read
them, through the widgets or the API (`/api/feeds/server/<source>/records/<table>`). Times are Unix
milliseconds, durations milliseconds.

| Table | Its rows |
|---|---|
| `intake` | one for each kind of thing that comes in, keyed `1-spans`, `2-dropped` (spans left out), `3-lines`, `4-profiles` and `5-refused`, in that order: `label`, `value` and `sub` (the texts the widget shows), `tone`, `rate` (a second, over the last minute), `minute` (how many in the last minute), `total` (since it started) and `last` (when the latest came). Spans left out, log lines and profiles show once some came |
| `services` | one for each service seen in the last day, keyed by its name: `rate` (spans a second), `errors` and `error_pct` (in the last minute), `p95`, `lines` (a second), `profiles` (in the last minute), `kinds`, `first` and `last` (seen) |
| `minutes` | one for each minute of the last hour since it started, keyed by its start in Unix seconds: `t`, `spans`, `errors`, `lines`, `profiles`, `refused` |
| `slowest` | up to 20, keyed `01`, `02`… slowest first: `service`, `name`, `kind`, `rate` (calls a minute), `p95`, `max` (the slowest lately), `trace` (its trace id) and `last` |
| `failing` | up to 20, keyed `01`… most errors first: `service`, `name`, `kind`, `errors` (a minute), `error_pct`, `error` (the latest's message), `trace` (its trace id) and `last` |
| `traces` | the 20 latest roots, keyed `01`… newest first: `trace`, `service`, `name`, `start`, `took`, `error` and `status` (its message) |
| `flames` | one for each service and kind of profile, keyed `<service> · <kind>`, written once a minute: `service`, `profile` (its kind) and `tree`, its merged call tree lately as UniDash's `/api/profiles/merge` gives a flame graph (`names`, `nodes`, `total` and `unit`), cut to its biggest functions to fit 8 KB, names to 120 bytes |
| `functions` | up to 50, keyed `001`…, by service and kind, hottest first: `service`, `profile` (its kind), `function`, `self` and `total` (shares, %) |
| `refused` | the 20 latest, keyed `01`… newest first: `t`, `from`, `via`, `what` (method and path), `status`, `why` and `client` (the sender's User-Agent) |

The slowest, failing, traces, functions, flames and refused tables keep the latest they had while nothing new comes:
the latest traces of a receiver nobody sends to any more are still its latest. It follows up to 500 services (past
them, new ones count as *(other services)*), 2,000 operations (span names with ids in them, like `GET /users/42`,
fill that up: name spans by their route) and 2,000 functions for each service and kind of profile (in its call tree
too: past them, new ones go into *other*).

## What it keeps over time

Once a minute (the first time 15 seconds after it starts) it prints what came in that minute, which UniDash
saves in the module's history tables (see *History tables* in UniDash's `docs/modules.md`) for the *Over time*
charts, for as long as *Server settings → History* keeps history:

| Table | Its rows |
|---|---|
| `services` | one for each service seen in the last day: `service`, `rate` (spans a second), `errors` (spans with errors), `error_pct`, `p95` (lately, when spans came), `lines` (log lines a second), `profiles` (in the minute) |
| `intake` | one: how many `spans`, `errors` (spans with errors), `lines`, `profiles` and `refused` requests came |

Each service keeps its own history as it's compressed (the key `services/service`), so charts draw a line for
each (`{ "key": "services/rate", "each": "service" }`) and queries pick one
(`avg_over_time({feed="server/<source>"} | services_service="shop" | unwrap services_rate [5m])`). That's
a row a minute for each service, up to 500 and *(other services)*.

## What it prints

What it takes in, for UniDash's log store: spans as `{"spans": […]}` (see *Trace and profile modules* in
`docs/modules.md`); log lines one to a message, or several as `{"lines": […]}`; profiles as `{"profiles": [{"ts",
"labels", "pprof"}]}`. Once a minute its figures, as `{"table": "services", "services": […], "intake": […]}` (up to
256 services a message), which UniDash saves without showing them. Dashboards get only how many came in each. In its
log (the *Server sources* page, and its card when it fails) it says when a port can't be used, what spans it left
out and why, and when its records can't be written, at most once a minute.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key. A collector in a container on
the same machine reaches it as `host.docker.internal`: Docker Desktop passes that on even to `127.0.0.1`, while
Docker Engine on Linux needs `--add-host=host.docker.internal:host-gateway` (Compose:
`extra_hosts: ["host.docker.internal:host-gateway"]`), which is the bridge's address (`172.17.0.1`), so the
receiver must listen there or on all addresses (the defaults), not on `127.0.0.1`.

OpenTelemetry Collector, traces over gRPC and logs over HTTP (either works for both; `encoding: json` works too
over HTTP; for basic auth, use the `basicauth` extension's `client_auth` with the key as password). Collectors before
0.144 call these exporters `otlp` and `otlphttp`, which later ones still take:

```yaml
exporters:
  otlp_grpc/unidash:
    endpoint: 192.168.1.10:4317
    tls:
      insecure: true
    headers:
      authorization: "Bearer KEY"
  otlp_http/unidash:
    endpoint: http://192.168.1.10:4318
    headers:
      Authorization: "Bearer KEY"
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [otlp_grpc/unidash]
    logs:
      receivers: [otlp, filelog]
      exporters: [otlp_http/unidash]
```

Grafana Alloy (`otelcol.exporter.otlphttp` with `endpoint = "http://192.168.1.10:4318"` for HTTP):

```
otelcol.exporter.otlp "unidash" {
  client {
    endpoint = "192.168.1.10:4317"
    tls { insecure = true }
    headers  = { "authorization" = "Bearer KEY" }
  }
}

otelcol.receiver.otlp "default" {
  grpc {}
  http {}
  output {
    logs   = [otelcol.exporter.otlp.unidash.input]
    traces = [otelcol.exporter.otlp.unidash.input]
  }
}
```

Any OpenTelemetry SDK, by environment (`OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf` with port 4318 for HTTP):

```
OTEL_TRACES_EXPORTER=otlp
OTEL_LOGS_EXPORTER=otlp
OTEL_EXPORTER_OTLP_PROTOCOL=grpc
OTEL_EXPORTER_OTLP_ENDPOINT=http://192.168.1.10:4317
OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer%20KEY
OTEL_SERVICE_NAME=shop
```
