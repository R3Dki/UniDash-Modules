package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// virtualDisk are block devices that aren't drives: they have a device link but are parts of one.
var virtualDisk = regexp.MustCompile(`^(loop|ram|zram|dm-|md|nbd|fd|mmcblk\d+(boot|rpmb)|zd)`)

// driveNames is each physical drive in /sys/block: one with a device behind it.
func driveNames(root string) []string {
	var out []string
	for _, dir := range glob(filepath.Join(root, "sys/block/*")) {
		name := filepath.Base(dir)
		if !virtualDisk.MatchString(name) && exists(filepath.Join(dir, "device")) {
			out = append(out, name)
		}
	}
	return out
}

// driveInfo is what a drive is: model, vendor, serial (when readable), size, kind and how it's attached.
func driveInfo(root, name string) obj {
	dir := filepath.Join(root, "sys/block", name)
	dev := filepath.Join(dir, "device")
	o := obj{"name": name}
	model := read(filepath.Join(dev, "model"))
	if model == "" {
		model = read(filepath.Join(dev, "name")) // mmc
	}
	o.set("model", model)
	if v := read(filepath.Join(dev, "vendor")); v != "ATA" && !strings.HasPrefix(v, "0x") {
		o.set("vendor", v)
	}
	serial := read(filepath.Join(dev, "serial"))
	if serial == "" { // SCSI and SATA: VPD page 0x80, root only
		if b, err := os.ReadFile(filepath.Join(dev, "vpd_pg80")); err == nil && len(b) > 4 {
			serial = string(b[4:min(len(b), 4+int(b[3]))])
		}
	}
	o.set("serial", serial)
	if s, ok := num(filepath.Join(dir, "size")); ok {
		o["size"] = s * 512
	}
	o["rotational"] = read(filepath.Join(dir, "queue/rotational")) == "1"
	o["removable"] = read(filepath.Join(dir, "removable")) == "1"
	link, _ := os.Readlink(dir)
	o.set("transport", transport(name, link, read(filepath.Join(dev, "type"))))
	return o
}

// transport says how a drive is attached, from its name and where its sysfs folder lives.
func transport(name, link, mmcType string) string {
	switch {
	case strings.Contains(link, "/usb"):
		return "usb"
	case strings.HasPrefix(name, "nvme"):
		return "nvme"
	case strings.HasPrefix(name, "mmcblk"):
		if mmcType == "SD" {
			return "sd"
		}
		return "mmc"
	case strings.HasPrefix(name, "vd") || strings.Contains(link, "/virtio"):
		return "virtio"
	case strings.HasPrefix(name, "xvd"):
		return "xen"
	case strings.Contains(link, "/ata"):
		return "sata"
	case strings.Contains(link, "/sas") || strings.Contains(link, "/end_device"):
		return "sas"
	case strings.HasPrefix(name, "sr"):
		return "optical"
	case strings.HasPrefix(name, "sd"):
		return "scsi"
	}
	return ""
}

// driveTemp is a drive's own temperature sensor (nvme, or drivetemp for SATA), in °C.
func driveTemp(root, name string) (float64, bool) {
	dev := filepath.Join(root, "sys/block", name, "device")
	for _, f := range append(glob(filepath.Join(dev, "hwmon*/temp1_input")), glob(filepath.Join(dev, "hwmon/hwmon*/temp1_input"))...) {
		if t, ok := num(f); ok {
			return scale(t, 1000, 1), true
		}
	}
	return 0, false
}

// diskCounters are one /proc/diskstats line's totals.
type diskCounters struct{ reads, writes, readSectors, writeSectors, ioMillis uint64 }

func diskstats(root string) map[string]diskCounters {
	m := map[string]diskCounters{}
	for _, l := range lines(filepath.Join(root, "proc/diskstats")) {
		f := strings.Fields(l)
		if len(f) < 14 {
			continue
		}
		u := func(i int) uint64 { return uint64(atoi(f[i])) }
		m[f[2]] = diskCounters{reads: u(3), readSectors: u(5), writes: u(7), writeSectors: u(9), ioMillis: u(12)}
	}
	return m
}

// diskRates sets a drive's read and write bytes/s, IO operations/s and busy % between two samples secs apart.
func diskRates(o obj, prev, cur diskCounters, secs float64) {
	if secs <= 0 || cur.reads < prev.reads || cur.writes < prev.writes {
		return
	}
	o["read"] = int64(float64((cur.readSectors-min(prev.readSectors, cur.readSectors))*512) / secs)
	o["write"] = int64(float64((cur.writeSectors-min(prev.writeSectors, cur.writeSectors))*512) / secs)
	o["iops"] = round(float64(cur.reads-prev.reads+cur.writes-prev.writes)/secs, 1)
	o["busy"] = pct(float64(cur.ioMillis-min(prev.ioMillis, cur.ioMillis)), secs*1000)
}
