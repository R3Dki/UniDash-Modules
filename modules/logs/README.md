# Logs

Follows the systemd journal into UniDash's log store, on the server or on an agent, and carries on where it stopped
after a restart. It runs `journalctl`, the journal's own reader, through a small collector that makes every line
readable: journald sends text holding control characters (colours, mostly) as a list of bytes, and the collector turns
it back into text and takes the colour codes out.

Install it on each machine to watch (`sudo unidash module install ./logs`), or add it as a server source for the
server's own journal. A widget can show one machine (`desk/logs`) or every machine together (`*/logs`).

## Settings

- **Only these units**: units separated by spaces, like `nginx.service ssh.service`. Patterns work as in
  `journalctl --unit` (`docker-*.scope`). Empty takes every unit, the kernel's lines too.
- **Lowest priority taken**: `debug` (the default) takes everything, `info` leaves out debug lines, `warning` takes
  warnings and worse, and so on up to `crit`.
- **Past entries to take the first time**: 100 by default. After that it carries on from the last entry it sent.

**Where it stopped**: the collector keeps the journal's cursor of the last entry it printed in its state folder
(`cursor`, written every second and when it stops), so a restart, or a crash, neither repeats nor misses entries. It's
the file `journalctl --cursor-file` used before, so a machine updated from the old version carries on too. A cursor
the journal can't use (copied from another machine, say) is dropped, and it starts as the first time.

On agents, which run as root, it reads every journal. Run as another user it sees that user's own journal only,
unless the user is in the `systemd-journal` (or `adm`) group.

## The widget

The newest lines, colored by level, with how many lines of each level came over the dashboard's time range as bars
above them. Each line shows its time, level, and the program that wrote it (`SYSLOG_IDENTIFIER`, else the unit); on a
card of every machine, the machine first.

On a dashboard the lines and counts come from the log store, over the dashboard's time range and as the filters
pick them, so picking *Errors* shows the range's errors even when newer lines have pushed them out of the newest 500.
New lines join as they come. Reports, snapshots and visitors of a public dashboard show the lines the feed keeps (its
newest 500) and count those.

**Options** (the card's *Edit* dialog): *Show* (counts and lines, lines only, or counts only), *Lines* (how many of the
newest it keeps to scroll through: 100, 500, 1,000 or 5,000) and *Lowest level* (where the level choice starts).

**Choices** (each viewer's own, kept in their browser): *Unit* (the units in the lines), *Level* (everything, info and
up, warnings and errors, or errors), *Search* (lines holding that text, in any case, marked in the lines) and, behind
the corner button on a card of every machine, *Machine*.

The toolbar over the lines wraps long lines, stops and starts following new ones, copies them, downloads them as a
`.log` file and opens them larger.

## What it sends

One message per journal entry, with the journal's own field names: `MESSAGE` (the line), `PRIORITY` (0 to 7, its
level), `SYSLOG_IDENTIFIER`, `_SYSTEMD_UNIT`, `_PID` and `__REALTIME_TIMESTAMP` (microseconds). In the log store each
line is labeled `unit` and `identifier`, with `_PID` as a field, so a search like
`{module="logs", unit="nginx.service"}` finds them.

## Building

The collector is in `collector/` (Go, standard library only). `./build.sh` builds it into `bin/` for 64-bit PCs,
64-bit ARM and 32-bit ARM (Raspberry Pi 1 and up); `run` picks the one for the machine.
