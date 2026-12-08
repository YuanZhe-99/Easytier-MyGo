//go:build !android

package daemon

import (
	"net/netip"
	"path/filepath"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// fusionTUN holds Desktop Privileged Fusion Mode's single TUN bridge and
// split-default exit route manager.
type fusionTUN struct {
	bridge  *netmux.TUNBridge
	exitMgr *exitroute.Manager
}

// startFusionTUNLocked creates EasyTier-MyGo's single Desktop Fusion TUN
// interface (etmygo0 / utun / EasyTier MyGo) and binds route and exit-route
// reconciliation to d.fusion.mux (caller holds d.fusion.mu).
func (d *Daemon) startFusionTUNLocked() {
	if d.fusion.tun != nil {
		d.closeFusionTUNLocked()
	}
	br, err := netmux.StartTUNBridge(d.fusion.mux, d.opts.Logf)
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

func (d *Daemon) closeFusionTUNLocked() {
	ft := d.fusion.tun
	d.fusion.tun = nil
	d.fusion.device = ""
	if ft == nil {
		return
	}
	if ft.exitMgr != nil {
		ft.exitMgr.Clear()
	}
	if ft.bridge != nil {
		_ = ft.bridge.Close()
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
	d.fusion.mu.Unlock()
	if ft == nil || ft.exitMgr == nil {
		return
	}

	ch := d.exitChoice()
	if ch.Network == "" {
		ft.exitMgr.Sync(exitroute.SyncInput{Active: false})
		return
	}
	online := d.fusionExitPeerOnline(ch)
	uris, remotes := d.fusionUnderlay()
	configured := []string{ch.Node}
	if ch.Node == "" {
		configured = []string{ch.Network}
	}
	out := ft.exitMgr.Sync(exitroute.SyncInput{
		Active:          true,
		Privileged:      true,
		AutoRoute:       true,
		TUNPrefix:       netip.PrefixFrom(netmux.FusionIPv4, 32),
		ConfiguredExits: configured,
		ExitPeerOnline:  online,
		PeerURIs:        uris,
		RemoteAddrs:     remotes,
	})
	if out.Error != "" {
		d.opts.Logf("fusion exit route: %s", out.Error)
	}
}

// fusionExitPeerOnline reports whether the chosen Fusion exit node is online.
func (d *Daemon) fusionExitPeerOnline(ch localapi.ExitChoice) bool {
	if ch.Network == "" {
		return false
	}
	d.mu.Lock()
	e := d.workers[ch.Network]
	d.mu.Unlock()
	if e == nil {
		return false
	}
	st := e.w.Status()
	if !st.Run || st.State == localapi.StateStopped {
		return false
	}
	if e.engine == profiles.EngineTailscale {
		return st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive
	}
	// EasyTier: verify the chosen peer IP (or any online peer when using document list) is reachable.
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || peer.PublicServer || peer.Offline {
			continue
		}
		if ch.Node == "" {
			return true
		}
		if a, ok := parsePeerAddr(peer.IPv4); ok && a.String() == ch.Node {
			return true
		}
	}
	return false
}

// fusionUnderlay collects peer URIs and remote connection addresses across all
// running EasyTier and Tailscale networks so every engine's encrypted underlay
// tunnels bypass the Fusion TUN while an exit node is active.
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
		if st.Tailscale.ControlHost != "" {
			peerURIs = append(peerURIs, "https://"+st.Tailscale.ControlHost)
		} else {
			peerURIs = append(peerURIs, "https://controlplane.tailscale.com")
		}
	}
	return peerURIs, remoteAddrs
}
