package gui

import (
	"cmp"
	"net/netip"
	"slices"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// Node list orders (Prefs.PeerSort); "" is by name.
const (
	peerSortName    = ""
	peerSortStatus  = "status"
	peerSortAddress = "address"
	peerSortLatency = "latency"
)

// peerSorts are the orders the node list offers: latency only where the
// engine measures it (EasyTier; Tailscale reports none).
func peerSorts(tailscale bool) []string {
	if tailscale {
		return []string{peerSortName, peerSortStatus, peerSortAddress}
	}
	return []string{peerSortName, peerSortStatus, peerSortAddress, peerSortLatency}
}

// peerSortLabel names an order in the interface.
func peerSortLabel(by string) string {
	switch by {
	case peerSortStatus:
		return L.PeerSortStatus()
	case peerSortAddress:
		return L.PeerSortAddress()
	case peerSortLatency:
		return L.PeerSortLatency()
	}
	return L.PeerSortName()
}

// orderPeers is the node list as shown: this device first, then the others
// in the chosen order, without offline nodes when hideOffline is set.
// Inputs: by is a peerSort* value; one the engine does not offer (latency
// on Tailscale) sorts by name.
// Returns: the nodes to show (a new slice) and how many offline nodes were
// left out.
// Notes: ties fall back to the name, then the host name, so the order is
// stable between refreshes.
func orderPeers(peers []localapi.PeerInfo, by string, hideOffline, tailscale bool) ([]localapi.PeerInfo, int) {
	if !slices.Contains(peerSorts(tailscale), by) {
		by = peerSortName
	}
	out := make([]localapi.PeerInfo, 0, len(peers))
	hidden := 0
	for _, p := range peers {
		if hideOffline && p.Offline && !p.Local {
			hidden++
			continue
		}
		out = append(out, p)
	}
	byName := func(a, b localapi.PeerInfo) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(friendlyName(a.Hostname)), strings.ToLower(friendlyName(b.Hostname))),
			strings.Compare(a.Hostname, b.Hostname))
	}
	slices.SortStableFunc(out, func(a, b localapi.PeerInfo) int {
		if a.Local != b.Local {
			if a.Local {
				return -1
			}
			return 1
		}
		var c int
		switch by {
		case peerSortStatus:
			c = cmp.Compare(peerRank(a), peerRank(b))
		case peerSortAddress:
			c = compareAddr(a.IPv4, b.IPv4)
		case peerSortLatency:
			c = compareLatency(a.LatencyMS, b.LatencyMS)
		}
		return cmp.Or(c, byName(a, b))
	})
	return out, hidden
}

// peerRank orders by reachability: direct, then relayed, then offline.
func peerRank(p localapi.PeerInfo) int {
	switch {
	case p.Offline:
		return 2
	case p.Direct || p.Tunnel == "direct":
		return 0
	}
	return 1
}

// compareAddr orders by IPv4 address, numerically; a node without one
// comes last.
func compareAddr(a, b string) int {
	pa, errA := netip.ParsePrefix(addrPrefix(a))
	pb, errB := netip.ParsePrefix(addrPrefix(b))
	switch {
	case errA != nil && errB != nil:
		return 0
	case errA != nil:
		return 1
	case errB != nil:
		return -1
	}
	return pa.Addr().Compare(pb.Addr())
}

// addrPrefix gives a bare address a host prefix, so both forms parse.
func addrPrefix(s string) string {
	if s != "" && !strings.Contains(s, "/") {
		return s + "/32"
	}
	return s
}

// compareLatency orders by latency, lowest first; an unknown latency (0 or
// less) comes last.
func compareLatency(a, b float64) int {
	switch {
	case a <= 0 && b <= 0:
		return 0
	case a <= 0:
		return 1
	case b <= 0:
		return -1
	}
	return cmp.Compare(a, b)
}
