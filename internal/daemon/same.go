package daemon

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// Same computer and unified node/service discovery (doc/en-us/same-computer.md):
// Every daemon (Desktop User, Desktop Helper, and Android) answers on TCP port
// 25880 with an Ed25519 + NetKey proof carrying its signed unified 4x4 NodeID
// and local sibling app Services (disclosed only to peers proving NetKey
// membership).
//
// Outbound node recognition runs across Fusion Mode, Independent Mode,
// single-network peers, and Android whenever at least one active network has
// remote peers (with zero background timers when idle or in Android
// StateStandby). Multi-path connection spreading in netmux.RouteTable stays
// strictly limited to Fusion Mode computers with >= 2 verified paths sharing
// the exact same Ed25519 public key.
const (
	sameTick    = 2 * time.Second
	askVerified = 60 * time.Second // a known computer is asked again
	probeEvery  = 10 * time.Second
	downAfter   = 2 // missed probes before a path is down
	// keepGone is how long a computer's path stays known (down) after its
	// peer left the network or the network stopped: connections to that
	// address go over the computer's other networks meanwhile.
	keepGone = 5 * time.Minute
	// unseenAfter is when a peer missing from its network's list counts
	// as gone from it.
	unseenAfter = 3 * sameTick
	// refreshSweepTimeout bounds on-demand active samehost sweeps triggered by
	// appbridge Resolve.
	refreshSweepTimeout     = 1200 * time.Millisecond
	refreshSweepConcurrency = 4
	refreshMinAgeForce      = 2 * time.Second
	refreshMinAgeImplicit   = 10 * time.Second
)

// unverifiedBackoffs defines the progressive retry intervals after an online
// peer fails port-25880 recognition (5s -> 15s -> 45s). After all retries fail,
// periodic background re-asking stops completely to avoid wasting battery/CPU
// until the peer reconnects, switches direct, or Resolve triggers RefreshPeers.
var unverifiedBackoffs = [...]time.Duration{
	5 * time.Second,
	15 * time.Second,
	45 * time.Second,
}

// samePeerKey is one peer address on one network.
type samePeerKey struct {
	network string
	addr    netip.Addr
}

// samePeer is what the daemon knows about one peer address.
type samePeer struct {
	asked, probed time.Time
	asking        bool
	probing       bool
	askFails      int            // consecutive failed 25880 asks while unverified
	found         samehost.Found // ID "": not a verified MyGo computer
	fails         int
	up            bool
	rtt           time.Duration
	relayed       bool
	seen          time.Time
	reported      bool // the path's up state the event log last showed
	reportedKnown bool
	networkName   string
	label         string // display only, taken from the peer on this path
	alias         bool
}

// unverifiedRetryWait returns the remaining delay before an unverified peer
// should be asked again, and ok=false once periodic retries are exhausted.
func (sp *samePeer) unverifiedRetryWait(now time.Time) (time.Duration, bool) {
	if sp.found.ID != "" {
		return 0, false
	}
	if sp.asked.IsZero() {
		return 0, true
	}
	// Initial failure (askFails==1) retries after 5s, fail 2 after 15s, fail 3
	// after 45s; after fail 4 (all 3 backoff retries failed), stop periodically
	// re-asking until peer reconnects or Resolve triggers an on-demand sweep.
	if sp.askFails > len(unverifiedBackoffs) {
		return 0, false
	}
	idx := 0
	if sp.askFails > 0 {
		idx = sp.askFails - 1
	}
	rem := unverifiedBackoffs[idx] - now.Sub(sp.asked)
	if rem < 0 {
		rem = 0
	}
	return rem, true
}

// dueAsk reports whether sp is due for a background samehost (TCP 25880) ask.
func (sp *samePeer) dueAsk(now time.Time) bool {
	if sp.asked.IsZero() {
		return true
	}
	if sp.found.ID != "" {
		return now.Sub(sp.asked) >= askVerified
	}
	rem, ok := sp.unverifiedRetryWait(now)
	return ok && rem <= 0
}

// peerLabel prefers a chosen tailnet name and otherwise keeps a human-readable
// device name from the peer list. Machine hostnames use the recognition reply.
func peerLabel(p localapi.PeerInfo) (string, bool) {
	if name := strings.TrimSpace(p.Name()); name != "" && name != strings.TrimSpace(p.Hostname) {
		return name, true
	}
	host := strings.TrimSpace(p.Hostname)
	if strings.IndexFunc(host, func(r rune) bool {
		return unicode.IsSpace(r) || r > unicode.MaxASCII || r == '\''
	}) >= 0 {
		return host, false
	}
	return "", false
}

// sameNet is one running network as the same-computer loop sees it.
type sameNet struct {
	id, name string
	tun      bool
	mini     bool
	socks5   netip.AddrPort
	own      netip.Addr
	key      samehost.NetKey
	keyOK    bool
	peers    []localapi.PeerInfo
}

// sameState is the loop's state; mu guards everything below it.
type sameState struct {
	mu    sync.Mutex
	id    *samehost.Identity
	srv   *samehost.Server
	peers map[samePeerKey]*samePeer
	keys  map[string]sameKeyCache
	view  localapi.Computers
	sem   chan struct{}
	wake  chan struct{}
}

// sameKeyCache is an EasyTier network's key for one running revision.
type sameKeyCache struct {
	rev string
	key samehost.NetKey
	ok  bool
}

// localNodeID returns this device's unified canonical 16-hex NodeID computed
// via MyGo-Network/nodeid (identical across HostUser, HostHelper, and
// HostAndroid), preferring any live converged Android NodeID and falling back
// to the daemon's Ed25519 computer key ID only when OS platform identity is
// unavailable.
func (d *Daemon) localNodeID() string {
	if d.opts.AndroidNodeID != nil {
		if raw := d.opts.AndroidNodeID(); raw != "" {
			if nid, err := nodeid.Parse(raw); err == nil && !nid.IsZero() {
				return nid.Hex()
			}
		}
	}
	if raw, _ := d.androidNodeID.Load().(string); raw != "" {
		if nid, err := nodeid.Parse(raw); err == nil && !nid.IsZero() {
			return nid.Hex()
		}
	}
	if nid, err := nodeid.LocalNodeID(); err == nil && !nid.IsZero() {
		return nid.Hex()
	}
	d.same.mu.Lock()
	id := d.same.id
	d.same.mu.Unlock()
	if id != nil {
		if id.NodeID != "" {
			return id.NodeID
		}
		return id.ID
	}
	return ""
}

// refreshNodeID applies a live converged Android NodeID and broadcasts the
// updated status across samehost, GUI sessions, and App Network Assistant
// bridge watchers without restarting the app.
func (d *Daemon) refreshNodeID(override string) {
	if override != "" {
		if nid, err := nodeid.Parse(override); err == nil && !nid.IsZero() {
			d.androidNodeID.Store(nid.Hex())
		}
	}
	cur := d.localNodeID()
	if cur != "" {
		d.same.mu.Lock()
		d.same.view.Self = cur
		d.same.mu.Unlock()
	}
	d.wakeSame()
	d.notify()
}

// localServices returns the local sibling app services currently registered
// with the App Network Assistant bridge for advertisement on port 25880.
func (d *Daemon) localServices() []samehost.ServiceInfo {
	if d.appBridge == nil {
		return nil
	}
	return d.appBridge.RegisteredServices()
}

// initSame loads this computer's Ed25519 identity and initializes sameState
// before the local API listener begins serving requests.
func (d *Daemon) initSame() bool {
	id, err := samehost.LoadIdentity(d.opts.StateDir)
	if err != nil {
		d.opts.Logf("computer key: %v", err)
		return false
	}
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	srv := samehost.NewServer(id, hostname)
	srv.SetNodeID(d.localNodeID)
	srv.SetServices(d.localServices)

	s := &d.same
	s.mu.Lock()
	s.id = id
	s.srv = srv
	s.peers = map[samePeerKey]*samePeer{}
	s.keys = map[string]sameKeyCache{}
	s.sem = make(chan struct{}, 8)
	s.wake = make(chan struct{}, 1)
	s.view = localapi.Computers{
		Self:    d.localNodeID(),
		KeyID:   id.ID,
		Balance: d.balanceState(off),
	}
	s.mu.Unlock()
	return true
}

// runSame runs the node recognition and multi-path balancing loop until ctx ends.
// Side effects: answers on port 25880 of active networks (or Android
// UserspaceStack), discovers peer NodeIDs & sibling app services across active
// networks, probes multi-network computers in enabled Fusion Mode, and pushes
// weighted targets into netmux.RouteTable. Disarms its timer completely when
// idle or during Android StateStandby.
func (d *Daemon) runSame(ctx context.Context) {
	s := &d.same
	s.mu.Lock()
	ready := s.id != nil
	srv := s.srv
	s.mu.Unlock()
	if !ready && !d.initSame() {
		return
	}
	if srv == nil {
		s.mu.Lock()
		srv = s.srv
		s.mu.Unlock()
	}
	if d.opts.UserspaceStack != nil && srv != nil {
		d.opts.UserspaceStack.SetInboundTCP(samehost.Port, func(conn net.Conn, _ netip.AddrPort) {
			srv.ServeConn(conn)
		})
		defer d.opts.UserspaceStack.SetInboundTCP(samehost.Port, nil)
	}
	if d.opts.Privileged && d.opts.Host == localapi.HostHelper {
		if exe, err := os.Executable(); err == nil {
			if err := samehost.AllowInbound(exe); err != nil {
				d.opts.Logf("firewall rule for computer recognition: %v", err)
			}
		}
	}
	var timer *time.Timer
	var tickC <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			tickC = nil
		}
	}
	defer stopTimer()
	for {
		wait := d.sameRound(ctx)
		if wait > 0 {
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(wait)
			}
			tickC = timer.C
		} else {
			stopTimer()
		}
		select {
		case <-ctx.Done():
			s.mu.Lock()
			if s.srv != nil {
				s.srv.Close()
			}
			s.mu.Unlock()
			d.setFusionComputers(nil)
			return
		case <-s.wake:
		case <-tickC:
		}
	}
}

// isAndroidPassiveInbound reports whether Android is currently in Tier-2
// PassiveInbound mode (backgrounded with no visible GUI session, zero active
// wake leases, and >=1 registered sibling app inbound service). In this mode
// overlay sockets stay open and port 25880 passively answers incoming queries,
// while outbound 25880 timers disarm completely to save battery.
func (d *Daemon) isAndroidPassiveInbound() bool {
	if d.opts.Host != localapi.HostAndroid {
		return false
	}
	if d.hasVisibleSession() {
		return false
	}
	return d.appBridge != nil && !d.appBridge.HasActiveLeases() && d.appBridge.HasRegisteredServices()
}

// sameNextTick reports how long runSame should wait before its next periodic
// pass, or 0 to disarm the timer completely when idle (no active networks,
// Android StateStandby, Android Tier-2 PassiveInbound, or all unverified peers
// exhausted with zero verified peers).
func (d *Daemon) sameNextTick(nets []sameNet) time.Duration {
	if d.isAndroidPassiveInbound() {
		return 0
	}
	hasRemote := false
	for _, n := range nets {
		if !n.keyOK || n.mini || !d.canDialSameNet(n) {
			continue
		}
		for _, peer := range n.peers {
			a, ok := peerIPv4(peer)
			if !peer.Local && !peer.PublicServer && !peer.Offline && ok && a != n.own {
				hasRemote = true
				break
			}
		}
		if hasRemote {
			break
		}
	}
	now := time.Now()
	s := &d.same
	s.mu.Lock()
	hasPeers := len(s.peers) > 0
	hasVerified := false
	hasPendingRetry := false
	minRetry := time.Duration(0)
	for _, sp := range s.peers {
		if sp.found.ID != "" {
			hasVerified = true
			continue
		}
		if sp.asking {
			hasPendingRetry = true
			if minRetry == 0 || 5*time.Second < minRetry {
				minRetry = 5 * time.Second
			}
			continue
		}
		if rem, ok := sp.unverifiedRetryWait(now); ok {
			hasPendingRetry = true
			if rem < sameTick {
				rem = sameTick
			}
			if minRetry == 0 || rem < minRetry {
				minRetry = rem
			}
		}
	}
	s.mu.Unlock()
	if !hasRemote && !hasPeers {
		return 0
	}
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	// Fast 2-second cadence when multi-path balancing can actively run (Fusion
	// Mode enabled with >= 2 networks or lingering peer failover state).
	if d.balances() && !off && (len(nets) >= 2 || hasPeers) {
		return sameTick
	}
	// If unverified peers are still within their progressive backoff window
	// (5s -> 15s -> 45s), wake right when the next retry is due.
	if hasPendingRetry {
		return min(max(minRetry, sameTick), 45*time.Second)
	}
	// Verified peers refresh gently at askVerified (60s) to pick up updated
	// NodeID/Services without constant radio wakeups.
	if hasVerified {
		return askVerified
	}
	// Remote peers exist that have not been tracked yet (e.g. direct call to
	// sameNextTick before sameRound populates s.peers): schedule initial pass.
	if hasRemote && !hasPeers {
		return 15 * time.Second
	}
	// All tracked online peers failed all progressive retries: disarm periodic
	// timers completely (zero background 25880 traffic until reconnect or Resolve).
	return 0
}

// wakeSame nudges runSame to run a round promptly after a network or setting change.
func (d *Daemon) wakeSame() {
	d.same.mu.Lock()
	ch := d.same.wake
	d.same.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// balances reports whether this daemon can spread connections across multiple
// verified networks in netmux (Desktop or Android Fusion Mode).
func (d *Daemon) balances() bool {
	return d.isFusion()
}

// discovers reports whether this daemon can actively spread connections across
// multi-network computers (kept as an alias for balances).
func (d *Daemon) discovers() bool {
	return d.balances()
}

// canDialSameNet reports whether this daemon has a reachable transport to dial
// TCP 25880 on network n.
func (d *Daemon) canDialSameNet(n sameNet) bool {
	if d.opts.Host == localapi.HostAndroid {
		return d.opts.UserspaceStack != nil
	}
	if d.isFusion() {
		return !n.mini
	}
	return n.tun || n.socks5.IsValid()
}

// sameDial returns the samehost.DialFunc appropriate for network n across
// Desktop Fusion, Desktop Independent (TUN or SOCKS5 userspace), and Android.
func (d *Daemon) sameDial(n sameNet) samehost.DialFunc {
	if d.opts.Host == localapi.HostAndroid {
		us := d.opts.UserspaceStack
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			if us == nil {
				return nil, samehost.ErrNotMyGo
			}
			return us.DialTCP(ctx, addr)
		}
	}
	if d.isFusion() {
		return d.fusionDial(n.id)
	}
	if n.tun {
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 3 * time.Second}
			return dialer.DialContext(ctx, "tcp", addr.String())
		}
	}
	if n.socks5.IsValid() {
		proxy := n.socks5
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			return netmux.DialSOCKS5TCP(ctx, proxy, addr.Addr().String(), addr.Port())
		}
	}
	return func(context.Context, netip.AddrPort) (net.Conn, error) {
		return nil, samehost.ErrNotMyGo
	}
}

// sameNets returns the active (non-standby, non-stopped) networks with this
// device's virtual IPv4 on each.
func (d *Daemon) sameNets() []sameNet {
	d.mu.Lock()
	ids := make([]string, 0, len(d.workers))
	entries := map[string]*workerEntry{}
	for id, e := range d.workers {
		ids = append(ids, id)
		entries[id] = e
	}
	d.mu.Unlock()
	slices.Sort(ids)
	fusion := d.isFusion()
	var out []sameNet
	for _, id := range ids {
		e := entries[id]
		st := e.w.Status()
		switch st.State {
		case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
		default:
			// StateStopped, StateStandby, StateStarting, StateFailed: skip so
			// Android StateStandby never triggers probes or wakes engines.
			continue
		}
		p, err := d.store.Get(id)
		if err != nil {
			continue
		}
		rdoc := d.routeDocOf(p, st.Applied)
		n := sameNet{
			id:     id,
			name:   p.Name,
			mini:   p.Mini,
			tun:    !fusion && rdoc.tun,
			socks5: rdoc.socks5,
		}
		detail := e.w.Detail()
		for _, peer := range detail.Peers {
			if peer.Local {
				if a, ok := peerIPv4(peer); ok {
					n.own = a
				}
			}
		}
		if !n.own.IsValid() {
			if a, ok := parsePeerAddr(st.VirtualIPv4); ok && a.Is4() {
				n.own = a
			}
		}
		if !n.own.IsValid() {
			continue
		}
		n.peers = detail.Peers
		if p.EngineKind() == profiles.EngineTailscale {
			if st.Tailscale != nil && st.Tailscale.State == "Running" && st.Tailscale.Tailnet != "" {
				n.key, n.keyOK = samehost.TailscaleKey(st.Tailscale.Tailnet), true
			}
		} else {
			n.key, n.keyOK = d.easyTierKey(p, st.Applied)
		}
		out = append(out, n)
	}
	return out
}

// peerIPv4 extracts a peer's virtual IPv4 address.
func peerIPv4(p localapi.PeerInfo) (netip.Addr, bool) {
	if pfx, err := netip.ParsePrefix(p.IPv4); err == nil && pfx.Addr().Is4() {
		return pfx.Addr(), true
	}
	if a, err := netip.ParseAddr(p.IPv4); err == nil && a.Is4() {
		return a, true
	}
	return netip.Addr{}, false
}

// easyTierKey derives the network key of the running EasyTier revision from
// its network name and secret (read here, never stored or logged).
func (d *Daemon) easyTierKey(p profiles.Profile, rev string) (samehost.NetKey, bool) {
	s := &d.same
	s.mu.Lock()
	if s.keys == nil {
		s.keys = map[string]sameKeyCache{}
	}
	if rev != "" {
		if c, ok := s.keys[p.ID]; ok && c.rev == rev && c.ok {
			s.mu.Unlock()
			return c.key, c.ok
		}
	}
	s.mu.Unlock()
	var text string
	if path, ok := d.store.FrozenPath(p.ID, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(p.ID)
	}
	var doc struct {
		Identity struct {
			Name   string `toml:"network_name"`
			Secret string `toml:"network_secret"`
		} `toml:"network_identity"`
	}
	c := sameKeyCache{rev: rev}
	if text != "" && toml.Unmarshal([]byte(text), &doc) == nil {
		c.key, c.ok = samehost.EasyTierKey(doc.Identity.Name, doc.Identity.Secret), true
	}
	if rev != "" && c.ok {
		s.mu.Lock()
		s.keys[p.ID] = c
		s.mu.Unlock()
	}
	return c.key, c.ok
}

// sameRound performs one pass: answers port 25880, asks peers on active
// networks (Fusion, Independent, single-network, and Android), probes
// multi-network computers when Fusion balancing is enabled, and updates views.
// Returns: the delay until the next periodic pass, or 0 to disarm the timer.
func (d *Daemon) sameRound(ctx context.Context) time.Duration {
	nets := d.sameNets()
	s := &d.same
	var own []samehost.Own
	var listen []netip.AddrPort
	loopback := false
	for _, n := range nets {
		if !n.keyOK {
			continue
		}
		own = append(own, samehost.Own{Addr: n.own, Key: n.key})
		if d.opts.Host != localapi.HostAndroid {
			if n.tun {
				listen = append(listen, netip.AddrPortFrom(n.own, samehost.Port))
			} else {
				loopback = true
			}
		}
	}
	if loopback {
		listen = append(listen, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), samehost.Port))
	}
	if s.srv != nil {
		s.srv.SetOwn(own)
		if d.opts.Host != localapi.HostAndroid {
			s.srv.Listen(listen)
		}
	}

	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	canBalance := d.balances() && !off
	passiveInbound := d.isAndroidPassiveInbound()

	now := time.Now()
	byID := map[string]sameNet{}
	for _, n := range nets {
		byID[n.id] = n
	}
	s.mu.Lock()
	if !passiveInbound {
		for _, n := range nets {
			if !n.keyOK || n.mini || !d.canDialSameNet(n) {
				continue
			}
			for _, peer := range n.peers {
				a, ok := peerIPv4(peer)
				if peer.Local || peer.PublicServer || peer.Offline || !ok || a == n.own {
					continue
				}
				k := samePeerKey{n.id, a}
				sp := s.peers[k]
				if sp == nil {
					sp = &samePeer{}
					s.peers[k] = sp
				}
				// Reset progressive backoff when a peer reappears after being
				// offline/absent or upgrades from relayed to direct P2P.
				if !sp.seen.IsZero() && now.Sub(sp.seen) > unseenAfter {
					sp.asked, sp.askFails = time.Time{}, 0
				} else if sp.found.ID == "" && sp.relayed && peer.Direct {
					sp.asked, sp.askFails = time.Time{}, 0
				}
				sp.seen, sp.relayed, sp.networkName = now, !peer.Direct, n.name
				sp.label, sp.alias = peerLabel(peer)
				if sp.dueAsk(now) && !sp.asking {
					sp.asking, sp.asked = true, now
					go d.askPeer(ctx, n, k)
				}
			}
		}
	}
	// Keep recently departed peers marked down for keepGone when Fusion
	// multi-path failover is active; otherwise prune promptly so standby/idle
	// stops disarm the timer immediately.
	if !passiveInbound {
		for k, sp := range s.peers {
			if now.Sub(sp.seen) <= unseenAfter {
				continue
			}
			if !canBalance || sp.found.ID == "" || now.Sub(sp.seen) > keepGone {
				if sp.found.ID != "" && sp.reportedKnown {
					d.pathEvent(sp, k, "gone")
				}
				delete(s.peers, k)
				continue
			}
			sp.up, sp.fails = false, downAfter
		}
	}
	count := map[string]int{}
	for _, sp := range s.peers {
		if sp.found.ID != "" && (s.id == nil || sp.found.ID != s.id.ID) {
			count[sp.found.ID]++
		}
	}
	if canBalance && !passiveInbound {
		for k, sp := range s.peers {
			if count[sp.found.ID] < 2 || sp.probing || now.Sub(sp.probed) < probeEvery || now.Sub(sp.seen) > unseenAfter {
				continue
			}
			if _, ok := byID[k.network]; !ok {
				continue
			}
			sp.probing, sp.probed = true, now
			go d.probePeer(ctx, byID[k.network], k)
		}
	}
	s.mu.Unlock()
	d.setSameView(count)
	return d.sameNextTick(nets)
}

// askPeer asks one peer over its active network transport which computer it is.
func (d *Daemon) askPeer(ctx context.Context, n sameNet, k samePeerKey) {
	s := &d.same
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	found, err := samehost.Ask(ctx, d.sameDial(n), k.addr, n.key)
	<-s.sem
	s.mu.Lock()
	sp := s.peers[k]
	if sp == nil {
		s.mu.Unlock()
		return
	}
	sp.asking = false
	changed := false
	reschedule := false
	switch {
	case err == nil:
		if sp.found.ID != found.ID {
			sp.fails, sp.reportedKnown = 0, false
			changed = true
		} else if sp.found.NodeID != found.NodeID || !sameServicesEqual(sp.found.Services, found.Services) {
			changed = true
		}
		sp.askFails = 0
		sp.found, sp.up = found, true
	case errors.Is(err, samehost.ErrNoProof):
		if sp.found.ID != "" {
			changed = true
		}
		sp.found, sp.up = samehost.Found{}, false
		sp.askFails++
		sp.asked = time.Now()
		reschedule = sp.askFails <= len(unverifiedBackoffs)
	default:
		if sp.found.ID == "" {
			sp.askFails++
			sp.asked = time.Now()
			reschedule = sp.askFails <= len(unverifiedBackoffs)
		}
	}
	s.mu.Unlock()
	if changed || reschedule {
		d.wakeSame()
	}
}

// sameServicesEqual reports whether two samehost service lists carry identical
// AppID, AppName, Service, Port, Protos, and Meta entries.
func sameServicesEqual(a, b []samehost.ServiceInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].AppID != b[i].AppID ||
			a[i].AppName != b[i].AppName ||
			a[i].Service != b[i].Service ||
			a[i].Port != b[i].Port ||
			!slices.Equal(a[i].Protos, b[i].Protos) ||
			!maps.Equal(a[i].Meta, b[i].Meta) {
			return false
		}
	}
	return true
}

// RefreshPeers runs a bounded (1.2s) parallel on-demand samehost (TCP 25880)
// discovery sweep across currently online unverified peers so appbridge
// Resolve discovers newly online devices by NodeID or Service within ~1s
// without requiring continuous background polling.
// Inputs: force=true (ResolveQuery.Refresh) re-asks unverified peers not asked
// in the last 2s; force=false re-asks unverified peers not asked in the last 10s.
func (d *Daemon) RefreshPeers(ctx context.Context, force bool) {
	if d.store == nil {
		return
	}
	sweepCtx, cancel := context.WithTimeout(ctx, refreshSweepTimeout)
	defer cancel()

	minAge := refreshMinAgeImplicit
	if force {
		minAge = refreshMinAgeForce
	}
	nets := d.sameNets()
	now := time.Now()

	type target struct {
		n sameNet
		k samePeerKey
	}
	var targets []target
	s := &d.same
	s.mu.Lock()
	if s.peers == nil {
		s.peers = map[samePeerKey]*samePeer{}
	}
	for _, n := range nets {
		if !n.keyOK || n.mini || !d.canDialSameNet(n) {
			continue
		}
		for _, peer := range n.peers {
			a, ok := peerIPv4(peer)
			if peer.Local || peer.PublicServer || peer.Offline || !ok || a == n.own {
				continue
			}
			k := samePeerKey{n.id, a}
			sp := s.peers[k]
			if sp == nil {
				sp = &samePeer{}
				s.peers[k] = sp
			}
			sp.seen, sp.relayed, sp.networkName = now, !peer.Direct, n.name
			sp.label, sp.alias = peerLabel(peer)
			if sp.found.ID != "" && !force {
				continue
			}
			if sp.found.ID != "" && now.Sub(sp.asked) < minAge {
				continue
			}
			if sp.asking || (!sp.asked.IsZero() && now.Sub(sp.asked) < minAge) {
				continue
			}
			sp.asking, sp.asked = true, now
			targets = append(targets, target{n: n, k: k})
		}
	}
	s.mu.Unlock()

	if len(targets) == 0 {
		return
	}

	sem := make(chan struct{}, refreshSweepConcurrency)
	var wg sync.WaitGroup
	var anyChanged bool
	var changeMu sync.Mutex

	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-sweepCtx.Done():
				s.mu.Lock()
				if sp := s.peers[t.k]; sp != nil {
					sp.asking = false
				}
				s.mu.Unlock()
				return
			}
			found, err := samehost.Ask(sweepCtx, d.sameDial(t.n), t.k.addr, t.n.key)
			s.mu.Lock()
			sp := s.peers[t.k]
			if sp != nil {
				sp.asking = false
				if err == nil {
					if sp.found.ID != found.ID || sp.found.NodeID != found.NodeID || !sameServicesEqual(sp.found.Services, found.Services) {
						changeMu.Lock()
						anyChanged = true
						changeMu.Unlock()
					}
					sp.askFails = 0
					sp.found, sp.up = found, true
				} else if sp.found.ID == "" {
					sp.asked = time.Now()
				}
			}
			s.mu.Unlock()
		}(t)
	}
	wg.Wait()

	if anyChanged {
		s.mu.Lock()
		count := map[string]int{}
		for _, sp := range s.peers {
			if sp.found.ID != "" && (s.id == nil || sp.found.ID != s.id.ID) {
				count[sp.found.ID]++
			}
		}
		s.mu.Unlock()
		d.setSameView(count)
		d.wakeSame()
	}
}

// probePeer measures one path's round trip over its active network transport.
func (d *Daemon) probePeer(ctx context.Context, n sameNet, k samePeerKey) {
	rtt, err := samehost.Probe(ctx, d.sameDial(n), k.addr)
	s := &d.same
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.peers[k]
	if sp == nil {
		return
	}
	sp.probing = false
	if err == nil {
		sp.fails, sp.up, sp.rtt = 0, true, rtt
		return
	}
	sp.fails++
	if sp.fails >= downAfter {
		sp.up = false
	}
}

// weight computes a path's share of new connections: faster paths take more,
// relayed ones less; a path that is down takes none.
func weight(sp *samePeer) float64 {
	if !sp.up {
		return 0
	}
	ms := float64(sp.rtt.Microseconds()) / 1000
	if ms <= 0 {
		ms = 50
	}
	w := 1000 / (ms + 10)
	if sp.relayed {
		w /= 2
	}
	return w
}

// setSameView rebuilds the computers snapshot (both multi-network List and
// all-verified Peers), records path-change events, and publishes the active
// weighted multi-path overlay into netmux strictly for Fusion Mode peers with
// >= 2 paths proven by the exact same Ed25519 public key.
func (d *Daemon) setSameView(count map[string]int) {
	s := &d.same
	d.mu.Lock()
	settings := d.settings
	d.mu.Unlock()

	selfNodeID := d.localNodeID()

	s.mu.Lock()
	selfKeyID := ""
	if s.id != nil {
		selfKeyID = s.id.ID
	}
	view := localapi.Computers{Self: selfNodeID, KeyID: selfKeyID}
	var targets []netmux.ComputerTarget
	allMap := map[string]*localapi.ComputerInfo{}
	tgt := map[string]*netmux.ComputerTarget{}
	keys := make([]samePeerKey, 0, len(s.peers))
	for k := range s.peers {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b samePeerKey) int {
		if c := strings.Compare(a.network, b.network); c != 0 {
			return c
		}
		return a.addr.Compare(b.addr)
	})
	excluded := map[string]bool{}
	aliased := map[string]bool{}
	for _, id := range settings.NoBalanceComputers {
		excluded[id] = true
		if norm := localapi.NormalizeNodeID(id); norm != "" {
			excluded[norm] = true
		}
	}
	for _, k := range keys {
		sp := s.peers[k]
		if sp.found.ID == "" || (selfKeyID != "" && sp.found.ID == selfKeyID) {
			continue
		}
		multi := count[sp.found.ID] >= 2
		if multi && (!sp.reportedKnown || sp.reported != sp.up) {
			if sp.reportedKnown || !sp.up {
				reason := "up"
				if !sp.up {
					reason = "down"
				}
				d.pathEvent(sp, k, reason)
			}
			sp.reported, sp.reportedKnown = sp.up, true
		}
		c := allMap[sp.found.ID]
		if c == nil {
			isExcl := excluded[sp.found.ID] || (sp.found.NodeID != "" && excluded[sp.found.NodeID])
			c = &localapi.ComputerInfo{
				ID:       sp.found.ID,
				NodeID:   sp.found.NodeID,
				Name:     sp.found.Name,
				Excluded: isExcl,
			}
			allMap[sp.found.ID] = c
			tgt[sp.found.ID] = &netmux.ComputerTarget{ID: sp.found.ID}
		} else {
			if c.NodeID == "" && sp.found.NodeID != "" {
				c.NodeID = sp.found.NodeID
			}
			if !c.Excluded && sp.found.NodeID != "" && excluded[sp.found.NodeID] {
				c.Excluded = true
			}
		}
		if len(sp.found.Services) > 0 {
			c.Services = mergePeerServices(c.Services, sp.found.Services)
		}
		// Iterate in stable path order. A chosen alias outranks an automatic
		// device name even when its path sorts last. Never name a group from a down path.
		if sp.up && sp.label != "" && (c.DisplayName == "" || sp.alias && !aliased[c.ID]) {
			c.DisplayName, aliased[c.ID] = sp.label, sp.alias
		}
		c.Paths = append(c.Paths, localapi.ComputerPath{
			Network: k.network, NetworkName: sp.networkName, Addr: k.addr.String(), Up: sp.up,
			RTTMS: float64(sp.rtt.Microseconds()) / 1000, Relayed: sp.relayed,
		})
		if multi {
			tgt[sp.found.ID].Paths = append(tgt[sp.found.ID].Paths, netmux.SamePath{
				Network: k.network, Dst: k.addr, Weight: weight(sp),
			})
		}
	}
	ids := make([]string, 0, len(allMap))
	for id := range allMap {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	activeBalance := d.balances() && !settings.NoBalance
	for _, id := range ids {
		c := allMap[id]
		if len(c.Paths) >= 2 {
			if activeBalance && !c.Excluded && hasWorkingPath(tgt[id].Paths) {
				targets = append(targets, *tgt[id])
				c.Balanced = true
			}
			view.List = append(view.List, *c)
		}
		view.Peers = append(view.Peers, *c)
	}
	s.mu.Unlock()

	if activeBalance {
		d.setFusionComputers(targets)
	} else {
		d.setFusionComputers(nil)
	}

	s.mu.Lock()
	view.Balance = d.balanceState(settings.NoBalance)
	changed := !sameViews(s.view, view)
	s.view = view
	s.mu.Unlock()
	if changed {
		d.notify()
	}
}

// mergePeerServices deduplicates and appends verified samehost services onto existing.
func mergePeerServices(existing []localapi.PeerService, incoming []samehost.ServiceInfo) []localapi.PeerService {
	out := existing
	for _, s := range incoming {
		dup := false
		for _, ex := range out {
			if ex.AppID == s.AppID && ex.Service == s.Service && ex.Port == s.Port {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, localapi.PeerService{
			AppID:   s.AppID,
			AppName: s.AppName,
			Service: s.Service,
			Port:    s.Port,
			Protos:  slices.Clone(s.Protos),
			Meta:    maps.Clone(s.Meta),
		})
	}
	return out
}

// cloneLocalServices returns a deep copy of localapi.PeerService entries.
func cloneLocalServices(in []localapi.PeerService) []localapi.PeerService {
	if len(in) == 0 {
		return nil
	}
	out := make([]localapi.PeerService, len(in))
	for i, s := range in {
		out[i] = localapi.PeerService{
			AppID:   s.AppID,
			AppName: s.AppName,
			Service: s.Service,
			Port:    s.Port,
			Protos:  slices.Clone(s.Protos),
			Meta:    maps.Clone(s.Meta),
		}
	}
	return out
}

func hasWorkingPath(paths []netmux.SamePath) bool {
	if len(paths) < 2 {
		return false
	}
	for _, p := range paths {
		if p.Weight > 0 {
			return true
		}
	}
	return false
}

// balanceState returns the Balance field of localapi.Computers.
func (d *Daemon) balanceState(off bool) string {
	switch {
	case off:
		return localapi.BalanceOff
	case !d.balances():
		return localapi.BalanceNeedsFusion
	}
	return localapi.BalanceOn
}

// pathEvent records a path of a computer going up, down, or away.
func (d *Daemon) pathEvent(sp *samePeer, k samePeerKey, reason string) {
	ev := health.Event{
		Time:      time.Now(),
		Component: health.Component{Kind: health.KindComputer, ID: sp.found.ID},
		Kind:      health.EventPathChanged,
		Reason:    reason,
		Detail:    strings.Join([]string{sp.found.Name, sp.networkName, k.addr.String()}, " · "),
	}
	switch reason {
	case "up":
		ev.From, ev.To = health.LevelFailed, health.LevelHealthy
	case "down":
		ev.From, ev.To = health.LevelHealthy, health.LevelFailed
	default:
		ev.From, ev.To = health.LevelHealthy, health.LevelUnknown
	}
	d.events.appendEvent(ev)
}

// sameViews compares two computers snapshots, ignoring round-trip jitter.
func sameViews(a, b localapi.Computers) bool {
	if a.Self != b.Self || a.KeyID != b.KeyID || a.Balance != b.Balance || a.Error != b.Error || a.Open != b.Open {
		return false
	}
	return sameComputerSlice(a.List, b.List) && sameComputerSlice(a.Peers, b.Peers)
}

// sameComputerSlice compares two ComputerInfo slices, ignoring RTT jitter.
func sameComputerSlice(a, b []localapi.ComputerInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || x.NodeID != y.NodeID || x.Name != y.Name || x.DisplayName != y.DisplayName ||
			x.Balanced != y.Balanced || x.Excluded != y.Excluded || len(x.Paths) != len(y.Paths) || len(x.Services) != len(y.Services) {
			return false
		}
		for j := range x.Paths {
			p, q := x.Paths[j], y.Paths[j]
			if p.Network != q.Network || p.Addr != q.Addr || p.Up != q.Up || p.Relayed != q.Relayed || p.Connections != q.Connections {
				return false
			}
		}
		for j := range x.Services {
			if x.Services[j].Service != y.Services[j].Service || x.Services[j].Port != y.Services[j].Port || x.Services[j].AppID != y.Services[j].AppID {
				return false
			}
		}
	}
	return true
}

// computers answers RequestComputers.
func (d *Daemon) computers() *localapi.Computers {
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	s := &d.same
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.view
	if nid := d.localNodeID(); nid != "" {
		v.Self = nid
	}
	v.Balance = d.balanceState(off)
	v.List = slices.Clone(v.List)
	v.Peers = slices.Clone(v.Peers)
	return &v
}

// decorateSame marks every peer of one network that proved itself over port
// 25880 (both single-network verified peers with Others==nil and multi-network
// computers with sibling network names in Others).
func (d *Daemon) decorateSame(detail *localapi.NetworkDetail, network string) {
	v := d.computers()
	source := v.Peers
	if len(source) == 0 {
		source = v.List
	}
	for i := range detail.Peers {
		a, ok := peerIPv4(detail.Peers[i])
		if !ok || detail.Peers[i].Local {
			continue
		}
		for _, c := range source {
			mine := slices.ContainsFunc(c.Paths, func(p localapi.ComputerPath) bool {
				return p.Network == network && p.Addr == a.String()
			})
			if !mine {
				continue
			}
			pc := &localapi.PeerComputer{
				ID:       c.ID,
				NodeID:   c.NodeID,
				Name:     c.Name,
				Balanced: c.Balanced,
				Services: cloneLocalServices(c.Services),
			}
			for _, p := range c.Paths {
				if p.Network != network && !slices.Contains(pc.Others, p.NetworkName) {
					pc.Others = append(pc.Others, p.NetworkName)
				}
			}
			detail.Peers[i].Computer = pc
		}
	}
}
