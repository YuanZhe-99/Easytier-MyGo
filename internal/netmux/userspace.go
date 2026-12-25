package netmux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	userspaceNICID       = 1
	userspaceFlowExpiry  = 2 * time.Minute
	userspaceMaxOutFlows = 4096
)

// InboundTCPHandler handles one accepted virtual TCP stream addressed to a
// registered port on FusionIPv4 or FusionIPv6.
type InboundTCPHandler func(conn net.Conn, remote netip.AddrPort)

// InboundUDPHandler handles one inbound virtual UDP flow addressed to a
// registered port on FusionIPv4 or FusionIPv6.
type InboundUDPHandler func(conn *gonet.UDPConn, remote netip.AddrPort)

// outFlowKey identifies one active outbound flow originated by UserspaceStack
// so Mode A (Android VPN + local tap) routes only matching replies to the stack.
type outFlowKey struct {
	proto uint8
	port  uint16
}

// serviceProxyEntry stores a fallback inbound TCP forwarder for a registered
// sibling app service port (used in Android Mode B or when the sibling app is
// excluded from Android VpnService tun0).
type serviceProxyEntry struct {
	handler  InboundTCPHandler
	tapModeA bool
}

// UserspaceStack attaches a pure-Go gVisor IPv4/IPv6 TCP/UDP network stack
// directly to netmux.Mux as a PacketLink (no OS TUN or VpnService required).
//
// On Android it serves two roles:
//   - Mode B (android_userspace): sole Mux ingress, enabling outbound SOCKS5
//     TCP+UDP and inbound virtual port forwarding while coexisting with Clash
//     or other third-party VPNs.
//   - Mode A (android_vpn): optional local tap alongside tun0 so port 25880
//     (samehost) and local helper dials work even though EasyTier-MyGo's own
//     UID is excluded from Android's VpnService.
type UserspaceStack struct {
	stack  *stack.Stack
	ep     *channel.Endpoint
	logf   func(string, ...any)
	ctx    context.Context
	cancel context.CancelFunc
	closed atomic.Bool

	mu         sync.RWMutex
	inboundTCP map[uint16]InboundTCPHandler
	serviceTCP map[uint16]serviceProxyEntry
	inboundUDP map[uint16]InboundUDPHandler
	outFlows   map[outFlowKey]int64
}

// NewUserspaceStack creates a gVisor TCP/UDP endpoint bound to FusionIPv4 and
// FusionIPv6 and ready to attach to Mux via SetIngress or SetLocalStack.
// Inputs: logf receives non-secret diagnostics (nil uses a no-op logger).
// Returns: the running UserspaceStack, or an initialization error.
func NewUserspaceStack(logf func(string, ...any)) (*UserspaceStack, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4, icmp.NewProtocol6},
	})
	ep := channel.New(512, MTU, "")
	if e := s.CreateNIC(userspaceNICID, ep); e != nil {
		s.Close()
		return nil, fmt.Errorf("userspace stack CreateNIC: %v", e)
	}
	v4 := FusionIPv4.As4()
	if e := s.AddProtocolAddress(userspaceNICID, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4(v4).WithPrefix(),
	}, stack.AddressProperties{}); e != nil {
		s.Close()
		return nil, fmt.Errorf("userspace stack add IPv4: %v", e)
	}
	v6 := FusionIPv6.As16()
	if e := s.AddProtocolAddress(userspaceNICID, tcpip.ProtocolAddress{
		Protocol:          ipv6.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom16(v6).WithPrefix(),
	}, stack.AddressProperties{}); e != nil {
		s.Close()
		return nil, fmt.Errorf("userspace stack add IPv6: %v", e)
	}
	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: userspaceNICID},
		{Destination: header.IPv6EmptySubnet, NIC: userspaceNICID},
	})

	ctx, cancel := context.WithCancel(context.Background())
	u := &UserspaceStack{
		stack:      s,
		ep:         ep,
		logf:       logf,
		ctx:        ctx,
		cancel:     cancel,
		inboundTCP: map[uint16]InboundTCPHandler{},
		serviceTCP: map[uint16]serviceProxyEntry{},
		inboundUDP: map[uint16]InboundUDPHandler{},
		outFlows:   map[outFlowKey]int64{},
	}
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 1024, u.handleInboundTCP).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, u.handleInboundUDP).HandlePacket)
	return u, nil
}

// ReadPacket reads one outbound L3 IPv4/IPv6 packet produced by gVisor
// (implements PacketLink).
// Side effects: records outbound transport source ports for AcceptsInbound.
func (u *UserspaceStack) ReadPacket(buf []byte) (int, error) {
	pb := u.ep.ReadContext(u.ctx)
	if pb == nil {
		return 0, net.ErrClosed
	}
	view := pb.ToView()
	n := copy(buf, view.AsSlice())
	view.Release()
	pb.DecRef()
	if n > 0 {
		u.recordOutboundPacket(buf[:n])
	}
	return n, nil
}

// WritePacket injects one inbound L3 IPv4/IPv6 packet into gVisor
// (implements PacketLink). Never blocks indefinitely.
func (u *UserspaceStack) WritePacket(pkt []byte) error {
	if u.closed.Load() {
		return net.ErrClosed
	}
	if len(pkt) < 1 {
		return nil
	}
	var proto tcpip.NetworkProtocolNumber
	switch pkt[0] >> 4 {
	case 4:
		proto = ipv4.ProtocolNumber
	case 6:
		proto = ipv6.ProtocolNumber
	default:
		return nil
	}
	pb := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(pkt),
	})
	u.ep.InjectInbound(proto, pb)
	pb.DecRef()
	return nil
}

// Close shuts down the gVisor stack and unblocks any pending ReadPacket call.
func (u *UserspaceStack) Close() error {
	if !u.closed.CompareAndSwap(false, true) {
		return nil
	}
	u.cancel()
	u.ep.Close()
	u.stack.Close()
	return nil
}

// DialTCP opens an outbound TCP stream through the userspace stack to addr.
// Inputs: ctx bounds the TCP handshake; addr is the virtual IPv4 or IPv6 peer.
// Returns: a connected net.Conn routed through Mux, or an error.
func (u *UserspaceStack) DialTCP(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
	if u.closed.Load() {
		return nil, net.ErrClosed
	}
	ip := addr.Addr().Unmap()
	if !ip.IsValid() || addr.Port() == 0 {
		return nil, errors.New("userspace dial: invalid target address")
	}
	var full tcpip.FullAddress
	var netProto tcpip.NetworkProtocolNumber
	if ip.Is4() {
		a4 := ip.As4()
		full = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom4(a4), Port: addr.Port()}
		netProto = ipv4.ProtocolNumber
	} else {
		a16 := ip.As16()
		full = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom16(a16), Port: addr.Port()}
		netProto = ipv6.ProtocolNumber
	}
	conn, err := gonet.DialContextTCP(ctx, u.stack, full, netProto)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// OpenUDP opens an unconnected userspace UDP socket bound to FusionIPv4 (v6=false)
// or FusionIPv6 (v6=true) on an ephemeral port for multi-destination SOCKS5 UDP relay.
// Returns: a net.PacketConn supporting ReadFrom/WriteTo over Mux.
func (u *UserspaceStack) OpenUDP(v6 bool) (net.PacketConn, error) {
	if u.closed.Load() {
		return nil, net.ErrClosed
	}
	var laddr tcpip.FullAddress
	var netProto tcpip.NetworkProtocolNumber
	if v6 {
		a16 := FusionIPv6.As16()
		laddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom16(a16), Port: 0}
		netProto = ipv6.ProtocolNumber
	} else {
		a4 := FusionIPv4.As4()
		laddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom4(a4), Port: 0}
		netProto = ipv4.ProtocolNumber
	}
	conn, err := gonet.DialUDP(u.stack, &laddr, nil, netProto)
	if err != nil {
		return nil, err
	}
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.Port > 0 {
		u.recordOutFlow(17, uint16(ua.Port))
	}
	return conn, nil
}

// DialUDP opens a connected userspace UDP socket to addr.
func (u *UserspaceStack) DialUDP(addr netip.AddrPort) (*gonet.UDPConn, error) {
	if u.closed.Load() {
		return nil, net.ErrClosed
	}
	ip := addr.Addr().Unmap()
	if !ip.IsValid() || addr.Port() == 0 {
		return nil, errors.New("userspace udp dial: invalid target address")
	}
	var laddr, raddr tcpip.FullAddress
	var netProto tcpip.NetworkProtocolNumber
	if ip.Is4() {
		la4 := FusionIPv4.As4()
		ra4 := ip.As4()
		laddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom4(la4), Port: 0}
		raddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom4(ra4), Port: addr.Port()}
		netProto = ipv4.ProtocolNumber
	} else {
		la16 := FusionIPv6.As16()
		ra16 := ip.As16()
		laddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom16(la16), Port: 0}
		raddr = tcpip.FullAddress{NIC: userspaceNICID, Addr: tcpip.AddrFrom16(ra16), Port: addr.Port()}
		netProto = ipv6.ProtocolNumber
	}
	conn, err := gonet.DialUDP(u.stack, &laddr, &raddr, netProto)
	if err != nil {
		return nil, err
	}
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.Port > 0 {
		u.recordOutFlow(17, uint16(ua.Port))
	}
	return conn, nil
}

// SetInboundTCP registers or removes (fn==nil) an inbound TCP handler for port.
func (u *UserspaceStack) SetInboundTCP(port uint16, fn InboundTCPHandler) {
	u.mu.Lock()
	if fn == nil {
		delete(u.inboundTCP, port)
	} else {
		u.inboundTCP[port] = fn
	}
	u.mu.Unlock()
}

// SetServiceProxyTCP registers or removes (fn==nil) a fallback inbound TCP
// handler for a registered sibling application service port.
// Inputs: tapModeA controls whether Mode A (tun0 active) also taps this port
// into UserspaceStack (set true only when the sibling app is excluded from tun0
// so tun0-routed apps keep direct kernel delivery and real remote peer IPs).
// Notes: explicit SetInboundTCP handlers (port 25880 and OpListenAccept) always
// take precedence over SetServiceProxyTCP.
func (u *UserspaceStack) SetServiceProxyTCP(port uint16, tapModeA bool, fn InboundTCPHandler) {
	u.mu.Lock()
	if fn == nil {
		delete(u.serviceTCP, port)
	} else {
		u.serviceTCP[port] = serviceProxyEntry{handler: fn, tapModeA: tapModeA}
	}
	u.mu.Unlock()
}

// SetInboundUDP registers or removes (fn==nil) an inbound UDP handler for port.
func (u *UserspaceStack) SetInboundUDP(port uint16, fn InboundUDPHandler) {
	u.mu.Lock()
	if fn == nil {
		delete(u.inboundUDP, port)
	} else {
		u.inboundUDP[port] = fn
	}
	u.mu.Unlock()
}

// AcceptsInbound reports whether pkt (after Mux inbound NAT to FusionIPv4/FusionIPv6)
// belongs to a registered inbound port or an active outbound flow of u.
// Notes: used by Mux.fromBackend in Android Mode A (local tap alongside tun0).
func (u *UserspaceStack) AcceptsInbound(pkt []byte) bool {
	if u.closed.Load() {
		return false
	}
	proto, _, dstPort, ok := parseTransportPorts(pkt)
	if !ok {
		return false
	}
	now := time.Now().UnixNano()
	u.mu.RLock()
	defer u.mu.RUnlock()
	if proto == 6 {
		if _, registered := u.inboundTCP[dstPort]; registered {
			return true
		}
		if entry, ok := u.serviceTCP[dstPort]; ok && entry.tapModeA {
			return true
		}
	} else if proto == 17 {
		if _, registered := u.inboundUDP[dstPort]; registered {
			return true
		}
	}
	if seen, ok := u.outFlows[outFlowKey{proto: proto, port: dstPort}]; ok {
		return now-seen <= int64(userspaceFlowExpiry)
	}
	return false
}

// recordOutboundPacket tracks outbound transport source ports emitted by gVisor
// for locally initiated client flows (excluding replies from registered inbound
// TCP/UDP listeners so server ports never linger in outFlows after unregistering
// or switching between Mode B and Mode A).
func (u *UserspaceStack) recordOutboundPacket(pkt []byte) {
	proto, srcPort, _, ok := parseTransportPorts(pkt)
	if !ok || srcPort == 0 {
		return
	}
	u.mu.RLock()
	var isServer bool
	if proto == 6 {
		_, isIn := u.inboundTCP[srcPort]
		_, isSvc := u.serviceTCP[srcPort]
		isServer = isIn || isSvc
	} else if proto == 17 {
		_, isServer = u.inboundUDP[srcPort]
	}
	u.mu.RUnlock()
	if isServer {
		return
	}
	u.recordOutFlow(proto, srcPort)
}

// recordOutFlow records an active outbound (proto, port) flow with bounded eviction.
func (u *UserspaceStack) recordOutFlow(proto uint8, port uint16) {
	now := time.Now().UnixNano()
	key := outFlowKey{proto: proto, port: port}
	u.mu.Lock()
	if len(u.outFlows) >= userspaceMaxOutFlows {
		cutoff := now - int64(userspaceFlowExpiry)
		for k, ts := range u.outFlows {
			if ts < cutoff {
				delete(u.outFlows, k)
			}
		}
	}
	u.outFlows[key] = now
	u.mu.Unlock()
}

// handleInboundTCP accepts inbound virtual TCP connections on registered ports.
func (u *UserspaceStack) handleInboundTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	u.mu.RLock()
	fn := u.inboundTCP[id.LocalPort]
	if fn == nil {
		if entry, ok := u.serviceTCP[id.LocalPort]; ok {
			fn = entry.handler
		}
	}
	u.mu.RUnlock()
	if fn == nil {
		r.Complete(true)
		return
	}
	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	kaIdle := tcpip.KeepaliveIdleOption(60 * time.Second)
	kaIntv := tcpip.KeepaliveIntervalOption(15 * time.Second)
	_ = ep.SetSockOpt(&kaIdle)
	_ = ep.SetSockOpt(&kaIntv)
	_ = ep.SetSockOptInt(tcpip.KeepaliveCountOption, 4)

	conn := gonet.NewTCPConn(&wq, ep)
	remoteIP, _ := tcpipAddrToNetip(id.RemoteAddress)
	remote := netip.AddrPortFrom(remoteIP, id.RemotePort)
	go fn(conn, remote)
}

// handleInboundUDP accepts inbound virtual UDP flows on registered ports.
func (u *UserspaceStack) handleInboundUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	u.mu.RLock()
	fn := u.inboundUDP[id.LocalPort]
	u.mu.RUnlock()
	if fn == nil {
		return false
	}
	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		return false
	}
	conn := gonet.NewUDPConn(&wq, ep)
	remoteIP, _ := tcpipAddrToNetip(id.RemoteAddress)
	remote := netip.AddrPortFrom(remoteIP, id.RemotePort)
	go fn(conn, remote)
	return true
}

// parseTransportPorts extracts IP protocol (6=TCP, 17=UDP), source port, and
// destination port from a raw IPv4 or IPv6 packet.
func parseTransportPorts(pkt []byte) (proto uint8, srcPort, dstPort uint16, ok bool) {
	if len(pkt) < 20 {
		return 0, 0, 0, false
	}
	switch pkt[0] >> 4 {
	case 4:
		ihl := int(pkt[0]&0x0f) * 4
		if ihl < 20 || len(pkt) < ihl+4 {
			return 0, 0, 0, false
		}
		proto = pkt[9]
		if proto != 6 && proto != 17 {
			return 0, 0, 0, false
		}
		return proto, binary.BigEndian.Uint16(pkt[ihl : ihl+2]), binary.BigEndian.Uint16(pkt[ihl+2 : ihl+4]), true
	case 6:
		if len(pkt) < 44 {
			return 0, 0, 0, false
		}
		proto = pkt[6]
		if proto != 6 && proto != 17 {
			return 0, 0, 0, false
		}
		return proto, binary.BigEndian.Uint16(pkt[40:42]), binary.BigEndian.Uint16(pkt[42:44]), true
	default:
		return 0, 0, 0, false
	}
}

// tcpipAddrToNetip converts a gVisor tcpip.Address into an unmapped netip.Addr.
func tcpipAddrToNetip(a tcpip.Address) (netip.Addr, bool) {
	raw := a.AsSlice()
	ip, ok := netip.AddrFromSlice(raw)
	if !ok {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}
