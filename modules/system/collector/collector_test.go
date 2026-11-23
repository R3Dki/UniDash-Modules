package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	linux = "testdata/linux"
	arm   = "testdata/arm"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

// fakeStatfs answers statfs for the fake tree: 1000 blocks of 4 KiB, 400 free, 300 available to users.
func fakeStatfs(t *testing.T) {
	old := statfs
	t.Cleanup(func() { statfs = old })
	statfs = func(path string, st *syscall.Statfs_t) error {
		*st = syscall.Statfs_t{Blocks: 1000, Bfree: 400, Bavail: 300, Frsize: 4096, Bsize: 4096, Files: 100, Ffree: 75}
		if strings.HasSuffix(path, "/media/pool") {
			st.Files = 0 // zfs and btrfs say nothing about inodes
		}
		return nil
	}
}

func fakeAddrs(t *testing.T) {
	old := ifaceAddrs
	t.Cleanup(func() { ifaceAddrs = old })
	ifaceAddrs = func() map[string][2][]string {
		return map[string][2][]string{"eth0": {{"192.168.1.10/24"}, {"2001:db8::10/64"}}}
	}
	oldLinks := wifiLinks
	t.Cleanup(func() { wifiLinks = oldLinks })
	wifiLinks = func() map[string]wifiLink {
		return map[string]wifiLink{"wlan0": {5180, 433, -60}, "eth0": {2412, 54, -40}}
	}
}

func TestStat(t *testing.T) {
	s := readStat(linux)
	eq(t, "all", s.all, cpuTimes{total: 10000, idle: 8500})
	eq(t, "cpu1", s.cores[1], cpuTimes{total: 5000, idle: 4400})
	eq(t, "btime", s.btime, int64(1700000000))
	eq(t, "busy", busy(cpuTimes{1000, 800}, cpuTimes{2000, 1550}), 25.0)
	eq(t, "no time passed", busy(cpuTimes{1000, 800}, cpuTimes{1000, 800}), 0.0)
	eq(t, "iowait going back", busy(cpuTimes{1000, 800}, cpuTimes{2000, 700}), 100.0)
	eq(t, "one decimal", busy(cpuTimes{0, 0}, cpuTimes{3, 2}), 33.3)
}

func TestCPU(t *testing.T) {
	prev := readStat(linux)
	cur := cpuStat{cores: map[int]cpuTimes{0: {prev.cores[0].total + 100, prev.cores[0].idle + 50}, 1: prev.cores[1]}}
	cores := coreList(linux, prev, cur, nil)
	eq(t, "cores", cores, []obj{{"name": "cpu0", "use": 50.0, "mhz": int64(1800)}, {"name": "cpu1", "use": 0.0, "mhz": int64(1900)}})
	eq(t, "packages", cpuPackages(linux), []obj{{"package": int64(0), "cores": 1, "threads": 2,
		"model": "Intel(R) Core(TM) i5-8250U CPU @ 1.60GHz", "vendor": "Intel", "maxMHz": int64(3400), "baseMHz": int64(1600),
		"caches": obj{"l1d": int64(32 << 10), "l1i": int64(32 << 10), "l2": int64(256 << 10), "l3": int64(6144 << 10)}}})
	eq(t, "arm packages", cpuPackages(arm), []obj{{"package": int64(0), "cores": 4, "threads": 4, "model": "Cortex-A72", "vendor": "ARM"}})
	load, threads := loadavg(linux)
	eq(t, "load", load, []float64{0.52, 0.58, 0.59})
	eq(t, "threads", threads, int64(1820))
	n, ok := users(linux)
	eq(t, "users", n, 2)
	eq(t, "users ok", ok, true)
	eq(t, "cache size", cacheSize("32M"), int64(32<<20))
}

func TestMemory(t *testing.T) {
	m := meminfo(linux)
	eq(t, "memory", memory(m), obj{"total": int64(16000000 << 10), "available": int64(8000000 << 10),
		"used": int64(8000000 << 10), "use": 50.0, "free": int64(2000000 << 10), "buffers": int64(100000 << 10),
		"cached": int64(5000000 << 10), "shared": int64(200000 << 10), "slab": int64(400000 << 10),
		"reclaimable": int64(300000 << 10), "dirty": int64(1000 << 10), "writeback": int64(0),
		"committed": int64(12000000 << 10), "zswap": int64(10000 << 10), "zswapped": int64(30000 << 10),
		"hugeTotal": int64(4 * 2048 << 10), "hugeFree": int64(2048 << 10), "hugeSize": int64(2048 << 10)})
	eq(t, "swap", swap(m), obj{"total": int64(4000000 << 10), "free": int64(3000000 << 10), "used": int64(1000000 << 10), "use": 25.0})
	eq(t, "swaps", swaps(linux), []obj{
		{"name": "/dev/zram0", "type": "partition", "size": int64(4000000 << 10), "used": int64(1000000 << 10), "priority": int64(100)},
		{"name": "/swap file", "type": "file", "size": int64(1000 << 10), "used": int64(0), "priority": int64(-2)}})
	eq(t, "zram", zram(linux), []obj{{"name": "zram0", "size": int64(4096000000), "data": int64(409600000),
		"compressed": int64(102400000), "used": int64(110000000), "ratio": 4.0, "algorithm": "zstd"}})
	eq(t, "old kernel", memAvailable(map[string]int64{"MemFree": 1, "Buffers": 2, "Cached": 3}), int64(6))
}

func TestMounts(t *testing.T) {
	var got []string
	for _, m := range realMounts(mounts(linux)) {
		got = append(got, m.mount+" "+m.fstype)
	}
	// /home is / again (same btrfs), /srv/data a bind of /data, /mnt/x's tmpfs is under an ext4 mounted over it;
	// proc, sysfs, cgroups, /run, devtmpfs, snaps, docker's overlays and the portal are left out
	eq(t, "real mounts", got, []string{"/ btrfs", "/boot ext4", "/data xfs", "/dev/shm tmpfs", "/media/pool zfs",
		"/mnt/my disk ext4", "/mnt/nas nfs4", "/mnt/x ext4", "/tmp tmpfs"})
	eq(t, "overlay root", realMount(mount{mount: "/", fstype: "overlay", source: "overlay"}), true)
	eq(t, "unescape", unescape(`a\040b\134c\0`), `a b\c\0`)
}

func TestFilesystems(t *testing.T) {
	fakeStatfs(t)
	fss := filesystems(linux, &fsStat{})
	eq(t, "count", len(fss), 9)
	eq(t, "root", fss[0], obj{"mount": "/", "device": "/dev/nvme0n1p3", "type": "btrfs", "size": uint64(4096000),
		"used": uint64(2457600), "free": uint64(1228800), "use": 66.7, "inodesUse": 25.0})
	eq(t, "no inodes", fss[4]["inodesUse"], nil)
	eq(t, "nfs device", fss[6]["device"], "nas:/export")
}

func TestHungStatfs(t *testing.T) {
	release := make(chan struct{})
	old := statfs
	t.Cleanup(func() { statfs = old })
	statfs = func(path string, st *syscall.Statfs_t) error {
		if path == "/hung" {
			<-release
		}
		st.Blocks = 1
		return nil
	}
	var s fsStat
	start := time.Now()
	if _, ok := s.stat("/hung", 50*time.Millisecond); ok {
		t.Fatal("a hung mount answered")
	}
	if _, ok := s.stat("/hung", time.Hour); ok || time.Since(start) > time.Second {
		t.Fatal("a mount still hung was asked again")
	}
	if _, ok := s.stat("/fine", time.Second); !ok {
		t.Fatal("another mount was stopped by the hung one")
	}
	close(release)
	for i := 0; ; i++ {
		if _, ok := s.stat("/hung", time.Second); ok {
			break
		}
		if i > 100 {
			t.Fatal("a mount that came back is still skipped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDrives(t *testing.T) {
	eq(t, "names", driveNames(linux), []string{"nvme0n1", "sda"})
	eq(t, "nvme", driveInfo(linux, "nvme0n1"), obj{"name": "nvme0n1", "model": "Samsung SSD 990 PRO 1TB",
		"serial": "S6Z1NU0X000000X", "size": int64(1953525168 * 512), "rotational": false, "removable": false, "transport": "nvme"})
	eq(t, "sata", driveInfo(linux, "sda"), obj{"name": "sda", "model": "WDC WD40EFRX-68N", "serial": "WD-WCC7K",
		"size": int64(7814037168 * 512), "rotational": true, "removable": false, "transport": "scsi"})
	temp, ok := driveTemp(linux, "nvme0n1")
	eq(t, "temp", temp, 35.9)
	eq(t, "temp ok", ok, true)
	for _, c := range [][4]string{
		{"sdb", "../devices/pci0000:00/0000:00:14.0/usb2/2-1/2-1:1.0/host6/target6:0:0/6:0:0:0/block/sdb", "", "usb"},
		{"sda", "../devices/pci0000:00/0000:00:17.0/ata1/host0/target0:0:0/0:0:0:0/block/sda", "", "sata"},
		{"mmcblk0", "../devices/platform/emmc2bus/fe340000.mmc/mmc_host/mmc0/mmc0:aaaa/block/mmcblk0", "SD", "sd"},
		{"vda", "../devices/pci0000:00/0000:00:04.0/virtio1/block/vda", "", "virtio"},
		{"sr0", "../devices/pci0000:00/0000:00:1f.2/ata2/host1/target1:0:0/1:0:0:0/block/sr0", "", "sata"},
	} {
		eq(t, "transport of "+c[0], transport(c[0], c[1], c[2]), c[3])
	}
	ds := diskstats(linux)
	eq(t, "diskstats", ds["nvme0n1"], diskCounters{reads: 1000, writes: 2000, readSectors: 80000, writeSectors: 160000, ioMillis: 1500})
	o := obj{}
	diskRates(o, diskCounters{reads: 100, writes: 100, readSectors: 1000, writeSectors: 2000, ioMillis: 100},
		diskCounters{reads: 300, writes: 200, readSectors: 5000, writeSectors: 4000, ioMillis: 1100}, 2)
	eq(t, "rates", o, obj{"read": int64(1024000), "write": int64(512000), "iops": 150.0, "busy": 50.0})
	o = obj{}
	diskRates(o, diskCounters{reads: 300}, diskCounters{reads: 1}, 2)
	eq(t, "counter reset", o, obj{})
}

func TestNet(t *testing.T) {
	names, counters := netdev(linux)
	eq(t, "names", names, []string{"lo", "eth0", "wlan0", "br0"})
	eq(t, "eth0", counters["eth0"], netCounters{rx: 1000000, rxPackets: 1000, rxErrors: 2, tx: 500000, txPackets: 800, txErrors: 1})
	eq(t, "eth0 info", netInfo(linux, "eth0"), obj{"name": "eth0", "mac": "9c:6b:00:00:00:01", "type": "ethernet", "driver": "e1000e"})
	eq(t, "wlan0 type", netInfo(linux, "wlan0")["type"], "wifi")
	eq(t, "br0 type", netInfo(linux, "br0")["type"], "bridge")
	eq(t, "lo has no MAC", netInfo(linux, "lo")["mac"], nil)
	o := obj{}
	netLive(o, linux, "eth0", netCounters{rx: 1000, rxPackets: 10, tx: 500, txPackets: 5},
		netCounters{rx: 3000, rxPackets: 30, tx: 1500, txPackets: 6, rxErrors: 2, txErrors: 1}, true, 2)
	eq(t, "live", o, obj{"state": "up", "speed": int64(1000), "mtu": int64(1500), "rx": int64(1000), "tx": int64(500),
		"rxPackets": 10.0, "txPackets": 0.5, "rxErrors": uint64(2), "txErrors": uint64(1)})
	o = obj{}
	netLive(o, linux, "wlan0", netCounters{}, netCounters{rx: 5}, false, 2)
	eq(t, "no speed, no rates without a previous sample", o, obj{"state": "up", "mtu": int64(1500), "rxErrors": uint64(0), "txErrors": uint64(0)})
	eq(t, "route", route(linux), obj{"iface": "eth0", "gateway": "192.168.1.1", "iface6": "eth0", "gateway6": "fe80::1"})
	eq(t, "dns", dns(linux), []string{"192.168.1.1", "2001:db8::1"})
	eq(t, "wifi", wireless(linux), map[string]float64{"wlan0": -52})
}

func TestGPU(t *testing.T) {
	gpus := gpuInfo(linux, readIDs(linux, "pci.ids"))
	eq(t, "info", gpus, []obj{
		{"slot": "0000:00:02.0", "model": "Iris Xe Graphics", "vendor": "Intel", "driver": "i915", "card": "card0"},
		{"slot": "0000:01:00.0", "model": "GeForce RTX 4070", "vendor": "NVIDIA"},
		{"slot": "0000:03:00.0", "model": "AMD Radeon RX 9060 XT", "vendor": "AMD", "driver": "amdgpu", "vram": int64(17095983104), "card": "card1"},
	})
	for _, g := range gpus {
		gpuLive(g, linux)
	}
	eq(t, "intel clock", gpus[0]["mhz"], int64(300))
	eq(t, "nvidia asleep", gpus[1]["asleep"], true)
	eq(t, "amd live", gpus[2], obj{"slot": "0000:03:00.0", "model": "AMD Radeon RX 9060 XT", "vendor": "AMD",
		"driver": "amdgpu", "vram": int64(17095983104), "card": "card1", "busy": 37.0, "vramUsed": int64(2357067776),
		"temp": 51.0, "power": 24.0, "mhz": int64(2450)})
	eq(t, "board gpu", gpuInfo(arm, nil), []obj{{"slot": "gpu", "card": "card1", "driver": "vc4-drm", "model": "brcm,bcm2711-vc5"}})
	eq(t, "nvidia-smi", parseNvidiaSmi("00000000:01:00.0, NVIDIA GeForce RTX 4070, 12282, 1024, 7, 45, 18.52, 210\n"+
		"00000000:02:00.0, Tesla T4, 15360, [N/A], [N/A], 40, [N/A], 300"), map[string]obj{
		"0000:01:00.0": {"model": "NVIDIA GeForce RTX 4070", "vram": int64(12282 << 20), "vramUsed": int64(1024 << 20),
			"busy": 7.0, "temp": 45.0, "power": 18.5, "mhz": int64(210)},
		"0000:02:00.0": {"model": "Tesla T4", "vram": int64(15360 << 20), "temp": 40.0, "mhz": int64(300)}})
	v, d := idsName(readIDs(linux, "pci.ids"), "8086", "46A8")
	eq(t, "pci.ids", v+" / "+d, "Intel Corporation / Alder Lake-UP3 GT2 [Iris Xe Graphics]")
	_, d = idsName(readIDs(linux, "pci.ids"), "8086", "0639")
	eq(t, "subsystem lines aren't devices", d, "")
}

func TestDisplays(t *testing.T) {
	eq(t, "displays", displays(linux, nil), []obj{
		{"name": "card1-DP-2", "connected": true, "width": int64(1920), "height": int64(1080), "refresh": 60.0,
			"monitor": "Test Monitor", "maker": "ABC", "inches": 23.8},
		// card1-HDMI-A-1 has nothing connected, so it's left out
	})
	cur := displays(linux, map[string]drmMode{"card1-DP-2": {width: 1280, height: 720, refresh: 59.94}})
	eq(t, "current mode", []any{cur[0]["width"], cur[0]["height"], cur[0]["refresh"]}, []any{int64(1280), int64(720), 59.94})
	if _, ok := parseEDID([]byte("not an edid")); ok {
		t.Error("junk read as an EDID")
	}
}

func TestSensors(t *testing.T) {
	s, temps := sensors(linux)
	eq(t, "sensors", s, []obj{
		{"chip": "amdgpu-pci-0300", "label": "edge", "type": "temp", "value": 43.0},
		{"chip": "amdgpu-pci-0300", "label": "junction", "type": "temp", "value": 51.0},
		{"chip": "amdgpu-pci-0300", "label": "fan1", "type": "fan", "value": 0.0},
		{"chip": "amdgpu-pci-0300", "label": "vddgfx", "type": "in", "value": 0.366},
		{"chip": "amdgpu-pci-0300", "label": "PPT", "type": "power", "value": 24.0},
		{"chip": "k10temp-pci-00c3", "label": "Tctl", "type": "temp", "value": 53.4},
		{"chip": "k10temp-pci-00c3", "label": "Tccd1", "type": "temp", "value": 35.5},
		{"chip": "nvme-pci-0400", "label": "Composite", "type": "temp", "value": 35.9},
		{"chip": "nvme-pci-0400", "label": "Sensor 2", "type": "temp", "value": 73.9},
		{"chip": "spd5118-i2c-16-51", "label": "temp1", "type": "temp", "value": 33.5},
	})
	eq(t, "temps", temps, obj{"cpu": 53.4, "gpu": 51.0, "disk": 73.9})
	s, temps = sensors(arm)
	eq(t, "thermal zones", s, []obj{{"chip": "cpu-thermal", "label": "thermal_zone0", "type": "temp", "value": 48.2}})
	eq(t, "arm temps", temps, obj{"cpu": 48.2})
	eq(t, "virtual chip", chipID("iwlwifi_1", "../../devices/virtual/thermal/thermal_zone0/hwmon8"), "iwlwifi_1-virtual-0")
}

func TestPower(t *testing.T) {
	bats, adapters := power(linux)
	eq(t, "batteries", bats, []obj{{"name": "BAT0", "model": "01AV430", "maker": "SMP", "technology": "Li-poly",
		"status": "Discharging", "percent": 80.0, "cycles": 120.0, "designCapacity": 57.0, "capacity": 51.3,
		"health": 90.0, "power": 9.12, "timeToEmpty": int64(16200)}})
	eq(t, "adapters", adapters, []obj{{"name": "AC", "type": "Mains", "online": false}})
}

func TestHostInfo(t *testing.T) {
	o := hostInfo(context.Background(), linux)
	for k, want := range map[string]any{
		"hostname": "testbox", "kernel": "6.8.0-test", "arch": "x86_64", "init": "systemd", "boot": int64(1700000000),
		"locale": "it_IT.UTF-8", "timezone": "Europe/Rome", "tpm": "2.0",
		"os":           obj{"name": "Test Linux 1.2 (Fake)", "id": "testos", "version": "1.2"},
		"packages":     obj{"dpkg": 2, "pacman": 2, "apk": 3, "flatpak": 2, "snap": 1},
		"packagesText": "3 (apk), 2 (dpkg), 2 (flatpak), 2 (pacman), 1 (snap)",
		// a placeholder serial is left out
		"product": obj{"vendor": "LENOVO", "name": "20KHCTO1WW", "version": "ThinkPad X1 Carbon 6th"},
		"board":   obj{"vendor": "LENOVO", "name": "20KHCTO1WW"},
		"chassis": obj{"type": "Notebook"},
		"bios":    obj{"vendor": "LENOVO", "version": "N23ET59W (1.34 )", "date": "11/08/2018"},
		"memoryModules": []obj{{"size": int64(32 << 30), "slot": "DIMM A1", "bank": "BANK 0", "type": "DDR5",
			"maxSpeed": uint32(6000), "speed": uint32(5600), "maker": "Kingston", "serial": "1234ABCD", "part": "KF560C36-32"}},
		"bluetooth": []obj{{"name": "hci0", "maker": "Intel Corp.", "model": "Bluetooth wireless interface", "driver": "btusb", "blocked": false}},
		"sound": []obj{{"index": int64(0), "id": "PCH", "driver": "HDA-Intel", "name": "HDA Intel PCH"},
			{"index": int64(1), "id": "AD1", "driver": "USB-Audio", "name": "AD1"}},
		"cameras": []obj{{"name": "Integrated Camera: Integrated C", "device": "video0"}},
	} {
		eq(t, k, o[k], want)
	}
	a := hostInfo(context.Background(), arm)
	eq(t, "board", a["product"], obj{"name": "Raspberry Pi 4 Model B Rev 1.4", "serial": "100000000000000a"})
}

func TestCollect(t *testing.T) {
	fakeStatfs(t)
	fakeAddrs(t)
	c := newCollector(context.Background(), linux)
	c.refreshInfo()
	prev := c.counters()
	prev.at = prev.at.Add(-time.Second)
	prev.stat.all = cpuTimes{prev.stat.all.total - 1000, prev.stat.all.idle - 750}
	d := prev.disks["nvme0n1"]
	d.readSectors -= 2000
	prev.disks["nvme0n1"] = d
	n := prev.nets["eth0"]
	n.rx -= 10000
	prev.nets["eth0"] = n
	c.prev = prev
	m := c.collect()
	b, err := encode(m)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	// the old script's keys, with their meaning: KiB, % with one decimal, the root filesystem
	for k, want := range map[string]any{"host": "testbox", "cpu": 25.0, "mem": 50.0, "memUsed": 8000000.0,
		"memTotal": 16000000.0, "disk": 60.0, "diskUsed": 2400.0, "diskTotal": 4000.0, "uptime": 3600.0,
		"load": []any{0.52, 0.58, 0.59}, "temps": map[string]any{"cpu": 53.4, "gpu": 51.0, "disk": 73.9}} {
		eq(t, k, got[k], want)
	}
	eq(t, "procs", got["procs"] != nil, true)
	near := func(what string, got any, want float64) { // the second between samples is a little more by now
		if f, _ := got.(float64); f < want*0.95 || f > want {
			t.Errorf("%s = %v, want about %v", what, got, want)
		}
	}
	drives := got["drives"].([]any)
	near("drive read", drives[0].(map[string]any)["read"], 2000*512)
	eq(t, "drive temp", drives[0].(map[string]any)["temp"], 35.9)
	nets := got["net"].([]any)
	eq(t, "net names", len(nets), 3)
	eth := nets[0].(map[string]any)
	near("eth0 rx", eth["rx"], 10000)
	eq(t, "eth0 ipv4", eth["ipv4"], []any{"192.168.1.10/24"})
	eq(t, "wifi signal, /proc/net/wireless's", nets[1].(map[string]any)["signal"], -52.0)
	eq(t, "wifi channel", nets[1].(map[string]any)["freq"], 5180.0)
	eq(t, "wifi speed, its sending rate", nets[1].(map[string]any)["speed"], 433.0)
	eq(t, "only on Wi-Fi", eth["freq"], nil)
	eq(t, "eth0 speed its own", eth["speed"], 1000.0)
	eq(t, "gpus", len(got["gpus"].([]any)), 3)
	eq(t, "info kept", got["info"].(map[string]any)["hostname"], "testbox")
	eq(t, "nothing cut", got["truncated"], nil)
}

func TestCaps(t *testing.T) {
	m := obj{"host": "big", "sensors": make([]obj, 2000), "info": obj{"cpus": make([]obj, 100)}}
	for i := range m["sensors"].([]obj) {
		m["sensors"].([]obj)[i] = obj{"chip": "chip", "label": strings.Repeat("x", 100), "type": "temp", "value": 1.5}
	}
	b, err := encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > maxBytes {
		t.Fatalf("message of %d bytes", len(b))
	}
	var got struct {
		Sensors   []any
		Info      struct{ Cpus []any }
		Truncated map[string]int
	}
	json.Unmarshal(b, &got)
	eq(t, "sensors", len(got.Sensors), 512)
	eq(t, "cpus", len(got.Info.Cpus), 64)
	eq(t, "truncated", got.Truncated, map[string]int{"sensors": 2000, "info.cpus": 100})

	huge := obj{"cores": make([]obj, 1024), "filesystems": make([]obj, 256)}
	for _, k := range []string{"cores", "filesystems"} {
		for i := range huge[k].([]obj) {
			huge[k].([]obj)[i] = obj{"name": strings.Repeat("y", 300)}
		}
	}
	b, _ = encode(huge)
	if len(b) > maxBytes || !strings.Contains(string(b), `"truncated":{"cores":1024,"filesystems":256}`) {
		t.Fatalf("a message too big for its caps: %d bytes, %s", len(b), b[len(b)-80:])
	}
}

func TestInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 2 * time.Second, "soon": 2 * time.Second, "-1": 2 * time.Second,
		"0.5": 500 * time.Millisecond, "10": 10 * time.Second, "NaN": 2 * time.Second, "0.01": 100 * time.Millisecond} {
		eq(t, "interval "+in, interval(in), want)
	}
}

func TestClean(t *testing.T) {
	eq(t, "placeholder", clean(" To Be Filled By O.E.M. "), "")
	eq(t, "controls", clean("a\x01b\tc"), "abc")
	eq(t, "long", len(clean(strings.Repeat("z", 300))), 128)
}

func TestNetlinkAttrs(t *testing.T) {
	b := append(nlAttr(4, []byte("wlan0\x00")), nlAttr(38|0x8000, []byte{0x3c, 0x14, 0, 0})...)
	eq(t, "padded", len(b), 12+8)
	a := nlAttrs(b)
	eq(t, "name", string(a[4]), "wlan0\x00")
	eq(t, "flags dropped", len(a[38]), 4)
	eq(t, "cut short", len(nlAttrs(b[:14])), 1)

	u32 := binary.NativeEndian.AppendUint32(nil, 4333)
	rate, signal := staInfo(append(nlAttr(7, []byte{0xc4}), nlAttr(8|0x8000, nlAttr(5, u32))...))
	eq(t, "rate in Mb/s", rate, int64(433))
	eq(t, "signal signed", signal, int64(-60))
	rate, _ = staInfo(nlAttr(8, nlAttr(1, binary.NativeEndian.AppendUint16(nil, 65))))
	eq(t, "old 16-bit rate rounded", rate, int64(7))
	rate, signal = staInfo(nil)
	eq(t, "nothing", rate+signal, int64(0))
}
