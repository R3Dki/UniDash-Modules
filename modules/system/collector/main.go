// Command collector prints the machine's information and live figures as one JSON line every few seconds, for
// UniDash's system module. It reads /proc, /sys, /etc and the firmware tables, so it needs nothing installed;
// nvidia-smi and rpm add what they know when they're there.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	infoEvery = 10 * time.Minute
	maxBytes  = 192 << 10 // well under the server's message limit
)

// caps are the most elements of each list a message holds; info's lists are under "info.".
var caps = map[string]int{"cores": 1024, "filesystems": 256, "net": 128, "sensors": 512, "drives": 128,
	"gpus": 32, "swaps": 64, "zram": 32, "batteries": 16, "adapters": 16, "info.cpus": 64, "info.displays": 64,
	"info.memoryModules": 128, "info.bluetooth": 16, "info.sound": 32, "info.cameras": 32}

func main() {
	every := interval(os.Getenv("SETTING_EVERY"))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	c := newCollector(ctx, "/")
	start := time.Now()
	c.prev = c.counters()
	c.refreshInfo()
	if !sleep(ctx, time.Second-time.Since(start)) {
		return
	}
	for {
		start = time.Now()
		if time.Since(c.infoAt) >= infoEvery {
			c.refreshInfo()
		}
		b, err := encode(c.collect())
		if err != nil {
			fmt.Fprintln(os.Stderr, "collector:", err)
			os.Exit(1)
		}
		if _, err := os.Stdout.Write(append(b, '\n')); err != nil {
			return // UniDash went away
		}
		if !sleep(ctx, every-time.Since(start)) {
			return
		}
	}
}

// interval is SETTING_EVERY in seconds, decimals allowed; 2 when it's empty or junk.
func interval(s string) time.Duration {
	f, ok := atof(s)
	if !ok || f <= 0 {
		return 2 * time.Second
	}
	return time.Duration(min(max(f, 0.1), 86400) * float64(time.Second))
}

// sleep waits, and says false when it's time to stop.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

type counters struct {
	at    time.Time
	stat  cpuStat
	disks map[string]diskCounters
	nets  map[string]netCounters
	ifs   []string
}

type collector struct {
	ctx       context.Context
	root      string
	fs        fsStat
	prev      counters
	info      obj
	infoAt    time.Time
	gpus      []obj
	drives    map[string]obj // what each drive and interface is, kept until info is gathered again
	nets      map[string]obj
	noCpufreq bool
}

func newCollector(ctx context.Context, root string) *collector {
	return &collector{ctx: ctx, root: root,
		noCpufreq: !exists(filepath.Join(root, "sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq"))}
}

func (c *collector) counters() counters {
	ifs, nets := netdev(c.root)
	return counters{at: time.Now(), stat: readStat(c.root), disks: diskstats(c.root), nets: nets, ifs: ifs}
}

func (c *collector) refreshInfo() {
	c.info = hostInfo(c.ctx, c.root)
	c.gpus = gpuInfo(c.root, readIDs(c.root, "pci.ids"))
	c.drives, c.nets = map[string]obj{}, map[string]obj{}
	c.infoAt = time.Now()
}

// collect reads one sample: the live figures against the previous sample's counters, and the info.
func (c *collector) collect() obj {
	cur := c.counters()
	prev := c.prev
	c.prev = cur
	secs := cur.at.Sub(prev.at).Seconds()
	p := func(rel string) string { return filepath.Join(c.root, rel) }
	m := obj{}
	m.set("host", read(p("proc/sys/kernel/hostname")))

	if prev.stat.all.total > 0 {
		m["cpu"] = busy(prev.stat.all, cur.stat.all)
	}
	var mhz map[int]int64
	if c.noCpufreq {
		procs, _ := cpuinfo(c.root)
		mhz = cpuMHz(procs)
	}
	cores := coreList(c.root, prev.stat, cur.stat, mhz)
	m.set("cores", cores)
	var use []any // each core's use alone, for a column per core
	for _, o := range cores {
		if u, ok := o["use"]; ok {
			use = append(use, u)
		}
	}
	if len(use) > 0 {
		m["coreUse"] = use
	}
	if load, threads := loadavg(c.root); load != nil {
		m["load"], m["threads"] = load, threads
	}
	if up, ok := uptime(c.root); ok {
		m["uptime"] = up
	}
	if n := processes(c.root); n > 0 {
		m["procs"] = n
	}
	if n, ok := users(c.root); ok {
		m["users"] = n
	}

	mi := meminfo(c.root)
	if total := mi["MemTotal"]; total > 0 {
		used := total - memAvailable(mi)
		m["mem"], m["memUsed"], m["memTotal"] = pct(float64(used), float64(total)), used, total
	}
	m.set("memory", memory(mi))
	m.set("swap", swap(mi))
	m.set("swaps", swaps(c.root))
	m.set("zram", zram(c.root))

	fss := filesystems(c.root, &c.fs)
	m.list("filesystems", fss)
	for _, f := range fss {
		if f["mount"] == "/" { // the old script's df -Pk /: used and size in KiB, used of size in %
			size, used := f["size"].(uint64), f["used"].(uint64)
			m["disk"], m["diskUsed"], m["diskTotal"] = pct(float64(used), float64(size)), used>>10, size>>10
		}
	}

	var drives []obj
	for _, name := range driveNames(c.root) {
		if c.drives[name] == nil {
			c.drives[name] = driveInfo(c.root, name)
		}
		o := c.drives[name].clone()
		if d, ok := cur.disks[name]; ok {
			if pd, ok := prev.disks[name]; ok {
				diskRates(o, pd, d, secs)
			}
		}
		if t, ok := driveTemp(c.root, name); ok {
			o["temp"] = t
		}
		drives = append(drives, o)
	}
	m.list("drives", drives)

	addrs := ifaceAddrs()
	wifi := wireless(c.root)
	var links map[string]wifiLink
	asked := false // nl80211 is asked once a sample
	var nets []obj
	for _, name := range cur.ifs {
		if name == "lo" {
			continue
		}
		if c.nets[name] == nil {
			c.nets[name] = netInfo(c.root, name)
		}
		o := c.nets[name].clone()
		pn, havePrev := prev.nets[name]
		netLive(o, c.root, name, pn, cur.nets[name], havePrev, secs)
		if o["type"] == "wifi" {
			if !asked {
				links, asked = wifiLinks(), true
			}
			l := links[name]
			if l.freq > 0 {
				o["freq"] = l.freq
			}
			if l.rate > 0 {
				o["speed"] = l.rate // its sending rate, as NetworkManager shows a Wi-Fi link's speed
			}
			if l.signal < 0 {
				o["signal"] = l.signal // /proc/net/wireless's, below, wins: not every kernel has it
			}
		}
		o.set("ipv4", addrs[name][0])
		o.set("ipv6", addrs[name][1])
		if s, ok := wifi[name]; ok {
			o["signal"] = s
		}
		nets = append(nets, o)
	}
	m.list("net", nets)
	m.set("route", route(c.root))
	m.set("dns", dns(c.root))

	gpus := c.gpuSample()
	m.list("gpus", gpus)
	sens, temps := sensors(c.root)
	for _, g := range gpus { // NVIDIA's own driver reports its temperature through nvidia-smi only
		if t, ok := g["temp"].(float64); ok && g["vendor"] == "NVIDIA" {
			hottest(temps, "gpu-thermal", t)
		}
	}
	m.list("sensors", sens)
	m.set("temps", temps)
	bats, adapters := power(c.root)
	m.list("batteries", bats)
	m.set("adapters", adapters)
	m.set("info", c.info)
	return m
}

// gpuSample is each GPU's info with its live figures; nvidia-smi's when it's there and an NVIDIA GPU is awake.
func (c *collector) gpuSample() []obj {
	out := make([]obj, 0, len(c.gpus))
	askNvidia := len(c.gpus) == 0
	for _, g := range c.gpus {
		o := g.clone()
		gpuLive(o, c.root)
		askNvidia = askNvidia || o["vendor"] == "NVIDIA" && o["asleep"] == nil
		out = append(out, o)
	}
	if !askNvidia || c.root != "/" {
		return out
	}
	for slot, n := range nvidiaSmi(c.ctx) {
		var o obj
		for _, g := range out {
			if g["slot"] == slot {
				o = g
			}
		}
		if o == nil {
			o = obj{"slot": slot, "vendor": "NVIDIA"}
			out = append(out, o)
		}
		for k, v := range n {
			o[k] = v
		}
	}
	return out
}

// encode writes a message as JSON, cutting lists to their caps, and to half of them again while it's too big;
// "truncated" says which lists were cut, from how many.
func encode(m obj) ([]byte, error) {
	full := map[string][]obj{}
	info, _ := m["info"].(obj)
	for key := range caps {
		holder, k := m, key
		if rest, ok := strings.CutPrefix(key, "info."); ok {
			holder, k = info, rest
		}
		if list, ok := holder[k].([]obj); ok {
			full[key] = list
		}
	}
	for div := 1; ; div *= 2 {
		cut := obj{}
		if info != nil {
			info = info.clone()
			m["info"] = info
		}
		for key, list := range full {
			holder, k := m, key
			if rest, ok := strings.CutPrefix(key, "info."); ok {
				holder, k = info, rest
			}
			limit := max(1, caps[key]/div)
			if len(list) > limit {
				holder[k] = list[:limit]
				cut[key] = len(list)
			} else {
				holder[k] = list
			}
		}
		delete(m, "truncated")
		m.set("truncated", cut)
		b, err := json.Marshal(m)
		if err != nil || len(b) <= maxBytes || div >= 1<<12 {
			return b, err
		}
	}
}
