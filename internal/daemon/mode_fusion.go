package daemon

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

// fusionState holds the daemon's Fusion Mode multiplexer and ingress state.
// In Independent Mode mux stays nil so Independent Mode carries zero Fusion
// overhead.
type fusionState struct {
	mu               sync.Mutex
	mux              *netmux.Mux
	proxy            *netmux.Proxy
	tun              *fusionTUN
	externalMux      bool // true on Android where phonehost owns the netmux.Mux
	ingress          string
	device           string
	proxyAddr        string
	err              string
	warning          string
	exitNet          string
	exitNode         string
	exitRouted       bool
	exitIPv6Bypassed bool
	exitErr          string
	exitInput        fusionExitInput
	exitDeadline     time.Time
	exitTimer        *time.Timer
	bridgePorts      map[string]int
	hooks            fusionHooks
}

// fusionExitState reports Desktop Privileged Fusion Mode's current exit-route
// state for network id.
func (d *Daemon) fusionExitState(id string) (routed, ipv6Bypassed bool, errMsg string) {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	if d.fusion.err != "" {
		return false, false, d.fusion.err
	}
	if d.fusion.exitNet == id {
		return d.fusion.exitRouted, d.fusion.exitIPv6Bypassed, d.fusion.exitErr
	}
	return false, false, ""
}

// initFusion initializes the Fusion multiplexer if this daemon runs in Fusion
// Mode (Android always; Desktop when Settings.NetworkMode == ModeFusion) and
// applies the saved NetworkPriority to both DNS and Fusion.
func (d *Daemon) initFusion() {
	d.mu.Lock()
	prio := slices.Clone(d.settings.NetworkPriority)
	d.mu.Unlock()
	if d.dns != nil {
		d.dns.SetPriority(prio)
	}
	if !d.isFusion() {
		return
	}
	d.ensureFusionMux(prio)
}

func (d *Daemon) ensureFusionMux(prio []string) *netmux.Mux {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	if d.fusion.mux == nil {
		if m, ok := d.opts.Tun.(*netmux.Mux); ok && m != nil {
			d.fusion.mux = m
			d.fusion.externalMux = true
		} else {
			d.fusion.mux = netmux.New(netmux.Options{
				TrackActivity: d.opts.Host == localapi.HostAndroid,
				Logf:          d.opts.Logf,
			})
			d.fusion.externalMux = false
		}
		traffic := d.same.trafficSignal()
		d.fusion.mux.OnComputerActivity(func() {
			select {
			case traffic <- struct{}{}:
			default:
			}
		})
	}
	if d.fusion.bridgePorts == nil {
		d.fusion.bridgePorts = map[string]int{}
	}
	d.fusion.mux.SetPriority(prio)
	d.fusion.mux.SetExit(d.exitChoice().Network)
	if d.opts.Host == localapi.HostAndroid {
		d.fusion.ingress = "tun"
		d.fusion.device = "tun0"
	} else if d.opts.Privileged {
		d.fusion.ingress = "tun"
		if d.fusion.tun == nil {
			d.startFusionTUNLocked()
		}
	} else {
		d.fusion.ingress = "proxy"
		d.startFusionProxyLocked()
	}
	return d.fusion.mux
}

// startFusionProxyLocked starts or restarts the loopback SOCKS5/HTTP Fusion
// proxy for Desktop No-Privileges mode (caller holds d.fusion.mu).
func (d *Daemon) startFusionProxyLocked() {
	if d.fusion.proxy != nil {
		_ = d.fusion.proxy.Close()
		d.fusion.proxy = nil
	}
	want := d.effectiveFusionProxy()
	p := &netmux.Proxy{
		Mux:           d.fusion.mux,
		Resolve:       d.dnsResolveHost,
		DNSGeneration: d.dns.ResolutionGeneration,
		Logf:          d.opts.Logf,
	}
	bound, err := p.Start(want)
	if err != nil {
		d.fusion.proxyAddr = want
		d.fusion.err = err.Error()
		d.opts.Logf("fusion proxy on %s: %v", want, err)
		return
	}
	d.fusion.proxy = p
	d.fusion.proxyAddr = bound
	d.fusion.err = ""
	d.opts.Logf("fusion proxy listening on %s (SOCKS5 TCP+UDP / HTTP CONNECT)", bound)
}

func (d *Daemon) dnsResolveHost(ctx context.Context, host string) ([]netip.Addr, string, bool) {
	if d.dns == nil {
		return nil, "", false
	}
	return d.dns.ResolveHost(ctx, host)
}

// allocFusionBridgePort returns (or allocates) a dedicated loopback TCP port
// for one backend engine's internal SOCKS5 bridge in Desktop Fusion Mode.
func (d *Daemon) allocFusionBridgePort(id string) int {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	if d.fusion.bridgePorts == nil {
		d.fusion.bridgePorts = map[string]int{}
	}
	if p := d.fusion.bridgePorts[id]; p > 0 {
		return p
	}
	used := map[int]bool{}
	for _, p := range d.fusion.bridgePorts {
		used[p] = true
	}
	base := d.opts.RPCPortBase
	if base == 0 {
		base = 15888
	}
	for port := base + 100; port < base+600; port++ {
		if used[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		d.fusion.bridgePorts[id] = port
		return port
	}
	// Fallback to an OS-assigned ephemeral loopback port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	d.fusion.bridgePorts[id] = port
	return port
}

// projectFusionEasyTier rewrites a desktop EasyTier network's started copy for
// Fusion Mode (flags.no_tun=true, flags.use_smoltcp=true, flags.accept_dns=false,
// socks5_proxy="socks5://127.0.0.1:<bridgePort>"). The saved document is never modified.
func (d *Daemon) projectFusionEasyTier(id, text string) (string, bool, error) {
	if !d.isFusion() || d.opts.Host == localapi.HostAndroid {
		return text, false, nil
	}
	p, err := d.store.Get(id)
	if err != nil || p.EngineKind() != profiles.EngineEasyTier {
		return text, false, nil
	}
	out := text
	var errEdit error
	if out, errEdit = configdoc.SetBool(out, "flags.no_tun", true); errEdit != nil {
		return text, false, errEdit
	}
	if p.Mini {
		// EasyTier mini does not support socks5_proxy; keep it receive-only in Fusion.
		return out, out != text, nil
	}
	if out, errEdit = configdoc.SetBool(out, "flags.use_smoltcp", true); errEdit != nil {
		return text, false, errEdit
	}
	if out, errEdit = configdoc.SetBool(out, "flags.accept_dns", false); errEdit != nil {
		return text, false, errEdit
	}
	port := d.allocFusionBridgePort(id)
	if port <= 0 {
		return text, false, fmt.Errorf("no free loopback port for Fusion bridge")
	}
	if out, errEdit = configdoc.SetString(out, "socks5_proxy", fmt.Sprintf("socks5://127.0.0.1:%d", port)); errEdit != nil {
		return text, false, errEdit
	}
	return out, out != text, nil
}

// fusionDial returns a samehost.DialFunc that dials peers through backend
// networkID's Fusion userspace bridge.
func (d *Daemon) fusionDial(networkID string) samehost.DialFunc {
	return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
		d.fusion.mu.Lock()
		mux := d.fusion.mux
		d.fusion.mu.Unlock()
		if mux == nil {
			return nil, netmux.ErrNoRoute
		}
		return mux.DialBackend(ctx, networkID, "tcp", addr.String())
	}
}

// setFusionComputers updates netmux's Same Computer weighted multi-path table.
func (d *Daemon) setFusionComputers(targets []netmux.ComputerTarget) {
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	d.fusion.mu.Unlock()
	if mux != nil {
		mux.SetComputers(targets)
	}
}

// syncPriority propagates a new NetworkPriority list to MyGo DNS, the desktop
// Fusion multiplexer, and any Android TunHost that supports priority ordering.
func (d *Daemon) syncPriority(prio []string) {
	if d.dns != nil {
		d.dns.SetPriority(prio)
	}
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	d.fusion.mu.Unlock()
	if mux != nil {
		mux.SetPriority(prio)
	}
	if pt, ok := d.opts.Tun.(interface{ SetPriority([]string) }); ok {
		pt.SetPriority(prio)
	}
	d.notify()
}

// switchNetworkMode switches Desktop between Independent Mode and Fusion Mode,
// rebuilding active workers so their engine projection matches the new mode.
func (d *Daemon) switchNetworkMode(newMode localapi.NetworkMode) {
	if newMode == localapi.ModeFusion {
		d.mu.Lock()
		prio := slices.Clone(d.settings.NetworkPriority)
		d.mu.Unlock()
		d.ensureFusionMux(prio)
	} else {
		d.stopFusion()
	}
	d.rebuildAllWorkers()
	d.wakeSame()
	d.notify()
}

// restartFusionIngress reloads Fusion Mode's ingress listener when FusionProxy
// changes.
func (d *Daemon) restartFusionIngress() {
	d.fusion.mu.Lock()
	if d.fusion.ingress == "proxy" && d.fusion.mux != nil {
		d.startFusionProxyLocked()
	}
	d.fusion.mu.Unlock()
	d.notify()
}

// stopFusion tears down the Fusion multiplexer, closes any proxy listener or
// Fusion TUN bridge, and clears ingress state.
func (d *Daemon) stopFusion() {
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	proxy := d.fusion.proxy
	ext := d.fusion.externalMux
	ft := d.detachFusionTUNLocked()
	if mux != nil {
		mux.OnComputerActivity(nil)
	}
	if d.fusion.exitTimer != nil {
		d.fusion.exitTimer.Stop()
		d.fusion.exitTimer = nil
	}
	d.fusion.exitInput = fusionExitInput{}
	d.fusion.exitDeadline = time.Time{}
	d.fusion.mux = nil
	d.fusion.proxy = nil
	d.fusion.externalMux = false
	d.fusion.ingress = ""
	d.fusion.warning = ""
	d.fusion.device = ""
	d.fusion.proxyAddr = ""
	d.fusion.err = ""
	d.fusion.exitNet = ""
	d.fusion.exitNode = ""
	d.fusion.exitRouted = false
	d.fusion.exitIPv6Bypassed = false
	d.fusion.exitErr = ""
	d.fusion.mu.Unlock()
	closeFusionTUN(ft)
	if proxy != nil {
		_ = proxy.Close()
	}
	if mux != nil && !ext {
		mux.CloseIngress()
	}
}

// rebuildAllWorkers retires drained workers before creating any new owner of their routes.
// Notes: the caller holds lifecycle, has stopped the engines and reconciles stored intent afterwards.
func (d *Daemon) rebuildAllWorkers() {
	d.mu.Lock()
	olds := d.workers
	d.workers = map[string]*workerEntry{}
	d.ports = map[int]string{}
	d.mu.Unlock()

	for _, e := range olds {
		e.cancel()
	}
	for _, e := range olds {
		<-e.w.Done()
	}
	for _, p := range d.store.List() {
		d.addWorker(p.ID)
	}
}

// fusionCheckPrivilege enforces Fusion Mode's pre-start rules: every engine
// runs in userspace behind EasyTier-MyGo's managed network, so no per-network
// TUN privilege or single-Tailscale-TUN cap applies; helper path-safety rules
// still apply when running in the privileged helper.
func (d *Daemon) fusionCheckPrivilege(id, text string) error {
	if p, err := d.store.Get(id); err == nil && p.EngineKind() == profiles.EngineTailscale {
		// Fusion runs Tailscale in userspace; no TUN/system-Tailscale clash.
		return d.checkTailscaleFusion(id, text)
	}
	if d.opts.Host == localapi.HostHelper {
		if err := checkHelperSafety(text); err != nil {
			return &supervisor.ConfigError{Detail: err.Error()}
		}
	}
	return nil
}

// fusionTailscaleExits lists exit candidates for a Tailscale network in Fusion
// Mode: every running tailnet's offered exit nodes are selectable on all OSes
// (including macOS and No-Privileges proxy mode) without touching OS routes
// from tailscaled.
func (d *Daemon) fusionTailscaleExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	if st.Tailscale == nil || st.Tailscale.State != "Running" {
		return nil
	}
	var out []localapi.ExitCandidate
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || !peer.ExitOption || peer.NodeID == "" {
			continue
		}
		out = append(out, localapi.ExitCandidate{
			Node:       peer.NodeID,
			Hostname:   peer.Name(),
			Addr:       peer.IPv4,
			Online:     !peer.Offline,
			Capability: "offered",
			Selectable: true,
		})
	}
	return out
}

// fusionEasyTierExits lists exit candidates for an EasyTier network in Fusion
// Mode: non-mini EasyTier networks are selectable even though easytier-core
// runs in userspace (no_tun) behind netmux.
func (d *Daemon) fusionEasyTierExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	sum, err := configdoc.Parse(d.runningText(p.ID, st.Applied))
	if err != nil {
		return nil
	}
	reason := ""
	if p.Mini {
		reason = "mini"
	}
	online := map[string]bool{}
	var peers []localapi.ExitCandidate
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || peer.PublicServer {
			continue
		}
		ip := peer.IPv4
		if pfx, err := netip.ParsePrefix(ip); err == nil {
			ip = pfx.Addr().String()
		}
		if _, err := netip.ParseAddr(ip); err != nil {
			continue
		}
		online[ip] = true
		peers = append(peers, localapi.ExitCandidate{
			Node:       ip,
			Hostname:   peer.Hostname,
			Addr:       ip,
			Online:     true,
			Capability: "unknown",
			Selectable: reason == "",
			Reason:     reason,
		})
	}
	var out []localapi.ExitCandidate
	if len(sum.ExitNodes) > 0 {
		list := localapi.ExitCandidate{
			Node:       "",
			Hostname:   strings.Join(sum.ExitNodes, ", "),
			Capability: "list",
			Selectable: reason == "",
			Reason:     reason,
		}
		for _, ip := range sum.ExitNodes {
			list.Online = list.Online || online[ip]
		}
		out = append(out, list)
	}
	return append(out, peers...)
}

// syncFusionBackend updates netmux's routing table from worker id's latest
// observed status and peer list (no-op in Independent Mode or on Android where
// in-process engines feed netmux directly via SetRangesWithPeers).
func (d *Daemon) syncFusionBackend(id string) {
	if !d.isFusion() {
		return
	}
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	ext := d.fusion.externalMux
	port := d.fusion.bridgePorts[id]
	d.fusion.mu.Unlock()
	if mux == nil || ext {
		return
	}
	defer d.checkFusionExit(mux)
	p, err := d.store.Get(id)
	if err != nil {
		mux.RemoveBackend(id)
		return
	}
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e == nil {
		mux.RemoveBackend(id)
		return
	}
	detail := e.w.Detail()
	st := detail.Status
	switch st.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
	default:
		if st.State == localapi.StateStopped || st.State == localapi.StateFailed {
			mux.RemoveBackend(id)
		}
		return
	}
	acceptRoutes := true
	if p.EngineKind() == profiles.EngineTailscale {
		acceptRoutes = d.routeDocOf(p, st.Applied).acceptRoutes
	}
	spec := backendSpecFromDetail(p, st, detail, port, acceptRoutes)
	mux.UpsertBackend(spec)
}

// removeFusionBackend removes a deleted or stopped network from netmux.
func (d *Daemon) removeFusionBackend(id string) {
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	delete(d.fusion.bridgePorts, id)
	d.fusion.mu.Unlock()
	if mux != nil {
		mux.RemoveBackend(id)
		d.checkFusionExit(mux)
	}
}

// fusionExitInput mirrors the desktop reconciler's normalized routing inputs.
type fusionExitInput struct {
	network, node   string
	running, online bool
	unknown         bool // no EasyTier peer evidence for this selection
	uris, remotes   []string
}

// matchesChoice rejects work collected before a user changed the network or exit peer.
func (in fusionExitInput) matchesChoice(ch localapi.ExitChoice) bool {
	return in.network == ch.Network && in.node == ch.Node
}

// exitDue compares reachability independently of the backend prefix table.
// Caller holds fusion.mu. Unrelated changes cannot extend offline grace.
func (f *fusionState) exitDue(in fusionExitInput, now time.Time) bool {
	prev := f.exitInput
	sameChoice := prev.network == in.network && prev.node == in.node
	// A confirmed loss still owns its original grace deadline, even if the
	// next publication or the timer callback finds no usable peer sample.
	if sameChoice && in.running && in.unknown && prev.running && !prev.online && !prev.unknown && !f.exitDeadline.IsZero() {
		in = prev
	}
	same := sameChoice && prev.running == in.running && prev.online == in.online && prev.unknown == in.unknown
	expired := !f.exitDeadline.IsZero() && !now.Before(f.exitDeadline)
	if same && !expired && slices.Equal(prev.uris, in.uris) && slices.Equal(prev.remotes, in.remotes) {
		return false
	}
	f.exitInput = in
	if !same || expired {
		f.exitDeadline = time.Time{}
		if in.running && !in.unknown {
			if in.online {
				f.exitDeadline = now.Add(5 * time.Minute)
			} else if !same || f.exitRouted {
				f.exitDeadline = now.Add(exitroute.DefaultOfflineGrace + time.Second)
			}
		}
	}
	return true
}

// checkFusionExit schedules desktop reconciliation only on changed inputs,
// offline grace expiry or underlay DNS refresh. Android owns its own exit state.
func (d *Daemon) checkFusionExit(mux *netmux.Mux) {
	if !d.opts.Privileged || d.opts.Host == localapi.HostAndroid {
		return
	}
	desktop, ok := any(d).(interface{ fusionExitObservation() fusionExitInput })
	if !ok {
		return
	}
	if _, due := d.scheduleFusionExit(mux, desktop.fusionExitObservation()); due {
		d.wakeFusionExit()
	}
}

// scheduleFusionExit shares deadlines between route publications, timer wakes and direct exit changes.
func (d *Daemon) scheduleFusionExit(mux *netmux.Mux, in fusionExitInput) (fusionExitInput, bool) {
	f := &d.fusion
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mux != mux || f.tun == nil || !in.matchesChoice(d.exitChoice()) {
		return in, false
	}
	if !f.exitDue(in, time.Now()) {
		return f.exitInput, false
	}
	if f.exitTimer != nil {
		f.exitTimer.Stop()
		f.exitTimer = nil
	}
	if mux != nil && !f.exitDeadline.IsZero() {
		f.exitTimer = time.AfterFunc(time.Until(f.exitDeadline), func() { d.checkFusionExit(mux) })
	}
	return f.exitInput, true
}

// backendSpecFromDetail constructs a Desktop Fusion netmux.BackendSpec from a
// running worker's observed NetworkStatus and NetworkDetail.
// Inputs: acceptRoutes controls whether peer-advertised subnets are routed
// (always true for non-mini EasyTier; reflects accept_routes for Tailscale).
// Notes: Desktop Fusion installs exact online remote peer host routes (/32 and
// /128) plus explicitly accepted shared subnets—never blanket 100.64.0.0/10,
// fd7a:115c:a1e0::/48, or local /24 mesh subnets—so userspace SOCKS5 engines
// cannot fall back to OS SystemDial and loop traffic back into the Fusion TUN.
func backendSpecFromDetail(p profiles.Profile, st localapi.NetworkStatus, detail localapi.NetworkDetail, bridgePort int, acceptRoutes bool) netmux.BackendSpec {
	spec := netmux.BackendSpec{
		ID:          p.ID,
		Name:        p.Name,
		Engine:      string(p.EngineKind()),
		ReceiveOnly: p.Mini,
		UDPAssoc:    p.EngineKind() == profiles.EngineTailscale,
	}
	if bridgePort > 0 && !p.Mini {
		spec.SOCKS5 = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(bridgePort))
	}
	tailscale := p.EngineKind() == profiles.EngineTailscale
	tsRunning := !tailscale || st.Tailscale == nil || st.Tailscale.State == "Running"
	for _, peer := range detail.Peers {
		if peer.Local {
			if pfx, ok := parsePeerPrefix(peer.IPv4, 24); ok {
				spec.SelfV4 = pfx.Addr()
				spec.Addrs = append(spec.Addrs, pfx)
			}
			if pfx, ok := parsePeerPrefix(peer.IPv6, 128); ok {
				spec.SelfV6 = pfx.Addr()
				spec.Addrs = append(spec.Addrs, pfx)
			}
			continue
		}
		if !tsRunning || peer.PublicServer || peer.Offline {
			continue
		}
		if a, ok := parsePeerAddr(peer.IPv4); ok {
			spec.Peers = append(spec.Peers, a)
		}
		if a, ok := parsePeerAddr(peer.IPv6); ok {
			spec.Peers = append(spec.Peers, a)
		}
		if acceptRoutes && !p.Mini {
			for _, sub := range peer.Subnets {
				if pfx, err := netip.ParsePrefix(sub); err == nil && pfx.IsValid() && pfx.Bits() > 0 {
					spec.Routes = append(spec.Routes, pfx.Masked())
				}
			}
		}
	}
	return spec
}

func parsePeerPrefix(raw string, defaultBits int) (netip.Prefix, bool) {
	if raw == "" {
		return netip.Prefix{}, false
	}
	if pfx, err := netip.ParsePrefix(raw); err == nil && pfx.IsValid() {
		return pfx, true
	}
	if a, err := netip.ParseAddr(raw); err == nil && a.IsValid() {
		return netip.PrefixFrom(a.Unmap(), defaultBits), true
	}
	return netip.Prefix{}, false
}

func parsePeerAddr(raw string) (netip.Addr, bool) {
	if raw == "" {
		return netip.Addr{}, false
	}
	if pfx, err := netip.ParsePrefix(raw); err == nil && pfx.IsValid() {
		return pfx.Addr().Unmap(), true
	}
	if a, err := netip.ParseAddr(raw); err == nil && a.IsValid() {
		return a.Unmap(), true
	}
	return netip.Addr{}, false
}

// fusionAddresses returns only the current installed helper adapter's addresses.
func (d *Daemon) fusionAddresses() (netmux.Addresses, bool) {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	if d.fusion.mux == nil || d.fusion.tun == nil {
		return netmux.Addresses{}, false
	}
	return d.fusion.mux.Addresses(), true
}

// fusionStatus constructs the current localapi.FusionStatus snapshot, enriching
// any active route conflicts with human-readable network names.
func (d *Daemon) fusionStatus() *localapi.FusionStatus {
	mode := d.effectiveNetworkMode()
	st := &localapi.FusionStatus{
		Active: mode == localapi.ModeFusion,
		Mode:   mode,
	}
	if !st.Active {
		return st
	}
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	st.Ingress = d.fusion.ingress
	st.Device = d.fusion.device
	st.ProxyAddr = d.fusion.proxyAddr
	st.Error = d.fusion.err
	st.Warning = d.fusion.warning
	d.adapterStatusLocked(st)
	d.fusion.mu.Unlock()

	var raw []netmux.Conflict
	if cp, ok := d.opts.Tun.(interface{ Conflicts() []netmux.Conflict }); ok {
		raw = cp.Conflicts()
	} else if mux != nil {
		raw = mux.Conflicts()
	}
	if len(raw) == 0 {
		return st
	}
	names := map[string]string{}
	if d.store != nil {
		for _, p := range d.store.List() {
			names[p.ID] = p.Name
		}
	}
	st.Conflicts = make([]localapi.RouteConflict, 0, len(raw))
	for _, c := range raw {
		rc := localapi.RouteConflict{
			Target:     c.Target,
			Winner:     c.Winner,
			WinnerName: names[c.Winner],
			Shadowed:   slices.Clone(c.Shadowed),
		}
		for _, sid := range c.Shadowed {
			rc.ShadowedNames = append(rc.ShadowedNames, names[sid])
		}
		st.Conflicts = append(st.Conflicts, rc)
	}
	return st
}
