# Zipkin

Takes Zipkin spans into UniDash's log store, from Zipkin clients (Brave, Spring Boot, zipkin-js, zipkin-go) and
OpenTelemetry's Zipkin exporter, as a Zipkin server would. Add it under *Server settings → Server sources*. It runs
`unidash receive zipkin`.

- `POST /api/v2/spans` on `:9411` by default, JSON or protobuf (`application/x-protobuf`), and `POST /api/v1/spans`,
  JSON; not Thrift. Bodies may be gzipped.
- **Push key**: when set, clients send `Authorization: Bearer KEY`, or basic auth with the key as password. Without
  one, anyone who can reach the port can push. Few Zipkin clients can send a header: leave it empty and limit who
  can send with a firewall or the listen address, or send through an OpenTelemetry Collector, which can.
- What goes where: `localEndpoint.serviceName` becomes the resource's `service.name` (the stream's
  `service_name`), its address and port `network.local.address` and `network.local.port`; the remote endpoint
  `peer.service`, `network.peer.address` and `network.peer.port`. Tags are attributes, annotations are events, and
  the kind is the span's. An `error` tag makes the status an error, its text the message; the `otel.status_code`,
  `otel.status_description` and `otel.scope.name` tags OpenTelemetry's exporter writes go back to the status and
  the scope. 64-bit trace ids get zeros in front, to 32 hex digits.
- A shared span (a server's half of a span whose id its client made) gets an id of its own, as a child of the
  client's half, and the server's own spans in the same batch follow it, so the trace stays a tree.
- v1 spans take their kind, service and times from their `cs`, `sr`, `ss` and `cr` annotations, their tags from
  binary annotations, and the other side from `ca` or `sa`.
- A span without a timestamp, or with a bad id, is left out (the push still succeeds) and noted in the module's log.

## Settings

- **Listen on**: the address and port, `:9411` by default.
- **Push key** (secret): when set, senders must send it as a bearer token (`Authorization: Bearer KEY`) or a basic
  auth password. Empty: anyone who can reach its ports can push.

## Its widgets

*Add widget* offers one card with everything in tabs, and a card for each part on its own. The tabbed card is
for dashboards: its *Show* option (in the card's *Edit* dialog) picks its tabs, and whether the link to Explore
shows under them. A report draws a card's tabs one after another inside the card, so for reports add the cards
of the parts you want instead: each one is sized for what it shows.

- **What comes in**: how many spans come a second (or a minute, when fewer than one a second come), how many spans
  had errors, and the requests it refused, with the latest reason; under them, the last hour by minute.
- **Over time**: a chart over the dashboard's time range, picked in its *Edit* dialog: what comes in a minute,
  or by service spans a second, the error rate or p95 (a line for each, up to 32). The tabbed card's *Over time* tab shows them all but p95.
- **Services**: each service that sent something in the last day: spans a second, errors and the error rate in the
  last minute, how long its requests take (p95: 95% of its roots, server and consumer spans took less); and when it
  was last seen. A chart above compares them.
- **Slowest operations**: operations (a service's span name) by their p95 lately, how often they're called a
  minute, and the slowest one's time and trace id.
- **Failing operations**: the operations that failed most lately: errors a minute, the error rate, the latest
  error and its trace id.
- **Latest traces**: the 20 latest traces to start, by their root span: when, which service, how long it took,
  whether it failed, and its trace id.
- **Refused requests**: the 20 latest pushes it refused: when, from which address, the request, the status it
  answered, and why: no push key or the wrong one, a path it doesn't take (a sender pointed at the wrong place, or
  sending metrics), a body it couldn't read.

*Lately* means the last few minutes, the latest counting most: those figures fade by half every 5 minutes.
*In the last minute* is exact. A trace id in the tables opens that trace in *Explore → Traces*, and a service opens its traces there.

## What it keeps for its widgets

While it runs as a server source, the receiver writes what it took in into its own records every 15 seconds
(see *Records* in UniDash's `docs/modules.md`), so its widgets show it on dashboards and in reports, and it
carries on from them after a restart. Only the module writes them, and whoever may see the source may read
them, through the widgets or the API (`/api/feeds/server/<source>/records/<table>`). Times are Unix
milliseconds, durations milliseconds.

| Table | Its rows |
|---|---|
| `intake` | one for each kind of thing that comes in, keyed `1-spans`, `2-dropped` (spans left out) and `5-refused`, in that order: `label`, `value` and `sub` (the texts the widget shows), `tone`, `rate` (a second, over the last minute), `minute` (how many in the last minute), `total` (since it started) and `last` (when the latest came). Spans left out show once some were |
| `services` | one for each service seen in the last day, keyed by its name: `rate` (spans a second), `errors` and `error_pct` (in the last minute), `p95`, `first` and `last` (seen) |
| `minutes` | one for each minute of the last hour since it started, keyed by its start in Unix seconds: `t`, `spans`, `errors`, `refused` |
| `slowest` | up to 20, keyed `01`, `02`… slowest first: `service`, `name`, `kind`, `rate` (calls a minute), `p95`, `max` (the slowest lately), `trace` (its trace id) and `last` |
| `failing` | up to 20, keyed `01`… most errors first: `service`, `name`, `kind`, `errors` (a minute), `error_pct`, `error` (the latest's message), `trace` (its trace id) and `last` |
| `traces` | the 20 latest roots, keyed `01`… newest first: `trace`, `service`, `name`, `start`, `took`, `error` and `status` (its message) |
| `refused` | the 20 latest, keyed `01`… newest first: `t`, `from`, `via`, `what` (method and path), `status`, `why` and `client` (the sender's User-Agent) |

The slowest, failing, traces and refused tables keep the latest they had while nothing new comes:
the latest traces of a receiver nobody sends to any more are still its latest. It follows up to 500 services (past
them, new ones count as *(other services)*) and 2,000 operations (span names with ids in them, like `GET /users/42`,
fill that up: name spans by their route).

## What it keeps over time

Once a minute (the first time 15 seconds after it starts) it prints what came in that minute, which UniDash
saves in the module's history tables (see *History tables* in UniDash's `docs/modules.md`) for the *Over time*
charts, for as long as *Server settings → History* keeps history:

| Table | Its rows |
|---|---|
| `services` | one for each service seen in the last day: `service`, `rate` (spans a second), `errors` (spans with errors), `error_pct`, `p95` (lately, when spans came) |
| `intake` | one: how many `spans`, `errors` (spans with errors) and `refused` requests came |

Each service keeps its own history as it's compressed (the key `services/service`), so charts draw a line for
each (`{ "key": "services/rate", "each": "service" }`) and queries pick one
(`avg_over_time({feed="server/<source>"} | services_service="shop" | unwrap services_rate [5m])`). That's
a row a minute for each service, up to 500 and *(other services)*.

## What it prints

What it takes in, for UniDash's log store: spans as `{"spans": […]}` (see *Trace and profile modules* in
`docs/modules.md`). Once a minute its figures, as `{"table": "services", "services": […], "intake": […]}` (up to 256
services a message), which UniDash saves without showing them. Dashboards get only how many came in each. In its log
(the *Server sources* page, and its card when it fails) it says when a port can't be used, what spans it left out
and why, and when its records can't be written, at most once a minute.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key.

OpenTelemetry Collector:

```yaml
exporters:
  zipkin/unidash:
    endpoint: http://192.168.1.10:9411/api/v2/spans
    headers:
      Authorization: "Bearer KEY"
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [zipkin/unidash]
```

Spring Boot (Micrometer Tracing with Brave or OpenTelemetry):

```
management.zipkin.tracing.endpoint=http://192.168.1.10:9411/api/v2/spans
management.tracing.sampling.probability=1.0
```

Any OpenTelemetry SDK, by environment:

```
OTEL_TRACES_EXPORTER=zipkin
OTEL_EXPORTER_ZIPKIN_ENDPOINT=http://192.168.1.10:9411/api/v2/spans
OTEL_SERVICE_NAME=shop
```

Brave, by hand: `URLConnectionSender.create("http://192.168.1.10:9411/api/v2/spans")` in an `AsyncZipkinSpanHandler`.
