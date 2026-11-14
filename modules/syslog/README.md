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

If a device can only send to port 514, redirect it on the UniDash machine:
`nft add rule ip nat prerouting udp dport 514 redirect to :5514` (or
`iptables -t nat -A PREROUTING -p udp --dport 514 -j REDIRECT --to-ports 5514`).

## Pointing things at it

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
