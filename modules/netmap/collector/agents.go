package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// latest is a feed's newest message and whether its machine is connected.
func latest(ctx context.Context, a *api, feed string) (json.RawMessage, bool, error) {
	var f struct {
		Connected bool              `json:"connected"`
		Data      []json.RawMessage `json:"data"`
	}
	if err := a.do(ctx, "GET", "/api/feeds/"+feed, nil, &f); err != nil {
		return nil, false, err
	}
	if len(f.Data) == 0 {
		return nil, f.Connected, nil
	}
	return f.Data[len(f.Data)-1], f.Connected, nil
}

// agentNames is every agent with the system or netmap module, from the feed list.
func agentNames(ctx context.Context, a *api) ([]string, error) {
	var list []struct {
		ID     string `json:"id"`
		Module string `json:"module"`
	}
	if err := a.do(ctx, "GET", "/api/feeds", nil, &list); err != nil {
		return nil, err
	}
	var out []string
	for _, f := range list {
		src, mod, _ := strings.Cut(f.ID, "/")
		if src != "server" && src != "*" && (mod == "system" || mod == "netmap") && agentRe.MatchString(src) && !slices.Contains(out, src) {
			out = append(out, src)
		}
	}
	slices.Sort(out)
	return out, nil
}

// sysMsg is what the map reads of the system module's message.
type sysMsg struct {
	Host  string           `json:"host"`
	Net   []map[string]any `json:"net"`
	Route struct {
		Iface   string `json:"iface"`
		Gateway string `json:"gateway"`
	} `json:"route"`
	Info map[string]any `json:"info"`
}

// agentMsg is what the module prints on an agent.
type agentMsg struct {
	Self      *machine       `json:"self"`
	Subnets   []string       `json:"subnets"`
	Scanned   int64          `json:"scanned"`
	Nodes     []host         `json:"nodes"`
	Truncated map[string]int `json:"truncated"`
}

// readAgent reads an agent's system and netmap feeds; nil when it has neither.
func readAgent(ctx context.Context, a *api, name string) (*agentData, error) {
	ad := &agentData{Name: name}
	found := false
	if raw, on, err := latest(ctx, a, name+"/system"); err == nil {
		found, ad.Online, ad.System = true, on, true
		var s sysMsg
		if json.Unmarshal(raw, &s) == nil && raw != nil {
			ad.M, ad.Info, ad.Net = s.machine(), s.Info, s.Net
		}
	} else if !notFound(err) {
		return nil, err
	}
	if raw, on, err := latest(ctx, a, name+"/netmap"); err == nil {
		found, ad.Online = true, ad.Online || on
		var n agentMsg
		if json.Unmarshal(raw, &n) == nil && raw != nil {
			ad.Subnets, ad.Scanned, ad.Hosts = n.Subnets, n.Scanned, n.Nodes
			if n.Truncated["nodes"] > 0 { // the message holds what history can keep: the whole scan is an action away
				var all agentMsg
				if a.do(ctx, "POST", "/api/feeds/"+name+"/netmap/actions/hosts", map[string]any{}, &all) == nil && len(all.Nodes) > 0 {
					ad.Hosts = all.Nodes
				}
				ad.Truncated = true
			}
			if ad.M == nil {
				ad.M = n.Self
			} else if n.Self != nil && n.Self.Gateway == ad.M.Gateway {
				ad.M.GatewayMAC = n.Self.GatewayMAC
			}
		}
	} else if !notFound(err) {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return ad, nil
}

// machine reads the system module's interfaces and default route.
func (s sysMsg) machine() *machine {
	m := &machine{Host: s.Host, Iface: s.Route.Iface, Gateway: s.Route.Gateway}
	for _, n := range s.Net {
		i := iface{Name: str(n["name"]), MAC: normMAC(str(n["mac"])), Type: str(n["type"]), Speed: num(n["speed"]), Freq: num(n["freq"]), State: str(n["state"])}
		if l, ok := n["ipv4"].([]any); ok {
			for _, ip := range l {
				if s, ok := ip.(string); ok {
					i.IPs = append(i.IPs, s)
				}
			}
		}
		if i.Name != "" {
			m.Ifaces = append(m.Ifaces, i)
		}
	}
	return m
}

// withSystem adds what the server's own system module reads of its interfaces: link speeds and Wi-Fi channels.
func (s *srv) withSystem(ctx context.Context, m *machine) {
	if s.api == nil {
		return
	}
	raw, _, err := latest(ctx, s.api, "server/system")
	var sm sysMsg
	if err != nil || raw == nil || json.Unmarshal(raw, &sm) != nil {
		return
	}
	for _, f := range sm.machine().Ifaces {
		for i := range m.Ifaces {
			if m.Ifaces[i].Name == f.Name {
				m.Ifaces[i].Speed, m.Ifaces[i].Freq = f.Speed, f.Freq
			}
		}
	}
}
