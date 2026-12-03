// Package routemap finds address ranges that the running networks route
// into this computer and that overlap each other or a local network
// (PLAN.md M3.3). It only reports: which route wins an overlap depends on
// the system's route order, so the application warns and changes nothing.
package routemap

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

// Kind says what a range overlaps.
type Kind string

const (
	// KindLAN is a local network of this computer (an interface's range).
	KindLAN Kind = "lan"
	// KindNetwork is a range another running network routes.
	KindNetwork Kind = "network"
)

// Claim is one range a network routes into this computer.
type Claim struct {
	Prefix netip.Prefix
	// Node is the node that shares the range; empty for the network's own
	// addresses.
	Node string
}

// Network is one running network that installs system routes (a TUN
// network; userspace and no_tun networks install none and are left out).
type Network struct {
	ID, Name string
	Claims   []Claim
}

// LAN is one local network of this computer.
type LAN struct {
	Prefix    netip.Prefix
	Interface string
}

// Overlap is one range of a network that overlaps something else.
type Overlap struct {
	// Network is the ID of the network whose range this is.
	Network string
	Claim   Claim
	Kind    Kind
	// With is the range it overlaps; Other names its owner: the other
	// network's name (KindNetwork) or the interface (KindLAN).
	With  netip.Prefix
	Other string
}

// Find reports every overlap of the networks' ranges with the local
// networks and with each other's ranges.
// Returns: overlaps ordered by network, then range; each pair is reported
// for both networks.
// Notes: ranges of one network never conflict with each other (several
// nodes may share one subnet); default routes (/0) are the exit node's
// business and are ignored.
func Find(lans []LAN, nets []Network) []Overlap {
	var out []Overlap
	for i, n := range nets {
		for _, c := range n.Claims {
			if c.Prefix.Bits() <= 0 {
				continue
			}
			for _, l := range lans {
				if l.Prefix.Overlaps(c.Prefix) {
					out = append(out, Overlap{Network: n.ID, Claim: c, Kind: KindLAN, With: l.Prefix, Other: l.Interface})
				}
			}
			for j, m := range nets {
				if i == j {
					continue
				}
				for _, d := range m.Claims {
					if d.Prefix.Bits() > 0 && d.Prefix.Overlaps(c.Prefix) {
						out = append(out, Overlap{Network: n.ID, Claim: c, Kind: KindNetwork, With: d.Prefix, Other: m.Name})
					}
				}
			}
		}
	}
	out = slices.CompactFunc(out, func(a, b Overlap) bool { return a == b })
	return out
}

// Tailscale's address ranges, which a TUN instance routes as a whole.
var (
	TailscaleIPv4 = netip.MustParsePrefix("100.64.0.0/10")
	TailscaleIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// LocalNetworks lists this computer's local networks: the ranges of its
// interfaces that are up, without loopback, link-local addresses and the
// running networks' own virtual devices.
// Inputs: own are the networks' own addresses on this computer, whose
// interfaces are left out.
// Notes: an interface's /32 or /128 address is kept: another VPN's device
// (a system Tailscale, for one) is a real overlap.
func LocalNetworks(own []netip.Addr) []LAN {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []LAN
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		lans, mine := lansOf(ifc.Name, addrs, own)
		if !mine {
			out = append(out, lans...)
		}
	}
	return out
}

// lansOf turns an interface's addresses into local networks.
// Returns: the ranges, and whether the interface carries one of own (then
// it is a running network's device, not a local network).
func lansOf(name string, addrs []net.Addr, own []netip.Addr) ([]LAN, bool) {
	var out []LAN
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		p, err := netip.ParsePrefix(ipn.String())
		if err != nil {
			continue
		}
		addr := p.Addr().Unmap()
		if slices.Contains(own, addr) {
			return nil, true
		}
		if addr.IsLinkLocalUnicast() || addr.IsLoopback() || addr.IsMulticast() {
			continue
		}
		out = append(out, LAN{Prefix: netip.PrefixFrom(addr, p.Bits()).Masked(), Interface: name})
	}
	slices.SortFunc(out, func(a, b LAN) int { return strings.Compare(a.Prefix.String(), b.Prefix.String()) })
	return out, false
}
