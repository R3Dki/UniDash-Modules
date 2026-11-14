# Docker

Follows the logs of every running Docker or Podman container into UniDash's log store, on the server or on an agent.

## Settings

- **API socket** (optional): the Docker Engine API socket. Empty tries `/var/run/docker.sock`, then Podman's
  `$XDG_RUNTIME_DIR/podman/podman.sock` (rootless) and `/run/podman/podman.sock`. Podman serves the API once its
  socket is on: `systemctl enable --now podman.socket` (add `--user` for rootless Podman).
- **Past logs to take the first time** (optional): like `30m` or `24h`. Empty: containers it hasn't seen before start
  from now.

## What it does

- Follows every running container, and each one that starts later, until it stops; a restarted container carries on.
- Keeps each container's last time in its state folder (`containers.json`, saved every second and when it stops), so a
  restart doesn't repeat lines or miss ones written meanwhile.
- Labels each line `container` (its name), `image`, `stream` (`stdout` or `stderr`) and, for Compose containers,
  `compose_project` and `compose_service`. Each line keeps the time Docker gave it. Levels are read from the text.

UniDash needs access to the socket. Membership of the `docker` group gives that, and also full control of Docker,
which is as good as root on that machine; this module only reads.
The widget lists the latest lines, filtered by text, container and, for all machines, machine.
