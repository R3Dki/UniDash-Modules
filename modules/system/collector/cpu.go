package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// cpuTimes is one /proc/stat cpu line: all jiffies, and the idle ones (idle + iowait).
type cpuTimes struct{ total, idle uint64 }

// cpuStat is /proc/stat: the total line, each core by its number, and the boot time.
type cpuStat struct {
	all   cpuTimes
	cores map[int]cpuTimes
	btime int64
}

func readStat(root string) cpuStat {
	s := cpuStat{cores: map[int]cpuTimes{}}
	for _, l := range lines(filepath.Join(root, "proc/stat")) {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		if f[0] == "btime" {
			s.btime = atoi(f[1])
			continue
		}
		if !strings.HasPrefix(f[0], "cpu") || len(f) < 5 {
			continue
		}
		var t cpuTimes
		for i, v := range f[1:min(len(f), 9)] { // user nice system idle iowait irq softirq steal; guest is in user
			n, _ := strconv.ParseUint(v, 10, 64)
			t.total += n
			if i == 3 || i == 4 {
				t.idle += n
			}
		}
		if f[0] == "cpu" {
			s.all = t
		} else if n, err := strconv.Atoi(f[0][3:]); err == nil {
			s.cores[n] = t
		}
	}
	return s
}

// busy is the % of time not idle between two samples.
func busy(prev, cur cpuTimes) float64 {
	if cur.total <= prev.total {
		return 0
	}
	dt := float64(cur.total - prev.total)
	return pct(dt-float64(cur.idle-min(cur.idle, prev.idle)), dt)
}

// coreList is each core's use and current clock, in core order.
func coreList(root string, prev, cur cpuStat, mhz map[int]int64) []obj {
	ids := make([]int, 0, len(cur.cores))
	for n := range cur.cores {
		ids = append(ids, n)
	}
	sort.Ints(ids)
	out := make([]obj, 0, len(ids))
	for _, n := range ids {
		o := obj{"name": "cpu" + strconv.Itoa(n)}
		if p, ok := prev.cores[n]; ok {
			o["use"] = busy(p, cur.cores[n])
		}
		if f, ok := num(filepath.Join(root, "sys/devices/system/cpu", "cpu"+strconv.Itoa(n), "cpufreq/scaling_cur_freq")); ok {
			o["mhz"] = f / 1000
		} else if m, ok := mhz[n]; ok {
			o["mhz"] = m
		}
		out = append(out, o)
	}
	return out
}

// cpuinfo is /proc/cpuinfo: each processor's fields, and the lines outside them (ARM's Hardware, Model).
func cpuinfo(root string) (map[int]map[string]string, map[string]string) {
	procs, global := map[int]map[string]string{}, map[string]string{}
	cur := global
	for _, l := range lines(filepath.Join(root, "proc/cpuinfo")) {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			cur = global
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "processor" {
			n, err := strconv.Atoi(v)
			if err != nil {
				continue
			}
			cur = map[string]string{}
			procs[n] = cur
			continue
		}
		cur[k] = v
	}
	return procs, global
}

// cpuMHz is cpuinfo's current clock of each processor, for machines without cpufreq.
func cpuMHz(procs map[int]map[string]string) map[int]int64 {
	m := map[int]int64{}
	for n, p := range procs {
		if f, ok := atof(p["cpu MHz"]); ok {
			m[n] = int64(f)
		}
	}
	return m
}

var (
	cpuVendors = map[string]string{"GenuineIntel": "Intel", "AuthenticAMD": "AMD", "HygonGenuine": "Hygon",
		"CentaurHauls": "Centaur", "Shanghai": "Zhaoxin", "0x41": "ARM", "0x42": "Broadcom", "0x43": "Cavium",
		"0x48": "HiSilicon", "0x4e": "NVIDIA", "0x51": "Qualcomm", "0x53": "Samsung", "0x61": "Apple", "0xc0": "Ampere"}
	armParts = map[string]string{"0xb76": "ARM1176", "0xc07": "Cortex-A7", "0xc08": "Cortex-A8", "0xc09": "Cortex-A9",
		"0xc0f": "Cortex-A15", "0xd03": "Cortex-A53", "0xd04": "Cortex-A35", "0xd05": "Cortex-A55", "0xd07": "Cortex-A57",
		"0xd08": "Cortex-A72", "0xd09": "Cortex-A73", "0xd0a": "Cortex-A75", "0xd0b": "Cortex-A76", "0xd0c": "Neoverse-N1",
		"0xd0d": "Cortex-A77", "0xd40": "Neoverse-V1", "0xd41": "Cortex-A78", "0xd44": "Cortex-X1", "0xd46": "Cortex-A510",
		"0xd47": "Cortex-A710", "0xd48": "Cortex-X2", "0xd49": "Neoverse-N2", "0xd4b": "Cortex-A78C", "0xd4d": "Cortex-A715",
		"0xd4e": "Cortex-X3", "0xd4f": "Neoverse-V2", "0xd80": "Cortex-A520", "0xd81": "Cortex-A720", "0xd82": "Cortex-X4",
		"0xd87": "Cortex-A725", "0xd85": "Cortex-X925"}
	ghz = regexp.MustCompile(`@ *([0-9.]+) *GHz`)
)

// cpuPackages is each CPU package (socket): model, vendor, cores, threads, clocks and caches.
func cpuPackages(root string) []obj {
	procs, global := cpuinfo(root)
	type pkg struct {
		cpus            []int
		cores           map[string]bool
		models          []string
		maxKHz, baseKHz int64
		caches          map[string]int64
		seen            map[string]bool
	}
	pkgs := map[int64]*pkg{}
	sysCPU := filepath.Join(root, "sys/devices/system/cpu")
	cpuDirs := glob(filepath.Join(sysCPU, "cpu[0-9]*"))
	if len(cpuDirs) == 0 { // no sysfs: one package of what cpuinfo lists
		for n := range procs {
			cpuDirs = append(cpuDirs, filepath.Join(sysCPU, "cpu"+strconv.Itoa(n)))
		}
	}
	for _, dir := range cpuDirs {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "cpu"))
		if err != nil {
			continue
		}
		if online := read(filepath.Join(dir, "online")); online == "0" {
			continue
		}
		id, _ := num(filepath.Join(dir, "topology/physical_package_id"))
		id = max(id, 0)
		p := pkgs[id]
		if p == nil {
			p = &pkg{cores: map[string]bool{}, caches: map[string]int64{}, seen: map[string]bool{}}
			pkgs[id] = p
		}
		p.cpus = append(p.cpus, n)
		core := read(filepath.Join(dir, "topology/core_cpus_list"))
		if core == "" {
			core = read(filepath.Join(dir, "topology/thread_siblings_list"))
		}
		if core == "" {
			core = strconv.Itoa(n)
		}
		p.cores[core] = true
		if m := cpuModel(procs[n]); m != "" && !contains(p.models, m) {
			p.models = append(p.models, m)
		}
		if f, ok := num(filepath.Join(dir, "cpufreq/cpuinfo_max_freq")); ok {
			p.maxKHz = max(p.maxKHz, f)
		}
		if f, ok := num(filepath.Join(dir, "cpufreq/base_frequency")); ok {
			p.baseKHz = max(p.baseKHz, f)
		}
		for _, c := range glob(filepath.Join(dir, "cache/index[0-9]*")) {
			level, typ := read(filepath.Join(c, "level")), read(filepath.Join(c, "type"))
			key := level + typ + read(filepath.Join(c, "shared_cpu_list"))
			if level == "" || p.seen[key] {
				continue
			}
			p.seen[key] = true
			name := "l" + level
			switch typ {
			case "Data":
				name += "d"
			case "Instruction":
				name += "i"
			}
			p.caches[name] += cacheSize(read(filepath.Join(c, "size")))
		}
	}
	ids := make([]int64, 0, len(pkgs))
	for id := range pkgs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := []obj{}
	for _, id := range ids {
		p := pkgs[id]
		first := procs[p.cpus[0]]
		o := obj{"package": id, "cores": len(p.cores), "threads": len(p.cpus)}
		model := strings.Join(p.models, " + ")
		if model == "" {
			model = global["Hardware"]
		}
		o.set("model", model)
		vendor := first["vendor_id"]
		if vendor == "" {
			vendor = first["CPU implementer"]
		}
		if v, ok := cpuVendors[vendor]; ok {
			vendor = v
		}
		o.set("vendor", vendor)
		if p.maxKHz > 0 {
			o["maxMHz"] = p.maxKHz / 1000
		}
		if p.baseKHz > 0 {
			o["baseMHz"] = p.baseKHz / 1000
		} else if m := ghz.FindStringSubmatch(model); m != nil {
			if f, ok := atof(m[1]); ok {
				o["baseMHz"] = int64(f * 1000)
			}
		}
		if len(p.caches) > 0 {
			c := obj{}
			for k, v := range p.caches {
				c[k] = v
			}
			o["caches"] = c
		}
		out = append(out, o)
	}
	return out
}

func cpuModel(p map[string]string) string {
	if m := p["model name"]; m != "" && !strings.HasPrefix(m, "ARMv") {
		return strings.Join(strings.Fields(m), " ")
	}
	if p["CPU implementer"] == "0x41" {
		if m, ok := armParts[strings.ToLower(p["CPU part"])]; ok {
			return m
		}
	}
	if m := p["model name"]; m != "" {
		return m
	}
	if p["CPU part"] != "" {
		return strings.TrimSpace(cpuVendors[p["CPU implementer"]] + " " + p["CPU part"])
	}
	return p["cpu model"] // MIPS and others
}

// cacheSize reads sysfs cache sizes: "48K", "32M".
func cacheSize(s string) int64 {
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "K"):
		mult = 1 << 10
	case strings.HasSuffix(s, "M"):
		mult = 1 << 20
	case strings.HasSuffix(s, "G"):
		mult = 1 << 30
	}
	return atoi(strings.TrimRight(s, "KMG")) * mult
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// loadavg is the three load averages and the number of threads.
func loadavg(root string) ([]float64, int64) {
	f := strings.Fields(read(filepath.Join(root, "proc/loadavg")))
	if len(f) < 4 {
		return nil, 0
	}
	load := make([]float64, 3)
	for i := range load {
		load[i], _ = atof(f[i])
	}
	_, threads, _ := strings.Cut(f[3], "/")
	return load, atoi(threads)
}

func uptime(root string) (int64, bool) {
	f := strings.Fields(read(filepath.Join(root, "proc/uptime")))
	if len(f) == 0 {
		return 0, false
	}
	u, ok := atof(f[0])
	return int64(u), ok
}

// processes counts /proc's process folders.
func processes(root string) int {
	d, err := os.Open(filepath.Join(root, "proc"))
	if err != nil {
		return 0
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	n := 0
	for _, name := range names {
		if name != "" && name[0] >= '0' && name[0] <= '9' {
			n++
		}
	}
	return n
}

// users counts login sessions: utmp's user processes, or logind's user sessions where there's no utmp.
func users(root string) (int, bool) {
	for _, f := range []string{"run/utmp", "var/run/utmp"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			continue
		}
		n := 0
		for i := 0; i+384 <= len(b); i += 384 { // glibc's struct utmp; ut_type is a short at its start
			if binary.LittleEndian.Uint16(b[i:]) == 7 {
				n++
			}
		}
		return n, true
	}
	files := glob(filepath.Join(root, "run/systemd/sessions/*"))
	if len(files) == 0 {
		return 0, false
	}
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, ".ref") {
			continue
		}
		if kv := keyValues(f); kv["CLASS"] == "user" && kv["STATE"] != "closing" {
			n++
		}
	}
	return n, true
}
