# Docker

Reads, follows and manages the Docker or Podman containers of a machine, on the server or on an agent, through the
engine's API socket: their logs and the engine's events into the log store; their state, health, ports, uptime,
restarts, compose project, CPU, memory, network and disk, the images, volumes, networks, compose projects and the
engine into records and history; and buttons to start, stop, update and remove them, run compose, run a command in
one and open a shell in one in the browser. It runs what's built into UniDash (`unidash docker watch` and
`unidash docker <action>`), which talks to the socket directly; only compose runs a program, `docker compose` or
`podman compose`.

## Settings

- **API socket** (optional): the API socket, as a path or `unix://` like `docker context ls` shows it. Empty tries, in
  order, `/var/run/docker.sock`, rootless Docker's `$XDG_RUNTIME_DIR/docker.sock`, Docker Desktop's
  `~/.docker/run/docker.sock` (macOS) and `~/.docker/desktop/docker.sock` (Linux), then Podman's
  `$XDG_RUNTIME_DIR/podman/podman.sock` (rootless) and `/run/podman/podman.sock`. `$XDG_RUNTIME_DIR` is
  `/run/user/<uid>` of the user UniDash runs as. A socket that isn't there stops it, saying so, and it tries again
  after a pause, as when Docker starts after UniDash. Run by hand, `unidash docker watch` and `docker-logs` take `$DOCKER_HOST` first
  (only `unix://`); modules don't get it, so set this instead.
- **Seconds between readings** (optional): how often it reads the containers, images and the rest, and the running
  containers' stats. Default 15. Each reading asks the engine for every running container's stats, which takes it a
  moment per container: on a machine with hundreds of containers, read less often.
- **Past logs to take the first time** (optional): like `30m` or `24h`. Empty: containers it hasn't seen before start
  from now.

**Podman** serves the same API once its socket is on: `systemctl enable --now podman.socket` (add `--user` for
rootless Podman, and run UniDash as that user, or point the setting at `/run/user/<uid>/podman/podman.sock`). Podman
writes log times in whole seconds: after a restart the module sends that second's lines again, and the log store
keeps each line once. podman-compose containers get their project and service from Podman's own labels too.

## What it does

- Follows every running container's logs, and each one that starts later, until it stops; a restarted container
  carries on. A container that exits at once still has its lines taken, and so does the last line of one that ends
  without a newline. Keeps each container's last time in its state folder (`containers.json`), so a restart doesn't
  repeat lines or miss ones written meanwhile; a container is forgotten when it's removed.
- Follows the engine's events as log lines labeled `stream=events` (with `container`, `image` and the compose
  labels): containers made, started, stopped, killed, dying (with the exit code; a warning unless it's 0), out of
  memory (an error), paused, restarted, removed and changing health (unhealthy is an error), images pulled, removed
  and tagged, volumes and networks made and removed. Execs aren't events here. It keeps the last event's time in
  `events.json`, so a restart takes up where it stopped.
- Every reading (15 seconds) writes the module's records, only the rows that changed: `containers` (by name: id,
  image, state, health, exit code, out of memory, made, started and finished, restarts and restart policy, ports,
  compose project and service, command, networks and their addresses, mounts, and the running ones' CPU %, memory
  less its page cache, memory limit and %, network and disk bytes and processes), `images` (tags, size, made,
  untagged, how many containers use it), `volumes`, `networks`, `projects` (compose projects: their folder, files,
  services, how many run) and `engine` (Docker or Podman, its version, system, CPUs, memory, counts, storage driver,
  socket and which compose there is). A row whose thing is gone is deleted.
- And prints the running containers' stats for the history tables `stats` (by `container`: `cpu` %, of one CPU as
  `docker stats` shows it, `mem`, `mem_pct`, `net_rx`, `net_tx`, `blk_r`, `blk_w` in bytes per second, `pids`) and
  `totals` (`running`, `stopped`, `paused`, `cpu`, `mem`), for charts over the dashboard's range and queries like
  `avg_over_time({feed="server/docker"} | stats_container="web" | unwrap stats_cpu [5m])`.

UniDash needs access to the socket. Membership of the `docker` group gives that, and also full control of Docker,
which is as good as root on that machine. For rootless Docker or Podman, run UniDash (or the agent) as the user that
owns them and point the setting at their socket.

## Actions

Each is its own action, so *Server settings → Users* can allow some and not others for each user (and a dashboard's
buttons show only what its viewer may press). Every one that changes something is in the audit log, with who pressed
it and its arguments. Containers are named by `id` (a name or an id), compose projects by `project`. An action has a
minute: pulling a big image may take longer, and then it says it's still going, and finishes on its own.

| Action | Asks first | What it does, and what it can break |
|---|---|---|
| `start` | no | Starts a stopped container. |
| `stop` | yes | Stops it (SIGTERM, then SIGKILL after its stop timeout). What it serves goes down; a restart policy of `always` brings it back when the engine restarts. |
| `restart` | yes | Stops and starts it: a short outage. |
| `pause`, `unpause` | pause asks | Freezes all its processes, and lets them go on. Connections to it hang meanwhile. |
| `kill` | yes | SIGKILL at once: no clean shutdown, so unsaved data in it is lost and a database may need recovery. |
| `remove` | yes | Removes the container, stopping it first. Its named and anonymous volumes stay; what it wrote outside volumes is gone. |
| `update` | yes | Pulls its image's tag again and, when that's newer, makes the container again on it with the same settings (name, environment, ports, mounts, networks and aliases, restart policy, labels, anonymous volumes rebound), then removes the old one. It stops for the moment that takes. If making or starting the new one fails, the old one is put back and started. A container started from an image id, not a tag, can't be updated. An image whose newer version needs other settings may not start: compose projects are better updated with `compose-pull` and `compose-up`. |
| `remove-image` | yes | Removes an image (`id`: its id or a tag). The engine refuses one a container uses. |
| `prune-images` | yes | Removes every image no container uses, tagged or not, like `docker image prune -a`. They can be pulled again, unless they were built here. |
| `prune-volumes` | yes | Deletes unused volumes, as the engine prunes them: Docker only anonymous ones, Podman every unused one. **What was in them is gone for good.** |
| `prune-networks` | yes | Removes networks no container uses. |
| `compose-up` | yes | `docker compose up -d` in the project's folder, with its compose files (from the containers' labels): makes again whatever changed. |
| `compose-down` | yes | `docker compose down`: removes the project's containers and networks (its volumes stay). |
| `compose-restart` | yes | `docker compose restart`. |
| `compose-pull` | no | `docker compose pull`: newer images, used at the next `compose-up`. |
| `exec` | no | Runs `cmd` in a running container with its `sh -c` (so pipes and quotes work, and the container needs a `sh`), as its user, and shows what it printed (up to 64 KB, 45 seconds) and its exit code. Runs anything, as root in most containers. |
| `shell` | no | Opens a terminal in the browser on a shell in the container (`bash`, else `sh`), as its user. The same as a root shell in most containers, and through a mounted socket or host folder, maybe on the machine too. |

Compose runs the first there is of `docker compose`, `docker-compose`, `podman compose` and `podman-compose` (Podman's first on a Podman engine), with `DOCKER_HOST` set to the module's socket, on the machine the
module runs on, which must have the project's files where the labels say (`com.docker.compose.project.working_dir`
and `config_files`), readable by UniDash's user; it says when there's no compose there or the files aren't. A project
made on another machine, or whose folder moved, can't be run from here.

**Permissions**: give most people none of these, or `start` and `restart` only. `exec` and `shell` are a root shell
in the container (the module's `shell` capability), and `kill`, `remove`, `update`, the prunes and `compose-down` can
lose data: keep them for administrators. The socket itself is root on the machine, whichever actions are allowed.

## The widgets

- **Logs**: the containers' log lines, as below.
- **Containers**: every container with its state, health, image, CPU, memory, ports, start time, restarts and
  project, and a menu on each row (start, stop, restart, pause, unpause, shell, update, kill, remove: the ones that
  fit its state). Choices: *State* and *Compose project*.
- **Container**: one container, picked in the corner menu: its state and health, CPU, memory and restarts, its
  details, its CPU, memory, network and disk over the dashboard's range, its logs, its buttons, and a box to run a
  command in it.
- **Compose projects**: each project, how many of its containers run, its services and folder, with up, and pull,
  restart and down in a menu.
- **Images, volumes and networks**: tabs of each, with what uses them, a button to remove an unused image, and the
  prune buttons.
- **Engine**: how many containers run, are stopped and paused, the engine's version and system, and all containers'
  CPU and memory over time.
- **Events**: the engine's events. On a card of every machine (`*/docker`) it shows every machine's, with a
  *Machine* choice.

On a card of every machine only *Logs* and *Events* show all machines: records and history are each machine's own, so
the other widgets show one machine's (pick its feed).

### Logs


The newest lines, colored by level, with how many lines of each level came over the dashboard's time range as bars
above them. Each line shows its time, level and container; on a card of every machine (`*/docker`), the machine first.

On a dashboard the lines and counts come from the log store, over the dashboard's time range and as the filters
pick them, so picking *Errors* shows the range's errors even when newer lines have pushed them out of the newest 500.
New lines join as they come. Reports, snapshots and visitors of a public dashboard show the lines the feed keeps (its
newest 500) and count those.

**Options** (the card's *Edit* dialog): *Show* (counts and lines, lines only, or counts only), *Lines* (how many of the
newest it keeps to scroll through: 100, 500, 1,000 or 5,000) and *Lowest level* (where the level choice starts).

**Choices** (each viewer's own, kept in their browser): *Container*, *Level* (everything, info and up, warnings and
errors, or errors), *Search* (lines holding that text, in any case, marked in the lines) and, behind the corner
button, *Compose project* and, on a card of every machine, *Machine*. A choice of labels shows once the lines have
some.

The toolbar over the lines wraps long lines, stops and starts following new ones, copies them, downloads them as a
`.log` file and opens them larger.

## What it sends

One message per log line, with the time Docker gave it: `{"ts", "line", "labels"}`, labeled `container` (its name),
`image`, `stream` (`stdout` or `stderr`) and, for Compose containers, `compose_project` and `compose_service`.
Levels are read from the text; a line without one counts as info in the widget. Events are lines too, with
`stream=events`, a level, and fields `event` and, for a container that died, `exit_code`. Each reading also sends
`{"table": "stats", "stats": [ … ], "totals": [ … ]}` for the history tables, which isn't a line.
