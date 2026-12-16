# Firewall

What a firewall passes and blocks, where it comes from on the world map, by port, place and interface, and its rules:
listed with their hits, and added, edited, moved, switched off and deleted from the dashboard. Every change is shown
as a diff first, is refused if it could cut UniDash off unless forced, and rolls back by itself unless it's confirmed
in time, as a router's *confirm changes* does.

Its engine is built into UniDash (`unidash firewall watch`, and `unidash firewall <action>` for its buttons), with
the standard library only.

## Where it reads from

| Backend (`backend`) | Runs as | Reads | Rules |
|---|---|---|---|
| `linux` (finds which), `nftables`, `iptables`, `ufw` | an agent on the machine (or the server, for its own) | the kernel's log of LOG/`log` rules (the journal, `/dev/kmsg` or a file such as `/var/log/ufw.log`), conntrack's new connections, `/proc/net/dev` | edited |
| `opnsense` | a server source | its firewall log and interface counters, over its REST API (a key and secret) | edited: rules of *Firewall → Automation → Filter* only |
| `mikrotik` | a server source | `/log` (topic firewall) and `/interface`, over RouterOS 7's REST API | edited |
| `openwrt` | a server source | `log read` and `network.device status`, over ubus (rpcd) | edited |
| `pfsense` | a server source | its firewall log and interfaces, over the REST API package (pfSense-pkg-RESTAPI v2, an API key) | read-only |
| `syslog` | a server source | any firewall's syslog, UDP and TCP on `listen` (default `:5514`) | none |

**Linux**: run as root, or give the agent's user the right to run `nft`, `iptables`, `iptables-save`,
`iptables-restore`, `ip6tables…` and `ufw` without a password, which it uses through `sudo -n` (the `sudo` setting).
Traffic shows from the kernel's log, so rules must log: ufw logs blocks with `ufw logging on`; for nftables add
`log prefix "BLOCK "` to a drop rule, for iptables a `-j LOG --log-prefix "BLOCK "` rule before the drop. A prefix
with ALLOW, ACCEPT or PASS counts as passed, with BLOCK, DROP, DENY or REJECT as blocked; others as `logged` says.
conntrack adds every new connection as passed (`conntrack` setting).

**OPNsense**: create a user with an API key (*System → Access → Users*), with the privileges *Firewall: Rules: API*,
*Diagnostics: Firewall log* and *Status: Traffic graph*. Rules from the older *Firewall → Rules* pages aren't in the
API: they show in the log, not the rules list.

**pfSense** has no API of its own: install the community REST API package. Its rules are read-only here: it numbers
them by their place, which shifts as rules come and go, and has no roll-back, so a change couldn't be undone safely.

**MikroTik**: RouterOS 7.1 or newer with `www-ssl` (or `www`) enabled, and a user in a group with `read, write,
rest-api` policies. Rules with options the form doesn't have (connection states, address lists, jumps) are listed,
moved, switched off and deleted, but not edited.

**OpenWrt**: `uhttpd-mod-ubus` (LuCI has it) and an rpcd user with ACLs for `uci` (the `firewall` config),
`log read` and `network.device status`, or root. SSH isn't used: it would need a library UniDash doesn't carry.

**syslog**: point the firewall's remote syslog at UniDash's address and `listen`'s port. It reads, before anything
else, the *Syslog patterns* you add (a regular expression with named groups `src`, `dst`, `sport`, `dport`,
`proto`, `iface`, `dir`, `rule`, `action`), then the kernel's netfilter lines (iptables, nftables, ufw, OpenWrt,
Ubiquiti EdgeRouter/USG/UniFi), pfSense's and OPNsense's `filterlog`, FortiGate traffic logs (`type=traffic`), Cisco
ASA and FTD (106001, 106006, 106007, 106023, 106100, 302013, 302015, 710003) and MikroTik's firewall log. Lines
nothing reads are counted, with a few of them shown, to write a pattern from.

## The map and places

The map, *Ports by place* and the top lists need IP places: a server admin turns them on in *Server settings → IP
places* (DB-IP Lite, about 130 MB, downloaded once and every month). Addresses in private and reserved ranges are
*Local network* and stay off the map. Maps credit DB-IP, as its licence (CC BY 4.0) asks.

## Changing rules

*Rules → New rule* (or *Edit* on a rule) writes a **draft**: the widget shows the change it would make and anything
wrong with it, and *Apply* makes it. Then it waits for **Confirm** (by default for 60 seconds, the `confirm` setting)
and rolls back by itself if nobody does: from a snapshot of the table (nftables, iptables), with the opposite command
(ufw, MikroTik), or by the device itself (OPNsense's savepoint, OpenWrt's `uci apply` with rollback), which works even
if the change cut UniDash off. One change waits at a time.

**Protected** rules are those keeping UniDash's own connection: established and related, loopback, and accept rules
for the server's address and port (an agent's), UniDash's own port (the server's), the device's API (remote backends)
and what `protect` adds. Deleting, moving, switching off or editing one, or adding a block that could match that
connection, is refused unless forced (*Delete anyway*, or *Force* in the form). The check is conservative, not
perfect: the roll-back is the net under it.

Each change is its own action (add, edit, move, enable, disable, delete, confirm, rollback), so *Server settings →
Users* can allow each one apart; drafts are written with the hidden `draft` action, patterns with `patterns`.

## Widgets

*Firewall* (blocked and passed now and over time), *Traffic map* (places, areas or countries; blocked, passed or
both; a port filter), *Ports by place*, *Port view* (one port or range: its places, events and history), *Top
blocked* (sources and ports), *Rule hits*, *Interfaces*, *Recent events*, *Rules* (with drafts and the change waiting
to be confirmed), *Syslog patterns* and *Every firewall* (a card of `*/firewall`, a row per machine).

A port filter is a port, a range or a list: `22`, `8000-8100`, `22, 80, 443, 8000-8100`. Empty means every port.
