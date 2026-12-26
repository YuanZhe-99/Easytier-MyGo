//go:build !android

package daemon

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

// fusionHooks holds optional Desktop Fusion test overrides (nil uses defaults).
type fusionHooks struct {
	startTUN       func(*netmux.Mux, func(string, ...any)) (*netmux.TUNBridge, error)
	diagnoseWintun func(privileged, failed bool, logf func(string, ...any))
}

// fusionTUN holds Desktop Privileged Fusion Mode's single TUN bridge,
// split-default exit route manager, and coalesced background exit-sync loop.
type fusionTUN struct {
	bridge     *netmux.TUNBridge
	exitMgr    *exitroute.Manager
	exitWake   chan struct{}
	exitCancel context.CancelFunc
	exitWG     sync.WaitGroup
}

// startFusionTUNLocked creates EasyTier-MyGo's single Desktop Fusion TUN
// interface (etmygo0 / utun / EasyTier MyGo) and binds route and exit-route
// reconciliation to d.fusion.mux (caller holds d.fusion.mu). Wintun setup
// failures trigger diagnostics and one retry without removing drivers or adapters.
func (d *Daemon) startFusionTUNLocked() {
	startTUN := d.fusion.hooks.startTUN
	if startTUN == nil {
		startTUN = netmux.StartTUNBridge
	}
	diagnoseWintun := d.fusion.hooks.diagnoseWintun
	if diagnoseWintun == nil {
		diagnoseWintun = supervisor.HealBrokenWintun
	}
	diagnoseWintun(d.opts.Privileged, false, d.opts.Logf)
	br, err := startTUN(d.fusion.mux, d.opts.Logf)
	if err != nil && supervisor.IsWintunSetupError(err.Error()) {
		d.opts.Logf("fusion TUN: Wintun setup failed (%v). Retrying once after diagnostics.", err)
		diagnoseWintun(d.opts.Privileged, true, d.opts.Logf)
		br, err = startTUN(d.fusion.mux, d.opts.Logf)
	}
	if err != nil {
		d.fusion.device = ""
		d.fusion.err = err.Error()
		d.opts.Logf("fusion TUN: %v", err)
		return
	}
	ft := &fusionTUN{bridge: br}
	if d.exitBackend != nil {
		ft.exitMgr = exitroute.NewManager(exitroute.ManagerConfig{
			NetworkID: "_fusion",
			Dir:       filepath.Join(d.opts.StateDir, "run", "_fusion"),
			Backend:   d.exitBackend,
		})
		ft.exitWake = make(chan struct{}, 1)
		ectx, ecancel := context.WithCancel(context.Background())
		ft.exitCancel = ecancel
		ft.exitWG.Add(1)
		go func() {
			defer ft.exitWG.Done()
			d.runFusionExitLoop(ectx, ft)
		}()
	}
	d.fusion.tun = ft
	d.fusion.device = br.Name()
	d.fusion.err = ""
	d.fusion.mux.OnChange(func(cfg netmux.Config) {
		if err := br.SyncRoutes(cfg.Routes); err != nil {
			d.opts.Logf("fusion TUN routes: %v", err)
		}
	})
	if err := br.SyncRoutes(d.fusion.mux.Config().Routes); err != nil {
		d.opts.Logf("fusion TUN initial routes: %v", err)
	}
	d.opts.Logf("fusion TUN active on %s (%s)", br.Name(), netmux.FusionIPv4)
}

// detachFusionTUNLocked clears the daemon's active Fusion TUN references and
// returns the detached handle so the caller can stop its goroutine and close
// OS resources outside d.fusion.mu.
func (d *Daemon) detachFusionTUNLocked() *fusionTUN {
	ft := d.fusion.tun
	d.fusion.tun = nil
	d.fusion.device = ""
	d.fusion.exitNet = ""
	d.fusion.exitNode = ""
	d.fusion.exitRouted = false
	d.fusion.exitIPv6Bypassed = false
	d.fusion.exitErr = ""
	return ft
}

// closeFusionTUN stops the background exit-sync loop, withdraws Fusion split
// defaults and underlay bypasses, and closes the Fusion TUN device.
func closeFusionTUN(ft *fusionTUN) {
	if ft == nil {
		return
	}
	if ft.exitCancel != nil {
		ft.exitCancel()
	}
	ft.exitWG.Wait()
	if ft.exitMgr != nil {
		_ = ft.exitMgr.Clear()
	}
	if ft.bridge != nil {
		_ = ft.bridge.Close()
	}
}

// wakeFusionExit triggers a coalesced asynchronous exit-route reconciliation
// so worker OnChange callbacks never block on DNS resolution or OS route commands.
func (d *Daemon) wakeFusionExit() {
	if !d.isFusion() || !d.opts.Privileged || d.opts.Host == localapi.HostAndroid {
		return
	}
	d.fusion.mu.Lock()
	ft := d.fusion.tun
	d.fusion.mu.Unlock()
	if ft == nil || ft.exitWake == nil {
		return
	}
	select {
	case ft.exitWake <- struct{}{}:
	default:
	}
}

func (d *Daemon) runFusionExitLoop(ctx context.Context, ft *fusionTUN) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ft.exitWake:
			d.syncFusionExit()
		}
	}
}

// syncFusionExit reconciles safe split-default OS exit routes (0.0.0.0/1 +
// 128.0.0.0/1) and cross-network /32 underlay bypasses for Desktop Privileged
// Fusion Mode. Never modifies the physical interface's global default or LAN routes.
func (d *Daemon) syncFusionExit() {
	if !d.isFusion() || !d.opts.Privileged || d.opts.Host == localapi.HostAndroid {
		return
	}
	d.fusion.mu.Lock()
	ft := d.fusion.tun
	mux := d.fusion.mux
	d.fusion.mu.Unlock()
	if ft == nil || ft.exitMgr == nil {
		d.recordFusionExit("", "", false, false, "")
		return
	}

	in, _ := d.scheduleFusionExit(mux, d.fusionExitObservation())
	d.reconcileFusionExit(ft, in)
}

// reconcileFusionExit keeps an unchanged selection intact while peer evidence is missing.
func (d *Daemon) reconcileFusionExit(ft *fusionTUN, in fusionExitInput) {
	d.fusion.mu.Lock()
	current := d.fusion.tun == ft && in.matchesChoice(d.exitChoice())
	sameChoice := d.fusion.exitNet == in.network && d.fusion.exitNode == in.node
	prevRouted := d.fusion.exitRouted
	d.fusion.mu.Unlock()
	if !current || in.running && in.unknown && sameChoice {
		return
	}
	if !in.running || in.unknown || (!in.online && prevRouted && !sameChoice) {
		// Immediately withdraw split defaults when the chosen network stopped
		// or the user switched to a different exit peer that is not ready yet
		// (avoiding an 8-second blackhole while the new exit engine restarts).
		ft.exitMgr.Sync(exitroute.SyncInput{Active: false})
		d.recordFusionExit(in.network, in.node, false, false, "")
		return
	}
	configured := []string{in.node}
	if in.node == "" {
		configured = []string{in.network}
	}
	out := ft.exitMgr.Sync(exitroute.SyncInput{
		Active:          true,
		Privileged:      true,
		AutoRoute:       true,
		TUNPrefix:       netip.PrefixFrom(netmux.FusionIPv4, 32),
		ConfiguredExits: configured,
		ExitPeerOnline:  in.online,
		PeerURIs:        in.uris,
		RemoteAddrs:     in.remotes,
	})
	if out.Error != "" {
		d.opts.Logf("fusion exit route: %s", out.Error)
	}
	d.recordFusionExit(in.network, in.node, out.SystemRouted, out.IPv6Bypassed, out.Error)
}

// recordFusionExit stores the latest Fusion split-default route status and
// wakes the affected worker so its ExitNodeStatus updates immediately.
func (d *Daemon) recordFusionExit(netID, nodeID string, routed, ipv6Bypassed bool, errMsg string) {
	d.fusion.mu.Lock()
	// DNS and route operations can finish after a direct switch or deselection.
	if ft := d.fusion.tun; ft != nil && ft.exitMgr != nil {
		ch := d.exitChoice()
		if ch.Network != netID || ch.Node != nodeID {
			d.fusion.mu.Unlock()
			return
		}
	}
	prevNet := d.fusion.exitNet
	changed := d.fusion.exitNet != netID ||
		d.fusion.exitNode != nodeID ||
		d.fusion.exitRouted != routed ||
		d.fusion.exitIPv6Bypassed != ipv6Bypassed ||
		d.fusion.exitErr != errMsg
	d.fusion.exitNet = netID
	d.fusion.exitNode = nodeID
	d.fusion.exitRouted = routed
	d.fusion.exitIPv6Bypassed = ipv6Bypassed
	d.fusion.exitErr = errMsg
	d.fusion.mu.Unlock()
	if !changed {
		return
	}
	if netID != "" {
		d.refreshWorker(netID)
	}
	if prevNet != "" && prevNet != netID {
		d.refreshWorker(prevNet)
	}
	if d.dns != nil {
		d.dns.NotifyNetworkChange()
	}
	d.notify()
}

// fusionExitObservation reads status and peers from one committed worker snapshot.
func (d *Daemon) fusionExitObservation() fusionExitInput {
	ch := d.exitChoice()
	in := fusionExitInput{network: ch.Network, node: ch.Node}
	if ch.Network == "" {
		return in
	}
	d.mu.Lock()
	e := d.workers[ch.Network]
	d.mu.Unlock()
	if e == nil {
		return in
	}
	in = d.fusionExitPeerState(ch, e.engine, e.w.Detail())
	if in.running && !in.unknown {
		in.uris, in.remotes = d.fusionUnderlay()
	}
	return in
}

// fusionExitPeerState gives explicit stops and failures precedence over collector uncertainty.
func (d *Daemon) fusionExitPeerState(ch localapi.ExitChoice, engine profiles.Engine, detail localapi.NetworkDetail) fusionExitInput {
	in := fusionExitInput{network: ch.Network, node: ch.Node}
	st := detail.Status
	if !st.Run || st.State == localapi.StateStopped || st.State == localapi.StateStandby {
		return in
	}
	in.running = true
	if st.Lifecycle == health.LifecycleStopped || st.State == localapi.StateFailed {
		// Core exited or confirmed failed: treat exit peer as offline so
		// exitroute fails open instead of blackholing traffic over stale peers.
		return in
	}
	if engine == profiles.EngineTailscale {
		// Any non-offline, non-none ExitNode state means tailscaled reports the
		// chosen exit peer online (do not wait on ExitNodeActive to avoid a
		// circular dependency with fusion.exitRouted).
		in.online = st.ExitNode != nil &&
			st.ExitNode.State != localapi.ExitNodePeerOffline &&
			st.ExitNode.State != localapi.ExitNodeNone
		return in
	}
	if st.State == localapi.StateUnknown || st.Cause == health.CauseCollector {
		in.unknown = true
		return in
	}
	// EasyTier: verify the chosen peer IP (or an entry of the document's exit_nodes list) is online.
	var wantList []string
	if ch.Node == "" {
		if sum, err := configdoc.Parse(d.runningText(ch.Network, st.Applied)); err == nil {
			wantList = sum.ExitNodes
		}
		if len(wantList) == 0 {
			return in
		}
	}
	for _, peer := range detail.Peers {
		if peer.Local || peer.PublicServer || peer.Offline {
			continue
		}
		a, ok := parsePeerAddr(peer.IPv4)
		if !ok {
			continue
		}
		ip := a.String()
		if ip == ch.Node || slices.Contains(wantList, ip) {
			in.online = true
			break
		}
	}
	return in
}

// fusionUnderlay collects peer URIs and remote connection addresses across all
// running EasyTier and Tailscale networks (including Tailscale control plane,
// active DERP relays, peer relays, and direct endpoints) so every engine's
// encrypted underlay tunnels bypass the Fusion TUN while an exit node is active.
func (d *Daemon) fusionUnderlay() (peerURIs, remoteAddrs []string) {
	peerURIs, remoteAddrs = d.underlayFor("")
	for _, p := range d.store.List() {
		if p.EngineKind() != profiles.EngineTailscale {
			continue
		}
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if st.Tailscale == nil || !st.Run || st.State == localapi.StateStopped {
			continue
		}
		if uris, addrs := e.w.Underlay(); len(uris) > 0 || len(addrs) > 0 {
			peerURIs = append(peerURIs, uris...)
			remoteAddrs = append(remoteAddrs, addrs...)
			continue
		}
		if st.Tailscale.ControlHost != "" {
			peerURIs = append(peerURIs, "https://"+st.Tailscale.ControlHost)
		} else {
			peerURIs = append(peerURIs, "https://controlplane.tailscale.com")
		}
	}
	slices.Sort(peerURIs)
	slices.Sort(remoteAddrs)
	return slices.Compact(peerURIs), slices.Compact(remoteAddrs)
}
