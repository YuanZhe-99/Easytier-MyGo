package netmux

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

// TestComputerWeightPublication guards immutable route reuse and immediate withdrawal.
func TestComputerWeightPublication(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	m := New(Options{})
	spec := BackendSpec{ID: "a", Peers: []netip.Addr{a, b}, Routes: []netip.Prefix{netip.PrefixFrom(a, 28)}}
	m.UpsertBackend(spec)
	m.UpsertBackend(BackendSpec{ID: "b"})
	targets := []ComputerTarget{{ID: "first", Paths: []SamePath{{"a", a, 10}, {"b", b, 20}}}}
	m.SetComputers(targets)
	before := m.Table()
	spec.Peers = []netip.Addr{b, a, b}
	m.UpsertBackend(spec)
	targets[0].Paths[0].Weight = 10.01
	m.SetComputers(targets)
	if m.Table() != before {
		t.Fatal("jitter or peer ordering replaced routes")
	}
	targets[0].Paths[0].Weight = 30
	m.SetComputers(targets)
	after := m.Table()
	if after == before || &after.prefixes[0] != &before.prefixes[0] || before.sameHost[a].Total != 30 || after.sameHost[a].Total != 50 {
		t.Fatal("weight change must only replace selector snapshot")
	}
	targets[0].Paths[0].Weight = 0
	m.SetComputers(targets)
	if ref, ip, ok := m.Table().ResolveRoute(a, ""); !ok || ref.ID != "b" || ip != b {
		t.Fatal("down path still selected")
	}
	spec.Routes = nil
	m.UpsertBackend(spec)
	if m.Table().LookupPacket(a.Next().Next()) != nil {
		t.Fatal("withdrawn prefix retained")
	}
}

// TestTCPOnlyComputerActivity checks that the bridge handshake and control
// payloads are silent while server-first application data counts.
func TestTCPOnlyComputerActivity(t *testing.T) {
	m := New(Options{})
	ip := netip.MustParseAddr("192.0.2.1")
	m.UpsertBackend(BackendSpec{ID: "a", Peers: []netip.Addr{ip}, SOCKS5: startFakeBackendSOCKS5(t, "echo")})
	m.SetComputers([]ComputerTarget{{ID: "peer", Paths: []SamePath{{"a", ip, 1}}}})
	b := m.Table().Backend("a")
	if supportsUDP(b) {
		t.Fatal("observer changed UDP capability")
	}
	for _, port := range []uint16{samehostTCPPort, 53, 443} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		c, err := DialBackend(ctx, b, "tcp", ip.String(), port)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if !m.ComputerActivity("peer").IsZero() {
			t.Fatal("handshake or control activity counted")
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var buf [64]byte
		n, err := c.Read(buf[:])
		c.Close()
		if n == 0 {
			t.Fatalf("missing payload: %v", err)
		}
	}
	if m.ComputerActivity("peer").IsZero() {
		t.Fatal("TCP-only payload ignored")
	}
}

// TestComputerUDPAssociation exercises connected and multiplexed SOCKS datagrams,
// including a reply that arrives after another device acquired the same address.
func TestComputerUDPAssociation(t *testing.T) {
	m := New(Options{})
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	m.UpsertBackend(BackendSpec{ID: "a", Peers: []netip.Addr{a, b}, SOCKS5: startFakeBackendSOCKS5(t, "echo"), UDPAssoc: true})
	targets := []ComputerTarget{{ID: "first", Paths: []SamePath{{"a", a, 1}}}, {ID: "second", Paths: []SamePath{{"a", b, 1}}}}
	m.SetComputers(targets)
	ref := m.Table().Backend("a")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := DialBackend(ctx, ref, "udp", a.String(), 443)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, ok := conn.(*SOCKS5UDPConn); !ok {
		t.Fatal("UDP association API hidden")
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if !m.ComputerActivity("first").IsZero() {
		t.Fatal("association setup counted")
	}
	if _, err = conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	first := m.ComputerActivity("first")
	if first.IsZero() {
		t.Fatal("connected send ignored")
	}
	m.AcknowledgeComputer("first", first)
	wakes := 0
	m.OnComputerActivity(func() { wakes++ })
	var buf [64]byte
	if _, err = conn.Read(buf[:]); err != nil || wakes != 1 {
		t.Fatalf("reply not attributed: %v", err)
	}
	sc, err := ref.dialSOCKS5UDP(ctx, netip.AddrPort{})
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	_ = sc.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = sc.WriteToAddr(nil, netip.AddrPortFrom(b, 443)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = sc.ReadFromAddr(buf[:]); err != nil {
		t.Fatal(err)
	}
	if !m.ComputerActivity("second").IsZero() {
		t.Fatal("empty datagram or unrequested reply counted")
	}
	for _, port := range []uint16{53, 5353, 443} {
		if _, err = sc.WriteToAddr([]byte{1}, netip.AddrPortFrom(b, port)); err != nil {
			t.Fatal(err)
		}
		if port == 443 {
			if m.ComputerActivity("second").IsZero() {
				t.Fatal("multiplexed destination ignored")
			}
			targets[1].ID = "replacement"
			m.SetComputers(targets)
		}
		if _, _, err = sc.ReadFromAddr(buf[:]); err != nil {
			t.Fatal(err)
		}
		if port != 443 && !m.ComputerActivity("second").IsZero() {
			t.Fatal("background datagram counted")
		}
	}
	if !m.ComputerActivity("replacement").IsZero() {
		t.Fatal("late reply credited to replacement device")
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.(*SOCKS5UDPConn).WriteToAddr([]byte{1}, netip.AddrPortFrom(b, 443)); err == nil || !m.ComputerActivity("replacement").IsZero() {
		t.Fatal("failed datagram counted")
	}
	if _, err = sc.WriteToAddr([]byte{1}, netip.AddrPortFrom(a, 444)); err != nil {
		t.Fatal(err)
	}
	m.RemoveBackend("a")
	m.UpsertBackend(ref.Spec)
	before := m.ComputerActivity("first")
	if _, _, err = sc.ReadFromAddr(buf[:]); err != nil {
		t.Fatal(err)
	}
	if !m.ComputerActivity("first").Equal(before) {
		t.Fatal("retired association credited after backend replacement")
	}
}

// TestComputerDialCapabilities guards against making a TCP-only bridge eligible for UDP.
func TestComputerDialCapabilities(t *testing.T) {
	m := New(Options{})
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	endpoint := netip.AddrPortFrom(netip.IPv6Loopback(), 1080)
	m.UpsertBackend(BackendSpec{ID: "a", Peers: []netip.Addr{a}, SOCKS5: endpoint})
	m.UpsertBackend(BackendSpec{ID: "b", Peers: []netip.Addr{b}, SOCKS5: endpoint, UDPAssoc: true})
	m.SetComputers([]ComputerTarget{{ID: "peer", Paths: []SamePath{{"a", a, 10}, {"b", b, 10}}}})
	if c := m.Table().ResolveCandidates(a, "", true); len(c) != 1 || c[0].Backend.ID != "a" || supportsUDP(c[0].Backend) {
		t.Fatal("TCP-only address hijacked for UDP")
	}
	if c := m.Table().ResolveCandidates(b, "", true); len(c) != 1 || c[0].Backend.ID != "b" {
		t.Fatal("UDP sent to TCP-only backend")
	}
}

// TestComputerPacketActivity separates Android standby timestamps from demand.
func TestComputerPacketActivity(t *testing.T) {
	for _, standby := range []bool{true, false} {
		m := New(Options{TrackActivity: standby})
		a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
		m.UpsertBackend(BackendSpec{ID: "a", Peers: []netip.Addr{a, b}})
		m.AttachLink("a", newMemLink(8))
		defer m.RemoveBackend("a")
		m.SetComputers([]ComputerTarget{{ID: "first", Paths: []SamePath{{"a", a, 1}}}, {ID: "second", Paths: []SamePath{{"a", b, 1}}}})
		wakes := 0
		m.OnComputerActivity(func() { wakes++ })
		m.Dispatch(buildTCP4Packet(a, b, 40000, samehostTCPPort, 2))
		if !m.ComputerActivity("second").IsZero() {
			t.Fatal("setup or recognition funded probes")
		}
		m.Dispatch(buildTCP4Packet(a, b, 40000, 443, 2))
		if m.ComputerActivity("second").IsZero() || !m.ComputerActivity("first").IsZero() {
			t.Fatal("incorrect device attribution")
		}
		m.Dispatch(buildTCP4Packet(a, b, 40001, 443, 2))
		if wakes != 1 {
			t.Fatal("activity reads rearmed a busy device")
		}
		m.AcknowledgeComputer("second", m.ComputerActivity("second"))
		m.Dispatch(buildTCP4Packet(a, b, 40002, 443, 2))
		if wakes != 2 {
			t.Fatal("new activity did not rearm")
		}
	}
}

// TestDesktopComputerActivity checks successful application I/O and control exclusion.
func TestDesktopComputerActivity(t *testing.T) {
	m := New(Options{})
	a := netip.MustParseAddr("192.0.2.1")
	m.UpsertBackend(BackendSpec{ID: "a", Peers: []netip.Addr{a}, Dial: func(context.Context, string, string) (net.Conn, error) {
		c, p := net.Pipe()
		go func() { defer p.Close(); var buf [1]byte; _, _ = p.Read(buf[:]) }()
		return c, nil
	}})
	m.SetComputers([]ComputerTarget{{ID: "first", Paths: []SamePath{{"a", a, 1}}}})
	for _, port := range []uint16{samehostTCPPort, 443} {
		c, err := DialBackend(context.Background(), m.Table().Backend("a"), "tcp", a.String(), port)
		if err != nil {
			t.Fatal(err)
		}
		if !m.ComputerActivity("first").IsZero() {
			t.Fatal("control or empty dial funded probes")
		}
		_, err = c.Write([]byte{1})
		c.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if m.ComputerActivity("first").IsZero() {
		t.Fatal("desktop payload ignored")
	}
}
