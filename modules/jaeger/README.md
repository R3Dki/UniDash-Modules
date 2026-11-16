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
