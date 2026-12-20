package daemon

import (
	"context"
	"errors"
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
)

// Same computer on several networks (doc/en-us/same-computer.md): a feature
// inside Fusion Mode. Every daemon answers on port 25880; in Fusion Mode, the
// daemon asks peers across all participating networks via netmux.DialBackend,
// probes multi-network computers every 10 s, and pushes weighted path targets
// into netmux.RouteTable so both Privileged TUN and No-Privileges SOCKS5 spread
// new connections and fail over automatically without a sidecar TUN.
const (
	sameTick    = 2 * time.Second
	askVerified = 60 * time.Second // a known computer is asked again
	askOthers   = 5 * time.Minute  // a peer that is not (yet) MyGo
	probeEvery  = 10 * time.Second
	downAfter   = 2 // missed probes before a path is down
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

// samePeer is what the daemon knows about one peer address.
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
	label         string // display only, taken from the peer on this path
	alias         bool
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
	s.view = localapi.Computers{Self: id.ID, Balance: d.balanceState(off)}
	s.mu.Unlock()
	return true
}

// runSame runs the same-computer loop until ctx ends.
// Side effects: answers on port 25880 of active networks; in Fusion Mode (when
// enabled) asks peers over netmux.DialBackend, probes paths, and pushes
// weighted path targets into netmux.RouteTable. Disarms its timer completely
// when idle, turned off, or in Independent Mode.
func (d *Daemon) runSame(ctx context.Context) {
	s := &d.same
	s.mu.Lock()
	ready := s.id != nil
	s.mu.Unlock()
	if !ready && !d.initSame() {
		return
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
			s.srv.Close()
			s.mu.Unlock()
			d.setFusionComputers(nil)
			return
		case <-s.wake:
		case <-tickC:
		}
	}
}

// sameNextTick reports how long runSame should wait before its next periodic
// pass, or 0 to disarm the timer completely when idle, turned off, or in
// Independent Mode.
func (d *Daemon) sameNextTick(nets []sameNet) time.Duration {
	if !d.discovers() {
		return 0
	}
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	if off {
		return 0
	}
	s := &d.same
	s.mu.Lock()
	hasPeers := len(s.peers) > 0
	s.mu.Unlock()
	if len(nets) < 2 && !hasPeers {
		return 0
	}
	return sameTick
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

// discovers reports whether this daemon actively discovers peers and spreads
// connections: Desktop Fusion Mode (both Privileged TUN and No-Privileges Proxy).
func (d *Daemon) discovers() bool {
	return d.isFusion() && d.opts.Host != localapi.HostAndroid
}

// sameNets returns the running networks with this computer's virtual IPv4 on each.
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
			continue
		}
		p, err := d.store.Get(id)
		if err != nil {
			continue
		}
		n := sameNet{id: id, name: p.Name, mini: p.Mini, tun: !fusion && d.routeDocOf(p, st.Applied).tun}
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

// sameRound performs one pass: answer port 25880, and in enabled Fusion Mode
// ask peers, probe multi-network computers, and push targets into netmux.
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
		s.mu.Lock()
		clear(s.peers)
		s.mu.Unlock()
		d.setFusionComputers(nil)
		d.setSameView(nil)
		return 0
	}
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	if off {
		s.mu.Lock()
		clear(s.peers)
		s.mu.Unlock()
		d.setFusionComputers(nil)
		d.setSameView(nil)
		return 0
	}

	now := time.Now()
	byID := map[string]sameNet{}
	for _, n := range nets {
		byID[n.id] = n
	}
	s.mu.Lock()
	for _, n := range nets {
		if !n.keyOK || n.mini {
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
			sp.label, sp.alias = peerLabel(peer)
			due := sp.asked.IsZero() || (sp.found.ID != "" && now.Sub(sp.asked) > askVerified) ||
				(sp.found.ID == "" && now.Sub(sp.asked) > askOthers)
			if due && !sp.asking {
				sp.asking, sp.asked = true, now
				go d.askPeer(ctx, n, k)
			}
		}
	}
	// Keep recently departed peers marked down for keepGone so traffic to their
	// address automatically fails over to the computer's remaining networks.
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
	d.setSameView(count)
	return d.sameNextTick(nets)
}

// askPeer asks one peer over its Fusion backend bridge which computer it is.
func (d *Daemon) askPeer(ctx context.Context, n sameNet, k samePeerKey) {
	s := &d.same
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	found, err := samehost.Ask(ctx, d.fusionDial(n.id), k.addr, n.key)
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
		sp.found, sp.up = samehost.Found{}, false
	default:
	}
}

// probePeer measures one path's round trip over its Fusion backend bridge.
func (d *Daemon) probePeer(ctx context.Context, n sameNet, k samePeerKey) {
	rtt, err := samehost.Probe(ctx, d.fusionDial(n.id), k.addr)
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

// setSameView rebuilds the computers list, records path-change events, and
// publishes the active weighted multi-path overlay into netmux.
func (d *Daemon) setSameView(count map[string]int) {
	s := &d.same
	d.mu.Lock()
	settings := d.settings
	d.mu.Unlock()
	s.mu.Lock()
	view := localapi.Computers{Self: s.id.ID}
	var targets []netmux.ComputerTarget
	list := map[string]*localapi.ComputerInfo{}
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
			tgt[sp.found.ID] = &netmux.ComputerTarget{ID: sp.found.ID}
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
		tgt[sp.found.ID].Paths = append(tgt[sp.found.ID].Paths, netmux.SamePath{
			Network: k.network, Dst: k.addr, Weight: weight(sp),
		})
	}
	ids := make([]string, 0, len(list))
	for id := range list {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	activeBalance := d.discovers() && !settings.NoBalance
	for _, id := range ids {
		c := list[id]
		if activeBalance && !excluded[id] && hasWorkingPath(tgt[id].Paths) {
			targets = append(targets, *tgt[id])
			c.Balanced = true
		}
		view.List = append(view.List, *c)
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
	case !d.discovers():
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
	if a.Self != b.Self || a.Balance != b.Balance || a.Error != b.Error || a.Open != b.Open || len(a.List) != len(b.List) {
		return false
	}
	for i := range a.List {
		x, y := a.List[i], b.List[i]
		if x.ID != y.ID || x.Name != y.Name || x.DisplayName != y.DisplayName || x.Balanced != y.Balanced || x.Excluded != y.Excluded || len(x.Paths) != len(y.Paths) {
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
	v.Balance = d.balanceState(off)
	v.List = slices.Clone(v.List)
	return &v
}

// decorateSame marks the peers of one network that are a computer seen on
// several networks.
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
