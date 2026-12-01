# Docker

Follows the logs of every Docker or Podman container into UniDash's log store, on the server or on an agent, through
the engine's API socket. It runs the follower built into UniDash (`unidash docker-logs`).

## Settings

- **API socket** (optional): the API socket, as a path or `unix://` like `docker context ls` shows it. Empty tries, in
  order, `/var/run/docker.sock`, rootless Docker's `$XDG_RUNTIME_DIR/docker.sock`, Docker Desktop's
  `~/.docker/run/docker.sock` (macOS) and `~/.docker/desktop/docker.sock` (Linux), then Podman's
  `$XDG_RUNTIME_DIR/podman/podman.sock` (rootless) and `/run/podman/podman.sock`. `$XDG_RUNTIME_DIR` is
  `/run/user/<uid>` of the user UniDash runs as. A socket that isn't there stops it, saying so, and it tries again
  after a pause, as when Docker starts after UniDash. Run by hand, `unidash docker-logs` takes `$DOCKER_HOST` first
  (only `unix://`); modules don't get it, so set this instead.
- **Past logs to take the first time** (optional): like `30m` or `24h`. Empty: containers it hasn't seen before start
  from now.

**Podman** serves the same API once its socket is on: `systemctl enable --now podman.socket` (add `--user` for
rootless Podman, and run UniDash as that user, or point the setting at `/run/user/<uid>/podman/podman.sock`). Podman
writes log times in whole seconds: after a restart the module sends that second's lines again, and the log store
keeps each line once. podman-compose containers get their project and service from Podman's own labels too.

## What it does

- Follows every running container, and each one that starts later, until it stops; a restarted container carries on.
  A container that exits at once still has its lines taken, and so does the last line of one that ends without a
  newline.
- Keeps each container's last time in its state folder (`containers.json`, saved every second and when it stops), so a
  restart doesn't repeat lines or miss ones written meanwhile, even by containers that stopped meanwhile. A container
  is forgotten when it's removed.

UniDash needs access to the socket. Membership of the `docker` group gives that, and also full control of Docker,
which is as good as root on that machine; this module only reads.

## The widget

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

One message per line, with the time Docker gave it: `{"ts", "line", "labels"}`, labeled `container` (its name),
`image`, `stream` (`stdout` or `stderr`) and, for Compose containers, `compose_project` and `compose_service`.
Levels are read from the text; a line without one counts as info in the widget.
