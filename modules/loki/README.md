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
- Lines may come out of order. A batch sent again (after a timeout or an error) doesn't double lines: as in Loki, a
  line with the same time, text and fields in a stream is kept once.

## Settings

- **Listen on**: `:3100` by default.
- **Push key** (secret): what clients must send. Empty: anyone who can reach the port can push.
- **Labels**: `service_name,job,host,container,app,namespace,level` by default. Other labels become fields.

**Send a test line** (the widget's button, for whoever may press it) pushes a line with the push key to the address it
listens on, as the service `unidash` (job `unidash-test`), so it shows in the widget a moment later.

## The widget

The newest lines, colored by level, with how many lines of each level came over the dashboard's time range as bars
above them. Each line shows its time, level, host, and its service (else its job, app or container).

On a dashboard the lines and counts come from the log store, over the dashboard's time range and as the filters
pick them, so picking *Errors* shows the range's errors even when newer lines have pushed them out of the newest 500.
New lines join as they come. Reports, snapshots and visitors of a public dashboard show the lines the feed keeps (its
newest 500) and count those.

**Options** (the card's *Edit* dialog): *Show* (counts and lines, lines only, or counts only), *Lines* (how many of the
newest it keeps to scroll through: 100, 500, 1,000 or 5,000) and *Lowest level* (where the level choice starts).

**Choices** (each viewer's own, kept in their browser): *Service*, *Level* (everything, info and up, warnings and
errors, or errors), *Search* (lines holding that text, in any case, marked in the lines) and, behind the corner
button, *Job*, *Host*, *Container*, *App* and *Namespace*. If you change the *Labels* setting, a label it no longer
keeps isn't offered. A choice of labels shows once the lines have some.

The toolbar over the lines wraps long lines, stops and starts following new ones, copies them, downloads them as a
`.log` file and opens them larger.

## Pointing things at it

Replace `192.168.1.10` with the UniDash server's address and `KEY` with the push key. A shipper in a container on
the same machine reaches it as `host.docker.internal`: Docker Desktop passes that on even to `127.0.0.1`, while
Docker Engine on Linux needs `--add-host=host.docker.internal:host-gateway` (Compose:
`extra_hosts: ["host.docker.internal:host-gateway"]`), which is the bridge's address (`172.17.0.1`), so the
receiver must listen there or on all addresses (the default `:3100`), not on `127.0.0.1`.

Promtail:

```yaml
clients:
  - url: http://192.168.1.10:3100/loki/api/v1/push
    basic_auth: { username: unidash, password: KEY }
```

Grafana Alloy (or `bearer_token = "KEY"` in place of `basic_auth`):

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
