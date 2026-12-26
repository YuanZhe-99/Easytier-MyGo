package daemon

import (
	"context"
	"net"
	"net/netip"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

var _ bridge.ScopedSOCKS5Handler = (*daemonBridgeProvider)(nil)

// bridgeMux snapshots the actual Fusion ingress without changing system routes.
func (d *Daemon) bridgeMux() *netmux.Mux {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	return d.fusion.mux
}

// bridgeWorkerReady excludes an engine still signing in or waiting for authorization.
func bridgeWorkerReady(st localapi.NetworkStatus) bool {
	return (st.State == localapi.StateConnected || st.State == localapi.StateDegraded) && (st.Tailscale == nil || st.Tailscale.State == "Running")
}

// bridgeNetworkCapabilities returns scoped egress, virtual/TUN ingress and the
// desktop proxy endpoint used to check ownership and native forwarding policy.
func (d *Daemon) bridgeNetworkCapabilities(prof profiles.Profile, st localapi.NetworkStatus, connected bool) (bool, bool, netip.AddrPort) {
	if !connected || !bridgeWorkerReady(st) {
		return false, false, netip.AddrPort{}
	}
	if d.opts.Host == localapi.HostAndroid || d.isFusion() {
		mux := d.bridgeMux()
		if mux == nil {
			return false, false, netip.AddrPort{}
		}
		b := mux.Table().Backend(prof.ID)
		if b == nil {
			return false, false, netip.AddrPort{}
		}
		// Desktop Fusion TUN intercepts outbound flows into engine proxies.
		// It does not prove a reverse path to a sibling application's listener.
		inbound := false
		if d.opts.Host == localapi.HostAndroid {
			inbound = d.opts.UserspaceStack != nil && mux.LocalStack() == d.opts.UserspaceStack && mux.CanReceiveTCP(prof.ID)
			if !inbound {
				return false, false, netip.AddrPort{}
			}
		}
		prx := netmux.Proxy{Mux: mux, CurrentBackend: func() *netmux.BackendRef { return b }}
		return !prof.Mini && prx.BindNetwork(prof.ID) == nil, inbound, b.Spec.SOCKS5
	}
	doc := d.routeDocOf(prof, st.Applied)
	return !prof.Mini && !doc.tun && doc.socks5.Addr().IsLoopback() && doc.socks5.Port() != 0, doc.tun && d.opts.Privileged, doc.socks5
}

// scopedPeerAddresses resolves only unique peer names from the selected worker.
// Never send a private name to another network or the system resolver.
func scopedPeerAddresses(peers []localapi.PeerInfo, host string) []netip.Addr {
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "" {
		return nil
	}
	var out []netip.Addr
	for _, peer := range peers {
		if peer.Local || peer.PublicServer || peer.Offline || (name != trimDNSName(peer.DNSName) && name != trimDNSName(peer.NodeName)) {
			continue
		}
		if out != nil {
			return nil
		}
		out = make([]netip.Addr, 0, 2)
		for _, raw := range []string{peer.IPv4, peer.IPv6} {
			if a, ok := parsePeerAddr(raw); ok {
				out = append(out, a.Unmap())
			}
		}
	}
	return out
}

// PrepareSOCKS5 pins the running worker and transport before the bridge receipt.
// Resources such as sockets and Android stacks are acquired only after upgrade.
func (p *daemonBridgeProvider) PrepareSOCKS5(ctx context.Context, caller bridge.Caller, id string) (func(net.Conn) error, error) {
	d := p.d
	unavailable := &bridge.APIError{Code: bridge.CodeUnsupported, Message: "network proxy unavailable"}
	android := d.opts.Host == localapi.HostAndroid
	if android != caller.TrustedAndroid {
		return nil, &bridge.APIError{Code: bridge.CodeForbidden, Message: "invalid bridge transport"}
	}
	if d.store == nil || id == "" {
		return nil, unavailable
	}
	e, prof, fail := d.lookup(id)
	if fail != nil || prof.Mini || prof.ID != id {
		return nil, unavailable
	}
	first := e.w.Status()
	fusion := android || d.isFusion()
	mux := d.bridgeMux()
	current := func(st localapi.NetworkStatus) bool {
		if !bridgeWorkerReady(st) || st.Applied != first.Applied || !st.StartedAt.Equal(first.StartedAt) || ctx.Err() != nil {
			return false
		}
		d.mu.Lock()
		active := d.settings.AppBridgeEnabled() && d.workers[id] == e
		d.mu.Unlock()
		return active && (android || d.isFusion() == fusion)
	}
	if !current(first) {
		return nil, unavailable
	}
	prx := &netmux.Proxy{Logf: d.opts.Logf, DNSGeneration: d.dns.ResolutionGeneration}
	prx.Resolve = func(_ context.Context, host string) ([]netip.Addr, string, bool) {
		detail := e.w.Detail()
		if !current(detail.Status) {
			return nil, id, true
		}
		d.decorateDNS(&detail, id)
		return scopedPeerAddresses(detail.Peers, host), id, true
	}
	if fusion {
		if mux == nil || android && (d.opts.UserspaceStack == nil || mux.LocalStack() != d.opts.UserspaceStack) {
			return nil, unavailable
		}
		prx.Mux = mux
		prx.CurrentBackend = func() *netmux.BackendRef {
			live := d.bridgeMux()
			if live != mux || !current(e.w.Status()) {
				return nil
			}
			b := mux.Table().Backend(id)
			if android && (b == nil || b.Link == nil) {
				return nil
			}
			return b
		}
	} else {
		doc := d.routeDocOf(prof, first.Applied)
		if doc.tun || !doc.socks5.Addr().IsLoopback() || doc.socks5.Port() == 0 {
			return nil, unavailable
		}
		prx.CurrentBackend = func() *netmux.BackendRef {
			detail := e.w.Detail()
			if !current(detail.Status) {
				return nil
			}
			spec := backendSpecFromDetail(prof, detail.Status, detail, 0, false)
			spec.SOCKS5 = doc.socks5
			return &netmux.BackendRef{ID: id, Spec: spec, SelfV4: spec.SelfV4, SelfV6: spec.SelfV6}
		}
	}
	if prx.BindNetwork(id) != nil {
		return nil, unavailable
	}
	return func(conn net.Conn) error { prx.ServeSOCKS5Stream(ctx, conn, true); return nil }, nil
}
