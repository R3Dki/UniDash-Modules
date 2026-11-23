# System

CPU, memory and disk use, load, uptime, and the CPU, GPU and disk temperatures, every couple of seconds; with them
each core, every filesystem, drive and network interface, the GPUs, every sensor, swap, batteries, and what the
machine is: its system, firmware, CPUs, memory modules, displays and other devices. It reads `/proc`, `/sys`, `/etc`
and the firmware tables directly, so it needs nothing installed.

Install it on each machine to watch (`sudo unidash module install ./system`), or add it as a server source to watch
the server itself. Its history keeps every value, so the charts go back as far as your history settings do.

**Widgets**

- *Overview*: bars for CPU, memory and disk (amber past 80%, red past 95%; disk amber at 85%), the temperatures the
  machine has sensors for, its name and uptime. It grows and shrinks with its card.
- *CPU and memory*: both as a chart over the dashboard's time range.

**Settings**

- *Seconds between updates*: default 2; decimals work (`0.5`).

**What it sends**: one message per update. The keys the module always had keep their meaning: `cpu`, `mem` and
`disk` in % (one decimal), `memUsed`, `memTotal`, `diskUsed` and `diskTotal` in KiB (disk is the root filesystem,
`/`), `load`, `uptime` in seconds, `temps` with `cpu`, `gpu` and `disk`. Next to them:

- `cores` (each core's use and clock), `procs`, `threads`, `users` (login sessions);
- `memory` (every `/proc/meminfo` figure worth showing), `swap`, `swaps` (each swap device or file), `zram`;
- `filesystems`, `drives` (what each drive is, with its reads, writes, IO operations, busy % and temperature);
- `net` (each interface with its addresses, rates, errors and link `speed` in Mb/s; a Wi-Fi one's `signal` in dBm,
  `freq`, its channel in MHz, and as its `speed` the rate it's sending at now, as `iw dev` and NetworkManager show them), `route` (the default gateways), `dns`;
- `gpus` (each GPU with its use, VRAM, temperature, power and clock), `sensors` (every hwmon reading),
  `batteries`, `adapters`;
- `info`: hostname, OS, kernel, architecture, init, product, board, chassis, BIOS, boot time, locale, time zone,
  package counts, CPU packages with their caches, memory modules, displays, Bluetooth adapters, sound cards,
  cameras and the TPM. It's gathered at start and every 10 minutes.

A key is left out when the machine doesn't have it, except the lists the widgets show (`filesystems`, `drives`, `net`, `gpus`, `sensors`, `batteries`), which are empty then. Lists are cut at a few hundred items (`truncated` says which
and from how many), so a message stays small; a typical one is 5 to 10 KB.

**Units**: sizes in bytes (except the old KiB keys above), rates per second (bytes, packets, IO operations), % as
0 to 100 with one decimal, temperatures in °C, clocks in MHz, power in W, voltages in V, current in A, battery
capacity in Wh, times in seconds, the boot time in Unix seconds.

**As root** (on agents, which run modules as root) it also reads the memory modules (size, type, speed, maker, part
and serial number, from the SMBIOS tables), the product, board and chassis serial numbers, SATA drive serials, and
each display's current mode; without root a display shows its preferred mode, which is usually the same.

**Optional programs**, used when they're on the PATH and never needed: `nvidia-smi` for NVIDIA GPUs (name, use,
VRAM, temperature, power, clock; NVIDIA's own driver reports nothing through `/sys`) and `rpm` for the number of
RPM packages. dpkg, pacman, apk, flatpak and snap packages are counted from their databases. GPU names come from
`pci.ids` (hwdata) and libdrm's `amdgpu.ids` when they're there.

**Temperatures**: `temps` is the hottest sensor of each kind, by driver: CPU (`coretemp`, `k10temp`, `zenpower`, ARM
thermal zones), GPU (`amdgpu`, `radeon`, `nouveau`, NVIDIA through `nvidia-smi`) and disk (`nvme`, `drivetemp`).
`sensors` has every reading, named as lm-sensors does (`k10temp-pci-00c3`). A GPU or chip that's asleep (a laptop's
second GPU) is left alone, since reading it would wake it.

**Filesystems**: those on a drive, network and shared ones (NFS, SMB, sshfs, ZFS, virtiofs and the like), tmpfs at
`/tmp` and `/dev/shm`, and `/` whatever it is. Left out: `/proc`, `/sys`, cgroups, `/run` and the other tmpfs,
snaps and other read-only images, and containers' overlays. A filesystem mounted at several places (bind mounts,
btrfs subvolumes) shows once, at its shortest path. `use` is as `df` says it: blocks kept for root count as full. A
network mount that hangs is skipped until it answers again.

**Building**: `run` starts the collector built for the machine from `bin/` (x86-64, 64-bit ARM, and 32-bit ARM from
ARMv6, the older Raspberry Pis). After changing the code in `collector/`, run its tests (`cd collector && go test
./...`) and `./build.sh`, which needs Go and builds all three.
