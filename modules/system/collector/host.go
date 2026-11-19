package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// hostInfo is what describes the machine: its system, firmware, packages and the devices that don't change
// between samples. GPUs, drives, interfaces and batteries are with their live figures instead.
func hostInfo(ctx context.Context, root string) obj {
	o := obj{}
	p := func(rel string) string { return filepath.Join(root, rel) }
	o.set("hostname", read(p("proc/sys/kernel/hostname")))
	osr := keyValues(p("etc/os-release"))
	if len(osr) == 0 {
		osr = keyValues(p("usr/lib/os-release"))
	}
	name := osr["PRETTY_NAME"]
	if name == "" {
		name = strings.TrimSpace(osr["NAME"] + " " + osr["VERSION"])
	}
	osInfo := obj{}
	osInfo.set("name", name)
	osInfo.set("id", osr["ID"])
	osInfo.set("version", osr["VERSION_ID"])
	o.set("os", osInfo)
	o.set("kernel", read(p("proc/sys/kernel/osrelease")))
	arch := read(p("proc/sys/kernel/arch"))
	if arch == "" && root == "/" {
		arch = unameMachine()
	}
	o.set("arch", arch)
	o.set("init", read(p("proc/1/comm")))
	if s := readStat(root); s.btime > 0 {
		o["boot"] = s.btime
	}
	o.set("locale", locale(root))
	o.set("timezone", timezone(root))
	pk := packages(ctx, root)
	o.set("packages", pk)
	o.set("packagesText", packagesText(pk))

	dmi := func(f string) string { return read(p("sys/class/dmi/id/" + f)) }
	product := obj{}
	product.set("vendor", dmi("sys_vendor"))
	product.set("name", dmi("product_name"))
	product.set("version", dmi("product_version"))
	product.set("family", dmi("product_family"))
	product.set("serial", dmi("product_serial"))
	product.set("uuid", dmi("product_uuid"))
	if product["name"] == nil { // ARM boards: the device tree's model and serial
		product.set("name", read(p("proc/device-tree/model")))
		product.set("serial", read(p("proc/device-tree/serial-number")))
	}
	o.set("product", product)
	board := obj{}
	board.set("vendor", dmi("board_vendor"))
	board.set("name", dmi("board_name"))
	board.set("version", dmi("board_version"))
	board.set("serial", dmi("board_serial"))
	o.set("board", board)
	chassis := obj{}
	if t, err := strconv.Atoi(dmi("chassis_type")); err == nil && t > 0 && t < len(chassisTypes) {
		chassis.set("type", chassisTypes[t])
	}
	chassis.set("vendor", dmi("chassis_vendor"))
	chassis.set("serial", dmi("chassis_serial"))
	o.set("chassis", chassis)
	bios := obj{}
	bios.set("vendor", dmi("bios_vendor"))
	bios.set("version", dmi("bios_version"))
	bios.set("date", dmi("bios_date"))
	bios.set("release", dmi("bios_release"))
	o.set("bios", bios)

	o.set("cpus", cpuPackages(root))
	o.set("memoryModules", memoryModules(root))
	o.set("displays", displays(root, drmModes(root)))
	usbIDs := readIDs(root, "usb.ids")
	o.set("bluetooth", bluetooth(root, usbIDs))
	o.set("sound", soundCards(root))
	o.set("cameras", cameras(root))
	if v := read(p("sys/class/tpm/tpm0/tpm_version_major")); v != "" {
		o.set("tpm", cmpOr(map[string]string{"1": "1.2", "2": "2.0"}[v], v))
	} else if exists(p("sys/class/tpm/tpm0")) {
		o["tpm"] = "present"
	}
	return o
}

var chassisTypes = []string{"", "Other", "Unknown", "Desktop", "Low Profile Desktop", "Pizza Box", "Mini Tower",
	"Tower", "Portable", "Laptop", "Notebook", "Hand Held", "Docking Station", "All in One", "Sub Notebook",
	"Space-saving", "Lunch Box", "Main Server Chassis", "Expansion Chassis", "SubChassis", "Bus Expansion Chassis",
	"Peripheral Chassis", "RAID Chassis", "Rack Mount Chassis", "Sealed-case PC", "Multi-system Chassis",
	"Compact PCI", "Advanced TCA", "Blade", "Blade Enclosure", "Tablet", "Convertible", "Detachable", "IoT Gateway",
	"Embedded PC", "Mini PC", "Stick PC"}

func unameMachine() string {
	var u syscall.Utsname
	if syscall.Uname(&u) != nil {
		return ""
	}
	var b []byte
	for _, c := range u.Machine {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}

// locale is the system's: locale.conf, Debian's default, or the environment's.
func locale(root string) string {
	for _, f := range []string{"etc/locale.conf", "etc/default/locale"} {
		kv := keyValues(filepath.Join(root, f))
		if v := kv["LANG"]; v != "" {
			return v
		}
	}
	for _, k := range []string{"LC_ALL", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// timezone is where /etc/localtime points, or /etc/timezone, or $TZ.
func timezone(root string) string {
	if t, err := os.Readlink(filepath.Join(root, "etc/localtime")); err == nil {
		if _, zone, ok := strings.Cut(t, "zoneinfo/"); ok {
			return zone
		}
	}
	if z := read(filepath.Join(root, "etc/timezone")); z != "" {
		return z
	}
	return os.Getenv("TZ")
}

// packages counts installed packages by manager, from their databases; rpm's only through rpm itself.
// packagesText is the counts as fastfetch writes them, most first: "3187 (rpm), 12 (flatpak)".
func packagesText(pk obj) string {
	names := make([]string, 0, len(pk))
	for k := range pk {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := pk[names[i]].(int), pk[names[j]].(int)
		return a > b || a == b && names[i] < names[j]
	})
	parts := make([]string, len(names))
	for i, k := range names {
		parts[i] = fmt.Sprintf("%d (%s)", pk[k], k)
	}
	return strings.Join(parts, ", ")
}

func packages(ctx context.Context, root string) obj {
	o := obj{}
	p := func(rel string) string { return filepath.Join(root, rel) }
	count := func(k string, n int) {
		if n > 0 {
			o[k] = n
		}
	}
	if b, err := os.ReadFile(p("var/lib/dpkg/status")); err == nil {
		count("dpkg", bytes.Count(b, []byte("\nStatus: install ok installed"))+
			map[bool]int{true: 1}[bytes.HasPrefix(b, []byte("Status: install ok installed"))])
	}
	if entries, err := os.ReadDir(p("var/lib/pacman/local")); err == nil {
		n := 0
		for _, e := range entries {
			if e.IsDir() {
				n++
			}
		}
		count("pacman", n)
	}
	for _, f := range []string{"lib/apk/db/installed", "usr/lib/apk/db/installed"} {
		if b, err := os.ReadFile(p(f)); err == nil {
			count("apk", bytes.Count(b, []byte("\nP:"))+map[bool]int{true: 1}[bytes.HasPrefix(b, []byte("P:"))])
			break
		}
	}
	count("flatpak", len(glob(p("var/lib/flatpak/app/*/*/*/active")))+len(glob(p("var/lib/flatpak/runtime/*/*/*/active"))))
	count("snap", len(glob(p("snap/*/current")))+len(glob(p("var/lib/snapd/snap/*/current"))))
	if root == "/" && (exists("/var/lib/rpm") || exists("/usr/lib/sysimage/rpm")) {
		if out := command(ctx, 10*time.Second, "rpm", "-qa", "--qf", "x\n"); out != "" {
			count("rpm", strings.Count(out, "\n")+1)
		}
	}
	return o
}

var memoryTypes = map[byte]string{0x03: "DRAM", 0x0f: "SDRAM", 0x11: "RDRAM", 0x12: "DDR", 0x13: "DDR2",
	0x14: "DDR2 FB-DIMM", 0x18: "DDR3", 0x19: "FBD2", 0x1a: "DDR4", 0x1b: "LPDDR", 0x1c: "LPDDR2", 0x1d: "LPDDR3",
	0x1e: "LPDDR4", 0x1f: "NVDIMM", 0x20: "HBM", 0x21: "HBM2", 0x22: "DDR5", 0x23: "LPDDR5", 0x24: "HBM3"}

// memoryModules is each populated memory slot, from SMBIOS type 17 entries (readable by root only).
func memoryModules(root string) []obj {
	var out []obj
	for _, f := range glob(filepath.Join(root, "sys/firmware/dmi/entries/17-*/raw")) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if o := parseMemoryDevice(b); o != nil {
			out = append(out, o)
		}
	}
	return out
}

// parseMemoryDevice reads an SMBIOS type 17 (memory device) structure: nil for an empty slot.
func parseMemoryDevice(b []byte) obj {
	if len(b) < 0x15 || b[0] != 17 || int(b[1]) > len(b) {
		return nil
	}
	n := int(b[1])
	strs := strings.Split(string(b[n:]), "\x00")
	str := func(off int) string {
		if off < n && b[off] > 0 && int(b[off]) <= len(strs) {
			return strs[b[off]-1]
		}
		return ""
	}
	w16 := func(off int) uint32 {
		if off+2 <= n {
			return uint32(binary.LittleEndian.Uint16(b[off:]))
		}
		return 0
	}
	w32 := func(off int) uint32 {
		if off+4 <= n {
			return binary.LittleEndian.Uint32(b[off:])
		}
		return 0
	}
	var size int64
	switch s := w16(0x0c); {
	case s == 0 || s == 0xffff:
		return nil
	case s == 0x7fff:
		size = int64(w32(0x1c)&0x7fffffff) << 20
	case s&0x8000 != 0:
		size = int64(s&0x7fff) << 10
	default:
		size = int64(s) << 20
	}
	o := obj{"size": size}
	o.set("slot", str(0x10))
	o.set("bank", str(0x11))
	if n > 0x12 {
		o.set("type", memoryTypes[b[0x12]])
	}
	speed := w16(0x15)
	if speed == 0xffff {
		speed = w32(0x54)
	}
	if speed > 0 {
		o["maxSpeed"] = speed
	}
	conf := w16(0x20)
	if conf == 0xffff {
		conf = w32(0x58)
	}
	if conf > 0 {
		o["speed"] = conf
	} else if speed > 0 {
		o["speed"] = speed
	}
	o.set("maker", str(0x17))
	o.set("serial", str(0x18))
	o.set("part", str(0x1a))
	return o
}

// bluetooth is each Bluetooth adapter: its maker and model (USB ones by usb.ids), driver, and whether rfkill
// blocks it.
func bluetooth(root string, usbIDs []byte) []obj {
	var out []obj
	for _, dir := range glob(filepath.Join(root, "sys/class/bluetooth/hci*")) {
		name := filepath.Base(dir)
		if strings.Contains(name, ":") {
			continue // a connection, not an adapter
		}
		o := obj{"name": name}
		if dev, err := filepath.EvalSymlinks(filepath.Join(dir, "device")); err == nil {
			usb := filepath.Dir(dev) // the USB device above its interface
			maker, model := read(filepath.Join(usb, "manufacturer")), read(filepath.Join(usb, "product"))
			if v := read(filepath.Join(usb, "idVendor")); v != "" {
				vn, dn := idsName(usbIDs, v, read(filepath.Join(usb, "idProduct")))
				maker, model = cmpOr(maker, vn), cmpOr(model, dn)
			}
			o.set("maker", maker)
			o.set("model", model)
			o.set("driver", linkBase(filepath.Join(dev, "driver")))
		}
		for _, rf := range glob(filepath.Join(dir, "rfkill*")) {
			o["blocked"] = read(filepath.Join(rf, "soft")) == "1" || read(filepath.Join(rf, "hard")) == "1"
		}
		out = append(out, o)
	}
	return out
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// soundCards is /proc/asound/cards: each ALSA card's number, id, driver and name.
func soundCards(root string) []obj {
	var out []obj
	for _, l := range lines(filepath.Join(root, "proc/asound/cards")) {
		head, name, ok := strings.Cut(l, "]: ")
		idx, id, ok2 := strings.Cut(head, "[")
		if !ok || !ok2 {
			continue
		}
		o := obj{"index": atoi(idx)}
		o.set("id", id)
		driver, short, _ := strings.Cut(name, " - ")
		o.set("driver", driver)
		o.set("name", short)
		out = append(out, o)
	}
	return out
}

// cameras is each video capture device's name: the first node of each device, codecs and ISPs left out.
func cameras(root string) []obj {
	var out []obj
	for _, dir := range glob(filepath.Join(root, "sys/class/video4linux/video*")) {
		name := read(filepath.Join(dir, "name"))
		if read(filepath.Join(dir, "index")) != "0" || name == "" {
			continue
		}
		lower := strings.ToLower(name)
		skip := false
		for _, w := range []string{"codec", "isp", "scaler", "decode", "encode", "image_fx", "hevc", "jpeg", "rpivid",
			"m2m", "mem2mem", "vpu", "vepu", "vdec", "venc", "rga", "pispbe"} {
			skip = skip || strings.Contains(lower, w)
		}
		if !skip {
			out = append(out, obj{"name": name, "device": filepath.Base(dir)})
		}
	}
	return out
}
