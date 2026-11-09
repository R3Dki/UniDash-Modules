# UniDash-Modules

UniDash Modules Repository

Modules for [UniDash](http://192.168.1.51:3000/tony/UniDash). Each folder in `modules/` is one module, ready to develop or install. The folder name is the module's id.

```
modules/
  logs/        the systemd journal
  power/       Wake-on-LAN, shut down and restart
  scheduler/   presses buttons on a timer or when a value crosses a limit
  system/      CPU, memory, disk, load, uptime and temperatures
  weather/     current weather and a 5-day forecast
```

| Module | Runs on | Can | Needs |
|---|---|---|---|
| `logs` | server and agents | read | `journalctl` |
| `power` | server and agents | power, network | |
| `scheduler` | server | control | |
| `system` | server and agents | read | `awk`, `df` |
| `weather` | server and agents | network | `curl` |

## Installing

UniDash only comes with the agent's built-in `agent` module. Install the modules you want on each machine that should run them (the server or an agent) from a checkout of this repository:

```bash
sudo unidash module install modules/system modules/logs
```

It shows what each module can do and needs, then asks. It installs and approves the module, and restarts UniDash on that machine. To install modules along with UniDash itself, put their folders in a `modules` folder next to UniDash's `install.sh` before running it.

A module that needs another module on the same machine lists it in `depends` in its `module.json`. If that module is neither installed nor in the same command, nothing is installed.

## Developing

A module is a `module.json`, an executable `run` that prints one JSON message per line, and optionally a `widget.js`. UniDash's README describes the whole format under *Writing a module*.

To try changes, point a local server at this folder. Without a local policy file, modules aren't checked:

```bash
echo 'a-password' | unidash passwd -data ./data
```

```bash
unidash serve -data ./data -modules ../UniDash-Modules/modules -policy ./no-policy.json -tls=false
```

UniDash's tests also check these modules when this repository is checked out next to UniDash, or when `UNIDASH_MODULES` points at its `modules` folder.

## Scheduler

Add a server source with the `scheduler` module to press other server sources' buttons by itself. Its *Rules* box takes one rule per line:

```
every 30m: press server/desk-power wake
at 23:30 mon-fri: press server/desk-power shutdown
when desk/system temps.cpu > 95: press server/desk-power shutdown
when desk/system load.0 < 0.2 for 10, wait 1h: press server/desk-power shutdown
```

- `every` takes times like `30s`, `15m`, `2h` or `1d`. `at` takes a time of day and days: `mon-fri`, `sat,sun`, or nothing for every day.
- `when` follows a feed live and checks the value each time the feed sends data, so it reacts as fast as the data arrives. The value is a field of the message (`temps.cpu`, `disks.0.used`); compare with `>`, `>=`, `<`, `<=`, `=` or `!=`. `for N` needs it in N messages in a row. It presses once, then only again after the condition was false in between. With `wait`, it also waits that long before pressing again.
- It only presses buttons of server sources: the power source passes a shutdown on to the PC's agent itself. Add `name=value` after the button to send it data.
- Set the source's *Runs as* to a user, and the scheduler can only read and press what that user may; a dedicated user with only *Power: Shut down* is a good choice. Everything it presses shows in *Settings → Audit* and in the target's *Logs* as that user "through source scheduler".

The widget lists each rule with its state: the value it last saw, when it next runs, and what pressing last said. The rules engine is built into UniDash (`unidash schedule`); this module runs it.

## Power: turning a PC on and off

1. Enable Wake-on-LAN in the PC's BIOS and network settings. It works over a cable; over Wi-Fi it almost never does.
2. Install an agent on the PC, and the `power` module on it.
3. Install the `power` module on the server too, and add a source with it: the PC's MAC address and its agent name.
4. Add a widget for that source.

*Turn on* sends the Wake-on-LAN packet from the server when the PC is on the server's network. When it isn't, the server asks every agent with the power module whether the PC is on theirs, and the one that is sends it. The server works out the PC's network from its IP: the *Hostname or IP* setting, or what the PC's agent last reported. If nobody can tell, the packet goes out from everywhere, which is harmless because only the PC with that MAC address wakes. Set *Other networks* to *off* to always send from the server.

*Shut down* and *Restart* go through the PC's agent. UniDash's agent installer lets the agent shut down and restart the machine through sudo for this, and nothing else.

## System, logs and weather

- **system** reads `/proc` and `/sys` directly (every 2 seconds, or *Seconds between updates*). For temperatures it keeps the hottest sensor of each kind, by driver: `temps.cpu`, `temps.gpu` and `temps.disk`. Machines without sensors leave them empty.
- **logs** follows the systemd journal, optionally of one service (*Only this systemd unit*). A widget can show one machine or all of them, filtered by service and text. UniDash puts its users in the `systemd-journal` group so they can read the whole journal.
- **weather** asks Open-Meteo, with no account or key: set a city, or a latitude and longitude, and the units.

All of them declare a table, so UniDash saves their history and charts their numbers.
