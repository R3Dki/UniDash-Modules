package main

import (
	"path/filepath"
	"strings"
)

// meminfo is /proc/meminfo in KiB (HugePages_* are counts).
func meminfo(root string) map[string]int64 {
	m := map[string]int64{}
	for _, l := range lines(filepath.Join(root, "proc/meminfo")) {
		k, v, ok := strings.Cut(l, ":")
		if f := strings.Fields(v); ok && len(f) > 0 {
			m[k] = atoi(f[0])
		}
	}
	return m
}

// memAvailable is MemAvailable, or what kernels before 3.14 would have said.
func memAvailable(m map[string]int64) int64 {
	if a, ok := m["MemAvailable"]; ok {
		return a
	}
	return m["MemFree"] + m["Buffers"] + m["Cached"]
}

// memory is the meminfo figures worth showing, in bytes, and the % used.
func memory(m map[string]int64) obj {
	if m["MemTotal"] == 0 {
		return nil
	}
	avail := memAvailable(m)
	o := obj{"total": m["MemTotal"] << 10, "available": avail << 10, "used": (m["MemTotal"] - avail) << 10,
		"use": pct(float64(m["MemTotal"]-avail), float64(m["MemTotal"]))}
	for k, name := range map[string]string{"MemFree": "free", "Buffers": "buffers", "Cached": "cached",
		"Shmem": "shared", "Slab": "slab", "SReclaimable": "reclaimable", "Dirty": "dirty", "Writeback": "writeback",
		"Committed_AS": "committed", "Zswap": "zswap", "Zswapped": "zswapped"} {
		if v, ok := m[k]; ok {
			o[name] = v << 10
		}
	}
	if m["HugePages_Total"] > 0 {
		size := m["Hugepagesize"] << 10
		o["hugeTotal"], o["hugeFree"], o["hugeSize"] = m["HugePages_Total"]*size, m["HugePages_Free"]*size, size
	}
	return o
}

// swap is the swap totals in bytes and the % used.
func swap(m map[string]int64) obj {
	if m["SwapTotal"] == 0 {
		return nil
	}
	used := m["SwapTotal"] - m["SwapFree"]
	return obj{"total": m["SwapTotal"] << 10, "free": m["SwapFree"] << 10, "used": used << 10,
		"use": pct(float64(used), float64(m["SwapTotal"]))}
}

// swaps is each /proc/swaps device or file.
func swaps(root string) []obj {
	var out []obj
	for _, l := range lines(filepath.Join(root, "proc/swaps")) {
		f := strings.Fields(l)
		if len(f) < 5 || f[0] == "Filename" {
			continue
		}
		// /proc/swaps writes spaces in names as \040
		out = append(out, obj{"name": strings.ReplaceAll(f[0], `\040`, " "), "type": f[1], "size": atoi(f[2]) << 10,
			"used": atoi(f[3]) << 10, "priority": atoi(f[4])})
	}
	return out
}

// zram is each zram device in use: its size, the data in it, compressed, and the memory it takes.
func zram(root string) []obj {
	var out []obj
	for _, dir := range glob(filepath.Join(root, "sys/block/zram*")) {
		size, _ := num(filepath.Join(dir, "disksize"))
		if size == 0 {
			continue
		}
		o := obj{"name": filepath.Base(dir), "size": size}
		if f := strings.Fields(read(filepath.Join(dir, "mm_stat"))); len(f) >= 3 {
			data, compr := atoi(f[0]), atoi(f[1])
			o["data"], o["compressed"], o["used"] = data, compr, atoi(f[2])
			if compr > 0 {
				o["ratio"] = round(float64(data)/float64(compr), 2)
			}
		}
		for _, a := range strings.Fields(read(filepath.Join(dir, "comp_algorithm"))) {
			if strings.HasPrefix(a, "[") {
				o.set("algorithm", strings.Trim(a, "[]"))
			}
		}
		out = append(out, o)
	}
	return out
}
