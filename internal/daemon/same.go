package daemon

import (
	"context"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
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
	sameTick     = 2 * time.Second
	askVerified  = 60 * time.Second // a known computer is asked again
	serviceGrace = 15 * time.Second
	serviceLease = askVerified + serviceGrace
	probeEvery   = 10 * time.Second
	downAfter    = 2 // missed probes before a path is down
	// keepGone is how long a computer's path stays known (down) after its
	// peer left the network or the network stopped: connections to that
	// address go over the computer's other networks meanwhile.
	keepGone = 5 * time.Minute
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
// until the peer reconnects or switches direct. An explicit lookup can make
// a separate bounded attempt without replenishing periodic retries.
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
	generation    sameGeneration
	asked, probed time.Time
	asking        bool
	probing       bool
	askFails      int            // consecutive failed 25880 asks while unverified
	found         samehost.Found // ID "": not a verified MyGo computer
	fails         int
	up            bool
	rtt           time.Duration
	jitter        time.Duration
	relayed       bool
	seen          time.Time
	absentSince   time.Time
	verifiedAt    time.Time
	identitySince time.Time // first proof for this path owner
	serviceUntil  time.Time
	renewBy       time.Time // preserve the old lease boundary during an in-flight renewal
	askOrder      uint64
	newer         map[string][]samehost.ServiceInfo
	reported      bool // the path's up state the event log last showed
	reportedKnown bool
	networkName   string
	label         string // display only, taken from the peer on this path
	alias         bool
}

// observe resets failure history only on a membership or transport transition.
func (sp *samePeer) observe(now time.Time, network string, p localapi.PeerInfo) {
	if !sp.absentSince.IsZero() || (sp.found.ID == "" && sp.relayed && p.Direct) {
		sp.asked, sp.askFails = time.Time{}, 0
	}
	sp.absentSince = time.Time{}
	sp.seen, sp.relayed, sp.networkName = now, !p.Direct, network
	sp.label, sp.alias = peerLabel(p)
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
	// re-asking until a topology transition or successful explicit recovery.
	if sp.askFails > len(unverifiedBackoffs) {
		return 0, false
	}
	idx := 0
	if sp.askFails > 0 {
		idx = sp.askFails - 1
	}
	rem := unverifiedBackoffs[idx] + sp.jitter - now.Sub(sp.asked)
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
		return now.Sub(sp.asked) >= askVerified+sp.jitter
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
	worker             *workerEntry
	started            time.Time
	revision, publicID string
	id, name           string
	tun                bool
	mini               bool
	socks5             netip.AddrPort
	own                netip.Addr
	key                samehost.NetKey
	keyOK              bool
	peers              []localapi.PeerInfo
}

// sameState is the loop's state; mu guards everything below it.
type sameState struct {
	roundMu         sync.Mutex       // serialize topology reads and admission, never network I/O
	listeners       []netip.AddrPort // guarded by roundMu
	listenRetry     bool
	trafficOnce     sync.Once
	traffic         chan struct{}
	viewMu          sync.Mutex // serialize route and snapshot publication
	lastScan        time.Time
	scanCursor      int
	batchCursor     int
	platformID      func() string // optional platform lookup, fixed before startup
	mu              sync.Mutex
	askOrder        uint64
	servicesChanged bool
	id              *samehost.Identity
	srv             *samehost.Server
	peers           map[samePeerKey]*samePeer
	keys            map[string]sameKeyCache
	view            localapi.Computers
	sem             chan struct{}
	wake            chan struct{}
}

// sameKeyCache is an EasyTier network's key for one running revision.
type sameKeyCache struct {
	rev string
	key samehost.NetKey
	ok  bool
}

// localNodeID returns this device's unified canonical 16-hex NodeID computed
// via MyGo-Network/nodeid (identical across HostUser, HostHelper, and
// HostAndroid). Missing platform identity cannot be replaced by a signing key ID.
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
	if lookup := d.same.platformID; lookup != nil {
		if nid, err := nodeid.Parse(lookup()); err == nil && !nid.IsZero() {
			return nid.Hex()
		}
		return ""
	}
	if nid, err := nodeid.LocalNodeID(); err == nil && !nid.IsZero() {
		return nid.Hex()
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
	self, balance := d.localNodeID(), d.balanceState(off)

	s := &d.same
	s.mu.Lock()
	s.id = id
	s.srv = srv
	s.peers = map[samePeerKey]*samePeer{}
	s.keys = map[string]sameKeyCache{}
	s.sem = make(chan struct{}, 8)
	s.wake = make(chan struct{}, 1)
	s.view = localapi.Computers{
		Self:    self,
		KeyID:   id.ID,
		Balance: balance,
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
	traffic := s.trafficSignal()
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
		case <-traffic:
		case <-tickC:
		}
	}
}

// trafficSignal provides a stable nonblocking signal across mux recreation.
func (s *sameState) trafficSignal() chan struct{} {
	s.trafficOnce.Do(func() { s.traffic = make(chan struct{}, 1) })
	return s.traffic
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

// backgroundDiscovery reports which networks need periodic peer recognition.
// Explicit resolution and inbound replies remain independent of this schedule.
func (d *Daemon) backgroundDiscovery() func(string) bool {
	if d.opts.Host != localapi.HostAndroid || d.hasVisibleSession() {
		return func(string) bool { return true }
	}
	if d.appBridge == nil || d.isAndroidPassiveInbound() {
		return func(string) bool { return false }
	}
	if d.appBridge.HasWatchers() {
		return func(string) bool { return true }
	}
	demand := d.appBridge.WakeDemand()
	return func(id string) bool {
		lease, _ := demand.ForNetwork(id)
		return lease
	}
}

// sameNextTick reports how long runSame should wait before its next periodic
// pass, or 0 to disarm the timer completely when idle (no active networks,
// Android StateStandby, Android Tier-2 PassiveInbound, or all unverified peers
// exhausted with zero verified peers).
func (d *Daemon) sameNextTick(nets []sameNet) time.Duration {
	requested := d.backgroundDiscovery()
	hasRemote := false
	for _, n := range nets {
		if !requested(n.id) || !d.recognizesOn(n) {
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
	d.mu.Lock()
	off, excluded := d.settings.NoBalance, d.settings.NoBalanceComputers
	d.mu.Unlock()
	balance := d.balances() && !off
	activity := d.sameActivity()
	s := &d.same
	s.mu.Lock()
	hasPeers := false
	hasVerified := false
	hasPendingRetry := false
	minRetry := time.Duration(0)
	for key, sp := range s.peers {
		if !requested(key.network) {
			continue
		}
		hasPeers = true
		if !sp.absentSince.IsZero() {
			rem := max(sameTick, keepGone-now.Sub(sp.absentSince))
			if minRetry == 0 || rem < minRetry {
				minRetry = rem
			}
			hasPendingRetry = true
			continue
		}
		if sp.found.ID != "" {
			hasVerified = true
			rem := askVerified
			if !sp.asked.IsZero() {
				rem = max(sameTick, askVerified+sp.jitter-now.Sub(sp.asked))
			}
			if sp.serviceUntil.After(now) {
				rem = min(rem, sp.serviceUntil.Sub(now))
			} else if len(sp.found.Services) > 0 {
				rem = sameTick
			}
			if minRetry == 0 || rem < minRetry {
				minRetry = rem
			}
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
	if balance && activity != nil {
		for sp := range s.probeDemand(activity.ComputerActivity, excluded) {
			rem := max(sameTick, probeEvery-now.Sub(sp.probed))
			if minRetry == 0 || rem < minRetry {
				minRetry = rem
			}
		}
	}
	s.mu.Unlock()
	if !hasRemote && !hasPeers {
		return 0
	}
	// If unverified peers are still within their progressive backoff window
	// (5s -> 15s -> 45s), wake right when the next retry is due.
	if hasPendingRetry || hasVerified {
		return minRetry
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

// recognizesOn admits authenticated discovery in either desktop network mode.
func (d *Daemon) recognizesOn(n sameNet) bool {
	return n.keyOK && !n.mini && d.canDialSameNet(n)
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

// sameRound performs one pass: answers port 25880, asks peers on active
// networks (Fusion, Independent, single-network, and Android), probes
// multi-network computers when Fusion balancing is enabled, and updates views.
// Returns: the delay until the next periodic pass, or 0 to disarm the timer.
func (d *Daemon) sameRound(ctx context.Context) time.Duration {
	s := &d.same
	s.roundMu.Lock()
	defer s.roundMu.Unlock()
	nets := d.sameNets()
	d.syncSameListeners(nets)
	return d.scheduleSame(ctx, nets)
}

// syncSameListeners publishes address proofs even while active discovery is disarmed.
// Failed binds are retried at the next topology or scheduled pass.
func (d *Daemon) syncSameListeners(nets []sameNet) {
	s := &d.same
	if s.srv == nil {
		return
	}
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
	s.srv.SetOwn(own)
	if d.opts.Host != localapi.HostAndroid && (s.listenRetry || !slices.Equal(s.listeners, listen)) {
		s.listenRetry = len(s.srv.Listen(listen)) != 0
		s.listeners = listen
	}
}

// scheduleSame admits due recognition and measurement work for the current topology.
func (d *Daemon) scheduleSame(ctx context.Context, nets []sameNet) time.Duration {
	s := &d.same
	d.mu.Lock()
	off, excluded := d.settings.NoBalance, d.settings.NoBalanceComputers
	d.mu.Unlock()
	canBalance := d.balances() && !off
	passiveInbound := d.isAndroidPassiveInbound()
	requested := d.backgroundDiscovery()

	now := time.Now()
	byID := map[string]sameNet{}
	for _, n := range nets {
		if d.recognizesOn(n) {
			byID[n.id] = n
		}
	}
	present := make(map[samePeerKey]bool)
	activity := d.sameActivity()
	due := map[string][]sameTask{}
	s.mu.Lock()
	if !passiveInbound {
		for _, n := range nets {
			if _, ok := byID[n.id]; !ok || !requested(n.id) {
				continue
			}
			for _, peer := range n.peers {
				a, ok := peerIPv4(peer)
				if peer.Local || peer.PublicServer || peer.Offline || !ok || a == n.own {
					continue
				}
				k := samePeerKey{n.id, a}
				if present[k] {
					continue
				}
				present[k] = true
				sp := s.observePeer(now, n, k, peer)
				if sp.dueAsk(now) && !sp.asking && ctx.Err() == nil {
					due[n.id] = append(due[n.id], sameTask{net: n, key: k, owner: sp})
				}
			}
		}
	}
	// Keep recently departed peers marked down for keepGone when Fusion
	// multi-path failover is active; otherwise prune promptly so standby/idle
	// stops disarm the timer immediately.
	if !passiveInbound {
		for k, sp := range s.peers {
			if _, exists := byID[k.network]; present[k] || (exists && !requested(k.network)) {
				continue
			}
			if sp.absentSince.IsZero() {
				copyPeer := *sp
				sp = &copyPeer
				s.peers[k] = sp
				sp.absentSince = now
				sp.newer = nil
				sp.clearServices()
				sp.asking = false
				sp.probing = false
			}
			if !canBalance || sp.found.ID == "" || now.Sub(sp.absentSince) >= keepGone {
				if sp.found.ID != "" && sp.reportedKnown {
					d.pathEvent(sp, k, "gone")
				}
				delete(s.peers, k)
				continue
			}
			sp.up, sp.fails = false, downAfter
		}
	}
	if canBalance && activity != nil && !passiveInbound && ctx.Err() == nil {
		demand := s.probeDemand(activity.ComputerActivity, excluded)
		for k, sp := range s.peers {
			if !demand[sp] || sp.asking || sp.probing || sp.dueAsk(now) || now.Sub(sp.probed) < probeEvery || !present[k] {
				continue
			}
			if _, ok := byID[k.network]; !ok {
				continue
			}
			due[k.network] = append(due[k.network], sameTask{net: byID[k.network], key: k, owner: sp})
		}
	}
	d.dispatchSame(ctx, nets, due, now, activity)
	s.mu.Unlock()
	d.setSameView()
	return d.sameNextTick(nets)
}
