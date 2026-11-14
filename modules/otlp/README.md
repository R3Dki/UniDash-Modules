# OpenTelemetry logs

Takes OpenTelemetry logs over OTLP/HTTP from collectors and SDKs into UniDash's log store. Add it under
*Server settings → Server sources*. It runs `unidash receive otlp`.

- `POST /v1/logs` on `:4318` by default, protobuf or JSON, optionally gzipped. Not gRPC (port 4317): set
  exporters to `http/protobuf`.
- **Push key**: when set, clients send `Authorization: Bearer KEY` (or basic auth with the key as password).
  Without one, anyone who can reach the port can push. TLS is there with `-tls-cert` and `-tls-key` when run by
  hand; otherwise put it behind a reverse proxy.
- What goes where: the body is the line (structured bodies as JSON); `timeUnixNano`, else
  `observedTimeUnixNano`, the time; the severity the level. `service.name` becomes the label `service_name`,
  `host.name` `host`, `container.name` `container`, `k8s.namespace.name` `namespace`, and any attribute named in
  *Labels* (dots as `_`) a label too. Every other resource, scope and log attribute is a field (nested ones as
  `a.b`), and trace and span ids are the fields `trace_id` and `span_id`.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key.

OpenTelemetry Collector:

```yaml
exporters:
  otlphttp/unidash:
    endpoint: http://192.168.1.10:4318
    headers:
      Authorization: "Bearer KEY"
service:
  pipelines:
    logs:
      receivers: [otlp, filelog]
      exporters: [otlphttp/unidash]
```

Grafana Alloy:

```
otelcol.exporter.otlphttp "unidash" {
  client {
    endpoint = "http://192.168.1.10:4318"
    headers  = { "Authorization" = "Bearer KEY" }
  }
}
```

Any OpenTelemetry SDK, by environment:

```
OTEL_LOGS_EXPORTER=otlp
OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://192.168.1.10:4318/v1/logs
OTEL_EXPORTER_OTLP_LOGS_HEADERS=Authorization=Bearer%20KEY
```
