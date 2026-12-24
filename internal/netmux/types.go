// Package netmux is EasyTier-MyGo's unified Fusion Mode network multiplexer.
//
// It manages a single virtual network owned by EasyTier-MyGo (either an L3
// packet TUN / Android VpnService or a loopback SOCKS5 + HTTP CONNECT proxy)
// and dispatches traffic across arbitrary concurrent EasyTier and Tailscale
// userspace backends, including networks sharing identical subnets.
//
// Hot-path packet and route lookups read an immutable RouteTable through an
// atomic.Pointer with zero global locks and zero heap allocations.
package netmux

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
)

var (
	// FusionIPv4 is the single fixed IPv4 host address assigned to EasyTier-MyGo's
	// Fusion TUN / Android VPN interface (/32). It lies inside Tailscale's
	// reserved 100.100.100.0/24 service block and never collides with any peer.
	FusionIPv4 = netip.MustParseAddr("100.100.100.2")

	// FusionIPv6 is the single fixed IPv6 ULA host address assigned to
	// EasyTier-MyGo's Fusion TUN / Android VPN interface (/128).
	FusionIPv6 = netip.MustParseAddr("fd4d:7947:6f00::1")

	// DNSAddr is MyGo DNS's virtual address inside the Fusion VPN/TUN.
	DNSAddr = netip.MustParseAddr("100.100.100.53")

	// tsRangeV4, tsRangeV6, and fusionULAPrefix are virtual mesh / Fusion
	// address spaces that must never fall through to a Tier-3 exit node.
	tsRangeV4       = netip.MustParsePrefix("100.64.0.0/10")
	tsRangeV6       = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	fusionULAPrefix = netip.MustParsePrefix("fd4d:7947:6f00::/48")
)

const (
	// DefaultProxyAddr is the default Desktop No-Privileges Fusion proxy listen address.
	DefaultProxyAddr = "127.0.0.1:10808"

	// MTU is the safe virtual interface MTU across EasyTier and Tailscale.
	MTU = 1280
)

// PacketLink connects a backend engine (or the host VPN/TUN interface) to Mux
// at Layer 3 using raw IPv4/IPv6 packets.
// Notes: WritePacket must not block indefinitely; implementations should drop
// when a backend queue is full so one stalled engine never blocks other networks.
type PacketLink interface {
	ReadPacket(buf []byte) (int, error)
	WritePacket(pkt []byte) error
	Close() error
}

// DialFunc opens a TCP or UDP connection through a backend or direct underlay.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// ResolverFunc resolves a hostname through MyGo DNS and returns any resolved
// addresses, the owning network ID (when answered by a network/tailnet/split
// rule), and handled=true when MyGo DNS authoritatively owns the name.
type ResolverFunc func(ctx context.Context, host string) (addrs []netip.Addr, networkID string, handled bool)

// Config is the L3 virtual interface configuration required by the current
// Fusion backends (used by Android VpnService and Desktop Privileged TUN).
type Config struct {
	// Addresses are the interface host addresses (/32 IPv4, /128 IPv6).
	Addresses []netip.Prefix
	// Routes are the deduplicated IP ranges routed into the interface.
	Routes []netip.Prefix
	// DNS is the virtual resolver address (invalid when MyGo DNS is off).
	DNS netip.Addr
	// Search are the networks' DNS suffixes.
	Search []string
}

// Equal reports whether two interface configurations are identical.
func (c Config) Equal(o Config) bool {
	return slices.Equal(c.Addresses, o.Addresses) &&
		slices.Equal(c.Routes, o.Routes) &&
		c.DNS == o.DNS &&
		slices.Equal(c.Search, o.Search)
}

// Empty reports whether no backend or sleeping zone requires the interface.
func (c Config) Empty() bool { return len(c.Addresses) == 0 }

// Counters tracks aggregate L3 packet statistics.
type Counters struct {
	In, Out, DNS, Dropped uint64
}

// BackendSpec describes one participating network backend's routing metadata
// and transport endpoint.
type BackendSpec struct {
	ID          string
	Name        string
	Engine      string
	SelfV4      netip.Addr
	SelfV6      netip.Addr
	Addrs       []netip.Prefix
	Peers       []netip.Addr
	Routes      []netip.Prefix
	ReceiveOnly bool
	SOCKS5      netip.AddrPort
	UDPAssoc    bool
	Dial        DialFunc
}

// SamePath is one candidate network path to a recognized multi-network computer.
type SamePath struct {
	Network string
	Dst     netip.Addr
	Weight  float64
}

// ComputerTarget describes one remote MyGo computer whose peer addresses can
// spread new connections across multiple working networks inside Fusion mode.
type ComputerTarget struct {
	ID    string
	Paths []SamePath
}

// ComputerPaths is the immutable, lock-free weighted path selector stored in
// RouteTable for every IP belonging to a multi-network computer.
type ComputerPaths struct {
	ID     string
	Paths  []SamePath
	Cumul  []float64 // cumulative positive weights matching Paths
	Total  float64
	cursor *atomic.Uint64
}

// Pick selects one working path proportionally to Path.Weight using a lock-free
// atomic counter (deterministic weighted spread with zero mutexes).
// Returns: the chosen SamePath and true, or zero and false when no path is up.
func (cp *ComputerPaths) Pick() (SamePath, bool) {
	if cp == nil || len(cp.Paths) == 0 || cp.Total <= 0 {
		return SamePath{}, false
	}
	if len(cp.Paths) == 1 {
		return cp.Paths[0], true
	}
	// Low-discrepancy golden-ratio sequence over [0, Total) gives smooth,
	// lock-free weighted spreading across arbitrary floating-point weights.
	n := cp.cursor.Add(1)
	const phiFrac = 0.6180339887498949
	frac := float64(n) * phiFrac
	frac -= float64(uint64(frac))
	pos := frac * cp.Total
	for i, c := range cp.Cumul {
		if pos < c {
			return cp.Paths[i], true
		}
	}
	return cp.Paths[len(cp.Paths)-1], true
}

// Conflict records an exact peer IP or equal-length shared subnet CIDR claimed
// by more than one running network, resolved by NetworkPriority.
type Conflict struct {
	Target   string
	Winner   string
	Shadowed []string
}

// RouteTarget pairs a backend snapshot with the concrete destination IP to dial
// on that backend (which may differ from the requested IP under Same Computer).
type RouteTarget struct {
	Backend *BackendRef
	DialIP  netip.Addr
}
