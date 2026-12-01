# Syslog

Receives syslog from routers, NAS boxes, switches, firewalls and servers, and keeps it in UniDash's log store.
Add it under *Server settings → Server sources*. It runs `unidash receive syslog`.

- UDP and TCP on the same port, `:5514` by default (ports under 1024 need root).
- RFC 5424 and the older BSD format (RFC 3164); on TCP, octet counting or one message per line.
- Labels: `host` (the hostname in the message, else the sender's address), `app` (the tag, without `[pid]`) and
  `facility` (`daemon`, `auth`, `local0`…); the level comes from the severity. Fields: `pid`, `msgid`, and RFC 5424
  structured data as `sd.<id>.<param>`. Messages it can't read are kept as they are, from the sender's address.
- **No password**: syslog has none. Allow only your devices with a firewall, or listen on one address
  (`192.168.1.10:5514`). TLS on TCP (RFC 5425) is there with `-tls-cert` and `-tls-key` when run by hand.

## Settings

- **Listen on**: `:5514` by default, UDP and TCP; `192.168.1.10:5514` listens on one network only.
- **Labels**: `host,app,facility` by default. Other labels become fields.

**Send a test line** (the widget's button, for whoever may press it) sends a line over TCP to the address it listens
on, from the app `unidash`, so it shows in the widget a moment later. It checks the receiver, not your firewall: to
check a device's path, send from the device, or with `logger -n 192.168.1.10 -P 5514 -T "hello"` from another machine.

## The widget

The newest lines, colored by level, with how many lines of each level came over the dashboard's time range as bars
above them. Each line shows its time, level, sender and app.

On a dashboard the lines and counts come from the log store, over the dashboard's time range and as the filters
pick them, so picking *Errors* shows the range's errors even when newer lines have pushed them out of the newest 500.
New lines join as they come. Reports, snapshots and visitors of a public dashboard show the lines the feed keeps (its
newest 500) and count those.

**Options** (the card's *Edit* dialog): *Show* (counts and lines, lines only, or counts only), *Lines* (how many of the
newest it keeps to scroll through: 100, 500, 1,000 or 5,000) and *Lowest level* (where the level choice starts).

**Choices** (each viewer's own, kept in their browser): *Sender*, *App*, *Level* (everything, info and up, warnings
and errors, or errors), *Search* (lines holding that text, in any case, marked in the lines) and, behind the corner
button, *Facility*. A choice of labels shows once the lines have some.

The toolbar over the lines wraps long lines, stops and starts following new ones, copies them, downloads them as a
`.log` file and opens them larger.

## Pointing things at it

If a device can only send to port 514, redirect it on the UniDash machine:
`nft add rule ip nat prerouting udp dport 514 redirect to :5514` (or
`iptables -t nat -A PREROUTING -p udp --dport 514 -j REDIRECT --to-ports 5514`).

Replace `192.168.1.10` with the UniDash server's address.

rsyslog (`/etc/rsyslog.d/unidash.conf`), RFC 5424 over TCP:

```
*.* action(type="omfwd" target="192.168.1.10" port="5514" protocol="tcp"
           template="RSYSLOG_SyslogProtocol23Format" TCP_Framing="octet-counted")
```

or simply `*.* @192.168.1.10:5514` (UDP) or `*.* @@192.168.1.10:5514` (TCP).

syslog-ng: `destination d_unidash { syslog("192.168.1.10" transport("tcp") port(5514)); };`

OpenWrt:

```
uci set system.@system[0].log_ip=192.168.1.10
uci set system.@system[0].log_port=5514
uci commit system && /etc/init.d/log restart
```

MikroTik:

```
/system logging action set remote remote=192.168.1.10 remote-port=5514
/system logging add topics=info action=remote
```

- pfSense / OPNsense: *Status → System Logs → Settings → Remote Logging*, server `192.168.1.10:5514`.
- Synology: *Log Center → Log Sending*, port 5514, format IETF (RFC 5424).
- UniFi: *Settings → System → Remote Logging*, syslog server and port 5514.
