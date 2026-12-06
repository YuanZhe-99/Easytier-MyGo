package daemon

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/balancer"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// Same computer on several networks (doc/en-us/same-computer.md): every
// daemon answers on its networks' addresses; the privileged helper also
// asks its TUN networks' peers, probes the paths of computers seen on two
// or more networks and balances new connections over the working ones.
const (
	sameTick    = 2 * time.Second
	askVerified = 60 * time.Second // a known computer is asked again
	askOthers   = 5 * time.Minute  // a peer that is not (yet) MyGo
	probeEvery  = 10 * time.Second
	downAfter   = 2 // missed probes before a path is down
	balRetry    = time.Minute
	// keepGone is how long a computer's path stays known (down) after its
	// peer left the network or the network stopped: connections to that
	// address go over the computer's other networks meanwhile.
	keepGone = 5 * time.Minute
	// unseenAfter is when a peer missing from its network's list counts
	// as gone from it.
	unseenAfter = 3 * sameTick
)

// samePeerKey is one peer address on one network.
type samePeerKey struct {
	network string
	addr    netip.Addr
}

// samePeer is what the helper knows about one peer address.
type samePeer struct {
	asked, probed time.Time
	asking        bool
	probing       bool
	found         samehost.Found // ID "": not a verified MyGo computer
	fails         int
	up            bool
	rtt           time.Duration
	relayed       bool
	seen          time.Time
	reported      bool // the path's up state the event log last showed
	reportedKnown bool
	networkName   string
}

// sameNet is one running network as the loop sees it.
type sameNet struct {
	id, name string
	tun      bool
	own      netip.Addr
	key      samehost.NetKey
	keyOK    bool
	ifIndex  int
	ifName   string
	peers    []localapi.PeerInfo
}

// sameState is the loop's state; mu guards everything below it.
type sameState struct {
	mu      sync.Mutex
	id      *samehost.Identity
	srv     *samehost.Server
	peers   map[samePeerKey]*samePeer
	bal     *balancer.Balancer
	balErr  string
	balNext time.Time
	// unsupported: this system has no balancer.
	unsupported bool
	keys        map[string]sameKeyCache
	view        localapi.Computers
	sem         chan struct{}
	wake        chan struct{}
}

// sameKeyCache is an EasyTier network's key for one running revision.
type sameKeyCache struct {
	rev string
	key samehost.NetKey
	ok  bool
}

// initSame loads this computer's identity and initializes sameState before
// the local API listener begins serving requests.
func (d *Daemon) initSame() bool {
	id, err := samehost.LoadIdentity(d.opts.StateDir)
	if err != nil {
		d.opts.Logf("computer key: %v", err)
		return false
	}
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	s := &d.same
	s.mu.Lock()
	s.id = id
	s.srv = samehost.NewServer(id, hostname)
	s.peers = map[samePeerKey]*samePeer{}
	s.keys = map[string]sameKeyCache{}
	s.sem = make(chan struct{}, 8)
	s.wake = make(chan struct{}, 1)
	s.view = localapi.Computers{Self: id.ID, Balance: d.balanceState(s, off)}
	s.mu.Unlock()
	return true
}

// runSame runs the same-computer loop until ctx ends.
// Side effects: listens on the networks' addresses; in the helper also
// opens connections to peers, adds a Windows Firewall rule for its port,
// and creates the balancer's adapter while a computer has two working
// paths.
func (d *Daemon) runSame(ctx context.Context) {
	s := &d.same
	s.mu.Lock()
	ready := s.id != nil
	s.mu.Unlock()
	if !ready && !d.initSame() {
		return
	}
	if d.opts.Privileged && d.opts.Host == localapi.HostHelper {
		balancer.Cleanup()
		if exe, err := os.Executable(); err == nil {
			if err := samehost.AllowInbound(exe); err != nil {
				d.opts.Logf("firewall rule for computer recognition: %v", err)
			}
		}
	}
	t := time.NewTicker(sameTick)
	defer t.Stop()
	for {
		d.sameRound(ctx)
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.srv.Close()
			bal := s.bal
			s.bal = nil
			s.mu.Unlock()
			if bal != nil {
				bal.Close()
			}
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

// wakeSame nudges runSame to run a round promptly after a setting change.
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

// discovers reports whether this daemon asks peers and balances: only
// the privileged helper, whose TUN networks can reach their peers.
func (d *Daemon) discovers() bool {
	return d.opts.Privileged && d.opts.Host == localapi.HostHelper
}

// sameNets is the running networks with this computer's address on each.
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
	var out []sameNet
	for _, id := range ids {
		e := entries[id]
		st := e.w.Status()
		switch st.State {
		case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
		default:
			continue
		}
		p, err := d.store.Get(id)
		if err != nil {
			continue
		}
		n := sameNet{id: id, name: p.Name, tun: d.routeDocOf(p, st.Applied).tun}
		detail := e.w.Detail()
		for _, peer := range detail.Peers {
			if peer.Local {
				if a, ok := peerIPv4(peer); ok {
					n.own = a
				}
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
		if n.tun {
			n.ifIndex, n.ifName, _ = balancer.FindInterface(n.own)
		}
		out = append(out, n)
	}
	return out
}

// peerIPv4 is a peer's virtual IPv4 address.
func peerIPv4(p localapi.PeerInfo) (netip.Addr, bool) {
	if pfx, err := netip.ParsePrefix(p.IPv4); err == nil && pfx.Addr().Is4() {
		return pfx.Addr(), true
	}
	if a, err := netip.ParseAddr(p.IPv4); err == nil && a.Is4() {
		return a, true
	}
	return netip.Addr{}, false
}

// easyTierKey is the key of the EasyTier revision a network runs, from
// its network name and secret (read here, never stored or logged).
func (d *Daemon) easyTierKey(p profiles.Profile, rev string) (samehost.NetKey, bool) {
	s := &d.same
	s.mu.Lock()
	if c, ok := s.keys[p.ID]; ok && c.rev == rev {
		s.mu.Unlock()
		return c.key, c.ok
	}
	s.mu.Unlock()
	var text string
	if path, ok := d.store.FrozenPath(p.ID, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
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
	s.mu.Lock()
	s.keys[p.ID] = c
	s.mu.Unlock()
	return c.key, c.ok
}

// sameRound is one pass: answer, ask, probe, balance.
func (d *Daemon) sameRound(ctx context.Context) {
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
		if n.tun {
			listen = append(listen, netip.AddrPortFrom(n.own, samehost.Port))
		} else {
			loopback = true
		}
	}
	if loopback {
		listen = append(listen, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), samehost.Port))
	}
	s.srv.SetOwn(own)
	s.srv.Listen(listen)
	if !d.discovers() {
		d.setSameView(nil, nets)
		return
	}
	now := time.Now()
	byID := map[string]sameNet{}
	for _, n := range nets {
		byID[n.id] = n
	}
	s.mu.Lock()
	for _, n := range nets {
		if !n.tun || !n.keyOK || n.ifIndex == 0 {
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
			if now.Sub(sp.seen) > unseenAfter {
				sp.asked = time.Time{} // back: ask again before trusting it
			}
			sp.seen, sp.relayed, sp.networkName = now, !peer.Direct, n.name
			due := sp.asked.IsZero() || (sp.found.ID != "" && now.Sub(sp.asked) > askVerified) ||
				(sp.found.ID == "" && now.Sub(sp.asked) > askOthers)
			if due && !sp.asking {
				sp.asking, sp.asked = true, now
				go d.askPeer(ctx, n, k)
			}
		}
	}
	// A peer that left, or whose network stopped, is down; a computer's
	// path is kept for keepGone, so its address still reaches the
	// computer over its other networks.
	for k, sp := range s.peers {
		if now.Sub(sp.seen) <= unseenAfter {
			continue
		}
		if sp.found.ID == "" || now.Sub(sp.seen) > keepGone {
			if sp.found.ID != "" && sp.reportedKnown {
				d.pathEvent(sp, k, "gone")
			}
			delete(s.peers, k)
			continue
		}
		sp.up, sp.fails = false, downAfter
	}
	// Probe the paths of computers seen on two or more networks.
	count := map[string]int{}
	for _, sp := range s.peers {
		if sp.found.ID != "" && sp.found.ID != s.id.ID {
			count[sp.found.ID]++
		}
	}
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
	s.mu.Unlock()
	d.setSameView(count, nets)
}

// sameDial opens a connection from this computer's address on network n,
// through that network's own interface.
func sameDial(n sameNet) samehost.DialFunc {
	return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
		return balancer.BoundDialer("tcp", n.own, n.ifIndex, n.ifName).DialContext(ctx, "tcp", addr.String())
	}
}

// askPeer asks one peer which computer it is.
func (d *Daemon) askPeer(ctx context.Context, n sameNet, k samePeerKey) {
	s := &d.same
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	found, err := samehost.Ask(ctx, sameDial(n), k.addr, n.key)
	<-s.sem
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.peers[k]
	if sp == nil {
		return
	}
	sp.asking = false
	switch {
	case err == nil:
		if sp.found.ID != found.ID {
			sp.fails, sp.reportedKnown = 0, false
		}
		sp.found, sp.up = found, true
	case errors.Is(err, samehost.ErrNoProof):
		// Something answers, but not for this address and network.
		sp.found, sp.up = samehost.Found{}, false
	default:
		// No answer: a known computer keeps its identity; its probes say
		// whether the path works.
	}
}

// probePeer measures one path's round trip.
func (d *Daemon) probePeer(ctx context.Context, n sameNet, k samePeerKey) {
	rtt, err := samehost.Probe(ctx, sameDial(n), k.addr)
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

// weight is a path's share of new connections: faster paths take more,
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

// setSameView rebuilds the computers list, reports path changes, and
// keeps the balancer in step.
// Inputs: count is how many paths each computer has (nil: this daemon
// does not ask peers).
func (d *Daemon) setSameView(count map[string]int, nets []sameNet) {
	s := &d.same
	d.mu.Lock()
	settings := d.settings
	d.mu.Unlock()
	byNet := map[string]sameNet{}
	for _, n := range nets {
		byNet[n.id] = n
	}
	s.mu.Lock()
	view := localapi.Computers{Self: s.id.ID}
	var targets []balancer.Target
	list := map[string]*localapi.ComputerInfo{}
	tgt := map[string]*balancer.Target{}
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
	for _, id := range settings.NoBalanceComputers {
		excluded[id] = true
	}
	for _, k := range keys {
		sp := s.peers[k]
		if sp.found.ID == "" || count[sp.found.ID] < 2 {
			continue
		}
		if !sp.reportedKnown || sp.reported != sp.up {
			if sp.reportedKnown || !sp.up {
				reason := "up"
				if !sp.up {
					reason = "down"
				}
				d.pathEvent(sp, k, reason)
			}
			sp.reported, sp.reportedKnown = sp.up, true
		}
		c := list[sp.found.ID]
		if c == nil {
			c = &localapi.ComputerInfo{ID: sp.found.ID, Name: sp.found.Name, Excluded: excluded[sp.found.ID]}
			list[sp.found.ID] = c
			tgt[sp.found.ID] = &balancer.Target{ID: sp.found.ID}
		}
		c.Paths = append(c.Paths, localapi.ComputerPath{
			Network: k.network, NetworkName: sp.networkName, Addr: k.addr.String(), Up: sp.up,
			RTTMS: float64(sp.rtt.Microseconds()) / 1000, Relayed: sp.relayed,
		})
		n := byNet[k.network]
		tgt[sp.found.ID].Paths = append(tgt[sp.found.ID].Paths, balancer.Path{
			Network: k.network, Dst: k.addr, Src: n.own, IfIndex: n.ifIndex, IfName: n.ifName, Weight: weight(sp),
		})
	}
	ids := make([]string, 0, len(list))
	for id := range list {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if !excluded[id] {
			targets = append(targets, *tgt[id])
		}
	}
	bal := s.bal
	s.mu.Unlock()

	bal = d.keepBalancer(bal, targets, settings)
	var routed map[netip.Addr]bool
	var counts balancer.Stats
	if bal != nil {
		routed = map[netip.Addr]bool{}
		for _, a := range bal.Routed() {
			routed[a] = true
		}
		counts, view.Open = bal.Counts()
	}
	for _, id := range ids {
		c := list[id]
		for i := range c.Paths {
			if routed[netip.MustParseAddr(c.Paths[i].Addr)] {
				c.Balanced = true
			}
			c.Paths[i].Connections = counts[c.Paths[i].Network]
		}
		view.List = append(view.List, *c)
	}
	s.mu.Lock()
	view.Balance, view.Error = d.balanceState(s, settings.NoBalance), s.balErr
	if view.Balance != localapi.BalanceError {
		view.Error = ""
	}
	changed := !sameViews(s.view, view)
	s.view = view
	s.mu.Unlock()
	if changed {
		d.notify()
	}
}

// keepBalancer starts, updates or closes the balancer for targets.
// Returns: the balancer now running (nil: none).
func (d *Daemon) keepBalancer(bal *balancer.Balancer, targets []balancer.Target, settings localapi.Settings) *balancer.Balancer {
	s := &d.same
	want := d.discovers() && !settings.NoBalance && balanceable(targets)
	if bal == nil && want {
		s.mu.Lock()
		retry := time.Now().Before(s.balNext)
		s.mu.Unlock()
		if retry {
			return nil
		}
		b, err := balancer.Start(d.opts.Logf)
		s.mu.Lock()
		if err != nil {
			s.balErr, s.balNext = err.Error(), time.Now().Add(balRetry)
			if errors.Is(err, balancer.ErrUnsupported) {
				s.unsupported, s.balNext = true, time.Now().Add(24*time.Hour)
			}
			s.mu.Unlock()
			d.opts.Logf("balancer: %v", err)
			return nil
		}
		s.bal, s.balErr = b, ""
		s.mu.Unlock()
		bal = b
	}
	if bal == nil {
		return nil
	}
	if settings.NoBalance {
		targets = nil
	}
	if err := bal.Set(targets); err != nil {
		d.opts.Logf("balancer routes: %v", err)
	}
	// The adapter stays while connections through it are open.
	if _, open := bal.Counts(); !want && open == 0 {
		s.mu.Lock()
		s.bal = nil
		s.mu.Unlock()
		bal.Close()
		return nil
	}
	return bal
}

// balanceable reports a computer with two paths, one of them up.
func balanceable(targets []balancer.Target) bool {
	for _, t := range targets {
		if balancer.Routable(t) {
			return true
		}
	}
	return false
}

// balanceState is the Balance field of the computers list.
// Notes: called with s.mu held.
func (d *Daemon) balanceState(s *sameState, off bool) string {
	switch {
	case off:
		return localapi.BalanceOff
	case !d.discovers():
		return localapi.BalanceNeedsHelper
	case s.unsupported:
		return localapi.BalanceUnsupported
	case s.balErr != "" && s.bal == nil:
		return localapi.BalanceError
	}
	return localapi.BalanceOn
}

// pathEvent records a path of a computer going up, down or away.
// Notes: called with d.same.mu held; the event store has its own lock.
func (d *Daemon) pathEvent(sp *samePeer, k samePeerKey, reason string) {
	ev := health.Event{Time: time.Now(), Component: health.Component{Kind: health.KindComputer, ID: sp.found.ID},
		Kind: health.EventPathChanged, Reason: reason, Detail: strings.Join([]string{sp.found.Name, sp.networkName, k.addr.String()}, " · ")}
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

// sameViews compares two computers lists, ignoring round-trip times.
func sameViews(a, b localapi.Computers) bool {
	if a.Self != b.Self || a.Balance != b.Balance || a.Error != b.Error || a.Open != b.Open || len(a.List) != len(b.List) {
		return false
	}
	for i := range a.List {
		x, y := a.List[i], b.List[i]
		if x.ID != y.ID || x.Name != y.Name || x.Balanced != y.Balanced || x.Excluded != y.Excluded || len(x.Paths) != len(y.Paths) {
			return false
		}
		for j := range x.Paths {
			p, q := x.Paths[j], y.Paths[j]
			if p.Network != q.Network || p.Addr != q.Addr || p.Up != q.Up || p.Relayed != q.Relayed || p.Connections != q.Connections {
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
	if v.Balance == "" {
		v.Balance = d.balanceState(s, off)
	}
	v.List = slices.Clone(v.List)
	return &v
}

// decorateSame marks the peers of one network that are a computer seen
// on several networks.
func (d *Daemon) decorateSame(detail *localapi.NetworkDetail, network string) {
	v := d.computers()
	for i := range detail.Peers {
		a, ok := peerIPv4(detail.Peers[i])
		if !ok || detail.Peers[i].Local {
			continue
		}
		for _, c := range v.List {
			mine := slices.ContainsFunc(c.Paths, func(p localapi.ComputerPath) bool {
				return p.Network == network && p.Addr == a.String()
			})
			if !mine {
				continue
			}
			pc := &localapi.PeerComputer{ID: c.ID, Name: c.Name, Balanced: c.Balanced}
			for _, p := range c.Paths {
				if p.Network != network && !slices.Contains(pc.Others, p.NetworkName) {
					pc.Others = append(pc.Others, p.NetworkName)
				}
			}
			detail.Peers[i].Computer = pc
		}
	}
}
