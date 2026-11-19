package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// idsName looks a vendor and device up in a pci.ids or usb.ids file's content.
func idsName(data []byte, vendor, device string) (string, string) {
	vendor, device = strings.ToLower(vendor), strings.ToLower(device)
	sc := bufio.NewScanner(bytes.NewReader(data))
	vname := ""
	for sc.Scan() {
		l := sc.Text()
		if vname == "" {
			if strings.HasPrefix(l, vendor+"  ") {
				vname = strings.TrimSpace(l[len(vendor):])
			}
			continue
		}
		if l == "" || l[0] == '#' || strings.HasPrefix(l, "\t\t") {
			continue
		}
		if l[0] != '\t' {
			break
		}
		if strings.HasPrefix(l[1:], device+"  ") {
			return vname, strings.TrimSpace(l[1+len(device):])
		}
	}
	return vname, ""
}

// readIDs reads the first of the files that's there: pci.ids or usb.ids from hwdata or misc.
func readIDs(root, name string) []byte {
	for _, d := range []string{"usr/share/hwdata", "usr/share/misc", "usr/share"} {
		if b, err := os.ReadFile(filepath.Join(root, d, name)); err == nil {
			return b
		}
	}
	return nil
}

// amdName is a Radeon's marketing name from libdrm's amdgpu.ids, by device and revision.
func amdName(root, device, revision string) string {
	prefix := strings.ToUpper(strings.TrimPrefix(device, "0x")) + ","
	rev := strings.ToUpper(strings.TrimPrefix(revision, "0x"))
	for _, l := range lines(filepath.Join(root, "usr/share/libdrm/amdgpu.ids")) {
		if !strings.HasPrefix(l, prefix) {
			continue
		}
		f := strings.SplitN(l, ",", 3)
		if len(f) == 3 && strings.TrimSpace(f[1]) == rev {
			return strings.TrimSpace(f[2])
		}
	}
	return ""
}

var pciVendors = map[string]string{"1002": "AMD", "1022": "AMD", "10de": "NVIDIA", "8086": "Intel", "1af4": "Red Hat",
	"15ad": "VMware", "1234": "QEMU", "1a03": "ASPEED", "102b": "Matrox", "5143": "Qualcomm", "1414": "Microsoft",
	"80ee": "VirtualBox", "1013": "Cirrus Logic", "18ca": "XGI", "1d17": "Zhaoxin", "1ed5": "Moore Threads"}

// shortName is the part of a pci.ids name in brackets, the marketing one: "Navi 44 [Radeon RX 9060 XT]".
func shortName(s string) string {
	if i, j := strings.LastIndex(s, "["), strings.LastIndex(s, "]"); i >= 0 && j > i+1 {
		return s[i+1 : j]
	}
	return s
}

// gpuInfo is each GPU: PCI display controllers, and DRM cards on other buses (ARM boards).
func gpuInfo(root string, pciIDs []byte) []obj {
	var out []obj
	seen := map[string]bool{}
	for _, dir := range glob(filepath.Join(root, "sys/bus/pci/devices/*")) {
		if !strings.HasPrefix(read(filepath.Join(dir, "class")), "0x03") {
			continue
		}
		slot := filepath.Base(dir)
		seen[slot] = true
		vendor := strings.TrimPrefix(read(filepath.Join(dir, "vendor")), "0x")
		device := strings.TrimPrefix(read(filepath.Join(dir, "device")), "0x")
		o := obj{"slot": slot}
		vname, dname := idsName(pciIDs, vendor, device)
		model := ""
		if vendor == "1002" {
			model = amdName(root, device, read(filepath.Join(dir, "revision")))
		}
		if model == "" && dname != "" {
			model = shortName(dname)
		}
		if model == "" {
			model = vendor + ":" + device
		}
		o.set("model", model)
		if v, ok := pciVendors[vendor]; ok {
			vname = v
		}
		o.set("vendor", vname)
		o.set("driver", linkBase(filepath.Join(dir, "driver")))
		if v, ok := num(filepath.Join(dir, "mem_info_vram_total")); ok && v > 0 {
			o["vram"] = v
		}
		if cards := glob(filepath.Join(dir, "drm/card[0-9]*")); len(cards) > 0 {
			o["card"] = filepath.Base(cards[0])
		}
		out = append(out, o)
	}
	for _, card := range glob(filepath.Join(root, "sys/class/drm/card[0-9]*")) {
		name := filepath.Base(card)
		if strings.Contains(name, "-") || exists(filepath.Join(card, "device/class")) {
			continue // a connector, or a PCI card listed above
		}
		driver := linkBase(filepath.Join(card, "device/driver"))
		if driver == "" || driver == "simple-framebuffer" || driver == "simpledrm" || driver == "efi-framebuffer" {
			continue
		}
		slot := linkBase(filepath.Join(card, "device"))
		if seen[slot] {
			continue
		}
		seen[slot] = true
		o := obj{"slot": slot, "card": name, "driver": driver}
		model, _, _ := strings.Cut(read(filepath.Join(card, "device/of_node/compatible")), "\x00")
		o.set("model", model)
		out = append(out, o)
	}
	return out
}

// asleep says whether a device is runtime-suspended: reading its GPU or sensors could wake it.
func asleep(dev string) bool { return read(filepath.Join(dev, "power/runtime_status")) == "suspended" }

// gpuLive sets a GPU's busy %, VRAM used, temperature (°C), power (W) and clock (MHz) from sysfs.
func gpuLive(o obj, root string) {
	slot, _ := o["slot"].(string)
	dev := filepath.Join(root, "sys/bus/pci/devices", slot)
	card, _ := o["card"].(string)
	if !exists(dev) {
		dev = filepath.Join(root, "sys/class/drm", card, "device")
	}
	if asleep(dev) {
		o["asleep"] = true
		return
	}
	if v, ok := num(filepath.Join(dev, "gpu_busy_percent")); ok {
		o["busy"] = float64(v)
	}
	if v, ok := num(filepath.Join(dev, "mem_info_vram_used")); ok {
		o["vramUsed"] = v
	}
	for _, hw := range glob(filepath.Join(dev, "hwmon/hwmon*")) {
		for _, f := range glob(filepath.Join(hw, "temp*_input")) {
			if t, ok := num(f); ok {
				if c := scale(t, 1000, 1); o["temp"] == nil || c > o["temp"].(float64) {
					o["temp"] = c
				}
			}
		}
		for _, f := range []string{"power1_average", "power1_input"} {
			if p, ok := num(filepath.Join(hw, f)); ok {
				o["power"] = scale(p, 1e6, 1)
				break
			}
		}
		if f, ok := num(filepath.Join(hw, "freq1_input")); ok {
			o["mhz"] = f / 1e6
		}
	}
	if o["mhz"] == nil {
		for _, f := range []string{"drm/" + card + "/gt_act_freq_mhz", "drm/" + card + "/gt_cur_freq_mhz",
			"tile0/gt0/freq0/act_freq", "tile0/gt0/freq0/cur_freq"} {
			if v, ok := num(filepath.Join(dev, f)); ok {
				o["mhz"] = v
				break
			}
		}
	}
}

// nvidiaSmi asks nvidia-smi about NVIDIA GPUs, by PCI slot: name, VRAM, use, temperature, power and clock.
func nvidiaSmi(ctx context.Context) map[string]obj {
	out := command(ctx, 3*time.Second, "nvidia-smi", "--query-gpu=pci.bus_id,name,memory.total,memory.used,"+
		"utilization.gpu,temperature.gpu,power.draw,clocks.gr", "--format=csv,noheader,nounits")
	return parseNvidiaSmi(out)
}

func parseNvidiaSmi(out string) map[string]obj {
	m := map[string]obj{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(l, ",")
		if len(f) < 8 {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		slot := strings.ToLower(f[0])
		if d, rest, ok := strings.Cut(slot, ":"); ok && len(d) > 4 { // 00000000:01:00.0 → 0000:01:00.0
			slot = d[len(d)-4:] + ":" + rest
		}
		o := obj{"model": f[1]}
		if v, ok := atof(f[2]); ok {
			o["vram"] = int64(v) << 20
		}
		if v, ok := atof(f[3]); ok {
			o["vramUsed"] = int64(v) << 20
		}
		if v, ok := atof(f[4]); ok {
			o["busy"] = v
		}
		if v, ok := atof(f[5]); ok {
			o["temp"] = v
		}
		if v, ok := atof(f[6]); ok {
			o["power"] = round(v, 1)
		}
		if v, ok := atof(f[7]); ok {
			o["mhz"] = int64(v)
		}
		m[slot] = o
	}
	return m
}
