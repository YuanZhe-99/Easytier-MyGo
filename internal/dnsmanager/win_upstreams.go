package dnsmanager

import (
	"net/netip"
	"sort"
	"strings"
)

const (
	winIfTypePropVirtual = 53
	winIfTypeTunnel      = 131
)

// winAdapterInfo summarizes one UP Windows network adapter for upstream DNS
// selection (platform-independent so unit tests run on every OS).
type winAdapterInfo struct {
	Name         string
	Desc         string
	IfType       uint32
	HasDefaultGW bool
	Metric       uint32
	Servers      []netip.AddrPort
}

// isOwnVirtualAdapter reports whether a is a TUN interface created by EasyTier
// MyGo itself, whose DNS servers must never be used as system upstreams.
func isOwnVirtualAdapter(a winAdapterInfo) bool {
	n := strings.ToLower(strings.TrimSpace(a.Name))
	switch n {
	case "easytier mygo", "mygo tailscale", "etmygo0", "tsmygo0":
		return true
	}
	return strings.HasPrefix(n, "easytier mygo ") || strings.HasPrefix(n, "mygo tailscale ")
}

// isVirtualWindowsAdapter reports whether a looks like a VPN, TUN, TAP or
// hypervisor virtual adapter whose DNS servers should not preempt a physical
// Wi-Fi or Ethernet interface (preventing forwarding loops with other TUN
// proxies such as songbird_tun, issue #6).
func isVirtualWindowsAdapter(a winAdapterInfo) bool {
	if a.IfType == winIfTypePropVirtual || a.IfType == winIfTypeTunnel {
		return true
	}
	n := strings.ToLower(a.Name)
	d := strings.ToLower(a.Desc)
	for _, pat := range []string{
		"wintun", "wireguard", "tailscale", "tap-windows", "openvpn",
		"vethernet", "hyper-v", "wsl", "vmware", "virtualbox", "vbox",
		"zerotier", "clash", "mihomo", "sing-box", "songbird",
	} {
		if strings.Contains(n, pat) || strings.Contains(d, pat) {
			return true
		}
	}
	if strings.HasSuffix(n, "_tun") || strings.HasSuffix(n, "-tun") || strings.Contains(n, " tun") {
		return true
	}
	return false
}

// selectWindowsUpstreams chooses and orders system DNS servers from UP Windows
// adapters: physical adapters with a default gateway first (lowest metric),
// else other physical adapters, else non-MyGo virtual adapters as a last
// resort.
// Inputs: adapters are UP, non-loopback adapters with their DNS servers.
// Returns: deduplicated DNS servers in priority order.
func selectWindowsUpstreams(adapters []winAdapterInfo) []netip.AddrPort {
	var tier1, tier2, tier3 []winAdapterInfo
	for _, a := range adapters {
		if len(a.Servers) == 0 || isOwnVirtualAdapter(a) {
			continue
		}
		switch {
		case isVirtualWindowsAdapter(a):
			tier3 = append(tier3, a)
		case a.HasDefaultGW:
			tier1 = append(tier1, a)
		default:
			tier2 = append(tier2, a)
		}
	}
	sortByMetric := func(list []winAdapterInfo) {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Metric < list[j].Metric })
	}
	collect := func(list []winAdapterInfo) []netip.AddrPort {
		sortByMetric(list)
		var out []netip.AddrPort
		seen := map[netip.Addr]bool{}
		for _, a := range list {
			for _, s := range a.Servers {
				if !seen[s.Addr()] {
					seen[s.Addr()] = true
					out = append(out, s)
				}
			}
		}
		return out
	}
	if out := collect(tier1); len(out) > 0 {
		return out
	}
	if out := collect(tier2); len(out) > 0 {
		return out
	}
	return collect(tier3)
}
