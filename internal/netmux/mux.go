package netmux

import (
	"context"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPendingPackets = 32
	wakeCooldown      = 3 * time.Second
	dnsWakeTimeout    = 6 * time.Second
	dnsSettleWindow   = 4 * time.Second
	wakeSettleWindow  = 5 * time.Second
)

// backend holds the mutable control-plane state of one attached or sleeping
// network inside Mux. Hot-path readers never touch this struct under Mux.mu;
// instead they read immutable BackendRef snapshots from Mux.table.
type backend struct {
	id         string
	spec       BackendSpec
	link       PacketLink
	attachment uint64
	state      backendState
	wokeAt     time.Time
	pending    [][]byte
	lastWake   time.Time
	lastAct    atomic.Int64
	nat        *natTable
	flows      *flowTracker
	natLogged  atomic.Bool
}

// Mux is EasyTier-MyGo's unified Fusion Mode network multiplexer.
// Safe for concurrent use; packet dispatch and route lookups read an immutable
// RouteTable through atomic.Pointer with zero global locks.
type Mux struct {
	logf          func(string, ...any)
	trackActivity bool // true on Android for standby idle detection

	// table is the lock-free hot-path routing snapshot.
	table atomic.Pointer[RouteTable]
	// ingress is the host-side L3 PacketLink (Android VpnService, Desktop TUN, or Mode B UserspaceStack).
	ingress atomic.Pointer[PacketLink]
	// localStack is an optional Mode A UserspaceStack tapped alongside tun0 so
	// port 25880 (samehost) and local helper dials work even when the app UID is
	// excluded from Android's VpnService.
	localStack atomic.Pointer[UserspaceStack]
	scoped     scopedStacks

	mu             sync.Mutex
	nextAttachment uint64 // monotonic even when a backend ID is removed and reused
	backends       map[string]*backend
	priority       []string
	exitID         string
	computers      []ComputerTarget
	activity       atomic.Pointer[computerIndex]
	activityWake   atomic.Pointer[func()]
	cursors        map[string]*atomic.Uint64
	zones          map[string][]string
	dnsUpdates     chan struct{}
	dnsReady       map[string]bool
	dnsTo          string
	search         []string
	dnsOff         bool
	fallbackDNS    func() []netip.AddrPort
	onChange       func(Config)
	onWake         func(id, reason, target string)
	lastCfg        Config
	addresses      Addresses

	in, out, dns, dropped atomic.Uint64
}

// Options configures a Mux instance.
type Options struct {
	// TrackActivity enables per-flow activity tracking for on-demand standby
	// (Android). Desktop leaves this false for minimal hot-path overhead.
	TrackActivity bool
	Logf          func(string, ...any)
}

// New creates a new Fusion Mode multiplexer with an empty routing table.
func New(opts Options) *Mux {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	m := &Mux{
		logf:          opts.Logf,
		trackActivity: opts.TrackActivity,
		backends:      map[string]*backend{},
		cursors:       map[string]*atomic.Uint64{},
		zones:         map[string][]string{},
		dnsReady:      map[string]bool{},
	}
	m.addresses = DefaultAddresses()
	m.table.Store(&RouteTable{addresses: m.addresses})
	return m
}

// Table returns the current immutable RouteTable snapshot without locking.
func (m *Mux) Table() *RouteTable {
	return m.table.Load()
}

// Counters returns the aggregate L3 packet counters.
func (m *Mux) Counters() Counters {
	return Counters{
		In:      m.in.Load(),
		Out:     m.out.Load(),
		DNS:     m.dns.Load(),
		Dropped: m.dropped.Load(),
	}
}

// Conflicts returns all active exact-IP and shared-CIDR conflicts.
func (m *Mux) Conflicts() []Conflict {
	return m.table.Load().Conflicts()
}

// OnChange registers a callback invoked (outside m.mu) whenever the required
// L3 interface Config changes.
func (m *Mux) OnChange(fn func(Config)) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

// OnWake registers a callback invoked (outside m.mu) when an outbound packet
// or matching DNS query requires waking a sleeping network.
func (m *Mux) OnWake(fn func(id, reason, target string)) {
	m.mu.Lock()
	m.onWake = fn
	m.mu.Unlock()
}

// SetFallbackDNS sets the upstream server source used when every network is
// sleeping and MyGo DNS's local server is stopped.
func (m *Mux) SetFallbackDNS(fn func() []netip.AddrPort) {
	m.mu.Lock()
	m.fallbackDNS = fn
	m.mu.Unlock()
}

// SetPriority sets the network priority list used to resolve IP and CIDR
// conflicts (highest priority first).
// Side effects: rebuilds and atomically publishes RouteTable.
func (m *Mux) SetPriority(order []string) {
	m.mu.Lock()
	if slices.Equal(m.priority, order) {
		m.mu.Unlock()
		return
	}
	m.priority = slices.Clone(order)
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// SetExit selects which network acts as the Tier-3 default exit backend
// ("" disables exit routing).
// Side effects: rebuilds and atomically publishes RouteTable.
func (m *Mux) SetExit(networkID string) {
	m.mu.Lock()
	if m.exitID == networkID {
		m.mu.Unlock()
		return
	}
	m.exitID = networkID
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// computerIndex limits activity storage to verified, eligible destinations.
type computerIndex struct {
	byID  map[string]*computerClock
	paths map[computerPath]*computerClock
}

// computerPath disambiguates overlapping addresses on different networks.
type computerPath struct {
	network string
	addr    netip.Addr
}

// computerClock records only observed application traffic for one identity.
type computerClock struct {
	last    atomic.Int64
	pending atomic.Bool
}

// indexComputersLocked retains clocks across path transitions for the same device.
func (m *Mux) indexComputersLocked() {
	old := m.activity.Load()
	if len(m.computers) == 0 {
		m.activity.Store(nil)
		return
	}
	next := &computerIndex{byID: map[string]*computerClock{}, paths: map[computerPath]*computerClock{}}
	for _, t := range m.computers {
		var clock *computerClock
		if old != nil {
			clock = old.byID[t.ID]
		}
		if clock == nil {
			clock = &computerClock{}
		}
		next.byID[t.ID] = clock
		for _, p := range t.Paths {
			if p.Weight <= 0 || !p.Dst.IsValid() {
				continue
			}
			key := computerPath{p.Network, p.Dst.Unmap()}
			if prev, exists := next.paths[key]; exists && prev != clock {
				next.paths[key] = nil
			} else {
				next.paths[key] = clock
			}
		}
	}
	m.activity.Store(next)
}

// OnComputerActivity installs a coalesced demand signal for the recognition loop.
func (m *Mux) OnComputerActivity(fn func()) {
	if fn == nil {
		m.activityWake.Store(nil)
		return
	}
	m.activityWake.Store(&fn)
}

// ComputerActivity returns zero until actual traffic reaches a verified device.
func (m *Mux) ComputerActivity(id string) time.Time {
	if idx := m.activity.Load(); idx != nil {
		if c := idx.byID[id]; c != nil {
			if ns := c.last.Load(); ns != 0 {
				return time.Unix(0, ns)
			}
		}
	}
	return time.Time{}
}

// AcknowledgeComputer rearms the edge signal on probe admission. Traffic
// racing with admission remains visible to the next scheduling decision.
func (m *Mux) AcknowledgeComputer(id string, through time.Time) {
	if idx := m.activity.Load(); idx != nil {
		if c := idx.byID[id]; c != nil && c.last.Load() <= through.UnixNano() {
			c.pending.Store(false)
		}
	}
}

// recordComputer coalesces notifications while preserving the latest timestamp.
func (m *Mux) recordComputer(id string, remote netip.Addr) {
	idx := m.activity.Load()
	if idx == nil {
		return
	}
	c := idx.paths[computerPath{id, remote.Unmap()}]
	if c == nil {
		return
	}
	m.touchComputer(c)
}

// touchComputer updates the captured identity even if a path changes concurrently.
func (m *Mux) touchComputer(c *computerClock) {
	now := time.Now().UnixNano()
	for old := c.last.Load(); old < now; old = c.last.Load() {
		if c.last.CompareAndSwap(old, now) {
			break
		}
	}
	if fn := m.activityWake.Load(); fn != nil && !c.pending.Load() && !c.pending.Swap(true) {
		(*fn)()
	}
}

// computerAt accepts only the active transport that owns this path. Rebuilding
// a route snapshot preserves live connections but replacing a backend does not.
func (b *BackendRef) computerAt(ip netip.Addr) *computerClock {
	if b == nil || b.mux == nil || !ip.IsValid() {
		return nil
	}
	idx := b.mux.activity.Load()
	if idx == nil {
		return nil
	}
	cur := b.mux.Table().Backend(b.ID)
	if cur == nil || cur.State != stateActive || cur.Spec.ReceiveOnly || cur.nat != b.nat || cur.attachment != b.attachment || cur.Spec.SOCKS5 != b.Spec.SOCKS5 || cur.SelfV4 != b.SelfV4 || cur.SelfV6 != b.SelfV6 {
		return nil
	}
	return idx.paths[computerPath{b.ID, ip.Unmap()}]
}

// computerConn observes payloads after the SOCKS handshake or an injected dial.
type computerConn struct {
	net.Conn
	backend *BackendRef
	remote  netip.Addr
	clock   *computerClock
	udp     bool
	sent    atomic.Bool
}

// transferred prevents a long-lived stream from funding a replacement identity.
func (c *computerConn) transferred(n int, outbound bool) {
	if n <= 0 || c.backend.computerAt(c.remote) != c.clock {
		return
	}
	if c.udp {
		if outbound {
			c.sent.Store(true)
		} else if !c.sent.Load() {
			return
		}
	}
	c.backend.mux.touchComputer(c.clock)
}

// Read counts delivered application bytes.
func (c *computerConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.transferred(n, false)
	return n, err
}

// Write counts accepted application bytes.
func (c *computerConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.transferred(n, true)
	return n, err
}

// CloseWrite preserves the relay's TCP half-close behavior.
func (c *computerConn) CloseWrite() error {
	if h, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return nil
}

// stableWeight quantizes positive weights to about five significant bits and
// retains the last published bucket inside a five percent hysteresis band.
func stableWeight(old, w float64) float64 {
	if w <= 0 || math.IsNaN(w) || math.IsInf(w, 0) {
		return 0
	}
	if old > 0 && math.Abs(w-old) <= old*0.05 {
		return old
	}
	f, e := math.Frexp(w)
	q := math.Ldexp(math.Round(f*64), e-6)
	if math.IsInf(q, 0) {
		return w
	}
	return q
}

// SetComputers republishes only selectors for weight changes. Membership
// and reachability changes also recompute host coverage and OS routes.
func (m *Mux) SetComputers(targets []ComputerTarget) {
	m.mu.Lock()
	samePaths, changed := len(targets) == len(m.computers), false
	for i, t := range targets {
		if !samePaths || t.ID != m.computers[i].ID || len(t.Paths) != len(m.computers[i].Paths) {
			samePaths = false
			break
		}
		for j, p := range t.Paths {
			old := m.computers[i].Paths[j]
			w := stableWeight(old.Weight, p.Weight)
			if old.Network != p.Network || old.Dst != p.Dst || (old.Weight > 0) != (w > 0) {
				samePaths = false
				break
			}
			changed = changed || old.Weight != w
		}
	}
	if samePaths && !changed {
		m.mu.Unlock()
		return
	}
	cp := make([]ComputerTarget, len(targets))
	for i, t := range targets {
		cp[i] = ComputerTarget{ID: t.ID, Paths: slices.Clone(t.Paths)}
		for j, p := range cp[i].Paths {
			var prev float64
			if samePaths {
				prev = m.computers[i].Paths[j].Weight
			}
			cp[i].Paths[j].Weight = stableWeight(prev, p.Weight)
		}
	}
	m.computers = cp
	if samePaths {
		next := *m.table.Load()
		next.sameHost = make(map[netip.Addr]*ComputerPaths, len(next.sameHost))
		for _, t := range cp {
			selector := &ComputerPaths{ID: t.ID, cursor: m.cursors[t.ID]}
			for _, p := range t.Paths {
				b := next.byID[p.Network]
				if p.Weight > 0 && p.Dst.IsValid() && b != nil && !b.Spec.ReceiveOnly {
					selector.Paths = append(selector.Paths, p)
					selector.Total += p.Weight
					selector.Cumul = append(selector.Cumul, selector.Total)
				}
			}
			if len(selector.Paths) > 0 {
				for _, p := range t.Paths {
					if p.Dst.IsValid() {
						next.sameHost[p.Dst.Unmap()] = selector
					}
				}
			}
		}
		m.table.Store(&next)
		m.mu.Unlock()
		return
	}
	m.indexComputersLocked()
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// UpsertBackend creates or updates a backend's routing metadata (self IPs,
// peers, routes, SOCKS5/Dial endpoint) without disturbing an attached PacketLink.
// Side effects: rebuilds RouteTable and notifies OnChange if Config changed.
func (m *Mux) UpsertBackend(spec BackendSpec) {
	// Primary address choice follows the caller's preference before sorting.
	if !spec.SelfV4.IsValid() || !spec.SelfV6.IsValid() {
		v4, v6 := selfAddrs(spec.Addrs)
		if !spec.SelfV4.IsValid() {
			spec.SelfV4 = v4
		}
		if !spec.SelfV6.IsValid() {
			spec.SelfV6 = v6
		}
	}
	spec.Addrs = normalizePrefixesPreserveHost(spec.Addrs)
	spec.Peers = normalizeAddrs(spec.Peers)
	spec.Routes = normalizePrefixes(spec.Routes)
	m.mu.Lock()
	b := m.backends[spec.ID]
	if b == nil {
		b = &backend{
			id:    spec.ID,
			state: stateActive,
			nat:   newNATTable(),
			flows: newFlowTracker(),
		}
		b.lastAct.Store(time.Now().UnixNano())
		m.backends[spec.ID] = b
	}
	if sameBackendSpec(b.spec, spec) {
		m.mu.Unlock()
		return
	}
	if b.spec.SelfV4 != spec.SelfV4 || b.spec.SelfV6 != spec.SelfV6 {
		b.nat.Clear()
		b.natLogged.Store(false)
	}
	b.spec = spec
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// sameBackendSpec treats injected dial functions as mutable dependencies.
func sameBackendSpec(a, b BackendSpec) bool {
	return a.Dial == nil && b.Dial == nil && a.ID == b.ID && a.Name == b.Name && a.Engine == b.Engine && a.SelfV4 == b.SelfV4 && a.SelfV6 == b.SelfV6 && a.SOCKS5 == b.SOCKS5 && a.UDPAssoc == b.UDPAssoc && a.ReceiveOnly == b.ReceiveOnly && slices.Equal(a.Addrs, b.Addrs) && slices.Equal(a.Peers, b.Peers) && slices.Equal(a.Routes, b.Routes)
}

// AttachLink binds an L3 PacketLink to backend id and starts copying inbound
// packets from link to the host ingress interface.
// Side effects: closes any earlier link on id; if id was sleeping, keeps saved
// routes and queued wake packets intact until Ready(id) is called.
func (m *Mux) AttachLink(id string, link PacketLink) {
	now := time.Now()
	nowNS := now.UnixNano()
	m.mu.Lock()
	b := m.backends[id]
	var oldLink PacketLink
	if b != nil && b.state == stateSleeping {
		oldLink = b.link
		b.link = link
		b.state = stateWaking
		b.wokeAt = now
		b.nat.Clear()
		b.flows.Clear()
		b.natLogged.Store(false)
	} else {
		if b != nil {
			oldLink = b.link
		} else {
			b = &backend{
				id:    id,
				spec:  BackendSpec{ID: id},
				nat:   newNATTable(),
				flows: newFlowTracker(),
			}
			m.backends[id] = b
		}
		b.link = link
		b.state = stateActive
	}
	m.nextAttachment++
	attachment := m.nextAttachment
	b.attachment = attachment
	b.lastAct.Store(nowNS)
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if oldLink != nil {
		_ = oldLink.Close()
	}
	if fn != nil {
		fn(cfg)
	}
	if link != nil {
		go m.fromBackend(b, link, attachment)
	}
}

// SetRanges updates a backend's addresses and routed prefixes while preserving
// its current peer list (implements supervisor.TunHost).
func (m *Mux) SetRanges(id string, addrs, routes []netip.Prefix) {
	m.mu.Lock()
	var peers []netip.Addr
	if b := m.backends[id]; b != nil {
		peers = b.spec.Peers
	}
	m.mu.Unlock()
	m.SetRangesWithPeers(id, addrs, routes, peers)
}

// SetRangesWithPeers updates a backend's addresses, routed prefixes, and exact
// remote peer host IPs for Tier-1 O(1) same-subnet merging.
// Notes: preserves existing Spec fields (Name, Engine, SOCKS5, Dial) and is
// safe to call while the backend is active or waking.
func (m *Mux) SetRangesWithPeers(id string, addrs, routes []netip.Prefix, peers []netip.Addr) {
	addrs = normalizePrefixesPreserveHost(addrs)
	routes = normalizePrefixes(routes)
	peers = normalizeAddrs(peers)
	v4, v6 := selfAddrs(addrs)

	m.mu.Lock()
	b := m.backends[id]
	if b == nil {
		m.mu.Unlock()
		return
	}
	if slices.Equal(b.spec.Addrs, addrs) && slices.Equal(b.spec.Routes, routes) && slices.Equal(b.spec.Peers, peers) {
		m.mu.Unlock()
		return
	}
	if b.spec.SelfV4 != v4 || b.spec.SelfV6 != v6 {
		b.nat.Clear()
		b.natLogged.Store(false)
	}
	b.spec.Addrs = addrs
	b.spec.Routes = routes
	b.spec.Peers = peers
	b.spec.SelfV4 = v4
	b.spec.SelfV6 = v6
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// Detach closes backend id's link and withdraws its ranges (implements supervisor.TunHost).
func (m *Mux) Detach(id string) { m.RemoveBackend(id) }

// HasRoutes reports whether backend id has at least one virtual address or
// route installed on the interface.
func (m *Mux) HasRoutes(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.backends[id]
	return b != nil && (len(b.spec.Addrs) > 0 || len(b.spec.Routes) > 0)
}

// Waking reports whether backend id is currently waking from standby or within
// its post-wake settle window.
func (m *Mux) Waking(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.backends[id]
	if b == nil {
		return false
	}
	return b.state == stateWaking || (!b.wokeAt.IsZero() && time.Since(b.wokeAt) < wakeSettleWindow)
}

// LastActivity returns the last traffic/DNS activity timestamp recorded for id.
func (m *Mux) LastActivity(id string) time.Time { return m.LastActive(id) }

// HasVPN reports whether a host-side L3 interface is attached.
func (m *Mux) HasVPN() bool { return m.HasIngress() }

// CloseVPN detaches and closes the host-side L3 interface.
func (m *Mux) CloseVPN() { m.CloseIngress() }

// Sleep puts backend id into on-demand standby by closing its PacketLink while
// keeping its saved routes and DNS zones intact on the host VPN interface.
func (m *Mux) Sleep(id string) {
	m.mu.Lock()
	b := m.backends[id]
	if b == nil || b.state == stateSleeping {
		m.mu.Unlock()
		return
	}
	oldLink := b.link
	b.link = nil
	b.attachment = 0
	b.state = stateSleeping
	b.wokeAt = time.Time{}
	b.lastWake = time.Time{}
	b.pending = nil
	b.nat.Clear()
	b.flows.Clear()
	b.natLogged.Store(false)
	delete(m.dnsReady, id)
	m.broadcastDNSUpdateLocked()
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if oldLink != nil {
		_ = oldLink.Close()
	}
	if fn != nil {
		fn(cfg)
	}
}

// DiscardPendingWakes retires payloads and cooldowns from an earlier physical
// link. The next eligible packet can request a wake immediately on the new link.
func (m *Mux) DiscardPendingWakes() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.backends {
		if len(b.pending) > 0 {
			m.dropped.Add(uint64(len(b.pending)))
			b.pending = nil
		}
		b.lastWake = time.Time{}
	}
}

// Ready marks a waking backend ready for outbound packets and flushes any
// packets queued during wake.
func (m *Mux) Ready(id string) {
	m.mu.Lock()
	b := m.backends[id]
	if b == nil || b.state != stateWaking || b.link == nil {
		m.mu.Unlock()
		return
	}
	b.state = stateActive
	pend := b.pending
	b.pending = nil
	link := b.link
	attachment := b.attachment
	addrs := b.spec.Addrs
	routes := b.spec.Routes
	v4, v6 := b.spec.SelfV4, b.spec.SelfV6
	now := time.Now()
	nowNS := now.UnixNano()
	b.lastAct.Store(nowNS)
	m.rebuildLocked()
	m.mu.Unlock()

	for _, pkt := range pend {
		// Never redirect an already queued payload to a different peer sharing the same IP.
		dst, ok := destination(pkt)
		if current := m.table.Load().LookupPacket(dst); !ok || current == nil || current.attachment != attachment {
			m.dropped.Add(1)
			continue
		}
		fk, active, teardown := classifyOutbound(pkt, addrs, routes, m.Addresses())
		if m.trackActivity {
			if active {
				b.flows.RecordOutbound(fk, nowNS)
			} else if teardown {
				b.flows.Delete(fk)
			}
		}
		if rw, orig, rep := b.nat.Outbound(pkt, v4, v6, now); rw && b.natLogged.CompareAndSwap(false, true) {
			m.logf("netmux: NAT source IP %s -> %s for network %s", orig, rep, id)
		}
		if err := link.WritePacket(pkt); err != nil {
			m.dropped.Add(1)
		} else {
			if active && fk.remPort != 53 {
				m.recordComputer(id, fk.remote)
			}
			m.out.Add(1)
		}
	}
}

// RemoveBackend detaches backend id, closes any attached PacketLink, and drops
// its routes and DNS zones.
func (m *Mux) RemoveBackend(id string) {
	m.mu.Lock()
	b := m.backends[id]
	_, zone := m.zones[id]
	_, ready := m.dnsReady[id]
	if b == nil && !zone && !ready {
		m.mu.Unlock()
		return
	}
	delete(m.backends, id)
	delete(m.zones, id)
	delete(m.dnsReady, id)
	m.broadcastDNSUpdateLocked()
	m.rebuildLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if b != nil && b.link != nil {
		_ = b.link.Close()
	}
	if fn != nil {
		fn(cfg)
	}
}

// IsSleeping reports whether backend id is currently in on-demand standby.
func (m *Mux) IsSleeping(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.backends[id]
	return b != nil && b.state == stateSleeping
}

// HasSleeping reports whether at least one backend is currently in standby.
func (m *Mux) HasSleeping() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.backends {
		if b.state == stateSleeping {
			return true
		}
	}
	return false
}

// LastActive returns the last activity timestamp recorded for backend id.
func (m *Mux) LastActive(id string) time.Time {
	m.mu.Lock()
	b := m.backends[id]
	m.mu.Unlock()
	if b == nil {
		return time.Time{}
	}
	if ns := b.lastAct.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// SetIngress binds the host-side L3 PacketLink (Android VpnService or Desktop
// Privileged TUN) and starts reading outbound packets from it.
// Side effects: closes the previous ingress link after the new reader starts.
func (m *Mux) SetIngress(link PacketLink) {
	var ptr *PacketLink
	if link != nil {
		l := link
		ptr = &l
	}
	old := m.ingress.Swap(ptr)
	if link != nil {
		go m.fromIngress(ptr)
	}
	if old != nil && *old != nil {
		_ = (*old).Close()
	}
}

// CloseIngress detaches and closes the host-side L3 PacketLink.
func (m *Mux) CloseIngress() {
	if old := m.ingress.Swap(nil); old != nil && *old != nil {
		_ = (*old).Close()
	}
}

// HasIngress reports whether a host-side L3 PacketLink is currently attached.
func (m *Mux) HasIngress() bool {
	p := m.ingress.Load()
	return p != nil && *p != nil
}

// SetLocalStack binds (or detaches when nil) a local UserspaceStack tapped
// alongside the primary host ingress (Android Mode A). Outbound packets from
// us route into Dispatch, and inbound packets matching us.AcceptsInbound are
// delivered to us instead of the primary ingress.
func (m *Mux) SetLocalStack(us *UserspaceStack) {
	prev := m.localStack.Swap(us)
	if us != nil && prev != us {
		go m.fromLocalStack(us)
	}
}

// LocalStack returns the tapped userspace stack or the primary stack in VPN-free mode.
func (m *Mux) LocalStack() *UserspaceStack {
	if us := m.localStack.Load(); us != nil {
		return us
	}
	if ptr := m.ingress.Load(); ptr != nil {
		us, _ := (*ptr).(*UserspaceStack)
		return us
	}
	return nil
}

// fromLocalStack reads outbound L3 packets produced by a tapped UserspaceStack
// until it is detached or closed.
func (m *Mux) fromLocalStack(us *UserspaceStack) {
	buf := make([]byte, 65536)
	for {
		k, err := us.ReadPacket(buf)
		if err != nil {
			return
		}
		if m.localStack.Load() != us {
			m.dropped.Add(1)
			return
		}
		m.Dispatch(buf[:k])
	}
}

// toIngress writes one inbound packet to the host-side L3 PacketLink (or to
// localStack when no OS ingress is attached in Mode B, or when localStack owns
// the packet's destination port/flow in Mode A).
func (m *Mux) toIngress(p []byte) {
	ptr := m.ingress.Load()
	hasIngress := ptr != nil && *ptr != nil
	if us := m.localStack.Load(); us != nil && (!hasIngress || us.AcceptsInbound(p)) {
		if err := us.WritePacket(p); err != nil {
			m.dropped.Add(1)
		} else {
			m.in.Add(1)
		}
		return
	}
	if !hasIngress {
		m.dropped.Add(1)
		return
	}
	if err := (*ptr).WritePacket(p); err != nil {
		m.dropped.Add(1)
		return
	}
	m.in.Add(1)
}

// fromIngress reads raw IP packets from the host-side L3 interface until closed.
func (m *Mux) fromIngress(ptr *PacketLink) {
	link := *ptr
	buf := make([]byte, 65536)
	for {
		k, err := link.ReadPacket(buf)
		if err != nil {
			return
		}
		if m.ingress.Load() != ptr {
			m.dropped.Add(1)
			return
		}
		m.Dispatch(buf[:k])
	}
}

// fromBackend copies inbound packets from a backend PacketLink to the host
// ingress interface, rewriting dst selfIP -> FusionIPv4/FusionIPv6 statelessly.
func (m *Mux) fromBackend(b *backend, link PacketLink, attachment uint64) {
	buf := make([]byte, 65536)
	for {
		k, err := link.ReadPacket(buf)
		if err != nil {
			return
		}
		ref := m.table.Load().Backend(b.id)
		if ref == nil || ref.attachment != attachment {
			m.dropped.Add(1)
			return
		}
		pkt := buf[:k]
		var now time.Time
		if m.trackActivity {
			now = time.Now()
			if fk, data := classifyInbound(pkt); data && b.flows.MatchInbound(fk, now.UnixNano()) {
				b.lastAct.Store(now.UnixNano())
				if fk.remPort != 53 {
					m.recordComputer(b.id, fk.remote)
				}
			}
		}
		b.nat.Inbound(pkt, ref.SelfV4, ref.SelfV6, true, now)
		if m.scoped.deliver(ref, pkt) {
			continue
		}
		m.toIngress(pkt)
	}
}

// Dispatch routes one outbound L3 IP packet from the host ingress interface to
// its winning backend (or MyGo DNS when addressed to DNSAddr).
// Notes: on the active steady-state path, Dispatch acquires zero global locks
// and makes zero heap allocations.
func (m *Mux) Dispatch(p []byte) {
	dst, ok := destination(p)
	if !ok {
		m.dropped.Add(1)
		return
	}
	tbl := m.table.Load()
	if dst == tbl.addresses.DNS {
		if q, ok := parseUDP4(p); ok && q.dstPort == 53 {
			m.dns.Add(1)
			go m.answerDNS(q)
			return
		}
		m.dropped.Add(1)
		return
	}
	ref := tbl.LookupPacket(dst)
	if ref == nil {
		m.dropped.Add(1)
		return
	}
	if ref.State != stateActive {
		m.dispatchWake(ref.ID, dst, p)
		return
	}
	m.writeBackend(ref, p)
}

// writeBackend sends to the selected attachment without a second route lookup.
func (m *Mux) writeBackend(ref *BackendRef, p []byte) {
	if ref.Link == nil {
		m.dropped.Add(1)
		return
	}
	var now time.Time
	var fk flowKey
	var active, teardown bool
	if ref.TrackActivity || m.activity.Load() != nil {
		fk, active, teardown = classifyOutbound(p, ref.Addrs, ref.Routes, m.Addresses())
	}
	if ref.TrackActivity {
		now = time.Now()
		nowNS := now.UnixNano()
		if active {
			ref.flows.RecordOutbound(fk, nowNS)
			ref.lastAct.Store(nowNS)
		} else if teardown {
			ref.flows.Delete(fk)
		}
	}
	if rw, orig, rep := ref.nat.Outbound(p, ref.SelfV4, ref.SelfV6, now); rw && ref.natLogged.CompareAndSwap(false, true) {
		m.logf("netmux: NAT source IP %s -> %s for network %s", orig, rep, ref.ID)
	}
	if err := ref.Link.WritePacket(p); err != nil {
		m.dropped.Add(1)
		return
	}
	if active && fk.remPort != 53 {
		m.recordComputer(ref.ID, fk.remote)
	}
	m.out.Add(1)
}

// dispatchWake handles the slow path when a packet hits a sleeping or waking
// backend: validates wakeability, queues up to maxPendingPackets, and invokes
// OnWake outside m.mu.
func (m *Mux) dispatchWake(id string, dst netip.Addr, p []byte) {
	now := time.Now()
	m.mu.Lock()
	b := m.backends[id]
	if b == nil {
		m.mu.Unlock()
		m.dropped.Add(1)
		return
	}
	if b.state == stateSleeping {
		if _, active, _ := classifyOutbound(p, b.spec.Addrs, b.spec.Routes, m.addresses); !active {
			m.mu.Unlock()
			m.dropped.Add(1)
			return
		}
		if len(b.pending) < maxPendingPackets {
			b.pending = append(b.pending, slices.Clone(p))
		}
		var wake func(id, reason, target string)
		if now.Sub(b.lastWake) >= wakeCooldown {
			b.lastWake = now
			wake = m.onWake
		}
		m.mu.Unlock()
		if wake != nil {
			wake(id, "packet", dst.String())
		}
		return
	}
	if b.state == stateWaking {
		if len(b.pending) < maxPendingPackets {
			b.pending = append(b.pending, slices.Clone(p))
		} else {
			m.dropped.Add(1)
		}
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	// Transitioned to active while we acquired m.mu; retry once.
	m.Dispatch(p)
}

// Config returns the L3 virtual interface configuration required by the
// current backends and DNS zones.
func (m *Mux) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.configLocked()
}

func (m *Mux) configLocked() Config {
	return m.configForLocked(m.table.Load())
}

// PreviewAddresses computes the Android VPN configuration before replacing its descriptor.
func (m *Mux) PreviewAddresses(a Addresses) Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.addresses == a {
		return m.configLocked()
	}
	return m.configForLocked(m.buildTableLocked(a))
}

// configForLocked assembles addresses and accepted routes from the same selection.
func (m *Mux) configForLocked(tbl *RouteTable) Config {
	var hasV4, hasV6 bool
	for _, b := range m.backends {
		if b.spec.SelfV4.IsValid() {
			hasV4 = true
		}
		if b.spec.SelfV6.IsValid() {
			hasV6 = true
		}
		for _, p := range b.spec.Peers {
			if p.Is4() {
				hasV4 = true
			} else if p.Is6() {
				hasV6 = true
			}
		}
		for _, r := range b.spec.Routes {
			if r.Addr().Is4() {
				hasV4 = true
			} else {
				hasV6 = true
			}
		}
	}
	c := Config{AddressConflict: tbl.addressConflict}
	if hasV4 {
		c.Addresses = append(c.Addresses, tbl.addresses.IPv4)
	}
	if hasV6 {
		c.Addresses = append(c.Addresses, tbl.addresses.IPv6)
	}
	if len(c.Addresses) == 0 {
		return c
	}
	routes := tbl.OSRoutes()
	if !m.dnsOff && (m.dnsTo != "" || len(m.zones) > 0) {
		c.DNS = tbl.addresses.DNS
		c.Search = m.searchLocked()
		routes = append(routes, netip.PrefixFrom(c.DNS, 32))
	}
	c.Routes = normalizePrefixes(routes)
	return c
}

func (m *Mux) searchLocked() []string {
	var all []string
	all = append(all, m.search...)
	for _, zs := range m.zones {
		all = append(all, zs...)
	}
	return normalizeStrings(all)
}

func (m *Mux) changedLocked() (func(Config), Config) {
	c := m.configLocked()
	if c.Equal(m.lastCfg) {
		return nil, c
	}
	m.lastCfg = c
	return m.onChange, c
}

func (m *Mux) rebuildLocked() {
	m.table.Store(m.buildTableLocked(m.addresses))
}

// buildTableLocked builds the candidate route table without publishing it.
func (m *Mux) buildTableLocked(addresses Addresses) *RouteTable {
	refs := make([]*BackendRef, 0, len(m.backends))
	for _, b := range m.backends {
		ref := &BackendRef{
			mux:           m,
			ID:            b.id,
			Spec:          b.spec,
			SelfV4:        b.spec.SelfV4,
			SelfV6:        b.spec.SelfV6,
			Addrs:         b.spec.Addrs,
			Routes:        b.spec.Routes,
			Link:          b.link,
			attachment:    b.attachment,
			State:         b.state,
			TrackActivity: m.trackActivity,
			nat:           b.nat,
			flows:         b.flows,
			lastAct:       &b.lastAct,
			natLogged:     &b.natLogged,
		}
		refs = append(refs, ref)
	}
	return buildRouteTable(refs, m.priority, m.exitID, m.computers, m.cursors, addresses)
}

// Run blocks until ctx ends, then closes the ingress interface and all attached
// backend PacketLinks cleanly.
func (m *Mux) Run(ctx context.Context) {
	<-ctx.Done()
	m.CloseIngress()
	m.mu.Lock()
	bs := m.backends
	m.backends = map[string]*backend{}
	m.zones = map[string][]string{}
	m.dnsReady = map[string]bool{}
	m.broadcastDNSUpdateLocked()
	m.table.Store(&RouteTable{})
	m.mu.Unlock()
	for _, b := range bs {
		if b.link != nil {
			_ = b.link.Close()
		}
	}
}

func normalizePrefixesPreserveHost(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	out := make([]netip.Prefix, 0, len(in))
	for _, p := range in {
		if p.IsValid() {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, comparePrefix)
	return slices.Compact(out)
}

func normalizeAddrs(in []netip.Addr) []netip.Addr {
	if len(in) == 0 {
		return nil
	}
	out := make([]netip.Addr, 0, len(in))
	for _, a := range in {
		if a = a.Unmap(); a.IsValid() {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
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
