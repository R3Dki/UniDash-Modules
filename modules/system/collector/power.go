package main

import (
	"math"
	"path/filepath"
)

// power is each battery (model, chemistry, capacities in Wh, charge, power in W, times in seconds) and each
// power adapter; peripherals' batteries (a mouse's) are left out.
func power(root string) (batteries, adapters []obj) {
	for _, dir := range glob(filepath.Join(root, "sys/class/power_supply/*")) {
		f := func(name string) string { return read(filepath.Join(dir, name)) }
		n := func(name string) (float64, bool) {
			v, ok := num(filepath.Join(dir, name))
			return float64(v), ok
		}
		name := filepath.Base(dir)
		switch f("type") {
		case "Mains", "USB", "Wireless":
			if f("scope") == "Device" {
				continue
			}
			o := obj{"name": name, "type": f("type")}
			if v, ok := n("online"); ok {
				o["online"] = v == 1
			}
			adapters = append(adapters, o)
		case "Battery":
			if f("scope") == "Device" {
				continue
			}
			o := obj{"name": name}
			o.set("model", f("model_name"))
			o.set("maker", f("manufacturer"))
			o.set("technology", f("technology"))
			o.set("status", f("status"))
			if v, ok := n("capacity"); ok {
				o["percent"] = v
			}
			if v, ok := n("cycle_count"); ok && v > 0 {
				o["cycles"] = v
			}
			// energy_* are µWh, charge_* µAh: those are made Wh with the design voltage
			volts := 0.0
			if v, ok := n("voltage_min_design"); ok {
				volts = v / 1e6
			} else if v, ok := n("voltage_now"); ok {
				volts = v / 1e6
			}
			wh := func(energy, charge string) (float64, bool) {
				if v, ok := n(energy); ok {
					return v / 1e6, true
				}
				if v, ok := n(charge); ok && volts > 0 {
					return v / 1e6 * volts, true
				}
				return 0, false
			}
			design, haveDesign := wh("energy_full_design", "charge_full_design")
			full, haveFull := wh("energy_full", "charge_full")
			now, haveNow := wh("energy_now", "charge_now")
			if haveDesign && design > 0 {
				o["designCapacity"] = round(design, 2)
				if haveFull {
					o["health"] = pct(full, design)
				}
			}
			if haveFull {
				o["capacity"] = round(full, 2)
			}
			watts, haveWatts := 0.0, false
			if v, ok := n("power_now"); ok {
				watts, haveWatts = math.Abs(v)/1e6, true
			} else if c, ok := n("current_now"); ok {
				if v, ok := n("voltage_now"); ok {
					watts, haveWatts = math.Abs(c)/1e6*v/1e6, true
				}
			}
			if haveWatts {
				o["power"] = round(watts, 2)
			}
			if haveWatts && watts > 0.05 && haveNow {
				switch f("status") {
				case "Discharging":
					o["timeToEmpty"] = int64(math.Round(now / watts * 3600))
				case "Charging":
					if haveFull && full > now {
						o["timeToFull"] = int64(math.Round((full - now) / watts * 3600))
					}
				}
			}
			batteries = append(batteries, o)
		}
	}
	return batteries, adapters
}
