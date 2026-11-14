# Loki receiver

Takes logs pushed in Grafana Loki's format, so Promtail, Grafana Alloy, Fluent Bit, Vector and Docker's Loki
driver can send to UniDash's log store. Add it under *Server settings → Server sources*. It runs
`unidash receive loki`.

- `POST /loki/api/v1/push` on `:3100` by default: JSON (also gzipped) or protobuf with snappy, the format
  Promtail, Alloy and the Docker driver use. `GET /ready` answers `ready` for health checks.
- **Push key**: when set, clients send it as the basic auth password (any user name) or as
  `Authorization: Bearer KEY`. Without one, anyone who can reach the port can push. TLS is there with
  `-tls-cert` and `-tls-key` when run by hand; otherwise put it behind a reverse proxy.
- Labels: `service_name`, `job`, `host`, `container`, `app` and `namespace` stay labels; other stream labels and
  structured metadata become fields, and a `level` or `detected_level` label becomes the line's level.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key.

Promtail:

```yaml
clients:
  - url: http://192.168.1.10:3100/loki/api/v1/push
    basic_auth: { username: unidash, password: KEY }
```

Grafana Alloy:

```
loki.write "unidash" {
  endpoint {
    url = "http://192.168.1.10:3100/loki/api/v1/push"
    basic_auth {
      username = "unidash"
      password = "KEY"
    }
  }
}
```

Fluent Bit:

```
[OUTPUT]
    name        loki
    match       *
    host        192.168.1.10
    port        3100
    http_user   unidash
    http_passwd KEY
    labels      job=fluentbit
```

Vector:

```toml
[sinks.unidash]
type = "loki"
inputs = ["my_logs"]
endpoint = "http://192.168.1.10:3100"
encoding.codec = "text"
labels.job = "vector"
auth.strategy = "basic"
auth.user = "unidash"
auth.password = "KEY"
```

Docker's Loki driver (its `container_name` and `compose_service` labels arrive as fields):

```
docker plugin install grafana/loki-docker-driver:latest --alias loki --grant-all-permissions
docker run --log-driver=loki \
  --log-opt loki-url="http://unidash:KEY@192.168.1.10:3100/loki/api/v1/push" nginx
```
