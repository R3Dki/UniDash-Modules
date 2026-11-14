# Files

Follows log files into UniDash's log store, on the server or on an agent.

## Settings

- **Files**: one pattern per line, like `/var/log/*.log` or `/srv/app/**/*.log`. `*`, `?` and `[...]` match within
  a folder name; `**` matches any number of folders, none included. New files matching a pattern are picked up within
  5 seconds.
- **Entry start pattern** (optional): a regular expression for entries that take several lines, like stack traces. A
  line matching it starts a new entry; other lines are added to the entry before. An entry is sent when the next one
  starts, or after 2 seconds with nothing new. For logs whose lines start with a date: `^\d{4}-\d\d-\d\d`.
- **Files found the first time start at**: `end` (the default) takes only lines written from now on; `start` takes
  everything already in them. Files that appear while it's running are always read from their start.

## What it handles

- **Rotation**: a file renamed away (`app.log` → `app.log.1`) is read to its end, then the new `app.log` from its
  start. A file copied and truncated (logrotate's `copytruncate`) is read again from the top. Deleted files are
  dropped once they stop changing.
- **Restarts**: it keeps each file's position in its state folder (`positions.json`, saved every second and when it
  stops), so a restart neither repeats nor misses lines. Files renamed while it was stopped are still recognized.
- **Long lines**: lines over 1 MB are cut (and the log store keeps at most its *Longest line*, 64 KB by default).

Each line is labeled `file`, the path it was read from. Levels are read from the text (`ERROR`, `level=warn`...).
UniDash needs permission to read the files: on most systems `/var/log` files are readable by the `adm` group.
The widget lists the latest lines, filtered by text, file and, for all machines, machine.
