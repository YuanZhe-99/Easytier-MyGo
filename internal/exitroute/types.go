// Package exitroute inspects and manages operating-system default routes
// and underlay bypass routes for EasyTier exit nodes.
//
// EasyTier's exit_nodes configuration only selects which peer receives
// non-local packets once they enter the TUN device; it does not install OS
// default routes, and setting routes = ["0.0.0.0/0"] fails on desktop OSes
// due to high metrics or route conflicts. When permitted (privileged helper
// + TUN), Manager installs split default routes (0.0.0.0/1 and 128.0.0.0/1)
// alongside /32 physical-gateway bypass routes for underlay peers, keeps the
// original 0.0.0.0/0 route intact, persists the active state for crash
// recovery, and withdraws routes on disconnect or sustained exit-peer loss.
package exitroute

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// OSRoute is one IPv4 routing-table entry used for inspection and planning.
type OSRoute struct {
	Prefix  netip.Prefix
	Gateway netip.Addr
	IfIndex int
	IfName  string
	Metric  uint32
}

// Backend reads and updates the host OS routing table.
type Backend interface {
	// FindTUN returns the OS interface index and name holding tunIP.
	FindTUN(tunIP netip.Addr) (ifIndex int, ifName string, ok bool)
	// ListIPv4Routes returns the active IPv4 routes.
	ListIPv4Routes() ([]OSRoute, error)
	// HasNonTUNIPv6Default reports whether a ::/0 route points to a
	// non-loopback interface other than tunIfIndex.
	HasNonTUNIPv6Default(tunIfIndex int) bool
	// AddSplitDefault installs 0.0.0.0/1 and 128.0.0.0/1 via the TUN interface.
	AddSplitDefault(tunIfIndex int, tunIfName string, tunIP netip.Addr) error
	// DelSplitDefault removes 0.0.0.0/1 and 128.0.0.0/1 from the TUN interface.
	DelSplitDefault(tunIfIndex int, tunIfName string, tunIP netip.Addr) error
	// AddBypassHost installs a /32 route for dst via the physical gateway/interface.
	AddBypassHost(dst, gw netip.Addr, physIfIndex int, physIfName string) error
	// DelBypassHost removes a /32 bypass route for dst.
	DelBypassHost(dst, gw netip.Addr, physIfIndex int, physIfName string) error
}

// BypassRoute records one /32 physical-gateway bypass route.
type BypassRoute struct {
	Dst     string `json:"dst"`
	Gateway string `json:"gateway,omitempty"`
	IfIndex int    `json:"if_index,omitempty"`
	IfName  string `json:"if_name,omitempty"`
}

// PersistedState is written to <state>/run/<id>/exitroute.json before OS
// routes are installed so a restart after a crash can clean up orphans.
type PersistedState struct {
	NetworkID      string        `json:"network_id"`
	TUNIfIndex     int           `json:"tun_if_index,omitempty"`
	TUNIfName      string        `json:"tun_if_name,omitempty"`
	TUNIP          string        `json:"tun_ip,omitempty"`
	SplitInstalled bool          `json:"split_installed,omitempty"`
	Bypasses       []BypassRoute `json:"bypasses,omitempty"`
}

// Evaluation summarizes the OS routing table relative to a TUN interface.
type Evaluation struct {
	SystemRouted   bool
	SplitConflict  bool
	PhysGateway    netip.Addr
	PhysIfIndex    int
	PhysIfName     string
	HasPhysDefault bool
}

var (
	splitLow  = netip.MustParsePrefix("0.0.0.0/1")
	splitHigh = netip.MustParsePrefix("128.0.0.0/1")
)

// Evaluate inspects routes to determine whether default IPv4 internet
// traffic routes through tunIfIndex and identifies the best non-TUN
// physical 0.0.0.0/0 gateway.
func Evaluate(routes []OSRoute, tunIfIndex int) Evaluation {
	var ev Evaluation
	for _, r := range routes {
		if r.Prefix != splitLow && r.Prefix != splitHigh {
			continue
		}
		if tunIfIndex <= 0 || r.IfIndex != tunIfIndex {
			ev.SplitConflict = true
		}
	}

	// Determine winning route for 0.0.0.0/1 and 128.0.0.0/1 via longest
	// prefix match (only /0 and /1 cover the entire half) then lowest metric.
	lowWin, lowOK := bestCoveringHalf(routes, splitLow)
	highWin, highOK := bestCoveringHalf(routes, splitHigh)
	if tunIfIndex > 0 && lowOK && highOK && lowWin.IfIndex == tunIfIndex && highWin.IfIndex == tunIfIndex {
		ev.SystemRouted = true
	}

	var bestPhys OSRoute
	for _, r := range routes {
		if r.Prefix.Bits() != 0 {
			continue
		}
		if tunIfIndex > 0 && r.IfIndex == tunIfIndex {
			continue
		}
		if r.IfIndex <= 0 && r.IfName == "" && !r.Gateway.IsValid() {
			continue
		}
		if !ev.HasPhysDefault || r.Metric < bestPhys.Metric {
			bestPhys = r
			ev.HasPhysDefault = true
		}
	}
	if ev.HasPhysDefault {
		ev.PhysGateway = bestPhys.Gateway
		ev.PhysIfIndex = bestPhys.IfIndex
		ev.PhysIfName = bestPhys.IfName
	}
	return ev
}

func bestCoveringHalf(routes []OSRoute, half netip.Prefix) (OSRoute, bool) {
	var best OSRoute
	found := false
	for _, r := range routes {
		if !r.Prefix.IsValid() || r.Prefix.Bits() > 1 {
			continue
		}
		if !r.Prefix.Overlaps(half) {
			continue
		}
		if !found ||
			r.Prefix.Bits() > best.Prefix.Bits() ||
			(r.Prefix.Bits() == best.Prefix.Bits() && r.Metric < best.Metric) {
			best = r
			found = true
		}
	}
	return best, found
}

// NeedsBypass reports whether underlay IPv4 address dst would otherwise be
// captured by the TUN split default routes and therefore needs a /32
// bypass route via the physical gateway.
// Notes: loopback, multicast, link-local, TUN-subnet addresses, and hosts
// already covered by any non-default route (0 < bits < 32) on either a local
// physical interface or the TUN itself (such as Fusion mesh subnets) return
// false so physical bypasses never hijack local LAN or virtual mesh traffic.
func NeedsBypass(routes []OSRoute, dst netip.Addr, tunIfIndex int, tunPrefix netip.Prefix) bool {
	if !dst.IsValid() || !dst.Is4() {
		return false
	}
	dst = dst.Unmap()
	if dst.IsLoopback() || dst.IsMulticast() || dst.IsLinkLocalUnicast() || dst.IsLinkLocalMulticast() || dst.IsUnspecified() {
		return false
	}
	if tunPrefix.IsValid() && tunPrefix.Contains(dst) {
		return false
	}
	// If any non-default route on a local physical interface (0 < bits < 32,
	// e.g. local LAN /24) or any non-default route on the TUN itself (bits > 1,
	// including Fusion mesh subnets and /32 peer routes) already covers dst,
	// never override it with a /32 physical-gateway bypass.
	for _, r := range routes {
		if !r.Prefix.IsValid() {
			continue
		}
		bits := r.Prefix.Bits()
		if bits <= 1 {
			continue
		}
		if bits >= 32 && (tunIfIndex <= 0 || r.IfIndex != tunIfIndex) {
			continue
		}
		if r.Prefix.Contains(dst) {
			return false
		}
	}
	return true
}

// FindTUNByInterfaces finds the local network interface carrying tunIP.
func FindTUNByInterfaces(tunIP netip.Addr) (ifIndex int, ifName string, ok bool) {
	if !tunIP.IsValid() {
		return 0, "", false
	}
	tunIP = tunIP.Unmap()
	ifaces, err := net.Interfaces()
	if err != nil {
		return 0, "", false
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			addr, okAddr := netip.AddrFromSlice(ip)
			if !okAddr {
				continue
			}
			if addr.Unmap() == tunIP {
				return iface.Index, iface.Name, true
			}
		}
	}
	return 0, "", false
}

// ExtractHost parses the host (IP or domain) from an EasyTier endpoint URI
// such as "udp://203.0.113.10:11010" or "tcp://public.easytier.cn:11010".
func ExtractHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(rawURL)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	if h, _, err := net.SplitHostPort(rawURL); err == nil {
		return h
	}
	return rawURL
}
