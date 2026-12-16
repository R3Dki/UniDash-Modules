# Roadmap

What's planned for the modules, and the UniDash features they need. Updated as modules are done; a module moves to
*Done* when its rewrite or first version is committed.

## Rewrites on the new format

One module (or a small group) at a time, each reviewed before the next.

- **Done**: every module is on the new format. system (with its Go collector), power, scheduler (rules as records,
  edited with forms) first, one at a time; then on 2026-11-29 the rest at once, by parallel agents with the user's
  decisions: the log modules (logs, files, docker, syslog, loki) with one shared log view; weather and notify as Go
  programs in their modules; prometheus, influxdb and jsonapi as Go collectors, and sql built into unidash with
  MySQL's protocol by hand, their queries as records polled into history; otlp, zipkin, jaeger and pyroscope keeping
  what they take in as records; probe's checks and load's scenarios as records with forms.
- **Next**: device modules (solar inverters, smart plugs, UPSes over MQTT, Modbus and SNMP) when wanted, and the
  network infrastructure modules below.

## New modules: network infrastructure

### Network map (done)

A map of the network as a node graph, to see it as a whole.

- **Discovery**: scan the network's infrastructure automatically, where possible.
- **Building and editing**: let the user build the map by hand, or edit what a scan found (add, remove and link
  components, move them), and keep those edits when the next scan runs.
- **Metrics per component**, picked by the user: data transferred (upload and download MB), packets sent and
  received, packet loss, packets dropped (a firewall blocking requests, say), and more.
- **Decided (2026-11-23)**:
  - Discovery is automatic and uses everything it can, together: UniDash agents (their interfaces, gateways and
    neighbors), SNMP from switches and routers (LLDP/CDP neighbors, MAC and ARP tables: the wiring), and subnet scans
    (every host and its name). Building by hand is only by choice, or to fix up what was found.
  - Metrics come from both: the map reads interface counters over SNMP itself, and any node can be tied to another
    module's feed (system, probe, later switch and firewall) to show its values.
  - The editor is UniDash's, for all modules: the node graph becomes a layout element with editing built in.
  - Each map is a source of the module, with its own scope (subnets, SNMP targets, agents), schedule and records,
    so there can be as many maps as networks (home, office, lab…). A card picks the map, and a view of it.
  - Kept as **module records** in UniDash's database (a UniDash feature any module can use for its own tables):
    `elements` (every node: id, kind, name, vendor, model, IP, MAC, agent or tied feed, icon, where it was found,
    what was edited by hand, hidden, first and last seen), `ports` (each node's interfaces), `links` (each
    connection, port to port: kind, speed, which method found it), and `views` (several layouts of one map: each
    node's position and visibility per view). Metrics over time go to history tables, by node and port. Scans never
    overwrite what was edited by hand, and a node deleted by hand stays hidden.
  - **Only data shared by all network nodes** lives in the map's tables. Switch, firewall, router and access point
    modules keep their own tables and metrics, so no table grows columns that make sense for one kind of device.
  - **The ISP is a node too**: its name, AS number and what else can be read, with a configurable icon (every node
    has one), a wireframe globe by default, the usual internet symbol.
  - **The ISP's address** comes from the router first (its WAN address over SNMP); if that gives no public address
    (no SNMP, or carrier NAT), from a STUN query. Its AS number and name come from a DNS lookup (Team Cymru),
    cached for a day; a setting turns the online part off.
  - **Scans run on the server and on agents**: agents with the module scan their own subnets, and the map merges
    everything.
  - **Switches** (2026-11-23): managed ones (with an address) are told apart by SNMP, else by their own web page's
    title, asked once a day of network gear makers only; unmanaged ones are guessed behind a switch port with several
    devices, else put in by hand (*Add a node between…*). A link made by hand replaces the scan's guessed one.
    Switches with no forwarding table (TP-Link Easy Smart, by its login; SNMP ones by their counters) are traced: a
    burst of packets to each host shows on the port that leads to it. A switch nothing sees into gets the wired-looking
    devices guessed behind it; *Put devices behind it…* moves them by hand.
  - **Cable or Wi-Fi** (2026-11-23): certain from agents, SNMP port types and LLDP; otherwise guessed (private MACs,
    Wi-Fi-only makers) and drawn fainter until the user confirms or corrects it. Cables are straight lines, Wi-Fi
    curves; each kind's curve, dash pattern and its march, the flowing dots and a glow are set by the theme.

### Firewall

Firewall data, analysed.

- **Traffic on the world map**: a heat map of traffic by point, area or region.
- **Ports per place**: which ports each point or region uses, and whether its requests pass or are blocked.
- **Port view**: pick a port or a range of ports, and see only the traffic on them.
- **Started (2026-12-16)**: `modules/firewall`, its engine built into UniDash (`unidash firewall`). Done: the map
  (points, areas, countries), ports per place, the port view, top blocked, rule hits, interfaces, recent events, a
  `*/firewall` card, history of counts by port and interface; rules listed, added, edited, moved, switched off and
  deleted, each change shown as a diff before, refused if it could block UniDash's own connection unless forced, and
  rolled back by itself unless confirmed. Backends: Linux with an agent (nftables, iptables, ufw; kernel log and
  conntrack), OPNsense (REST, its own savepoint roll-back), MikroTik (REST, undone from UniDash), OpenWrt (ubus, uci's
  own roll-back), pfSense (REST package, read-only: rules numbered by place, no roll-back), and any firewall's syslog
  (netfilter/ufw/OpenWrt/Ubiquiti, filterlog, FortiGate, Cisco ASA, MikroTik, and patterns of your own; read-only).
  Left: Windows Firewall and macOS pf (with their agents), OpenWrt over SSH, pfSense's rule editing once its API
  keeps ids, events into the log store, and checking against real devices.

### Switch

- The switch's data: ports, traffic, errors and the like.
- Controlling ports, where enabled and possible.
- VLANs.

### Router

- The router's data and functions.

### Access point

- The access point's data and functions.

### Other network infrastructure

All network gear and its functions: whatever else the network has, as the modules above grow.

## UniDash features these need

- **Node graph in layouts**: the network graph (`ui.network`) as a layout element, drawn in reports too, and made
  to scale from a few nodes to a few thousand: smooth with ~1,000, details by zoom level, fit to view, search, and
  leaf nodes grouped behind their switch ("24 hosts") until opened.
- **Editing graphs**: adding, removing, linking and moving nodes on a dashboard, with the result saved.
- **Places of IP addresses (done, 2026-12-16)**: DB-IP Lite, opt-in in *Server settings → IP places*; `/api/places`.
- **Port filters (done, 2026-12-16)**: `where: { "port": { "ports": "22, 8000-8100" } }` in layouts; world maps of rows.

## Later

- **Custom UI elements from modules (done, 2026-12-16)**: a module brings layout elements of its own in module.json's
  `elements`, used in its layouts like the built-in ones: templates of built-in elements with parameters, and script
  elements drawn by its `elements.js` (high risk, like `widget.js`) with a fallback for reports. The system module's
  overview tiles are a template (docs/modules.md, Custom elements).
- **Kubernetes (first version, 2026-12-16)**: `modules/kubernetes`, its engine built into UniDash (`unidash
  kubernetes`, standard library only): nodes, namespaces, pods, workloads, services, ingresses, jobs into records,
  metrics-server's CPU and memory into history, events and pods' logs into the log store; restart, scale, delete pod,
  cordon, exec and a shell over websocket exec. Low priority. Left: checking against a real cluster (k3s, kind), old
  auth-provider logins, draining nodes, paging for very large clusters.
- **Windows and macOS agents**: after the modules, not a priority.
- **Device modules** (solar inverters, smart plugs, UPSes and the like over MQTT, Modbus and SNMP): when wanted.
