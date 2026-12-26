package netmux

import (
	"context"
	"net"
	"net/netip"
	"slices"

	"github.com/YuanZhe-99/MyGo-Network/netaddr"
)

// CanReceiveTCP requires a live packet attachment and the local virtual acceptor.
func (m *Mux) CanReceiveTCP(id string) bool {
	stack := m.LocalStack()
	b := m.Table().Backend(id)
	return stack != nil && !stack.closed.Load() && b != nil && b.Link != nil && b.State == stateActive && b.attachment != 0 && (b.SelfV4.Is4() || b.SelfV6.Is6())
}

// scopedBackend bypasses priority, same-host and exit selection entirely.
func (p *Proxy) scopedBackend(id string) *BackendRef {
	if p.CurrentBackend != nil {
		return p.CurrentBackend()
	}
	if p.Mux != nil {
		return p.Mux.Table().Backend(id)
	}
	return nil
}

// BindNetwork commits one bridge stream to a specific active transport before upgrade.
func (p *Proxy) BindNetwork(id string) error {
	if id == "" || p.scope != nil {
		return ErrNoRoute
	}
	b := p.scopedBackend(id)
	if b == nil || b.ID != id || b.Spec.ReceiveOnly || b.State != stateActive {
		return ErrNoRoute
	}
	if b.Link != nil {
		if p.Mux == nil || b.attachment == 0 || (!b.SelfV4.IsValid() && !b.SelfV6.IsValid()) {
			return ErrNoRoute
		}
		if stack := p.Mux.LocalStack(); stack == nil || stack.closed.Load() {
			return ErrNoRoute
		}
	} else if b.Spec.Dial == nil && (!b.Spec.SOCKS5.Addr().IsLoopback() || b.Spec.SOCKS5.Port() == 0) {
		return ErrNoRoute
	}
	p.scope = b
	return nil
}

// scopeUDP requires a transport that implements the stream relay's datagram path.
func (p *Proxy) scopeUDP() bool {
	return p.scope.Link != nil || (p.scope.Spec.UDPAssoc && p.scope.Spec.SOCKS5.IsValid())
}

// ownsTarget permits exact peers and explicitly accepted routes only. An interface
// prefix, a DNS answer or a default exit alone cannot establish ownership.
func (b *BackendRef) ownsTarget(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.Zone() != "" || ip == FusionIPv4 || ip == FusionIPv6 || ip == DNSAddr || ip == b.SelfV4 || ip == b.SelfV6 || netaddr.IsInvalidProxyOrReservedIP(ip.AsSlice()) {
		return false
	}
	if b.Link != nil && (ip.Is4() && !b.SelfV4.Is4() || ip.Is6() && !b.SelfV6.Is6()) {
		return false
	}
	if slices.Contains(b.Spec.Peers, ip) {
		return true
	}
	for _, r := range b.Spec.Routes {
		if r.Bits() > 0 && r.Contains(ip) && !isOwnMeshPrefix(r.Masked(), b.Spec.Addrs) {
			return true
		}
	}
	return false
}

// scopedTarget checks ownership again after DNS and on every UDP write.
func (p *Proxy) scopedTarget(ip netip.Addr, hint string, udp bool) (RouteTarget, bool) {
	s := p.scope
	if s == nil || (hint != "" && hint != s.ID) || (udp && !p.scopeUDP()) {
		return RouteTarget{}, false
	}
	b := p.scopedBackend(s.ID)
	if b == nil || b.ID != s.ID || b.State != stateActive || b.Spec.ReceiveOnly || b.attachment != s.attachment || b.nat != s.nat || b.Spec.SOCKS5 != s.Spec.SOCKS5 || b.Spec.UDPAssoc != s.Spec.UDPAssoc || b.SelfV4 != s.SelfV4 || b.SelfV6 != s.SelfV6 || !b.ownsTarget(ip) {
		return RouteTarget{}, false
	}
	return RouteTarget{Backend: b, DialIP: ip.Unmap()}, true
}

// dialScoped never calls the general resolver fallback or a destination-only stack dialer.
func (p *Proxy) dialScoped(ctx context.Context, network, host string, port uint16) (net.Conn, error) {
	if port == 0 || network != "tcp" {
		return nil, ErrNoRoute
	}
	ip, err := netip.ParseAddr(host)
	ips := []netip.Addr{ip}
	if err != nil {
		if p.Resolve == nil {
			return nil, ErrNoRoute
		}
		addrs, id, handled := p.Resolve(ctx, host)
		if !handled || id != p.scope.ID {
			return nil, ErrNoRoute
		}
		ips = addrs
	}
	var last error = ErrNoRoute
	for _, addr := range ips {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, ok := p.scopedTarget(addr, p.scope.ID, false)
		if !ok {
			continue
		}
		var c net.Conn
		if target.Backend.Link != nil {
			c, last = p.dialScopedTCP(ctx, netip.AddrPortFrom(target.DialIP, port))
		} else {
			c, last = DialBackend(ctx, target.Backend, network, target.DialIP.String(), port)
		}
		if last == nil {
			return c, nil
		}
	}
	return nil, last
}
