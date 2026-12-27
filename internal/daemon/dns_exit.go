package daemon

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

type physIfCache struct {
	mu      sync.Mutex
	ifIndex int
	ifName  string
	at      time.Time
}

const physIfTTL = 5 * time.Second

// dnsExitTargets collects the per-network exit node targets requested by
// custom DNS entries (excluding "follow global exit", where ExitNetwork == "").
// Returns: an error if two custom DNS entries request different exit nodes on
// the same network.
func dnsExitTargets(s dnsmanager.Settings) (map[string]string, error) {
	targets := map[string]string{}
	for _, raw := range dnsmanager.EffectiveUpstreams(s) {
		if raw.Kind != dnsmanager.UpstreamCustom || raw.Route != dnsmanager.RouteExit || raw.ExitNetwork == "" {
			continue
		}
		if prev, ok := targets[raw.ExitNetwork]; ok && prev != raw.ExitNode {
			return nil, fmt.Errorf("custom DNS entries cannot use two different exit nodes on the same network")
		}
		targets[raw.ExitNetwork] = raw.ExitNode
	}
	return targets, nil
}

// checkDNSExitConflicts validates that custom DNS exit choices do not conflict
// with each other or with the global exit choice on the same network, and that
// IPv6-literal DNS servers are not assigned to EasyTier exit nodes (which are
// IPv4-only per EasyTier upstream issue #2464).
func (d *Daemon) checkDNSExitConflicts(global localapi.ExitChoice, s dnsmanager.Settings) error {
	targets, err := dnsExitTargets(s)
	if err != nil {
		return err
	}
	if global.Network != "" {
		if node, ok := targets[global.Network]; ok && node != global.Node {
			name := global.Network
			if d.store != nil {
				if p, err := d.store.Get(global.Network); err == nil && p.Name != "" {
					name = p.Name
				}
			}
			return fmt.Errorf("network %q cannot use two different exit nodes at once (global exit and custom DNS)", name)
		}
	}
	if d.store == nil {
		return nil
	}
	for _, raw := range dnsmanager.EffectiveUpstreams(s) {
		if raw.Kind != dnsmanager.UpstreamCustom || raw.Route != dnsmanager.RouteExit {
			continue
		}
		p, err := dnsmanager.ParseUpstream(raw.Address)
		if err != nil {
			continue
		}
		if p.AddrPort.IsValid() && p.AddrPort.Addr().Unmap().Is6() {
			netID := raw.ExitNetwork
			if netID == "" {
				netID = global.Network
			}
			if netID != "" {
				if prof, err := d.store.Get(netID); err == nil && prof.EngineKind() == profiles.EngineEasyTier {
					return fmt.Errorf("EasyTier exit nodes support IPv4 DNS servers only (%s)", raw.Address)
				}
			}
		}
	}
	return nil
}

// canCarryDNSOnlyExit reports whether network id can run a DNS-only exit node
// inside its engine without installing global OS routes.
func (d *Daemon) canCarryDNSOnlyExit(id string) bool {
	if d.store == nil {
		return false
	}
	p, err := d.store.Get(id)
	if err != nil {
		return false
	}
	if d.opts.Host == localapi.HostAndroid {
		return p.EngineKind() == profiles.EngineTailscale
	}
	if d.isFusion() {
		return !p.Mini
	}
	// Independent mode: only a Tailscale userspace network with an explicit
	// SOCKS5 proxy can forward DNS-only exit traffic without touching OS routes.
	if p.EngineKind() == profiles.EngineTailscale {
		if text, _, err := d.store.Config(id); err == nil {
			if s, err := tsdoc.Parse(text); err == nil && s.Mode == tsdoc.ModeUserspace && s.SOCKS5.IsValid() {
				return true
			}
		}
	}
	return false
}

// engineExitFor returns the exit node that network id's engine should configure
// (either because it is the computer's global exit node, or because a custom
// DNS entry uses it in userspace/Fusion mode without installing OS routes).
func (d *Daemon) engineExitFor(id string) (node string, allowLAN bool, active bool) {
	if ch := d.exitChoice(); ch.Network == id {
		return ch.Node, ch.AllowLAN, true
	}
	if d.dns == nil || !d.canCarryDNSOnlyExit(id) {
		return "", false, false
	}
	targets, err := dnsExitTargets(d.dns.Settings())
	if err != nil {
		return "", false, false
	}
	if n, ok := targets[id]; ok {
		return n, false, true
	}
	return "", false, false
}

// applyDNSExits updates any running network whose DNS-only exit assignment
// changed after DNS settings were updated.
func (d *Daemon) applyDNSExits(ctx context.Context, oldS, newS dnsmanager.Settings) {
	oldT, _ := dnsExitTargets(oldS)
	newT, _ := dnsExitTargets(newS)
	global := d.exitChoice()

	affected := map[string]bool{}
	for id := range oldT {
		affected[id] = true
	}
	for id := range newT {
		affected[id] = true
	}
	for id := range affected {
		if id == global.Network {
			continue // global exit already owns this network's exit target
		}
		oldNode, hadOld := oldT[id]
		newNode, hasNew := newT[id]
		if hadOld == hasNew && oldNode == newNode {
			continue
		}
		d.mu.Lock()
		e := d.workers[id]
		d.mu.Unlock()
		if e == nil || !e.running {
			continue
		}
		switch {
		case e.engine == profiles.EngineTailscale:
			wantNode := ""
			if hasNew && d.canCarryDNSOnlyExit(id) {
				wantNode = newNode
			}
			if err := e.w.SetExitNode(ctx, wantNode, false); err != nil {
				d.opts.Logf("network %s: dns exit node: %v", id, err)
			}
			e.w.Refresh()
		case !e.mini && d.isFusion() && d.opts.Host != localapi.HostAndroid:
			if err := e.w.Restart(ctx); err != nil {
				d.opts.Logf("network %s: restart for dns exit node: %v", id, err)
			}
		}
	}
}

// hasActiveGlobalExit reports whether a global exit node is currently routing
// host traffic on this desktop.
func (d *Daemon) hasActiveGlobalExit() bool {
	ch := d.exitChoice()
	if ch.Network == "" {
		return false
	}
	if d.isFusion() {
		routed, _, _ := d.fusionExitState(ch.Network)
		return routed
	}
	d.mu.Lock()
	e := d.workers[ch.Network]
	d.mu.Unlock()
	if e == nil {
		return false
	}
	st := e.w.Status()
	return st.ExitNode != nil && st.ExitNode.SystemRouted
}

// ownTUNIndices returns interface indices belonging to EasyTier MyGo's own
// TUN interfaces (Fusion TUN and any running Independent TUN networks).
func (d *Daemon) ownTUNIndices() map[int]bool {
	out := map[int]bool{}
	if d.exitBackend == nil {
		return out
	}
	if a, ok := d.fusionAddresses(); ok {
		if idx, _, found := d.exitBackend.FindTUN(a.IPv4.Addr()); found && idx > 0 {
			out[idx] = true
		}
	}
	d.mu.Lock()
	ws := make([]*workerEntry, 0, len(d.workers))
	for _, e := range d.workers {
		ws = append(ws, e)
	}
	d.mu.Unlock()
	for _, e := range ws {
		st := e.w.Status()
		if a, ok := parsePeerAddr(st.VirtualIPv4); ok {
			if idx, _, found := d.exitBackend.FindTUN(a); found && idx > 0 {
				out[idx] = true
			}
		}
	}
	return out
}

// physInterface returns the best non-TUN IPv4 default-route interface index
// and name, cached briefly to keep direct DNS dialing cheap.
func (d *Daemon) physInterface() (int, string) {
	if d.exitBackend == nil {
		return 0, ""
	}
	d.physIf.mu.Lock()
	if time.Since(d.physIf.at) < physIfTTL {
		idx, name := d.physIf.ifIndex, d.physIf.ifName
		d.physIf.mu.Unlock()
		return idx, name
	}
	d.physIf.mu.Unlock()

	routes, err := d.exitBackend.ListIPv4Routes()
	if err != nil {
		return 0, ""
	}
	own := d.ownTUNIndices()
	var best exitroute.OSRoute
	found := false
	for _, r := range routes {
		if r.Prefix.Bits() != 0 || own[r.IfIndex] {
			continue
		}
		if r.IfIndex <= 0 && r.IfName == "" && !r.Gateway.IsValid() {
			continue
		}
		if !found || r.Metric < best.Metric {
			best, found = r, true
		}
	}
	idx, name := 0, ""
	if found {
		idx, name = best.IfIndex, best.IfName
	}
	d.physIf.mu.Lock()
	d.physIf.ifIndex, d.physIf.ifName, d.physIf.at = idx, name, time.Now()
	d.physIf.mu.Unlock()
	return idx, name
}

// dnsDirectDial opens a direct connection for MyGo DNS that bypasses any
// active global exit node via socket interface binding (never modifying OS
// routes). Local LAN, link-local, loopback, and running VPN targets use a
// normal dialer so they keep reaching their own interfaces.
func (d *Daemon) dnsDirectDial(ctx context.Context, network, addr string) (net.Conn, error) {
	plain := &net.Dialer{Timeout: 3 * time.Second}
	if d.opts.Host == localapi.HostAndroid || !d.opts.Privileged || !d.hasActiveGlobalExit() {
		return plain.DialContext(ctx, network, addr)
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		if ip, perr := netip.ParseAddr(host); perr == nil {
			ip = ip.Unmap()
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.Zone() != "" {
				return plain.DialContext(ctx, network, addr)
			}
			if d.dns != nil && d.dns.Registry().Table().InPrefixes(ip) {
				return plain.DialContext(ctx, network, addr)
			}
			for _, lan := range d.localNetworks(nil) {
				if lan.Prefix.Contains(ip) {
					return plain.DialContext(ctx, network, addr)
				}
			}
		}
	}
	idx, name := d.physInterface()
	if idx <= 0 && name == "" {
		return plain.DialContext(ctx, network, addr)
	}
	return dnsmanager.BindDirectDial(idx, name)(ctx, network, addr)
}

type daemonDNSExitDialer struct{ d *Daemon }

// ActiveGlobalExit returns the computer's currently selected global exit
// network ID and node ("" when no global exit is configured), allowing pooled
// DoH transports to key by the concrete exit target and never leak across
// global exit switches.
func (x daemonDNSExitDialer) ActiveGlobalExit() (string, string) {
	ch := x.d.exitChoice()
	return ch.Network, ch.Node
}

// DialExit routes one custom DNS connection through (networkID, exitNode),
// independent of the computer's global exit choice whenever the current mode
// supports it; returns ErrExitUnavailable when the target cannot be used so
// the forwarder cleanly falls back to direct.
func (x daemonDNSExitDialer) DialExit(ctx context.Context, networkID, exitNode, proto, addr string) (net.Conn, string, error) {
	d := x.d
	global := d.exitChoice()
	if networkID == "" {
		if global.Network == "" {
			return nil, "", dnsmanager.ErrExitUnavailable
		}
		networkID, exitNode = global.Network, global.Node
	}
	p, err := d.store.Get(networkID)
	if err != nil {
		return nil, "", dnsmanager.ErrExitUnavailable
	}
	d.mu.Lock()
	e := d.workers[networkID]
	d.mu.Unlock()
	if e == nil {
		return nil, "", dnsmanager.ErrExitUnavailable
	}
	st := e.w.Status()
	if !st.Run || st.State == localapi.StateStopped || st.State == localapi.StateStandby || st.State == localapi.StateFailed {
		return nil, "", dnsmanager.ErrExitUnavailable
	}
	if !d.exitPeerOnline(p, st, e, exitNode) {
		return nil, "", dnsmanager.ErrExitUnavailable
	}

	// Desktop Fusion mode (both Privileged TUN and No-Privileges proxy):
	// dial directly through backend's userspace SOCKS5 bridge without touching
	// global OS exit routes.
	if d.isFusion() && d.opts.Host != localapi.HostAndroid {
		d.fusion.mu.Lock()
		mux := d.fusion.mux
		d.fusion.mu.Unlock()
		if mux == nil {
			return nil, "", dnsmanager.ErrExitUnavailable
		}
		if p.EngineKind() == profiles.EngineEasyTier {
			if p.Mini {
				return nil, "", dnsmanager.ErrExitUnavailable
			}
			if proto == "udp" || proto == "udp4" || proto == "udp6" {
				return nil, networkID, dnsmanager.ErrExitTCPOnly
			}
			host, _, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				return nil, networkID, splitErr
			}
			ip, ipErr := netip.ParseAddr(host)
			if ipErr != nil {
				return nil, networkID, dnsmanager.ErrExitNeedsIP
			}
			if ip.Unmap().Is6() {
				return nil, networkID, dnsmanager.ErrExitUnavailable
			}
			c, err := mux.DialBackend(ctx, networkID, "tcp", addr)
			return c, networkID, err
		}
		if p.EngineKind() == profiles.EngineTailscale {
			if st.Tailscale == nil || st.Tailscale.State != "Running" {
				return nil, "", dnsmanager.ErrExitUnavailable
			}
			c, err := mux.DialBackend(ctx, networkID, proto, addr)
			return c, networkID, err
		}
		return nil, "", dnsmanager.ErrExitUnavailable
	}

	// Android (always Fusion): Tailscale uses in-process tsnet.Dial; EasyTier
	// uses the active global exit path when it owns the exit route.
	if d.opts.Host == localapi.HostAndroid {
		if p.EngineKind() == profiles.EngineTailscale {
			if st.Tailscale == nil || st.Tailscale.State != "Running" {
				return nil, "", dnsmanager.ErrExitUnavailable
			}
			if dialer, ok := d.opts.TailscaleHost.(interface {
				Dial(ctx context.Context, id, network, addr string) (net.Conn, error)
			}); ok {
				c, err := dialer.Dial(ctx, networkID, proto, addr)
				return c, networkID, err
			}
			return nil, "", dnsmanager.ErrExitUnavailable
		}
		if global.Network == networkID && global.Node == exitNode && st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive {
			var dialer net.Dialer
			c, err := dialer.DialContext(ctx, proto, addr)
			return c, networkID, err
		}
		return nil, "", dnsmanager.ErrExitUnavailable
	}

	// Desktop Independent mode:
	// 1) If this target is the active global OS-routed exit node, an unbound
	// dialer leaves through its TUN automatically.
	if global.Network == networkID && global.Node == exitNode && st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive && st.ExitNode.SystemRouted {
		dialer := &net.Dialer{Timeout: 3 * time.Second}
		c, err := dialer.DialContext(ctx, proto, addr)
		return c, networkID, err
	}
	// 2) Userspace Tailscale network with its own SOCKS5 proxy.
	if p.EngineKind() == profiles.EngineTailscale && st.Tailscale != nil && st.Tailscale.State == "Running" {
		if s, err := tsdoc.Parse(d.runningText(networkID, st.Applied)); err == nil && s.Mode == tsdoc.ModeUserspace && s.SOCKS5.IsValid() {
			host, portStr, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				return nil, networkID, splitErr
			}
			port, perr := strconv.ParseUint(portStr, 10, 16)
			if perr != nil {
				return nil, networkID, perr
			}
			switch proto {
			case "udp", "udp4", "udp6":
				ip, ierr := netip.ParseAddr(host)
				if ierr != nil {
					return nil, networkID, dnsmanager.ErrExitNeedsIP
				}
				c, err := netmux.DialSOCKS5UDP(ctx, s.SOCKS5, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
				return c, networkID, err
			default:
				c, err := netmux.DialSOCKS5TCP(ctx, s.SOCKS5, host, uint16(port))
				return c, networkID, err
			}
		}
	}
	return nil, "", dnsmanager.ErrExitUnavailable
}

// exitPeerOnline reports whether the requested exit node on network p is
// currently online.
func (d *Daemon) exitPeerOnline(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry, exitNode string) bool {
	if p.EngineKind() == profiles.EngineTailscale {
		if st.Tailscale == nil || st.Tailscale.State != "Running" || exitNode == "" {
			return false
		}
		for _, peer := range e.w.Detail().Peers {
			if !peer.Local && peer.NodeID == exitNode {
				return !peer.Offline && peer.ExitOption
			}
		}
		return false
	}
	if p.Mini {
		return false
	}
	var wantList []string
	if exitNode == "" {
		if sum, err := configdoc.Parse(d.runningText(p.ID, st.Applied)); err == nil {
			wantList = sum.ExitNodes
		}
		if len(wantList) == 0 {
			return false
		}
	}
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || peer.PublicServer || peer.Offline {
			continue
		}
		a, ok := parsePeerAddr(peer.IPv4)
		if !ok {
			continue
		}
		ip := a.String()
		if exitNode != "" {
			if ip == exitNode {
				return true
			}
			continue
		}
		if slices.Contains(wantList, ip) {
			return true
		}
	}
	return false
}

// dnsExitCandidates lists exit nodes across running networks annotated with
// DNS-specific selectability in the current run mode and network mode.
func (d *Daemon) dnsExitCandidates() []dnsmanager.DNSExitCandidate {
	page := d.exitPage()
	if page == nil {
		return nil
	}
	global := page.Choice
	out := make([]dnsmanager.DNSExitCandidate, 0, len(page.Candidates))
	for _, c := range page.Candidates {
		dc := dnsmanager.DNSExitCandidate{
			Network:     c.Network,
			NetworkName: c.NetworkName,
			Engine:      c.Engine,
			Node:        c.Node,
			Hostname:    c.Hostname,
			Addr:        c.Addr,
			Online:      c.Online,
			Global:      c.Active,
		}
		if global.Network == c.Network && global.Node != c.Node {
			dc.Selectable, dc.Reason = false, "exit-conflict"
			out = append(out, dc)
			continue
		}
		switch {
		case d.opts.Host == localapi.HostAndroid:
			if c.Engine == string(profiles.EngineTailscale) {
				dc.Selectable = true
			} else if c.Active {
				dc.Selectable = true
			} else {
				dc.Selectable, dc.Reason = false, "android-global-only"
			}
		case d.isFusion():
			if c.Reason != "" {
				dc.Selectable, dc.Reason = false, c.Reason
			} else {
				dc.Selectable = true
			}
		default:
			// Independent mode: active global exit or userspace Tailscale with SOCKS5.
			if c.Active {
				dc.Selectable = true
			} else if c.Engine == string(profiles.EngineTailscale) && d.canCarryDNSOnlyExit(c.Network) {
				dc.Selectable = true
			} else if c.Reason == "mini" {
				dc.Selectable, dc.Reason = false, "mini"
			} else {
				dc.Selectable, dc.Reason = false, "needs-fusion"
			}
		}
		out = append(out, dc)
	}
	return out
}

// dnsUpstreamState reports whether an exit-routed custom DNS entry is
// currently falling back to a direct connection, and why.
func (d *Daemon) dnsUpstreamState(entry dnsmanager.UpstreamEntry) (directFallback bool, reason string) {
	if entry.Kind != dnsmanager.UpstreamCustom || entry.Route != dnsmanager.RouteExit {
		return false, ""
	}
	global := d.exitChoice()
	netID, node := entry.ExitNetwork, entry.ExitNode
	if netID == "" {
		if global.Network == "" {
			return true, "no-global-exit"
		}
		netID, node = global.Network, global.Node
	}
	p, err := d.store.Get(netID)
	if err != nil {
		return true, "network-missing"
	}
	d.mu.Lock()
	e := d.workers[netID]
	d.mu.Unlock()
	if e == nil {
		return true, "network-stopped"
	}
	st := e.w.Status()
	if !st.Run || st.State == localapi.StateStopped || st.State == localapi.StateStandby || st.State == localapi.StateFailed {
		return true, "network-stopped"
	}
	if global.Network == netID && global.Node != node {
		return true, "exit-conflict"
	}
	if !d.isFusion() && d.opts.Host != localapi.HostAndroid {
		isActiveGlobal := global.Network == netID && global.Node == node && st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive && st.ExitNode.SystemRouted
		if !isActiveGlobal && !d.canCarryDNSOnlyExit(netID) {
			return true, "needs-fusion"
		}
	}
	if d.opts.Host == localapi.HostAndroid && p.EngineKind() == profiles.EngineEasyTier {
		if !(global.Network == netID && global.Node == node && st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive) {
			return true, "android-global-only"
		}
	}
	if !d.exitPeerOnline(p, st, e, node) {
		return true, "peer-offline"
	}
	return false, ""
}
