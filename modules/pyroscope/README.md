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
