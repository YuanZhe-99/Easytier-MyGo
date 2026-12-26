package netmux

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/MyGo-Network/dialer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// TestScopedRouteEvidence rejects default and self prefixes without exact peer evidence.
func TestScopedRouteEvidence(t *testing.T) {
	ip := netip.AddrFrom4([4]byte{10, 1, 2, 3})
	own := netip.PrefixFrom(ip.Prev(), 24)
	b := &BackendRef{Spec: BackendSpec{Addrs: []netip.Prefix{own}, Routes: []netip.Prefix{own.Masked(), netip.PrefixFrom(ip, 0).Masked()}}}
	if b.ownsTarget(ip) {
		t.Fatal("implicit subnet accepted")
	}
	b.Spec.Peers = []netip.Addr{ip}
	if !b.ownsTarget(ip) {
		t.Fatal("exact peer rejected")
	}
}

// TestScopedLinkOwnership checks that a replacement link cannot inherit a session.
func TestScopedLinkOwnership(t *testing.T) {
	m := New(Options{})
	stack, err := NewUserspaceStack(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stack.Close()
	m.SetLocalStack(stack)
	peer := netip.AddrFrom4([4]byte{10, 2, 3, 4})
	wrong := newCaptureLink()
	right := newPeerStackLink(t, peer)
	for _, id := range []string{"a", "b"} {
		m.UpsertBackend(BackendSpec{ID: id, SelfV4: peer.Prev(), Peers: []netip.Addr{peer}})
		if id == "a" {
			m.AttachLink(id, wrong)
		} else {
			m.AttachLink(id, right)
		}
		defer m.RemoveBackend(id)
	}
	p := &Proxy{Mux: m}
	if err := p.BindNetwork("b"); err != nil {
		t.Fatal(err)
	}
	addr := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(peer.As4()), Port: 3000}
	ln, err := gonet.ListenTCP(right.stack, addr, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}
	}()
	pc, err := gonet.DialUDP(right.stack, &addr, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		var buf [64]byte
		n, from, err := pc.ReadFrom(buf[:])
		if err == nil {
			_, _ = pc.WriteTo(buf[:n], from)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	open := func(ctx context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go p.ServeSOCKS5Stream(ctx, server, true)
		return client, nil
	}
	tcpConn, err := dialer.DialSOCKS5TCP(ctx, open, peer.String(), addr.Port)
	if err != nil {
		t.Fatal(err)
	}
	defer tcpConn.Close()
	udpConn, err := dialer.DialSOCKS5UDP(ctx, open, netip.AddrPortFrom(peer, addr.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer udpConn.Close()
	for _, c := range []net.Conn{tcpConn, udpConn} {
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Write([]byte{42}); err != nil {
			t.Fatal(err)
		}
		var got [1]byte
		if _, err := io.ReadFull(c, got[:]); err != nil || got[0] != 42 {
			t.Fatal("missing scoped echo", err)
		}
	}
	if len(wrong.written) != 0 {
		t.Fatal("traffic reached higher priority network")
	}
	target, ok := p.scopedTarget(peer, "", true)
	if !ok || target.Backend.ID != "b" || m.Table().LookupPacket(peer) == target.Backend {
		t.Fatal("scope lost to route priority")
	}
	m.RemoveBackend("b")
	m.AttachLink("b", newCaptureLink())
	m.SetRangesWithPeers("b", []netip.Prefix{netip.PrefixFrom(peer.Prev(), 24)}, nil, []netip.Addr{peer})
	if _, ok := p.scopedTarget(peer, "", true); ok {
		t.Fatal("stale attachment")
	}
}

// TestResolvedLinkSelection checks an ordinary proxy connection with a split DNS hint.
func TestResolvedLinkSelection(t *testing.T) {
	m := New(Options{})
	stack, err := NewUserspaceStack(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stack.Close()
	m.SetLocalStack(stack)
	ip := netip.AddrFrom4([4]byte{10, 2, 3, 4})
	wrong, right := newCaptureLink(), newPeerStackLink(t, ip)
	for _, id := range []string{"default", "owner"} {
		m.UpsertBackend(BackendSpec{ID: id, SelfV4: ip.Prev(), Peers: []netip.Addr{ip}})
		if id == "owner" {
			m.AttachLink(id, right)
		} else {
			m.AttachLink(id, wrong)
		}
		defer m.RemoveBackend(id)
	}
	addr := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ip.As4()), Port: 3000}
	ln, err := gonet.ListenTCP(right.stack, addr, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			defer c.Close()
			_, _ = c.Write([]byte{7})
		}
	}()
	p := &Proxy{Mux: m, DialTCP: stack.DialTCP, OpenUDP: stack.OpenUDP, Resolve: func(context.Context, string) ([]netip.Addr, string, bool) { return []netip.Addr{ip}, "owner", true }}
	t.Run("udp", func(t *testing.T) {
		pc, err := gonet.DialUDP(right.stack, &addr, nil, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()
		go func() {
			var b [32]byte
			n, from, err := pc.ReadFrom(b[:])
			if err == nil {
				_, _ = pc.WriteTo(b[:n], from)
			}
		}()
		open := func(ctx context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			go p.ServeSOCKS5Stream(ctx, server, true)
			return client, nil
		}
		u, err := dialer.DialSOCKS5UDP(t.Context(), open, netip.AddrPort{})
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		_ = u.SetDeadline(time.Now().Add(time.Second))
		if _, err = u.WriteToHost([]byte{9}, "box.mesh.test", addr.Port); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		if _, _, err = u.ReadFromAddr(b[:]); err != nil || b[0] != 9 || len(wrong.written) != 0 {
			t.Fatalf("UDP response %v, packets on other network=%d", err, len(wrong.written))
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, err := p.dialTarget(ctx, "tcp", "box.mesh.test", addr.Port)
	if err != nil {
		t.Fatalf("hinted dial failed: %v, packets on other network=%d", err, len(wrong.written))
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err = io.ReadFull(c, b[:]); err != nil || b[0] != 7 || len(wrong.written) != 0 {
		t.Fatal("wrong network for DNS answer", err)
	}
}

// TestIndependentScopedProxy checks strict operation with no route table or default fallback.
func TestIndependentScopedProxy(t *testing.T) {
	peer := netip.AddrFrom4([4]byte{10, 3, 4, 5})
	calls := 0
	b := &BackendRef{ID: "selected", Spec: BackendSpec{Peers: []netip.Addr{peer}, Dial: func(context.Context, string, string) (net.Conn, error) { calls++; return nil, ErrNoRoute }}}
	p := &Proxy{CurrentBackend: func() *BackendRef { return b }, DirectDial: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unexpected system dial")
		return nil, ErrNoRoute
	}}
	if p.BindNetwork("missing") == nil {
		t.Fatal("unknown network accepted")
	}
	if err := p.BindNetwork("selected"); err != nil {
		t.Fatal(err)
	}
	_, _ = p.dialTarget(t.Context(), "tcp", peer.String(), 1)
	b = nil
	_, _ = p.dialTarget(t.Context(), "tcp", peer.String(), 1)
	if calls != 1 {
		t.Fatal("independent backend withdrawal ignored")
	}
}

// TestScopedProxyIsolation exercises overlapping addresses and stale route snapshots.
func TestScopedProxyIsolation(t *testing.T) {
	m := New(Options{})
	ip := netip.AddrFrom4([4]byte{10, 1, 2, 3})
	var calls []string
	for _, id := range []string{"a", "b"} {
		m.UpsertBackend(BackendSpec{ID: id, Peers: []netip.Addr{ip}, Dial: func(context.Context, string, string) (net.Conn, error) {
			calls = append(calls, id)
			return nil, ErrNoRoute
		}})
	}
	p := &Proxy{Mux: m, DirectDial: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("direct fallback")
		return nil, ErrNoRoute
	}}
	if err := p.BindNetwork("b"); err != nil {
		t.Fatal(err)
	}
	p.Resolve = func(context.Context, string) ([]netip.Addr, string, bool) { return []netip.Addr{ip}, "a", true }
	for _, host := range []string{ip.String(), ip.Next().String(), "peer.invalid"} {
		if _, err := p.dialTarget(t.Context(), "tcp", host, 1); err == nil {
			t.Fatal("unexpected success")
		}
	}
	if len(calls) != 1 || calls[0] != "b" {
		t.Fatal("cross-network dial")
	}
	if a, _ := newAssociationCache(p).lookup(t.Context(), "peer.invalid"); a.IsValid() {
		t.Fatal("conflicting UDP answer accepted")
	}
	if _, ok := p.scopedTarget(ip, "", true); ok {
		t.Fatal("UDP unsupported")
	}
	m.RemoveBackend("b")
	_, _ = p.dialTarget(t.Context(), "tcp", ip.String(), 1)
	if len(calls) != 1 {
		t.Fatal("withdrawn route used")
	}
}
