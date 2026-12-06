//go:build linux

// Package vpnmux is the dispatcher behind Android's one VPN interface
// (doc/en-us/android.md, "One VPN, two engines"): it reads the interface's
// packets and sends each to the network whose range holds its destination,
// writes the networks' packets back to the interface, and answers DNS
// queries to MyGo DNS's address through the in-process resolver.
//
// Networks attach one end of a packet socket each (one IP packet per
// message). The interface's configuration (addresses, routes, DNS) follows
// the attached networks; OnChange asks the VPN module to rebuild it.
package vpnmux

import (
	"cmp"
	"context"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Config is the VPN interface the attached networks need.
type Config struct {
	// Addresses are the networks' host addresses (/32 IPv4, /128 IPv6) so the
	// interface never installs overlapping connected routes in table main.
	Addresses []netip.Prefix
	// Routes are the ranges sent into the VPN.
	Routes []netip.Prefix
	// DNS is the resolver's address (invalid: the system's DNS stays).
	DNS netip.Addr
	// Search are the networks' DNS suffixes.
	Search []string
}

// Equal reports whether two configurations build the same interface.
func (c Config) Equal(o Config) bool {
	return slices.Equal(c.Addresses, o.Addresses) && slices.Equal(c.Routes, o.Routes) && c.DNS == o.DNS && slices.Equal(c.Search, o.Search)
}

// Empty reports whether no network needs the interface.
func (c Config) Empty() bool { return len(c.Addresses) == 0 }

// Counters are the dispatcher's packet counts.
type Counters struct {
	In, Out, DNS, Dropped uint64
}

type selfPair struct {
	v4, v6 netip.Addr
}

// network is one attached or sleeping network.
type network struct {
	id        string
	f         *os.File
	addrs     []netip.Prefix
	routes    []netip.Prefix
	sleeping  bool
	waking    bool // attached from standby; outgoing packets queue until Ready
	wokeAt    time.Time
	pending   [][]byte
	lastWake  time.Time
	lastAct   atomic.Int64
	self      atomic.Pointer[selfPair]
	nat       *natTable
	flows     *flowTracker
	natLogged atomic.Bool
}

const (
	maxPendingPackets = 32
	wakeCooldown      = 3 * time.Second
	dnsWakeTimeout    = 6 * time.Second
	dnsSettleWindow   = 4 * time.Second
	wakeSettleWindow  = 5 * time.Second
)

// route is one routing entry.
type route struct {
	p   netip.Prefix
	to  *network
	own bool // true when p equals one of to's own address subnets
}

// Mux is the dispatcher. Safe for concurrent use.
type Mux struct {
	logf func(string, ...any)

	mu          sync.Mutex
	vpn         *os.File
	nets        map[string]*network
	zones       map[string][]string
	dnsUpdates  chan struct{}
	dnsReady    map[string]bool
	table       []route
	dnsTo       string // MyGo DNS's server ("ip:port"), "" when it is off
	search      []string
	dnsOff      bool
	fallbackDNS func() []netip.AddrPort
	onChange    func(Config)
	onWake      func(id, reason, target string)
	last        Config

	in, out, dns, dropped atomic.Uint64
}

// New makes a dispatcher with no interface and no networks.
func New(logf func(string, ...any)) *Mux {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Mux{
		logf:     logf,
		nets:     map[string]*network{},
		zones:    map[string][]string{},
		dnsReady: map[string]bool{},
	}
}

// OnChange sets the function told about each new interface configuration
// (outside the lock).
func (m *Mux) OnChange(f func(Config)) {
	m.mu.Lock()
	m.onChange = f
	m.mu.Unlock()
}

// OnWake registers a callback invoked (outside the lock) when outbound
// traffic or a matching DNS lookup requires waking a sleeping network.
// Notes: callbacks must not block because packet wakes invoke OnWake on the
// VPN read loop.
func (m *Mux) OnWake(f func(id, reason, target string)) {
	m.mu.Lock()
	m.onWake = f
	m.mu.Unlock()
}

// SetFallbackDNS sets the upstream server source used when every network is
// sleeping and MyGo DNS's local resolver is stopped.
func (m *Mux) SetFallbackDNS(fn func() []netip.AddrPort) {
	m.mu.Lock()
	m.fallbackDNS = fn
	m.mu.Unlock()
}

// SetDNSOff records whether the user explicitly disabled MyGo DNS, so
// sleeping zones alone will not keep the VPN interface DNS enabled.
func (m *Mux) SetDNSOff(off bool) {
	m.mu.Lock()
	if m.dnsOff == off {
		m.mu.Unlock()
		return
	}
	m.dnsOff = off
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// SetZones records the DNS suffixes owned by network id so queries matching
// those zones keep routing through the VPN and wake the network from standby.
func (m *Mux) SetZones(id string, zones []string) {
	norm := normalizeStrings(zones)
	m.mu.Lock()
	if len(norm) == 0 {
		delete(m.zones, id)
	} else {
		m.zones[id] = norm
	}
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// Counters returns the packet counts so far.
func (m *Mux) Counters() Counters {
	return Counters{In: m.in.Load(), Out: m.out.Load(), DNS: m.dns.Load(), Dropped: m.dropped.Load()}
}

// Attach takes over fd, a network's end of its packet socket, and starts
// copying its packets to the interface.
// Side effects: an earlier socket of the same network is closed; if the
// network was sleeping, its saved ranges and queued wake packets remain until Ready.
func (m *Mux) Attach(id string, fd int) {
	_ = syscall.SetNonblock(fd, true) // pollable: Close ends a pending Read
	f := os.NewFile(uintptr(fd), "net-"+id)
	now := time.Now()
	nowNS := now.UnixNano()
	m.mu.Lock()
	old := m.nets[id]
	var oldF *os.File
	var n *network
	if old != nil && old.sleeping {
		oldF = old.f
		old.f = f
		old.sleeping = false
		old.waking = true
		old.wokeAt = now
		if old.nat == nil {
			old.nat = newNATTable()
		} else {
			old.nat.Clear()
		}
		if old.flows == nil {
			old.flows = newFlowTracker()
		} else {
			old.flows.Clear()
		}
		old.natLogged.Store(false)
		n = old
	} else {
		if old != nil {
			oldF = old.f
		}
		n = &network{id: id, f: f, nat: newNATTable(), flows: newFlowTracker()}
		m.nets[id] = n
	}
	n.lastAct.Store(nowNS)
	m.rebuildLocked()
	fchg, c := m.changedLocked()
	m.mu.Unlock()
	if oldF != nil {
		oldF.Close()
	}
	if fchg != nil {
		fchg(c)
	}
	go m.fromNetwork(n, f)
}

// Sleep puts network id into on-demand standby by closing its engine socket
// while keeping its addresses, routes, and DNS zones intact on the VPN interface.
func (m *Mux) Sleep(id string) {
	m.mu.Lock()
	n := m.nets[id]
	if n == nil || n.sleeping {
		m.mu.Unlock()
		return
	}
	oldF := n.f
	n.f = nil
	n.sleeping = true
	n.waking = false
	n.wokeAt = time.Time{}
	n.lastWake = time.Time{}
	n.pending = nil
	n.nat.Clear()
	n.flows.Clear()
	n.natLogged.Store(false)
	delete(m.dnsReady, id)
	m.broadcastDNSUpdateLocked()
	f, c := m.changedLocked()
	m.mu.Unlock()
	if oldF != nil {
		oldF.Close()
	}
	if f != nil {
		f(c)
	}
}

// Ready marks a woken network ready for outbound traffic and flushes any
// queued wake packets into its socket.
func (m *Mux) Ready(id string) {
	m.mu.Lock()
	n := m.nets[id]
	if n == nil || n.sleeping || n.f == nil || !n.waking {
		m.mu.Unlock()
		return
	}
	n.waking = false
	pend := n.pending
	n.pending = nil
	f := n.f
	addrs := slices.Clone(n.addrs)
	routes := slices.Clone(n.routes)
	sp := n.self.Load()
	now := time.Now()
	n.lastAct.Store(now.UnixNano())
	m.mu.Unlock()
	var selfV4, selfV6 netip.Addr
	if sp != nil {
		selfV4, selfV6 = sp.v4, sp.v6
	}
	for _, pkt := range pend {
		if fk, active, teardown := classifyOutbound(pkt, addrs, routes); active {
			n.flows.RecordOutbound(fk, now)
		} else if teardown {
			n.flows.Delete(fk)
		}
		if rw, orig, rep := n.nat.Outbound(pkt, selfV4, selfV6, now); rw && n.natLogged.CompareAndSwap(false, true) {
			m.logf("vpnmux: NAT source IP %s -> %s for network %s", orig, rep, id)
		}
		if err := writePacketNonBlock(f, pkt); err != nil {
			m.dropped.Add(1)
		} else {
			m.out.Add(1)
		}
	}
}

// NotifyDNSReady marks network id ready in MyGo DNS and unblocks any
// waiting lookups once the DNS forwarder target is active.
func (m *Mux) NotifyDNSReady(id string) {
	m.mu.Lock()
	m.dnsReady[id] = true
	if m.dnsTo != "" {
		m.broadcastDNSUpdateLocked()
	}
	m.mu.Unlock()
}

// Sleeping reports whether network id is currently in on-demand standby.
func (m *Mux) Sleeping(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.nets[id]
	return n != nil && n.sleeping
}

// Waking reports whether network id has re-attached from standby and is
// waiting for its engine and mesh routes to settle before flushing packets.
func (m *Mux) Waking(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.nets[id]
	return n != nil && n.waking
}

// HasRoutes reports whether network id currently has attached or saved ranges.
func (m *Mux) HasRoutes(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.nets[id]
	return n != nil && (len(n.addrs) > 0 || len(n.routes) > 0)
}

// LastActivity returns the most recent time non-background traffic passed for id.
func (m *Mux) LastActivity(id string) time.Time {
	m.mu.Lock()
	n := m.nets[id]
	m.mu.Unlock()
	if n == nil {
		return time.Time{}
	}
	ns := n.lastAct.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// SetRanges sets a network's own addresses and routed ranges.
// Notes: while a woken network is settling, previously saved routes are
// preserved as a union so partial OSPF/peer snapshots never drop proxied
// subnets or rebuild the VPN mid-wake.
func (m *Mux) SetRanges(id string, addrs, routes []netip.Prefix) {
	normAddrs := sortPrefixes(addrs)
	normRoutes := sortPrefixes(routes)
	now := time.Now()
	m.mu.Lock()
	n := m.nets[id]
	if n == nil {
		m.mu.Unlock()
		return
	}
	settling := n.waking || (!n.wokeAt.IsZero() && now.Sub(n.wokeAt) < wakeSettleWindow)
	if settling {
		if len(normAddrs) == 0 {
			normAddrs = n.addrs
		}
		if len(n.routes) > 0 {
			combined := make([]netip.Prefix, 0, len(n.routes)+len(normRoutes))
			combined = append(combined, n.routes...)
			combined = append(combined, normRoutes...)
			normRoutes = sortPrefixes(combined)
		}
	}
	if slices.Equal(n.addrs, normAddrs) && slices.Equal(n.routes, normRoutes) {
		m.mu.Unlock()
		return
	}
	oldV4, oldV6 := selfAddrs(n.addrs)
	newV4, newV6 := selfAddrs(normAddrs)
	n.addrs, n.routes = normAddrs, normRoutes
	n.self.Store(&selfPair{v4: newV4, v6: newV6})
	if oldV4 != newV4 || oldV6 != newV6 {
		n.nat.Clear()
		n.natLogged.Store(false)
	}
	m.rebuildLocked()
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// Detach closes a network's socket and withdraws its ranges and DNS zones.
func (m *Mux) Detach(id string) {
	m.mu.Lock()
	n := m.nets[id]
	delete(m.nets, id)
	delete(m.zones, id)
	delete(m.dnsReady, id)
	m.broadcastDNSUpdateLocked()
	var oldF *os.File
	if n != nil {
		oldF = n.f
		n.f = nil
		n.pending = nil
		n.nat.Clear()
		n.flows.Clear()
	}
	m.rebuildLocked()
	f, c := m.changedLocked()
	m.mu.Unlock()
	if oldF != nil {
		oldF.Close()
	}
	if f != nil {
		f(c)
	}
}

// SetDNS points the interface's DNS at MyGo DNS's server (server is its
// "ip:port"; "" turns the VPN's active DNS forwarder off) with the networks' suffixes.
func (m *Mux) SetDNS(server string, search []string) {
	m.mu.Lock()
	m.dnsTo, m.search = server, normalizeStrings(search)
	if server != "" {
		m.broadcastDNSUpdateLocked()
	}
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// Config is the interface the attached networks need now.
func (m *Mux) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.configLocked()
}

func (m *Mux) configLocked() Config {
	var c Config
	ids := make([]string, 0, len(m.nets))
	for id := range m.nets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		n := m.nets[id]
		for _, a := range n.addrs {
			if hp := hostPrefix(a); hp.IsValid() {
				c.Addresses = append(c.Addresses, hp)
			}
		}
		c.Routes = append(c.Routes, n.routes...)
	}
	c.Addresses = sortPrefixes(c.Addresses)
	c.Routes = sortPrefixes(c.Routes)
	keepDNS := m.dnsTo != "" || (!m.dnsOff && m.hasZonesLocked())
	if len(c.Addresses) > 0 && keepDNS {
		c.DNS = DNSAddr
		c.Routes = sortPrefixes(append(c.Routes, netip.PrefixFrom(DNSAddr, 32)))
		var search []string
		for _, s := range m.search {
			if !isReverseZone(s) {
				search = append(search, s)
			}
		}
		for _, id := range ids {
			for _, z := range m.zones[id] {
				if isReverseZone(z) {
					continue
				}
				search = append(search, z)
				if _, after, ok := strings.Cut(z, "."); ok && after == "mygo.internal" {
					search = append(search, "mygo.internal")
				}
			}
		}
		c.Search = normalizeStrings(search)
	}
	return c
}

// hostPrefix narrows a network address to /32 (IPv4) or /128 (IPv6) so
// VpnService.addAddress never creates overlapping connected subnet routes in table main.
func hostPrefix(p netip.Prefix) netip.Prefix {
	a := p.Addr().Unmap()
	if !a.IsValid() {
		return netip.Prefix{}
	}
	if a.Is4() {
		return netip.PrefixFrom(a, 32)
	}
	return netip.PrefixFrom(a, 128)
}

func isReverseZone(z string) bool {
	z = strings.Trim(strings.ToLower(strings.TrimSpace(z)), ".")
	return z == "in-addr.arpa" || strings.HasSuffix(z, ".in-addr.arpa") ||
		z == "ip6.arpa" || strings.HasSuffix(z, ".ip6.arpa")
}

func (m *Mux) hasZonesLocked() bool {
	for id, zs := range m.zones {
		if m.nets[id] != nil && len(zs) > 0 {
			return true
		}
	}
	return false
}

func (m *Mux) broadcastDNSUpdateLocked() {
	if m.dnsUpdates != nil {
		close(m.dnsUpdates)
		m.dnsUpdates = nil
	}
}

func (m *Mux) dnsUpdateChLocked() <-chan struct{} {
	if m.dnsUpdates == nil {
		m.dnsUpdates = make(chan struct{})
	}
	return m.dnsUpdates
}

func sortPrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return cmp.Compare(a.Bits(), b.Bits())
	})
	return slices.Compact(out)
}

func normalizeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.Trim(strings.ToLower(strings.TrimSpace(s)), "."); s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// changedLocked returns the change function and the new configuration
// when it differs from the last one reported.
func (m *Mux) changedLocked() (func(Config), Config) {
	c := m.configLocked()
	if c.Equal(m.last) {
		return nil, c
	}
	m.last = c
	return m.onChange, c
}

// rebuildLocked rebuilds the routing table deterministically: longest prefix
// first, then a network's own address subnet ahead of foreign/shared routes,
// then lexicographically by network ID.
func (m *Mux) rebuildLocked() {
	m.table = m.table[:0]
	ids := make([]string, 0, len(m.nets))
	for id := range m.nets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		n := m.nets[id]
		for _, p := range n.routes {
			pm := p.Masked()
			own := false
			for _, a := range n.addrs {
				if a.Masked() == pm {
					own = true
					break
				}
			}
			m.table = append(m.table, route{p: pm, to: n, own: own})
		}
	}
	slices.SortStableFunc(m.table, func(a, b route) int {
		if c := b.p.Bits() - a.p.Bits(); c != 0 {
			return c
		}
		if a.own != b.own {
			if a.own {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.to.id, b.to.id)
	})
}

// lookup finds the network for a destination.
func (m *Mux) lookup(dst netip.Addr) *network {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.table {
		if r.p.Contains(dst) {
			return r.to
		}
	}
	return nil
}

// SetVPN takes over fd, a new interface from the VPN module, and starts
// reading it; the previous interface is closed after the switch, so no
// packet is lost to a gap.
func (m *Mux) SetVPN(fd int) {
	f := os.NewFile(uintptr(fd), "vpn-"+strconv.Itoa(fd))
	m.mu.Lock()
	old := m.vpn
	m.vpn = f
	m.mu.Unlock()
	go m.fromVPN(f)
	if old != nil {
		old.Close()
	}
}

// CloseVPN closes the interface (the networks stay attached).
func (m *Mux) CloseVPN() {
	m.mu.Lock()
	old := m.vpn
	m.vpn = nil
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

// HasVPN reports whether an interface is attached.
func (m *Mux) HasVPN() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.vpn != nil
}

// toVPN writes one packet to the interface.
func (m *Mux) toVPN(p []byte) {
	m.mu.Lock()
	v := m.vpn
	m.mu.Unlock()
	if v == nil {
		m.dropped.Add(1)
		return
	}
	if _, err := v.Write(p); err != nil {
		m.dropped.Add(1)
		return
	}
	m.in.Add(1)
}

// fromNetwork copies a network's packets to the interface until its
// socket closes, restoring NATed destination addresses and recording activity
// only for payload belonging to phone-initiated flows.
func (m *Mux) fromNetwork(n *network, f *os.File) {
	buf := make([]byte, 65536)
	for {
		k, err := f.Read(buf)
		if err != nil {
			return
		}
		pkt := buf[:k]
		now := time.Now()
		if fk, data := classifyInbound(pkt); data && n.flows.MatchInbound(fk, now) {
			n.lastAct.Store(now.UnixNano())
		}
		if sp := n.self.Load(); sp != nil {
			n.nat.Inbound(pkt, sp.v4, sp.v6, now)
		}
		m.toVPN(pkt)
	}
}

// fromVPN reads the interface until it is closed and dispatches each
// packet.
func (m *Mux) fromVPN(f *os.File) {
	buf := make([]byte, 65536)
	for {
		k, err := f.Read(buf)
		if err != nil {
			return
		}
		m.dispatch(buf[:k])
	}
}

// dispatch sends one packet from the interface to its network, queues it and
// wakes the network if sleeping/waking, or handles MyGo DNS queries.
func (m *Mux) dispatch(p []byte) {
	dst, ok := destination(p)
	if !ok {
		m.dropped.Add(1)
		return
	}
	if dst == DNSAddr {
		if q, ok := parseUDP4(p); ok && q.dstPort == 53 {
			m.dns.Add(1)
			go m.answer(q)
			return
		}
		m.dropped.Add(1)
		return
	}
	now := time.Now()
	m.mu.Lock()
	var n *network
	for _, r := range m.table {
		if r.p.Contains(dst) {
			n = r.to
			break
		}
	}
	if n == nil {
		m.mu.Unlock()
		m.dropped.Add(1)
		return
	}
	if n.sleeping {
		if !shouldWakePacket(p, n.addrs, n.routes) {
			m.mu.Unlock()
			m.dropped.Add(1)
			return
		}
		if len(n.pending) < maxPendingPackets {
			n.pending = append(n.pending, slices.Clone(p))
		}
		var wake func(id, reason, target string)
		if now.Sub(n.lastWake) >= wakeCooldown {
			n.lastWake = now
			wake = m.onWake
		}
		id := n.id
		m.mu.Unlock()
		if wake != nil {
			wake(id, "packet", dst.String())
		}
		return
	}
	if n.waking {
		if len(n.pending) < maxPendingPackets {
			n.pending = append(n.pending, slices.Clone(p))
		} else {
			m.dropped.Add(1)
		}
		m.mu.Unlock()
		return
	}
	f := n.f
	addrs := slices.Clone(n.addrs)
	routes := slices.Clone(n.routes)
	sp := n.self.Load()
	id := n.id
	m.mu.Unlock()
	if f == nil {
		m.dropped.Add(1)
		return
	}
	if fk, active, teardown := classifyOutbound(p, addrs, routes); active {
		n.flows.RecordOutbound(fk, now)
		n.lastAct.Store(now.UnixNano())
	} else if teardown {
		n.flows.Delete(fk)
	}
	if sp != nil {
		if rw, orig, rep := n.nat.Outbound(p, sp.v4, sp.v6, now); rw && n.natLogged.CompareAndSwap(false, true) {
			m.logf("vpnmux: NAT source IP %s -> %s for network %s", orig, rep, id)
		}
	}
	if err := writePacketNonBlock(f, p); err != nil {
		m.dropped.Add(1)
		return
	}
	m.out.Add(1)
}

// writePacketNonBlock writes one datagram without blocking the VPN read loop if
// an engine's socketpair buffer is temporarily full.
func writePacketNonBlock(f *os.File, p []byte) error {
	rc, err := f.SyscallConn()
	if err != nil {
		_, err = f.Write(p)
		return err
	}
	var werr error
	if err := rc.Write(func(fd uintptr) bool {
		werr = syscall.Sendto(int(fd), p, syscall.MSG_DONTWAIT, nil)
		return true
	}); err != nil {
		return err
	}
	return werr
}

// answer wakes a sleeping network when q asks for one of its DNS zones,
// relays queries through MyGo DNS when active, retries transient NXDOMAIN/SERVFAIL
// during post-wake mesh convergence so delayed OSPF peers resolve without cached
// negative responses, or forwards directly to the underlying network's DNS servers
// while all networks are sleeping.
func (m *Mux) answer(q udp4) {
	qname, _ := parseDNSQuestion(q.payload)
	start := time.Now()
	type wakeCall struct {
		id, reason, target string
		fn                 func(id, reason, target string)
	}
	var wakes []wakeCall
	var matchedIDs []string
	var waitIDs []string
	var shouldSettle bool
	var wokeAt time.Time

	m.mu.Lock()
	if qname != "" {
		var bestLen int
		var matchID string
		for id, zs := range m.zones {
			for _, z := range zs {
				if matchZone(qname, z) && len(z) > bestLen {
					bestLen, matchID = len(z), id
				}
			}
		}
		if matchID != "" {
			matchedIDs = []string{matchID}
		} else if matchZone(qname, "mygo.internal") {
			// User-defined *.mygo.internal aliases have no per-network suffix match;
			// wake any sleeping network owning a *.mygo.internal zone.
			for id, zs := range m.zones {
				for _, z := range zs {
					if _, after, ok := strings.Cut(z, "."); ok && after == "mygo.internal" {
						matchedIDs = append(matchedIDs, id)
						break
					}
				}
			}
		}
		for _, id := range matchedIDs {
			n := m.nets[id]
			if n == nil {
				continue
			}
			settling := !n.wokeAt.IsZero() && start.Sub(n.wokeAt) < dnsSettleWindow
			if n.sleeping || n.waking {
				waitIDs = append(waitIDs, id)
				shouldSettle = true
				if n.sleeping && start.Sub(n.lastWake) >= wakeCooldown {
					n.lastWake = start
					if m.onWake != nil {
						wakes = append(wakes, wakeCall{id: id, reason: "dns", target: qname, fn: m.onWake})
					}
				}
			} else if !n.sleeping {
				n.lastAct.Store(start.UnixNano())
				if settling {
					shouldSettle = true
				}
			}
			if n.wokeAt.After(wokeAt) {
				wokeAt = n.wokeAt
			}
		}
	}
	m.mu.Unlock()

	for _, w := range wakes {
		w.fn(w.id, w.reason, w.target)
	}
	deadline := start.Add(dnsWakeTimeout)
	if len(waitIDs) > 0 {
		for {
			m.mu.Lock()
			anyAlive := false
			ready := m.dnsTo != ""
			for _, id := range waitIDs {
				if m.nets[id] == nil {
					continue
				}
				anyAlive = true
				if !m.dnsReady[id] {
					ready = false
				}
			}
			var ch <-chan struct{}
			if anyAlive && !ready {
				ch = m.dnsUpdateChLocked()
			}
			m.mu.Unlock()
			if !anyAlive || ready {
				break
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				break
			}
			t := time.NewTimer(rem)
			select {
			case <-ch:
				t.Stop()
			case <-t.C:
			}
		}
	}

	m.mu.Lock()
	to := m.dnsTo
	fallback := m.fallbackDNS
	for _, id := range matchedIDs {
		if n := m.nets[id]; n != nil && n.wokeAt.After(wokeAt) {
			wokeAt = n.wokeAt
		}
	}
	m.mu.Unlock()
	if to != "" {
		reply := exchangeDNSUDP(to, q.payload, dnsWakeTimeout)
		if shouldSettle && (reply == nil || dnsRCode(reply) == 2 || dnsRCode(reply) == 3) {
			base := wokeAt
			if base.IsZero() {
				base = start
			}
			settleDeadline := base.Add(dnsSettleWindow)
			if deadline.Before(settleDeadline) {
				settleDeadline = deadline
			}
			for to != "" && (reply == nil || dnsRCode(reply) == 2 || dnsRCode(reply) == 3) {
				rem := time.Until(settleDeadline)
				if rem <= 0 {
					break
				}
				m.mu.Lock()
				ch := m.dnsUpdateChLocked()
				to = m.dnsTo
				m.mu.Unlock()
				if to == "" {
					break
				}
				t := time.NewTimer(min(rem, 300*time.Millisecond))
				select {
				case <-ch:
					t.Stop()
				case <-t.C:
				}
				reply = exchangeDNSUDP(to, q.payload, dnsWakeTimeout)
			}
		}
		if reply != nil {
			m.toVPN(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, reply))
		}
		return
	}
	if fallback != nil {
		for _, srv := range fallback() {
			if reply := exchangeDNSUDP(srv.String(), q.payload, 3*time.Second); reply != nil {
				m.toVPN(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, reply))
				return
			}
		}
	}
}

// dnsRCode extracts the 4-bit response code from a wire-format DNS reply (-1 if malformed).
func dnsRCode(reply []byte) int {
	if len(reply) < 4 {
		return -1
	}
	return int(reply[3] & 0x0f)
}

func exchangeDNSUDP(addr string, payload []byte, timeout time.Duration) []byte {
	c, err := net.Dial("udp", addr)
	if err != nil {
		return nil
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if _, err := c.Write(payload); err != nil {
		return nil
	}
	buf := make([]byte, 65535-28)
	k, err := c.Read(buf)
	if err != nil {
		return nil
	}
	return buf[:k]
}

// Run keeps nothing of its own: it closes the interface and every
// network's socket when ctx ends.
func (m *Mux) Run(ctx context.Context) {
	<-ctx.Done()
	m.CloseVPN()
	m.mu.Lock()
	nets := m.nets
	m.nets = map[string]*network{}
	m.zones = map[string][]string{}
	m.dnsReady = map[string]bool{}
	m.broadcastDNSUpdateLocked()
	m.table = nil
	m.mu.Unlock()
	for _, n := range nets {
		if n.f != nil {
			n.f.Close()
		}
	}
}
