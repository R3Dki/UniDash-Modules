# Network map

A map of the network: every node, how they're wired, and their traffic. It finds them by itself, from everything it
can reach at once: UniDash agents, SNMP on switches and routers, and sweeps of the subnets. The ISP is a node too.
Building or fixing the map by hand is up to you (the map editor does it); nothing needs it.

**Setting it up**: install it on the server (`sudo unidash module install ./netmap`) and add a server source for each
network to map (*Server settings → Server sources → Add*, module Network map): home, office, lab… Each has its own
settings, scan and records. With no settings at all, a map sweeps the server's own LAN subnets and takes in every
agent. Install it on agents too, to sweep the subnets they're on (the server can't reach those from outside), and
have the system module on them for their interfaces and gateways.

## What it finds, and how

- **UniDash agents**: each agent's `system` feed gives its interfaces (MACs, addresses, speeds, Wi-Fi or wired, a
  Wi-Fi one's channel), its
  default gateway and DNS; its own `netmap` copy gives the sweep of its subnets. An agent is a node named after it,
  tied to its system feed, with its interfaces as ports, and its icon from its chassis (laptop, desktop, board or
  server).
- **SNMP** (through `unidash snmp`): name, description, maker (from sysObjectID, else the MAC), model (ENTITY-MIB),
  every interface (IF-MIB: name, MAC, speed, state, 64-bit counters), its addresses and subnets and ARP table
  (IP-MIB), LLDP and CDP neighbors, and forwarding tables (Q-BRIDGE-MIB, else BRIDGE-MIB: which MAC is on which port,
  and the ports' VLANs). The devices listed in *SNMP devices* are asked, and the gateways the sweeps find unless *Ask
  the gateways too* is off (quietly, when they don't answer).
- **Sweeps**: every address of the subnets is pinged, at most *Pings a second* and 32 waiting at once, a second each;
  then the kernel's ARP cache gives the MACs (and the hosts that answer ARP but not ping, behind a firewall), reverse
  DNS the names, mDNS the names of the rest that answer it (with *Ask devices what they are* on: a TV's
  `Samsung AU7170 55 TV`, a printer's `HP OfficeJet 5200 series`, an Apple device's own, else the host name it gives,
  as Bonjour, Avahi and Android answer), and the system's list of MAC prefixes the makers (`/usr/share/hwdata/oui.txt`, ieee-data,
  Wireshark's `manuf` or nmap's, whichever is there; none is bundled). Private MACs (phones, VMs) have no maker.
- **What each device is**: SNMP devices say it (LLDP capabilities, forwarding, a bridge table). The rest is read
  from its maker and, for network gear, its own web page: with *Ask devices what they are* on, a host made by a maker
  of switches, routers and access points (TP-Link, Netgear, Tenda, Ubiquiti, MikroTik, Cisco, Zyxel…) is asked for
  its web page, over http then https, once a day: one page and the page it sends on to, on its own address. The
  title, or the name its login asks for (`TL-SG108E`, `NETGEAR GS308E`, `Archer AX55`), says a switch, an access
  point, a router, a firewall, a printer, a camera or storage, and so does a login page known by what's in it when
  its title says nothing (TP-Link's Easy Smart switches); the title is kept in `info.web`. Makers of one kind of
  thing make it that kind without asking: Synology and QNAP storage, Epson and Brother printers, Hikvision cameras,
  Espressif and Tuya smart home modules. A managed switch, which has an address, is found this way; an unmanaged one
  has none, so nothing on the network can see it: either an SNMP switch sees several devices behind one of its ports
  (below), or *Add a node between…* in the editor puts it in.
- **What's behind a switch with no forwarding table**: TP-Link's Easy Smart switches have no SNMP and no MAC address
  table, and some SNMP switches don't give theirs. With an Easy Smart switch's login (*Switches with a login*,
  *Switch user*, *Switch password*), or SNMP on the other kind, the map reads the switch's ports (their links and
  speeds, and its model) each scan, and **traces** the hosts on the server's own subnets through it: it sends a host
  100 one-byte UDP packets to its discard port (half a second; no privileges needed), and the port whose packets-sent
  counter jumps by about that many leads to it. Each port's usual traffic is measured first and taken off, and a port
  has to stand out clearly. A burst to the router tells the port toward it when the server is behind the switch; the
  port the bursts come in by tells it otherwise, and where the server is. Each host is traced once a day, at most 64
  a scan. A host alone on a port is plugged in there; several on one port have an unmanaged switch (or access point)
  of their own there, guessed as above; hosts beyond the uplink aren't behind it. The login is used only during a
  scan, logged out after; the switch lets 16 users in at once, so nobody is logged out.
- **A switch nothing sees into**: with no login, no SNMP and no forwarding table, nothing says what's plugged into
  it. When the map knows just one such switch (with an address) on a subnet, the devices there that look wired (not
  Wi-Fi, not routers or other network gear) are drawn behind it, as guesses, for you to confirm or correct; *Behind a
  switch nothing reports* `gateway` leaves them on their gateway instead. *Put devices behind it…* in the editor
  moves them by hand.
- **The ISP**: its address is the router's WAN address over SNMP when that's public, else what a STUN server sees
  (one binding request, RFC 5389); its AS number and name come from Team Cymru over DNS, cached a day. It's the node
  `isp`, a globe, linked to the edge router (the one with the public address, else the server's gateway, else an
  agent's) on its WAN port when known.

**Links**, surest first, each with how it was found (`via`): LLDP and CDP neighbors, port to port (`lldp`, `cdp`);
then forwarding tables (`fdb`): two switches that learn each other with no third one learned on both sides between
them, a host alone on a switch port (plugged in there), every client an access point's radio learned (on Wi-Fi), and
a port with several devices behind it and no router among them, not an uplink: an **unmanaged switch** is guessed
there, the node `hub:<switch>/<port>` named *Unmanaged switch*, linked to the port and to each device (it goes once a
scan stops seeing it, after 3 scans); then what tracing found (`trace`, the same way); then the guesses behind a
switch nothing sees into (`guess`); then anything still unlinked joins its subnet's gateway (`gateway`), the
gateways being the machines' default routes and the routers' own addresses; and the ISP beyond the edge router
(`wan`).

**Cable or Wi-Fi** (a link's `kind`), and whether that's only a guess (`guess`): certain from an agent's own
interface (Wi-Fi or Ethernet), the server's, an SNMP port's type (an 802.11 radio is Wi-Fi) and LLDP and CDP (cables).
Otherwise it's guessed: Wi-Fi for a private (randomized) MAC address, as phones and laptops use on Wi-Fi (not a
virtual machine's or a container's), and for makers of things that only have Wi-Fi (smart home modules, phones,
Wi-Fi chips: Espressif, Tuya, Apple, Samsung…); a cable for network gear and everything else. The map draws guesses
fainter; confirming or correcting one in the editor makes it sure, and scans leave it so. The ISP's link has no kind.

**Links made by hand win over guesses**: a link made in the editor puts its second end (*To*) behind its first, or
its first behind the second when only the first isn't network gear (a router, switch, access point or firewall);
that node loses the link to its gateway (or the switch) that a scan only guessed, at once and in every scan after, so
putting devices behind a switch by hand moves them there, and the switch keeps its own link. The
map follows its own records for that: a change made by anyone else (the editor, another viewer) has it merged again
two seconds later, not at the next scan.
Links found in forwarding tables or by LLDP stay: those are what the network says.

## Settings

| Setting | |
|---|---|
| *Subnets to scan* | one per line (`192.168.1.0/24`, or one address); default the machine's own private subnets; `none` for no sweep. IPv4 only. On an agent, its own |
| *Largest subnet* | /20 by default: a larger subnet is refused, saying so; a default one is swept around the machine's address. Up to /16 |
| *Pings a second* | 50 by default, up to 500 |
| *Minutes between scans* | 10 by default. Pings, traffic and errors come every 30 seconds whatever it is |
| *Ask devices what they are* | on by default: names over mDNS each scan, and network gear's web page once a day each (above). On agents too, for their sweeps; organizations' sources don't ask over mDNS |
| *Switches with a login*, *Switch user*, *Switch password* | Easy Smart switches' addresses, one per line, and their web login (one for all; the password is a secret setting). The user is `admin` by default |
| *Behind a switch nothing reports* | `guess` (default) or `gateway` (above) |
| *SNMP devices* | `host` or `host:port`, one per line |
| *Ask the gateways too* | on by default |
| *SNMP version*, *community*, *v3 user*, *authentication* and *privacy* and their passphrases | one set for the map; the community and passphrases are secret settings, which reach `unidash snmp` in its environment, never on a command line |
| *Agents* | `all` (default), names one per line, or `none` |
| *Online lookups* | on by default; off asks nothing on the internet (below) |
| *STUN server* | `stun.cloudflare.com:3478` by default |
| *Forget hosts after days* | 30 by default; 0 never. Only hosts a scan found: routers, switches and anything edited by hand stay |

**Scan now** (an action) starts a scan at once; agents keep their own schedule. *Edit the map* is a hidden action:
the permission to change the map's records from a dashboard.

**Needs no root**: pings go through an unprivileged ICMP socket where the kernel allows it
(`net.ipv4.ping_group_range`, open to everyone on most distributions), else through the system's `ping`; reading the
ARP cache needs nothing. Nothing uses raw sockets, which would. Without either way to ping, sweeps read only the ARP
cache, and the message says so in `errors`.

**What's asked on the internet**, only with *Online lookups* on, and only when the map has a gateway: one STUN
request per scan to the STUN server (when the router doesn't give the address), and two DNS TXT lookups at Team Cymru
(`<address reversed>.origin.asn.cymru.com`, `AS<n>.asn.cymru.com`) through the system's resolver, at most once a day
for the same address. Off, the ISP is only the router's WAN address, when SNMP gives one. Reverse DNS for names goes
to the system's resolver, usually the LAN's own.

**Gentle on the network**: nothing outside the subnets is ever pinged; the server pings only what's inside its map's
subnets (agents ping their own). SNMP asks up to 4 devices at once, one request after another on each, with a 2 second
timeout and one retry. Network gear's web pages are asked 8 at once, once a day each, two pages at most, 4 seconds a
page, never at an address the sweep skips; nothing is sent but the GET. mDNS is asked once a scan, a few packets to its
multicast group on the interfaces with the hosts that have no name, from port 5353 as Avahi does (shared with it),
and the answers are waited for 1.5 seconds. Tracing sends each host 100 one-byte packets
once a day, one host after another, never to an address the sweep skips. Organizations' sources (`UNIDASH_OUTBOUND=restricted`) never ping the server's own, loopback or
link-local addresses, and `unidash snmp` refuses internal ones itself.

## Records

The map is kept in the source's records (`/api/feeds/self/netmap/records/<table>`), which the map's widgets read and
its editor changes:

- `elements`: every node. `id` is the chassis MAC for SNMP devices, the agent's name for agents, the MAC (else the
  address) for hosts, `hub:<switch>/<port>` for an unmanaged switch guessed behind a port, `isp` for the ISP. `kind`
  (`router`, `switch`, `ap`, `firewall`, `phone`, `printer`, `camera`, `nas`, `iot`, `host`, `isp`), `name`,
  `ip`, `mac`, `vendor`, `model`, `agent`, `tied` (a feed whose figures the node shows: an agent's `<agent>/system`),
  `icon` (UniDash's icon names: `router`, `switch`, `access-point`, `desktop`, `laptop`, `server`, `globe`…), `info`
  (what only some kinds have: an SNMP device's description, location and contact, an agent's OS, the ISP's AS
  number, name, country and prefix, a device's web page title `web`, what a guessed switch is behind `guess`), `found` (`agent`, `snmp`, `scan` or `stun`; `manual` for what the editor
  added), `edited`, `hidden`, `first` and `last` seen (Unix seconds).
- `ports`: each node's interfaces: `id` `<element>/<name>`, `element`, `name`, `index` (ifIndex), `mac`, `speed`
  (Mb/s), `state` (`up`, `down`, `disabled`…), `vlans`.
- `links`: `id` is the sorted ends `a:aport|b:bport` (a port is empty when it isn't known), `a`, `aport`, `b`,
  `bport`, `kind` (`cable`, `wifi`, empty for the ISP's; the editor adds `vpn` and `virtual`), `guess` (the kind, or
  with `via` `guess` the link itself, is only likely), `via` (how it was found, above), `speed` (the slower end's,
  Mb/s), `band` (a Wi-Fi link's: `2.4 GHz`, `5 GHz`, `6 GHz` or `60 GHz`), `found`, `edited`, `hidden`, `first` and
  `last`. An end's speed is its port's (a switch's, an SNMP device's, an agent's interface); a machine with an agent,
  and the server itself, also give theirs where the port isn't known, from the interface they reach the network by
  (the server's from its own System module): a Wi-Fi interface's speed is the rate it's sending at now, and its
  channel gives the band. The map widget shows both when a
  link is hovered.
- `views`: each node's place and visibility per view: the editor's alone; the module never writes it.

**A scan never undoes the user's work**: it writes only what changed (in batches, deletes first), never a column
listed in a row's `edited` (the editor lists the columns set by hand there, as a list of names), never a row with
`hidden` true (a node or link deleted by hand stays deleted, and so do its ports and links), and never `found:
manual`. A value a scan doesn't find this time (a name reverse DNS or mDNS didn't give) isn't cleared. `last` moves each scan
that sees it, `first` is set once. Links a scan made and no longer finds go after 3 scans; hosts it found go after
*Forget hosts after days*, and so does a host's row keyed by its address once its MAC is known. Each table holds up to
*Records per feed and table* rows (*Server settings → Rules*).

## What it sends

Every 30 seconds, and after each scan:

```json
{
  "nodeCount": 14, "linkCount": 13, "downCount": 1,
  "scanned": 1795436933, "took": 12.7,
  "nodes": [{ "id": "b8:27:eb:01:02:03", "up": false, "rtt": 0.6, "loss": 30 }],
  "ports": [{ "id": "00:1b:21:aa:bb:00/gi2", "element": "00:1b:21:aa:bb:00", "port": "gi2",
              "rx": 125000, "tx": 800, "rxp": 20.5, "txp": 3.1, "errors": 0, "discards": 0.033 }],
  "isp": { "name": "Example Networks Ltd", "ip": "203.0.113.7", "asn": 64500, "rx": 1250000, "tx": 98000, "up": true },
  "errors": ["snmp 10.0.0.9:161: no answer in 2s, asked 2 times: …"]
}
```

- `nodes`: each node's `up`, `rtt` (ms) and `loss` (%, over the last 10 rounds). A host is pinged once a round (all
  of them within 20 seconds at the set rate, taking turns beyond that); it's down after two rounds without an
  answer, and only once it has answered at all (one that never does is behind a firewall, not down). An agent is up
  while it's connected, an SNMP device while it answers, the server always. Down nodes come first.
- `ports`: per port, figures a second from the counters' changes: `rx` and `tx` bytes, `rxp` and `txp` packets,
  `errors` and `discards` (in and out together). 32-bit counters (devices without the 64-bit ones) are taken across a
  wrap; a counter that went back (a restart) is left out for that round, as is a rate the link's speed can't carry.
  Agents' interfaces come from their system feed. Linked ports come first.
- `isp`: the WAN port's `rx` (download) and `tx` (upload) and its state, when the edge router is an SNMP device.
- `scanning` while a scan runs; `errors` says what failed (a device, the records, the agents, the ISP lookup).

History keeps `nodeCount`, `linkCount`, `downCount` and `isp.rx`, `isp.tx`, `isp.up`, and the tables `nodes` (`id`,
`up`, `rtt`, `loss`) and `ports` (`id`, `element`, `port`, `rx`, `tx`, `rxp`, `txp`, `errors`, `discards`), keyed by
`nodes/id`, `ports/id` and `ports/element`. A message holds up to 256 of each (what a history table keeps of one),
and stays under 192 KB; `truncated` says which lists were cut, from how many.

**On an agent** the message is its sweep: `self` (its interfaces and gateway), `subnets`, `scanned`, `took`, `nodes`
(each host's `id`, `ip`, `mac`, `name`, `vendor`, `kind` and `web` when its web page said, `subnet`, `up`, `rtt`, `loss`), `nodeCount`, `downCount`. When
there are more hosts than a message holds, the server reads the whole sweep with the agent's hidden `hosts` action.

## Not yet

Cisco's per-VLAN forwarding tables (community@vlan), the LLDP-V2 MIB, IPv6 neighbor tables and access points'
client tables (beyond what their bridge table learns on the radio) aren't read, so a phone's or a gadget's Wi-Fi band,
and the speed of a port on an unmanaged switch or a router without SNMP, aren't known; mDNS is asked at each scan but
its announcements aren't listened to between scans, SSDP isn't spoken, and a device that gives its name to nothing
but the router's DHCP (most phones and tablets, with their private MACs) keeps its address as its name; vendors' own discovery protocols (TP-Link's and Netgear's switch tools) aren't spoken; switches' web
pages are read for Easy Smart switches only (Netgear's Plus switches and others: later, with the switch module);
tracing runs from the server only, on its own subnets; sweeps are IPv4 only; one set of SNMP credentials, and one
switch login, serves a whole map.

## Building

`run` starts the collector built for the machine from `bin/` (x86-64, 64-bit ARM, and 32-bit ARM from ARMv6). After
changing the code in `collector/` (Go, standard library only), run its tests (`cd collector && go test ./...`) and
`./build.sh`, which needs Go and builds all three.
