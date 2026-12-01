# Files

Follows log files into UniDash's log store, on the server or on an agent: every file matching your patterns, new ones
as they appear, through rotation, joining entries of several lines like stack traces, and carrying on where it stopped
after a restart. It runs the tailer built into UniDash (`unidash tail`).

## Settings

- **Files**: one pattern per line, like `/var/log/nginx/*.log` or `/srv/app/**/*.log`. `*`, `?` and `[...]` match
  within a folder name; `**` matches any number of folders, none included. New files matching a pattern are picked up
  within 5 seconds. Empty follows `/var/log/*.log`.
- **Entry start pattern** (optional): a regular expression for entries that take several lines, like stack traces. A
  line matching it starts a new entry; other lines are added to the entry before. An entry is sent when the next one
  starts, or after 2 seconds with nothing new. For logs whose lines start with a date: `^\d{4}-\d\d-\d\d`.
- **Files found the first time start at**: `end` (the default) takes only lines written from now on; `start` takes
  everything already in them. Files that appear while it's running are always read from their start.

The patterns stay a setting rather than a list of records: they're one list with nothing else to each pattern, edited
now and then, and a change only restarts the tailer, which carries on from the positions it saved.

## What it handles

- **Rotation**: a file renamed away (`app.log` → `app.log.1`) is read to its end, then the new `app.log` from its
  start. A file copied and truncated (logrotate's `copytruncate`) is read again from the top. Deleted files are
  dropped once they stop changing.
- **Restarts**: it keeps each file's position in its state folder (`positions.json`, saved every second and when it
  stops), so a restart neither repeats nor misses lines. Files renamed while it was stopped are still recognized.
- **Long lines**: lines over 1 MB are cut (and the log store keeps at most its *Longest line*, 64 KB by default).

UniDash needs permission to read the files: on most systems `/var/log` files are readable by the `adm` group, and
agents run as root. A file it can't read is said once in its log, and left out.

## The widget

The newest lines, colored by level, with how many lines of each level came over the dashboard's time range as bars
above them. Each line shows its time, level and file; on a card of every machine (`*/files`), the machine first.

On a dashboard the lines and counts come from the log store, over the dashboard's time range and as the filters
pick them, so picking *Errors* shows the range's errors even when newer lines have pushed them out of the newest 500.
New lines join as they come. Reports, snapshots and visitors of a public dashboard show the lines the feed keeps (its
newest 500) and count those.

**Options** (the card's *Edit* dialog): *Show* (counts and lines, lines only, or counts only), *Lines* (how many of the
newest it keeps to scroll through: 100, 500, 1,000 or 5,000) and *Lowest level* (where the level choice starts).

**Choices** (each viewer's own, kept in their browser): *File* (the files in the lines), *Level* (everything, info and
up, warnings and errors, or errors), *Search* (lines holding that text, in any case, marked in the lines) and, behind
the corner button on a card of every machine, *Machine*. A choice of labels shows once the lines have some.

The toolbar over the lines wraps long lines, stops and starts following new ones, copies them, downloads them as a
`.log` file and opens them larger.

## What it sends

One message per entry: `{"ts", "line", "labels": {"file": "/var/log/app.log"}}`, the path it was read from. Levels
are read from the text (`ERROR`, `level=warn`, `[W]`…); a line without one counts as info in the widget.
