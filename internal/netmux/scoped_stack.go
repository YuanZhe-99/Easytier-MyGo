package netmux

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// scopedStacks shares a private packet queue per active Android attachment.
// Ordinary VPN and userspace packets never enter these outbound queues.
type scopedStacks struct {
	open   atomic.Int64
	mu     sync.Mutex
	active map[uint64]*scopedStack
	ports  sync.Map // scopedPort -> *scopedSocket
}

// scopedSocket distinguishes replies from unrelated VPN traffic using the
// same local port. The peer set is bounded even for multi-target UDP streams.
type scopedSocket struct {
	stack   *scopedStack
	mu      sync.Mutex
	remotes map[netip.AddrPort]struct{}
}

// accepts records outbound destinations before transmission and matches replies.
func (s *scopedSocket) accepts(remote netip.AddrPort, outbound bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.remotes[remote]; ok {
		return true
	}
	if !outbound || len(s.remotes) >= 256 {
		return false
	}
	s.remotes[remote] = struct{}{}
	return true
}

type scopedPort struct {
	v6    bool
	proto uint8
	port  uint16
}

type scopedStack struct {
	*UserspaceStack
	mux     *Mux
	backend *BackendRef
	common  *UserspaceStack
	refs    int
}

// current returns only the original attachment, even if the same ID rejoins.
func (s *scopedStack) current() *BackendRef {
	b := s.mux.Table().Backend(s.backend.ID)
	if b == nil || b.attachment != s.backend.attachment || b.State != stateActive || b.Spec.ReceiveOnly || b.Link == nil || b.SelfV4 != s.backend.SelfV4 || b.SelfV6 != s.backend.SelfV6 || s.mux.LocalStack() != s.common || s.common.closed.Load() {
		return nil
	}
	return b
}

// pump revalidates every packet, including retransmits, without default routing.
func (s *scopedStack) pump() {
	buf := make([]byte, 65536)
	for {
		n, err := s.ReadPacket(buf)
		if err != nil {
			return
		}
		pkt := buf[:n]
		b := s.current()
		dst, ok := destination(pkt)
		if b == nil || !ok || !b.ownsTarget(dst) {
			continue
		}
		proto, port, remote, ok := parseTransportPorts(pkt)
		if !ok {
			continue
		}
		value, ok := s.mux.scoped.ports.Load(scopedPort{dst.Is6(), proto, port})
		if !ok {
			continue
		}
		socket := value.(*scopedSocket)
		if socket.stack != s || !socket.accepts(netip.AddrPortFrom(dst, remote), true) {
			continue
		}
		s.mux.writeBackend(b, pkt)
	}
}

// deliver intercepts replies only for reserved sockets on their originating link.
func (ss *scopedStacks) deliver(b *BackendRef, pkt []byte) bool {
	if ss.open.Load() == 0 {
		return false
	}
	proto, remote, port, ok := parseTransportPorts(pkt)
	if !ok {
		return false
	}
	v6 := pkt[0]>>4 == 6
	value, ok := ss.ports.Load(scopedPort{v6, proto, port})
	if !ok {
		return false
	}
	socket := value.(*scopedSocket)
	s := socket.stack
	if b.attachment != s.backend.attachment {
		return false
	}
	var src netip.Addr
	if v6 {
		src = netip.AddrFrom16([16]byte(pkt[8:24]))
	} else {
		src = netip.AddrFrom4([4]byte(pkt[12:16]))
	}
	if !socket.accepts(netip.AddrPortFrom(src, remote), false) {
		return false
	}
	if current := s.current(); current != nil && current.ownsTarget(src) {
		_ = s.WritePacket(pkt)
	}
	return true
}

// reserveSocket reserves a port in the common stack before binding it in the
// scoped stack. No SYN or datagram can leave before reply ownership is installed.
func (p *Proxy) reserveSocket(v6 bool, proto tcpip.TransportProtocolNumber) (*scopedStack, tcpip.FullAddress, tcpip.NetworkProtocolNumber, func(), error) {
	var local tcpip.FullAddress
	common := p.Mux.LocalStack()
	if common == nil || common.closed.Load() {
		return nil, local, 0, nil, ErrNoRoute
	}
	var family tcpip.NetworkProtocolNumber = ipv4.ProtocolNumber
	local.NIC = userspaceNICID
	local.Addr = tcpip.AddrFrom4(FusionIPv4.As4())
	if v6 {
		family = ipv6.ProtocolNumber
		local.Addr = tcpip.AddrFrom16(FusionIPv6.As16())
	}
	var q waiter.Queue
	ep, e := common.stack.NewEndpoint(proto, family, &q)
	if e != nil {
		return nil, local, 0, nil, ErrNoRoute
	}
	if e = ep.Bind(local); e != nil {
		ep.Close()
		return nil, local, 0, nil, ErrNoRoute
	}
	bound, e := ep.GetLocalAddress()
	if e != nil || bound.Port == 0 {
		ep.Close()
		return nil, local, 0, nil, ErrNoRoute
	}
	local.Port = bound.Port
	key := scopedPort{v6, uint8(proto), local.Port}
	ss := &p.Mux.scoped
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if _, taken := ss.ports.Load(key); taken {
		ep.Close()
		return nil, local, 0, nil, ErrNoRoute
	}
	if ss.active == nil {
		ss.active = make(map[uint64]*scopedStack)
	}
	attachment := p.scope.attachment
	s := ss.active[attachment]
	if s == nil {
		u, err := NewUserspaceStack(p.Mux.logf)
		if err != nil {
			ep.Close()
			return nil, local, 0, nil, err
		}
		s = &scopedStack{UserspaceStack: u, mux: p.Mux, backend: p.scope, common: common}
		ss.active[attachment] = s
		go s.pump()
	} else if s.current() == nil {
		ep.Close()
		return nil, local, 0, nil, ErrNoRoute
	}
	s.refs++
	ss.ports.Store(key, &scopedSocket{stack: s, remotes: make(map[netip.AddrPort]struct{})})
	ss.open.Add(1)
	release := sync.OnceFunc(func() {
		ss.mu.Lock()
		ss.ports.Delete(key)
		ss.open.Add(-1)
		s.refs--
		last := s.refs == 0
		if last {
			delete(ss.active, attachment)
		}
		ss.mu.Unlock()
		if last {
			_ = s.Close()
		}
		ep.Close()
	})
	return s, local, family, release, nil
}

type scopedTCPConn struct {
	*gonet.TCPConn
	release func()
}

func (c *scopedTCPConn) Close() error { defer c.release(); return c.TCPConn.Close() }

type scopedUDPConn struct {
	net.PacketConn
	release func()
}

func (c *scopedUDPConn) Close() error { defer c.release(); return c.PacketConn.Close() }

// dialScopedTCP binds both directions to a single packet link for the stream lifetime.
func (p *Proxy) dialScopedTCP(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	s, local, family, release, err := p.reserveSocket(dst.Addr().Is6(), tcp.ProtocolNumber)
	if err != nil {
		return nil, err
	}
	remote := tcpip.FullAddress{NIC: userspaceNICID, Port: dst.Port(), Addr: tcpip.AddrFromSlice(dst.Addr().AsSlice())}
	c, err := gonet.DialTCPWithBind(ctx, s.stack, local, remote, family)
	if err != nil {
		release()
		return nil, err
	}
	return &scopedTCPConn{c, release}, nil
}

// openScopedUDP keeps the original stream framing and isolates each address family.
func (p *Proxy) openScopedUDP(v6 bool) (net.PacketConn, error) {
	s, local, family, release, err := p.reserveSocket(v6, udp.ProtocolNumber)
	if err != nil {
		return nil, err
	}
	c, err := gonet.DialUDP(s.stack, &local, nil, family)
	if err != nil {
		release()
		return nil, err
	}
	return &scopedUDPConn{c, release}, nil
}
