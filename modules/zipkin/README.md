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
