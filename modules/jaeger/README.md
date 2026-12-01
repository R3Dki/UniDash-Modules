# Jaeger

Takes Jaeger spans into UniDash's log store, as a Jaeger agent and collector would: from Jaeger clients (Thrift over
UDP or HTTP) and from Jaeger agents (gRPC). Add it under *Server settings → Server sources*. It runs
`unidash receive jaeger`.

- **UDP `:6831`**: Thrift compact, what most Jaeger clients (Go, Java, Python, C++) send to an agent on its default
  port. **UDP `:6832`**: Thrift binary, what the Node.js client sends. Only `emitBatch`; Zipkin's Thrift on the old
  agent port 5775 isn't taken.
- **HTTP `:14268`**: `POST /api/traces`, a Thrift binary batch, what clients send with `JAEGER_ENDPOINT` set.
  Bodies may be gzipped.
- **gRPC `:14250`**: `jaeger.api_v2.CollectorService/PostSpans`, what Jaeger agents send to a collector.
- Each port can move (*Listen on*, *gRPC on*, *UDP compact on*, *UDP binary on*), or be turned off with `off`. If
  the gRPC or a UDP port is taken (by a Jaeger agent on the same machine, say), the module says so in its log and
  goes on without it; only *Listen on* being taken stops it.
- **Push key**: when set, HTTP clients send it as `Authorization: Bearer KEY` or a basic auth password, and gRPC
  clients as the `authorization` header. UDP has no key: anyone who can reach those ports can send, so limit them
  with a firewall or the address, or turn them off. TLS is there with `-tls-cert` and `-tls-key` when run by hand,
  for HTTP and gRPC.
- Flags are kept (1 sampled, 2 debug), and so is the trace state OpenTelemetry's exporter put in `w3c.tracestate`.
- What goes where: the process's service name becomes the resource's `service.name` (the stream's
  `service_name`), its tags the resource's attributes. Span tags are attributes, except `span.kind` (the kind),
  `error` (true makes the status an error) and the `otel.status_code`, `otel.status_description` and
  `otel.scope.name` tags OpenTelemetry's Jaeger exporter wrote. Logs are events, named by their `event` field. The
  first child-of reference is the parent; the others, and follows-from ones, are links.
- A span with a bad id or no start time is left out and noted in the module's log; so is a packet that isn't a
  Jaeger batch (UDP has nobody to tell).

## Settings

- **Listen on**: Thrift over HTTP, `:14268` by default. If it's taken, the module stops.
- **gRPC on**: Jaeger agents' gRPC, `:14250` by default; `off` for none.
- **UDP compact on** and **UDP binary on**: what clients send to an agent, `:6831` and `:6832` by default; `off` for
  none.
- **Push key** (secret): when set, HTTP and gRPC senders must send it as a bearer token (`Authorization: Bearer KEY`)
  or a basic auth password. Empty: anyone who can reach its ports can push. UDP has no key.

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
- **Refused requests**: the 20 latest pushes it refused: when, from which address, over what (HTTP, gRPC, UDP), the
  request, the status it answered, and why: no push key or the wrong one, a path it doesn't take (a sender pointed at
  the wrong place, or sending metrics), a body it couldn't read.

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
(the *Server sources* page, and its card when it fails) it says when a port can't be used, what spans or packets it
left out and why, and when its records can't be written, at most once a minute.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key.

Jaeger clients, by environment (to the agent ports, no key):

```
JAEGER_AGENT_HOST=192.168.1.10
JAEGER_AGENT_PORT=6831
JAEGER_SERVICE_NAME=shop
```

or straight over HTTP, with the key (`JAEGER_USER` and `JAEGER_PASSWORD` for basic auth instead):

```
JAEGER_ENDPOINT=http://192.168.1.10:14268/api/traces
JAEGER_AUTH_TOKEN=KEY
```

A UDP packet holds at most 65,000 bytes or so; clients keep their batches under it, so very large spans are better
sent over HTTP.

A Jaeger agent (`jaeger-agent`), forwarding to it over gRPC:

```
jaeger-agent --reporter.grpc.host-port=192.168.1.10:14250
```

OpenTelemetry SDKs and the OpenTelemetry Collector no longer send Jaeger's formats: point them at the
OpenTelemetry module instead.
