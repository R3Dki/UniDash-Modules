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
- **The widget** shows the log lines as they come and, above them, how many spans and profiles came in the last
  minute and this source's latest traces, each opening in *Explore → Traces*.
- **Profiles** (OTLP 1.8's `v1development` profiles) are kept as pprof, by `service_name` and profile type (see
  *Explore → Profiles*, and UniDash's `docs/profiles.md`): each profile becomes one of its sample type, one per
  `service.name` its samples carry (as the eBPF profiler's processes do), labelled with the resource's, scope's and
  profile's text attributes; the samples' attributes stay on the samples. A profile carrying its original pprof is
  kept as that. Collectors send profiles only with `--feature-gates=service.profilesSupport`, in a `profiles`
  pipeline to either exporter.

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
