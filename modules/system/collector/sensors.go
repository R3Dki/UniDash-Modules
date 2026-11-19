package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	pciAddr = regexp.MustCompile(`^[0-9a-f]{4}:([0-9a-f]{2}):([0-9a-f]{2})\.([0-7])$`)
	i2cAddr = regexp.MustCompile(`^(\d+)-([0-9a-f]{4})$`)
)

// chipID names a sensor chip as lm-sensors does, stable across boots: amdgpu-pci-0300, spd5118-i2c-16-51.
func chipID(name, link string) string {
	parts := strings.Split(link, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if m := i2cAddr.FindStringSubmatch(parts[i]); m != nil {
			a, _ := strconv.ParseUint(m[2], 16, 16)
			return name + "-i2c-" + m[1] + "-" + strconv.FormatUint(a, 16)
		}
		if m := pciAddr.FindStringSubmatch(parts[i]); m != nil {
			bus, _ := strconv.ParseUint(m[1], 16, 8)
			dev, _ := strconv.ParseUint(m[2], 16, 8)
			fn, _ := strconv.ParseUint(m[3], 16, 8)
			return name + "-pci-" + leftPad(strconv.FormatUint(bus<<8|dev<<3|fn, 16), 4)
		}
	}
	if strings.Contains(link, "/virtual/") {
		return name + "-virtual-0"
	}
	if strings.Contains(link, "/ACPI") || strings.Contains(link, "/LNXTHERM") {
		return name + "-acpi-0"
	}
	return name + "-isa-0"
}

func leftPad(s string, n int) string { return strings.Repeat("0", max(0, n-len(s))) + s }

// sensorKinds turn each hwmon input into its unit: °C, RPM, V, W, A.
var sensorKinds = []struct {
	kind     string
	div      float64
	decimals int
}{{"temp", 1000, 1}, {"fan", 1, 0}, {"in", 1000, 3}, {"power", 1e6, 2}, {"curr", 1000, 3}}

var inputFile = regexp.MustCompile(`^(temp|fan|in|power|curr)(\d+)_(input|average)$`)

// sensors is every hwmon reading with its chip and label, chips that are asleep left out (reading would wake
// them); thermal zones when there's no hwmon temperature at all.
func sensors(root string) (out []obj, temps obj) {
	temps = obj{}
	type chip struct{ id, name, dir string }
	var chips []chip
	seen := map[string]int{}
	for _, dir := range glob(filepath.Join(root, "sys/class/hwmon/*")) {
		name := read(filepath.Join(dir, "name"))
		if name == "" || asleep(filepath.Join(dir, "device")) {
			continue
		}
		link, _ := os.Readlink(dir)
		id := chipID(name, link)
		if seen[id]++; seen[id] > 1 {
			id += "-" + strconv.Itoa(seen[id])
		}
		chips = append(chips, chip{id, name, dir})
	}
	sort.SliceStable(chips, func(i, j int) bool { return chips[i].id < chips[j].id })
	anyTemp := false
	for _, c := range chips {
		entries, _ := os.ReadDir(c.dir)
		type input struct {
			kind, file string
			n          int
		}
		var inputs []input
		have := map[string]bool{}
		for _, e := range entries {
			m := inputFile.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			key := m[1] + m[2]
			if have[key] { // power1_input and power1_average: one is enough
				continue
			}
			have[key] = true
			n, _ := strconv.Atoi(m[2])
			inputs = append(inputs, input{m[1], e.Name(), n})
		}
		sort.Slice(inputs, func(i, j int) bool {
			if inputs[i].kind != inputs[j].kind {
				return kindOrder(inputs[i].kind) < kindOrder(inputs[j].kind)
			}
			return inputs[i].n < inputs[j].n
		})
		for _, in := range inputs {
			v, ok := num(filepath.Join(c.dir, in.file))
			if !ok {
				continue
			}
			k := sensorKinds[kindOrder(in.kind)]
			value := scale(v, k.div, k.decimals)
			if k.kind == "temp" {
				if value < -60 || value > 250 {
					continue // an input with nothing on it
				}
				hottest(temps, c.name, value)
				anyTemp = true
			}
			label := read(filepath.Join(c.dir, in.kind+strconv.Itoa(in.n)+"_label"))
			if label == "" {
				label = in.kind + strconv.Itoa(in.n)
			}
			out = append(out, obj{"chip": c.id, "label": label, "type": k.kind, "value": value})
		}
	}
	if anyTemp {
		return out, temps
	}
	for _, z := range glob(filepath.Join(root, "sys/class/thermal/thermal_zone*")) {
		if t, ok := num(filepath.Join(z, "temp")); ok {
			typ, v := read(filepath.Join(z, "type")), scale(t, 1000, 1)
			out = append(out, obj{"chip": typ, "label": filepath.Base(z), "type": "temp", "value": v})
			hottest(temps, typ, v)
		}
	}
	return out, temps
}

func kindOrder(kind string) int {
	for i, k := range sensorKinds {
		if k.kind == kind {
			return i
		}
	}
	return 0
}

var tempKinds = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"cpu", regexp.MustCompile(`^(coretemp|k10temp|zenpower|cpu[_-]thermal|soc[_-]thermal|x86_pkg_temp)$`)},
	{"gpu", regexp.MustCompile(`^(amdgpu|radeon|nouveau|gpu[_-]thermal)$`)},
	{"disk", regexp.MustCompile(`^(nvme|drivetemp)$`)},
}

// hottest keeps the hottest temperature of each kind in temps, by the sensor's driver name, as the old script did.
func hottest(temps obj, driver string, v float64) {
	for _, k := range tempKinds {
		if k.re.MatchString(driver) && (temps[k.kind] == nil || v > temps[k.kind].(float64)) {
			temps[k.kind] = v
		}
	}
}
