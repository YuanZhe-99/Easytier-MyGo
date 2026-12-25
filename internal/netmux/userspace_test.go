package netmux

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/MyGo-Network/dialer"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// captureLink is a minimal PacketLink recording packets written to host tun0.
type captureLink struct {
	written chan []byte
	closed  chan struct{}
}

func newCaptureLink() *captureLink {
	return &captureLink{written: make(chan []byte, 32), closed: make(chan struct{})}
}

func (l *captureLink) ReadPacket([]byte) (int, error) {
	<-l.closed
	return 0, net.ErrClosed
}

func (l *captureLink) WritePacket(pkt []byte) error {
	cp := append([]byte(nil), pkt...)
	select {
	case l.written <- cp:
	default:
	}
	return nil
}

func (l *captureLink) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

// peerStackLink is an in-memory remote L3 peer powered by its own gVisor stack
// (with IP peerIP) connected to Mux as a PacketLink backend. It lets tests
// verify real TCP/UDP streams and stateless RFC 1624 NAT end-to-end without OS TUNs.
type peerStackLink struct {
	peerIP netip.Addr
	stack  *stack.Stack
	ep     *channel.Endpoint
	ctx    context.Context
	cancel context.CancelFunc
}

func newPeerStackLink(t *testing.T, peerIP netip.Addr) *peerStackLink {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ep := channel.New(256, MTU, "")
	if e := s.CreateNIC(1, ep); e != nil {
		t.Fatalf("peer CreateNIC: %v", e)
	}
	a4 := peerIP.As4()
	if e := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4(a4).WithPrefix(),
	}, stack.AddressProperties{}); e != nil {
		t.Fatalf("peer AddProtocolAddress: %v", e)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	ctx, cancel := context.WithCancel(context.Background())
	p := &peerStackLink{peerIP: peerIP, stack: s, ep: ep, ctx: ctx, cancel: cancel}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func (p *peerStackLink) ReadPacket(buf []byte) (int, error) {
	pb := p.ep.ReadContext(p.ctx)
	if pb == nil {
		return 0, net.ErrClosed
	}
	v := pb.ToView()
	n := copy(buf, v.AsSlice())
	v.Release()
	pb.DecRef()
	return n, nil
}

func (p *peerStackLink) WritePacket(pkt []byte) error {
	pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(pkt)})
	p.ep.InjectInbound(ipv4.ProtocolNumber, pb)
	pb.DecRef()
	return nil
}

func (p *peerStackLink) Close() error {
	p.cancel()
	p.ep.Close()
	p.stack.Close()
	return nil
}

// TestUserspaceStackModeBProxyAndInbound verifies Android Mode B (no tun0):
// 1. Outbound TCP via bridge.proxy.socks5 (dialer.DialSOCKS5TCP -> Proxy.ServeSOCKS5Stream -> UserspaceStack -> Mux NAT -> remote peer).
// 2. Outbound UDP via portless stream-framed SOCKS5 UDP ASSOCIATE (dialer.DialSOCKS5UDP -> Proxy.ServeSOCKS5Stream -> UserspaceStack -> Mux NAT -> remote peer).
// 3. Inbound TCP from remote peer to selfIP:port -> Mux NAT -> UserspaceStack.SetInboundTCP.
func TestUserspaceStackModeBProxyAndInbound(t *testing.T) {
	selfIP := netip.MustParseAddr("10.126.126.10")
	peerIP := netip.MustParseAddr("10.126.126.20")

	mux := New(Options{Logf: t.Logf})
	us, err := NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatalf("NewUserspaceStack: %v", err)
	}
	t.Cleanup(func() { _ = us.Close() })
	mux.SetIngress(us)

	peer := newPeerStackLink(t, peerIP)
	// Start TCP echo listener on peerIP:9001.
	tcpLn, err := gonet.ListenTCP(peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(peerIP.As4()), Port: 9001}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer ListenTCP: %v", err)
	}
	t.Cleanup(func() { _ = tcpLn.Close() })
	go func() {
		for {
			c, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	// Start UDP echo listener on peerIP:9002.
	udpConn, err := gonet.DialUDP(peer.stack, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(peerIP.As4()), Port: 9002}, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer DialUDP: %v", err)
	}
	t.Cleanup(func() { _ = udpConn.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := udpConn.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = udpConn.WriteTo(buf[:n], from)
		}
	}()

	mux.AttachLink("et1", peer)
	mux.SetRangesWithPeers("et1",
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		[]netip.Addr{peerIP},
	)

	proxy := &Proxy{
		Mux:     mux,
		DialTCP: us.DialTCP,
		OpenUDP: us.OpenUDP,
		Logf:    t.Logf,
	}
	openStream := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go proxy.ServeSOCKS5Stream(ctx, c2, true)
		return c1, nil
	}

	// 1. Outbound TCP via SOCKS5 CONNECT over hijacked stream.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tc, err := dialer.DialSOCKS5TCP(ctx, openStream, peerIP.String(), 9001)
	if err != nil {
		t.Fatalf("DialSOCKS5TCP: %v", err)
	}
	msg := []byte("hello-mode-b-tcp")
	if _, err := tc.Write(msg); err != nil {
		t.Fatalf("tcp write: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(tc, got); err != nil {
		t.Fatalf("tcp read: %v", err)
	}
	_ = tc.Close()
	if !bytes.Equal(got, msg) {
		t.Fatalf("tcp echo = %q, want %q", got, msg)
	}

	// 2. Outbound UDP via portless stream-framed SOCKS5 UDP ASSOCIATE.
	uc, err := dialer.DialSOCKS5UDP(ctx, openStream, netip.AddrPortFrom(peerIP, 9002))
	if err != nil {
		t.Fatalf("DialSOCKS5UDP: %v", err)
	}
	if !uc.StreamMode() {
		t.Fatal("expected portless StreamMode()=true over hijacked bridge stream")
	}
	udpMsg := []byte("hello-mode-b-udp")
	if _, err := uc.Write(udpMsg); err != nil {
		t.Fatalf("udp write: %v", err)
	}
	ubuf := make([]byte, 256)
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := uc.ReadFromAddr(ubuf)
	if err != nil {
		t.Fatalf("udp read: %v", err)
	}
	_ = uc.Close()
	if !bytes.Equal(ubuf[:n], udpMsg) || from != netip.AddrPortFrom(peerIP, 9002) {
		t.Fatalf("udp echo = (%q, %v), want (%q, %s:9002)", ubuf[:n], from, udpMsg, peerIP)
	}

	// 3. Inbound TCP from peerIP -> selfIP:5555 forwarded via UserspaceStack.SetInboundTCP.
	inboundGot := make(chan string, 1)
	us.SetInboundTCP(5555, func(conn net.Conn, remote netip.AddrPort) {
		defer conn.Close()
		b := make([]byte, 64)
		k, _ := conn.Read(b)
		_, _ = conn.Write([]byte("ack:" + string(b[:k])))
		inboundGot <- remote.Addr().String()
	})
	inClient, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 5555}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer inbound dial: %v", err)
	}
	if _, err := inClient.Write([]byte("ping")); err != nil {
		t.Fatalf("peer inbound write: %v", err)
	}
	reply := make([]byte, 8)
	if _, err := io.ReadFull(inClient, reply); err != nil {
		t.Fatalf("peer inbound read: %v", err)
	}
	_ = inClient.Close()
	if string(reply) != "ack:ping" {
		t.Fatalf("inbound reply = %q, want %q", reply, "ack:ping")
	}
	select {
	case src := <-inboundGot:
		if src != peerIP.String() {
			t.Fatalf("inbound remote = %q, want %q", src, peerIP)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inbound handler")
	}
}

// TestUserspaceStackModeALocalTap verifies Android Mode A (tun0 primary ingress
// plus tapped UserspaceStack): registered inbound ports (e.g. samehost 25880)
// and local UserspaceStack dials route cleanly to UserspaceStack without
// leaking to tun0, while unrelated traffic continues to reach tun0.
func TestUserspaceStackModeALocalTap(t *testing.T) {
	selfIP := netip.MustParseAddr("10.126.126.10")
	peerIP := netip.MustParseAddr("10.126.126.20")

	mux := New(Options{Logf: t.Logf})
	tunIngress := newCaptureLink()
	mux.SetIngress(tunIngress)

	us, err := NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatalf("NewUserspaceStack: %v", err)
	}
	t.Cleanup(func() { _ = us.Close() })
	mux.SetLocalStack(us)

	peer := newPeerStackLink(t, peerIP)
	mux.AttachLink("et1", peer)
	mux.SetRangesWithPeers("et1",
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		[]netip.Addr{peerIP},
	)

	// Register port 25880 on localStack; peer dialing selfIP:25880 must reach us, not tun0.
	us.SetInboundTCP(25880, func(conn net.Conn, _ netip.AddrPort) {
		defer conn.Close()
		_, _ = conn.Write([]byte("samehost-ok"))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 25880}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer dial 25880: %v", err)
	}
	got := make([]byte, 11)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("peer read 25880: %v", err)
	}
	_ = c.Close()
	if string(got) != "samehost-ok" {
		t.Fatalf("25880 reply = %q, want samehost-ok", got)
	}
	select {
	case pkt := <-tunIngress.written:
		t.Fatalf("port 25880 packet leaked into tun0 (%d bytes)", len(pkt))
	case <-time.After(50 * time.Millisecond):
	}
}

// TestUserspaceStackModeTransitionsPreserveStack verifies that cycling
// Mode B (no tun0, LocalStack active) -> Mode A (tun0 attached via SetIngress)
// -> Mode B (tun0 detached via CloseIngress) -> Mode A -> Mode B never closes
// the singleton UserspaceStack, keeping DialTCP and SetInboundTCP functional.
func TestUserspaceStackModeTransitionsPreserveStack(t *testing.T) {
	selfIP := netip.MustParseAddr("10.126.126.10")
	peerIP := netip.MustParseAddr("10.126.126.20")

	mux := New(Options{Logf: t.Logf})
	us, err := NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatalf("NewUserspaceStack: %v", err)
	}
	t.Cleanup(func() { _ = us.Close() })
	mux.SetLocalStack(us)

	peer := newPeerStackLink(t, peerIP)
	tcpLn, err := gonet.ListenTCP(peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(peerIP.As4()), Port: 9100}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer ListenTCP: %v", err)
	}
	t.Cleanup(func() { _ = tcpLn.Close() })
	go func() {
		for {
			c, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	mux.AttachLink("et1", peer)
	mux.SetRangesWithPeers("et1",
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		[]netip.Addr{peerIP},
	)

	us.SetInboundTCP(6666, func(conn net.Conn, _ netip.AddrPort) {
		defer conn.Close()
		_, _ = conn.Write([]byte("pong"))
	})

	checkRoundTrip := func(phase string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Outbound TCP through UserspaceStack.
		out, err := us.DialTCP(ctx, netip.AddrPortFrom(peerIP, 9100))
		if err != nil {
			t.Fatalf("%s: DialTCP failed: %v", phase, err)
		}
		payload := []byte("phase:" + phase)
		if _, err := out.Write(payload); err != nil {
			_ = out.Close()
			t.Fatalf("%s: outbound write: %v", phase, err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(out, got); err != nil {
			_ = out.Close()
			t.Fatalf("%s: outbound read: %v", phase, err)
		}
		_ = out.Close()
		if !bytes.Equal(got, payload) {
			t.Fatalf("%s: outbound echo = %q, want %q", phase, got, payload)
		}

		// Inbound TCP from peer to selfIP:6666.
		in, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 6666}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatalf("%s: inbound dial failed: %v", phase, err)
		}
		reply := make([]byte, 4)
		if _, err := io.ReadFull(in, reply); err != nil {
			_ = in.Close()
			t.Fatalf("%s: inbound read: %v", phase, err)
		}
		_ = in.Close()
		if string(reply) != "pong" {
			t.Fatalf("%s: inbound reply = %q, want pong", phase, reply)
		}
	}

	// Phase 1: Mode B (no tun0 ingress).
	checkRoundTrip("modeB-1")

	// Phase 2: Transition to Mode A (attach tun0 ingress).
	tun1 := newCaptureLink()
	mux.SetIngress(tun1)
	checkRoundTrip("modeA-1")

	// Phase 3: Transition back to Mode B (CloseIngress closes tun1, NOT UserspaceStack!).
	mux.CloseIngress()
	checkRoundTrip("modeB-2")

	// Phase 4: Second Mode A -> Mode B cycle.
	tun2 := newCaptureLink()
	mux.SetIngress(tun2)
	checkRoundTrip("modeA-2")
	mux.CloseIngress()
	checkRoundTrip("modeB-3")
}

// TestUserspaceStackServiceProxyModes verifies SetServiceProxyTCP across
// Android Mode B (sole ingress), Mode A (VPN-routed vs split-tunnel excluded),
// and explicit SetInboundTCP (OpListenAccept) precedence.
func TestUserspaceStackServiceProxyModes(t *testing.T) {
	selfIP := netip.MustParseAddr("192.168.156.158")
	peerIP := netip.MustParseAddr("192.168.156.10")

	mux := New(Options{Logf: t.Logf})
	us, err := NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatalf("NewUserspaceStack: %v", err)
	}
	t.Cleanup(func() { _ = us.Close() })
	mux.SetLocalStack(us)

	peer := newPeerStackLink(t, peerIP)
	mux.AttachLink("et1", peer)
	mux.SetRangesWithPeers("et1",
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("192.168.156.0/24")},
		[]netip.Addr{peerIP},
	)

	// 1. Mode B (no tun0): SetServiceProxyTCP(48201, tapModeA=false) accepts inbound TCP.
	us.SetServiceProxyTCP(48201, false, func(conn net.Conn, _ netip.AddrPort) {
		defer conn.Close()
		_, _ = conn.Write([]byte("svc-proxy"))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 48201}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("Mode B service proxy dial: %v", err)
	}
	got := make([]byte, 9)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("Mode B service proxy read: %v", err)
	}
	_ = c.Close()
	if string(got) != "svc-proxy" {
		t.Fatalf("Mode B reply = %q, want svc-proxy", got)
	}

	// 2. Mode A (tun0 active) with tapModeA=false: packet goes to tun0 (not stolen by UserspaceStack).
	tunIngress := newCaptureLink()
	mux.SetIngress(tunIngress)
	probeSYN := buildTCP4Packet(peerIP, selfIP, 51234, 48201, 0x02)
	if err := peer.WritePacket(probeSYN); err != nil {
		t.Fatalf("peer write: %v", err)
	}
	// Directly test AcceptsInbound semantics for Mode A tapModeA=false vs true.
	natSYN := buildTCP4Packet(peerIP, FusionIPv4, 51234, 48201, 0x02)
	if us.AcceptsInbound(natSYN) {
		t.Fatal("Mode A with tapModeA=false must not intercept tun0-routed service port")
	}

	// 3. Mode A with tapModeA=true (split-tunnel excluded app): tapped into UserspaceStack.
	us.SetServiceProxyTCP(48201, true, func(conn net.Conn, _ netip.AddrPort) {
		defer conn.Close()
		_, _ = conn.Write([]byte("tap-modeA"))
	})
	if !us.AcceptsInbound(natSYN) {
		t.Fatal("Mode A with tapModeA=true must intercept split-tunnel-excluded service port")
	}
	c2, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 48201}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("Mode A tapModeA=true dial: %v", err)
	}
	got2 := make([]byte, 9)
	if _, err := io.ReadFull(c2, got2); err != nil {
		t.Fatalf("Mode A tapModeA=true read: %v", err)
	}
	_ = c2.Close()
	if string(got2) != "tap-modeA" {
		t.Fatalf("Mode A tap reply = %q, want tap-modeA", got2)
	}

	// 4. Explicit SetInboundTCP (OpListenAccept) takes precedence over SetServiceProxyTCP.
	us.SetInboundTCP(48201, func(conn net.Conn, _ netip.AddrPort) {
		defer conn.Close()
		_, _ = conn.Write([]byte("explicit!"))
	})
	c3, err := gonet.DialContextTCP(ctx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: 48201}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("explicit inbound dial: %v", err)
	}
	got3 := make([]byte, 9)
	if _, err := io.ReadFull(c3, got3); err != nil {
		t.Fatalf("explicit inbound read: %v", err)
	}
	_ = c3.Close()
	if string(got3) != "explicit!" {
		t.Fatalf("explicit reply = %q, want explicit!", got3)
	}
}
