package netmux

import (
	"cmp"
	"net/netip"
	"slices"
	"sync/atomic"
)

type backendState uint8

const (
	stateActive backendState = iota
	stateSleeping
	stateWaking
)

// BackendRef is an immutable snapshot of one backend published inside RouteTable
// so the hot-path packet dispatcher reads all metadata with zero locks and zero
// heap allocations.
type BackendRef struct {
	ID            string
	Spec          BackendSpec
	SelfV4        netip.Addr
	SelfV6        netip.Addr
	Addrs         []netip.Prefix
	Routes        []netip.Prefix
	Link          PacketLink
	attachment    uint64
	State         backendState
	TrackActivity bool
	mux           *Mux // owner of the verified-device activity index
	nat           *natTable
	flows         *flowTracker
	lastAct       *atomic.Int64
	natLogged     *atomic.Bool
}

// HostTarget is a Tier-1 exact remote peer route (/32 IPv4 or /128 IPv6).
type HostTarget struct {
	Backend *BackendRef
}

// CIDRTarget is a Tier-2 prefix route ordered by specificity, own-subnet
// preference, NetworkPriority rank, and lexicographical network ID.
type CIDRTarget struct {
	Prefix  netip.Prefix
	Backend *BackendRef
	Own     bool
	Rank    int
}

// RouteTable is an immutable routing snapshot swapped atomically on control-plane
// updates (network join/leave, peer list change, priority reorder, exit switch,
// or Same Computer path update).
type RouteTable struct {
	addresses       Addresses
	addressConflict bool
	hosts           map[netip.Addr]HostTarget
	prefixes        []CIDRTarget
	exit            *BackendRef
	byID            map[string]*BackendRef
	sameHost        map[netip.Addr]*ComputerPaths
	conflicts       []Conflict
	osRoutes        []netip.Prefix
	hasDefaultV4    bool
	hasDefaultV6    bool
}

// LookupPacket finds the destination backend for an L3 packet without locking
// or allocating memory.
// Inputs: dst is the packet's unmapped IPv4 or IPv6 destination address.
// Returns: the winning BackendRef, or nil when no route covers dst.
func (t *RouteTable) LookupPacket(dst netip.Addr) *BackendRef {
	if t == nil || !dst.IsValid() {
		return nil
	}
	dst = dst.Unmap()
	if t.addresses.Contains(dst) {
		return nil
	}
	if ht, ok := t.hosts[dst]; ok {
		return ht.Backend
	}
	for i := range t.prefixes {
		if t.prefixes[i].Prefix.Contains(dst) {
			return t.prefixes[i].Backend
		}
	}
	if t.exit == nil || !isExitRoutable(dst) {
		return nil
	}
	if dst.Is6() && t.exit.Spec.Engine == "easytier" {
		// EasyTier's built-in SOCKS5/exit NAT drops all IPv6 packets.
		return nil
	}
	return t.exit
}

var ipv4Broadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})

// isExitRoutable reports whether dst may fall through to the Tier-3 exit node.
// Loopback, multicast (mDNS/SSDP), link-local, unspecified, limited broadcast,
// and virtual mesh/CGNAT/ULA ranges (100.64.0.0/10, fd7a:115c:a1e0::/48,
// fd4d:7947:6f00::/48) must never be dialed through an exit node's SOCKS5
// bridge (tailscaled excludes CGNAT from exit routing and would fall back to OS
// SystemDial, looping back into the Fusion TUN).
func isExitRoutable(dst netip.Addr) bool {
	dst = dst.Unmap()
	if !dst.IsValid() || dst.IsLoopback() || dst.IsMulticast() ||
		dst.IsLinkLocalUnicast() || dst.IsLinkLocalMulticast() ||
		dst.IsUnspecified() || dst == ipv4Broadcast ||
		tsRangeV4.Contains(dst) || tsRangeV6.Contains(dst) || fusionULAPrefix.Contains(dst) {
		return false
	}
	return true
}

// supportsUDP reports whether backend b can relay general UDP datagrams.
func supportsUDP(b *BackendRef) bool {
	return b != nil && !b.Spec.ReceiveOnly && (b.Link != nil || b.Spec.UDPAssoc || b.Spec.Dial != nil)
}

// pickWeightedUDP selects one index in paths proportionally to Weight using
// cp's lock-free golden-ratio cursor.
func pickWeightedUDP(cp *ComputerPaths, paths []SamePath) int {
	if len(paths) <= 1 {
		return 0
	}
	var total float64
	for _, sp := range paths {
		total += sp.Weight
	}
	if total <= 0 {
		return 0
	}
	n := cp.cursor.Add(1)
	const phiFrac = 0.6180339887498949
	frac := float64(n) * phiFrac
	frac -= float64(uint64(frac))
	pos := frac * total
	var acc float64
	for i, sp := range paths {
		acc += sp.Weight
		if pos < acc {
			return i
		}
	}
	return len(paths) - 1
}

// ResolveCandidates returns the ordered candidate (backend, dialIP) targets for
// a stream (udp=false) or datagram (udp=true) flow to dst.
// Inputs: dst is the target IP; hintNetID optionally forces a specific network
// (e.g. from MyGo DNS answering a network-scoped domain on a colliding IP);
// udp selects protocol-safe UDP candidate filtering.
// Returns: ordered targets (weighted Same Computer pick first, followed by
// fallback working paths), or nil when no route covers dst.
// Notes: when udp is true, traffic addressed to an active non-UDP backend (such
// as EasyTier) is never redirected onto another engine via Same Computer, and
// TCP-only backends are excluded when spreading UDP across Same Computer paths.
func (t *RouteTable) ResolveCandidates(dst netip.Addr, hintNetID string, udp bool) []RouteTarget {
	if t == nil || !dst.IsValid() {
		return nil
	}
	dst = dst.Unmap()
	if t.addresses.Contains(dst) {
		return nil
	}
	if hintNetID != "" {
		if b := t.byID[hintNetID]; b != nil && !b.Spec.ReceiveOnly {
			return []RouteTarget{{Backend: b, DialIP: dst}}
		}
		return nil
	}

	orig := t.LookupPacket(dst)
	if orig != nil && orig.Spec.ReceiveOnly {
		orig = nil
	}

	if cp := t.sameHost[dst]; cp != nil {
		if udp {
			// Do not hijack UDP addressed directly to an active non-UDP backend
			// (e.g., WireGuard/disco probes aimed at an EasyTier peer IP) onto
			// another engine; return orig so callers either drop synchronously
			// or apply UDP-53 -> TCP-53 fallback without leaking to underlay.
			if orig != nil && !supportsUDP(orig) {
				return []RouteTarget{{Backend: orig, DialIP: dst}}
			}
			var udpPaths []SamePath
			for _, sp := range cp.Paths {
				if supportsUDP(t.byID[sp.Network]) {
					udpPaths = append(udpPaths, sp)
				}
			}
			if len(udpPaths) > 0 {
				pick := pickWeightedUDP(cp, udpPaths)
				out := make([]RouteTarget, 0, len(udpPaths))
				appendUnique := func(b *BackendRef, ip netip.Addr) {
					if b == nil || b.Spec.ReceiveOnly {
						return
					}
					for _, prev := range out {
						if prev.Backend.ID == b.ID && prev.DialIP == ip {
							return
						}
					}
					out = append(out, RouteTarget{Backend: b, DialIP: ip})
				}
				first := udpPaths[pick]
				appendUnique(t.byID[first.Network], first.Dst)
				for i, sp := range udpPaths {
					if i == pick {
						continue
					}
					appendUnique(t.byID[sp.Network], sp.Dst)
				}
				if len(out) > 0 {
					return out
				}
			}
		} else {
			out := make([]RouteTarget, 0, len(cp.Paths)+1)
			appendUnique := func(b *BackendRef, ip netip.Addr) {
				if b == nil || b.Spec.ReceiveOnly {
					return
				}
				for _, prev := range out {
					if prev.Backend.ID == b.ID && prev.DialIP == ip {
						return
					}
				}
				out = append(out, RouteTarget{Backend: b, DialIP: ip})
			}
			if sp, ok := cp.Pick(); ok {
				appendUnique(t.byID[sp.Network], sp.Dst)
			}
			for _, sp := range cp.Paths {
				appendUnique(t.byID[sp.Network], sp.Dst)
			}
			if orig != nil {
				appendUnique(orig, dst)
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	if orig == nil {
		return nil
	}
	return []RouteTarget{{Backend: orig, DialIP: dst}}
}

// ResolveRoute picks the primary target backend and dial destination IP for a
// stream connection (used by callers needing a single chosen path).
// Inputs: dst is the target IP; hintNetID optionally forces a specific network.
// Returns: the chosen BackendRef, the actual IP to dial on that backend, and ok.
func (t *RouteTable) ResolveRoute(dst netip.Addr, hintNetID string) (*BackendRef, netip.Addr, bool) {
	cands := t.ResolveCandidates(dst, hintNetID, false)
	if len(cands) == 0 {
		return nil, netip.Addr{}, false
	}
	return cands[0].Backend, cands[0].DialIP, true
}

// Backend returns the immutable snapshot of network id, or nil if absent.
func (t *RouteTable) Backend(id string) *BackendRef {
	if t == nil {
		return nil
	}
	return t.byID[id]
}

// Conflicts returns a copy of the exact-IP and shared-CIDR route conflicts
// resolved by NetworkPriority.
func (t *RouteTable) Conflicts() []Conflict {
	if t == nil || len(t.conflicts) == 0 {
		return nil
	}
	out := make([]Conflict, len(t.conflicts))
	for i, c := range t.conflicts {
		out[i] = Conflict{
			Target:   c.Target,
			Winner:   c.Winner,
			Shadowed: slices.Clone(c.Shadowed),
		}
	}
	return out
}

// OSRoutes returns the deduplicated non-default + default prefixes that the
// Fusion TUN or Android VPN interface should install.
func (t *RouteTable) OSRoutes() []netip.Prefix {
	if t == nil {
		return nil
	}
	return slices.Clone(t.osRoutes)
}

// HasDefault reports whether any active route or exit backend covers IPv4 or
// IPv6 default routes.
func (t *RouteTable) HasDefault() (v4, v6 bool) {
	if t == nil {
		return false, false
	}
	return t.hasDefaultV4, t.hasDefaultV6
}

// buildRouteTable constructs a fresh immutable RouteTable from the current
// backend snapshots, network priority order, exit choice, and Same Computer
// multi-path overlay.
func buildRouteTable(
	refs []*BackendRef,
	priority []string,
	exitID string,
	computers []ComputerTarget,
	cursors map[string]*atomic.Uint64,
	addresses Addresses,
) *RouteTable {
	rankOf := func(id string) int {
		for i, p := range priority {
			if p == id {
				return i
			}
		}
		return len(priority)
	}

	// Sort backends in deterministic priority order: rank ascending, then ID.
	ordered := slices.Clone(refs)
	slices.SortFunc(ordered, func(a, b *BackendRef) int {
		if c := cmp.Compare(rankOf(a.ID), rankOf(b.ID)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	t := &RouteTable{
		addresses: addresses,
		hosts:     map[netip.Addr]HostTarget{},
		byID:      make(map[string]*BackendRef, len(ordered)),
	}

	// Track claims for conflict detection.
	hostClaims := map[netip.Addr][]string{}
	cidrClaims := map[netip.Prefix][]string{}
	var osNonDefault []netip.Prefix

	for _, b := range ordered {
		t.byID[b.ID] = b
		if addresses.Contains(b.SelfV4) || addresses.Contains(b.SelfV6) {
			t.addressConflict = true
		}
		if b.ID == exitID && !b.Spec.ReceiveOnly {
			t.exit = b
		}
		if b.Spec.ReceiveOnly {
			continue
		}
		rank := rankOf(b.ID)

		// Tier-1: exact remote peer host routes (/32 & /128).
		seenPeer := map[netip.Addr]bool{}
		for _, peer := range b.Spec.Peers {
			ip := peer.Unmap()
			if !ip.IsValid() || ip == b.SelfV4 || ip == b.SelfV6 || seenPeer[ip] {
				continue
			}
			seenPeer[ip] = true
			if _, exists := t.hosts[ip]; !exists {
				t.hosts[ip] = HostTarget{Backend: b}
			}
			hostClaims[ip] = append(hostClaims[ip], b.ID)
		}

		// Tier-2: CIDR routes.
		for _, p := range b.Routes {
			if !p.IsValid() {
				continue
			}
			pm := p.Masked()
			if pm.Bits() == 0 {
				if pm.Addr().Is4() {
					t.hasDefaultV4 = true
				} else {
					t.hasDefaultV6 = true
				}
				// Default routes go to Tier-3 exit rather than shadowing specific CIDRs.
				if t.exit == nil {
					t.exit = b
				}
				continue
			}
			own := isOwnMeshPrefix(pm, b.Addrs)
			if !own && pm.Bits() > 1 && (pm.Overlaps(addresses.IPv4) || pm.Overlaps(addresses.IPv6) || pm.Contains(addresses.DNS)) {
				t.addressConflict = true
			}
			t.prefixes = append(t.prefixes, CIDRTarget{
				Prefix:  pm,
				Backend: b,
				Own:     own,
				Rank:    rank,
			})
			osNonDefault = append(osNonDefault, pm)
			// Shared non-mesh subnets (proxy_network / Tailscale PrimaryRoutes)
			// claimed by multiple networks are real route conflicts; shared base
			// mesh subnets (e.g. two 10.x.x.0/24 networks or two 100.64.0.0/10
			// tailnets) merge cleanly via Tier-1 peer IPs without false alarms.
			if !own {
				if !slices.Contains(cidrClaims[pm], b.ID) {
					cidrClaims[pm] = append(cidrClaims[pm], b.ID)
				}
			}
		}
	}

	// Sort Tier-2 prefixes: longest prefix first, own mesh ahead of foreign,
	// then NetworkPriority rank, then ID.
	slices.SortStableFunc(t.prefixes, func(a, b CIDRTarget) int {
		if c := cmp.Compare(b.Prefix.Bits(), a.Prefix.Bits()); c != 0 {
			return c
		}
		if a.Own != b.Own {
			if a.Own {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.Rank, b.Rank); c != 0 {
			return c
		}
		return cmp.Compare(a.Backend.ID, b.Backend.ID)
	})

	// Record exact peer IP conflicts and shared non-mesh CIDR conflicts.
	var hostKeys []netip.Addr
	for ip, ids := range hostClaims {
		if len(ids) > 1 {
			hostKeys = append(hostKeys, ip)
		}
	}
	slices.SortFunc(hostKeys, netip.Addr.Compare)
	for _, ip := range hostKeys {
		ids := hostClaims[ip]
		t.conflicts = append(t.conflicts, Conflict{
			Target:   ip.String(),
			Winner:   ids[0],
			Shadowed: slices.Clone(ids[1:]),
		})
	}
	var cidrKeys []netip.Prefix
	for pfx, ids := range cidrClaims {
		if len(ids) > 1 {
			cidrKeys = append(cidrKeys, pfx)
		}
	}
	slices.SortFunc(cidrKeys, comparePrefix)
	for _, pfx := range cidrKeys {
		ids := cidrClaims[pfx]
		t.conflicts = append(t.conflicts, Conflict{
			Target:   pfx.String(),
			Winner:   ids[0],
			Shadowed: slices.Clone(ids[1:]),
		})
	}

	// Build Same Computer weighted path overlay before finalizing OS routes so
	// downed paths of a recognized multi-network computer keep an exact /32 or
	// /128 host route into the Fusion TUN and fail over automatically.
	if len(computers) > 0 {
		t.sameHost = make(map[netip.Addr]*ComputerPaths)
		for _, ct := range computers {
			var working []SamePath
			var cumul []float64
			var total float64
			for _, sp := range ct.Paths {
				if sp.Weight <= 0 || !sp.Dst.IsValid() || addresses.Contains(sp.Dst.Unmap()) {
					continue
				}
				b := t.byID[sp.Network]
				if b == nil || b.Spec.ReceiveOnly {
					continue
				}
				working = append(working, sp)
				total += sp.Weight
				cumul = append(cumul, total)
			}
			if len(working) == 0 {
				continue
			}
			cur := cursors[ct.ID]
			if cur == nil {
				cur = &atomic.Uint64{}
				cursors[ct.ID] = cur
			}
			cp := &ComputerPaths{
				ID:     ct.ID,
				Paths:  working,
				Cumul:  cumul,
				Total:  total,
				cursor: cur,
			}
			// Bind ALL known addresses of this computer (including downed paths)
			// so dialing a downed path automatically fails over to working paths!
			for _, sp := range ct.Paths {
				if sp.Dst.IsValid() {
					t.sameHost[sp.Dst.Unmap()] = cp
				}
			}
		}
	}

	// Deduplicate OS routes and ensure every Tier-1 remote peer IP and every
	// Same Computer address with an active failover path is covered by at least
	// one OS route.
	osNonDefault = normalizePrefixes(osNonDefault)
	var extraPeers []netip.Prefix
	addHostRoute := func(ip netip.Addr) {
		if addresses.Contains(ip) {
			t.addressConflict = true
			return
		}
		if !ip.IsValid() {
			return
		}
		for _, r := range osNonDefault {
			if r.Contains(ip) {
				return
			}
		}
		extraPeers = append(extraPeers, netip.PrefixFrom(ip, ip.BitLen()))
	}
	for ip := range t.hosts {
		addHostRoute(ip)
	}
	for ip := range t.sameHost {
		addHostRoute(ip)
	}
	t.osRoutes = normalizePrefixes(append(osNonDefault, extraPeers...))
	if t.hasDefaultV4 {
		t.osRoutes = append(t.osRoutes, netip.MustParsePrefix("0.0.0.0/0"))
	}
	if t.hasDefaultV6 {
		t.osRoutes = append(t.osRoutes, netip.MustParsePrefix("::/0"))
	}
	t.osRoutes = normalizePrefixes(t.osRoutes)

	return t
}

// isOwnMeshPrefix reports whether pfx is a backend's own mesh address subnet
// (including Tailscale's shared 100.64.0.0/10 and fd7a:115c:a1e0::/48 ranges).
func isOwnMeshPrefix(pfx netip.Prefix, addrs []netip.Prefix) bool {
	if pfx == tsRangeV4 || pfx == tsRangeV6 {
		return true
	}
	for _, a := range addrs {
		if a.Masked() == pfx {
			return true
		}
	}
	return false
}

func comparePrefix(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return cmp.Compare(a.Bits(), b.Bits())
}

func normalizePrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	out := make([]netip.Prefix, 0, len(in))
	for _, p := range in {
		if p.IsValid() {
			out = append(out, p.Masked())
		}
	}
	slices.SortFunc(out, comparePrefix)
	return slices.Compact(out)
}
