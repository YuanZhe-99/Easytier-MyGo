//go:build !android

package netmux

import (
	"context"
	"io"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"testing"
	"time"

	sing "github.com/sagernet/sing-tun"
	M "github.com/sagernet/sing/common/metadata"
)

// testSingDevice exposes a memory queue using sing-tun's packet framing.
type testSingDevice struct{ *memLink }

// Name returns an in-memory test interface name.
func (testSingDevice) Name() (string, error) { return "memory", nil }

// Start leaves in-memory packet queues ready for I/O.
func (testSingDevice) Start() error { return nil }

// UpdateRouteOptions rejects unexpected delegation of system route ownership.
func (testSingDevice) UpdateRouteOptions(sing.Options) error { return ErrNoRoute }

// Read emulates a native read including platform-specific headroom.
func (d testSingDevice) Read(p []byte) (int, error) {
	n, err := d.ReadPacket(p[sing.PacketOffset:])
	return n + sing.PacketOffset, err
}

// Write exposes the IP packet alone to the test.
func (d testSingDevice) Write(p []byte) (int, error) {
	return len(p), d.WritePacket(p[sing.PacketOffset:])
}

// TestSingDeviceBridge round-trips a real UDP flow through an adapted device and SOCKS5.
func TestSingDeviceBridge(t *testing.T) {
	m := New(Options{})
	a, err := SelectAddresses(Addresses{}, "172.29.253.1", "fd42::1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.SetAddresses(a)
	peer := netip.MustParseAddr("100.64.0.8")
	m.UpsertBackend(BackendSpec{ID: "ts", Peers: []netip.Addr{peer}, UDPAssoc: true, SOCKS5: startFakeBackendSOCKS5(t, "TS")})
	dev := testSingDevice{newMemLink(1)}
	b, err := newTUNBridgeWithDevice(m, &singDevice{Tun: dev}, "memory", &fakeTUNSystem{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	dev.inCh <- buildUDP4(a.IPv4.Addr(), peer, 45000, 5555, []byte("hello"))
	select {
	case p := <-dev.outCh:
		if u, ok := parseUDP4(p); !ok || u.src != peer || u.dst != a.IPv4.Addr() || string(u.payload) != "TS:hello" {
			t.Fatal("unexpected UDP reply")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sing-tun bridge stalled")
	}
}

// TestSingStackPolicy checks build capabilities, firewall isolation and TCP relay routing.
func TestSingStackPolicy(t *testing.T) {
	for _, stack := range []string{"system", "mixed"} {
		if ValidateAdapter("native", stack) == nil || (runtime.GOOS == "windows" && ValidateAdapter("sing-tun", stack) == nil) {
			t.Fatalf("unsafe %s selection", stack)
		}
		if (ValidateAdapter("sing-tun", stack) == nil) != slices.Contains(SingStacks(), stack) {
			t.Fatal("mismatched advertised stacks")
		}
	}
	m := New(Options{})
	dst := netip.MustParseAddrPort("10.24.0.3:8080")
	m.UpsertBackend(BackendSpec{ID: "et", Peers: []netip.Addr{dst.Addr()}, Dial: func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != dst.String() {
			return nil, ErrNoRoute
		}
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	}})
	b := newBridge(m, nil, "fake", nil, t.Logf)
	defer b.cancel()
	h := singHandler{b}
	if h.JudgeFlow(6, dst, dst, nil).Action != sing.ActionAccept || h.JudgeFlow(17, dst, netip.AddrPortFrom(DNSAddr, 53), nil).Action != sing.ActionDrop {
		t.Fatal("invalid flow verdict")
	}
	client, server := net.Pipe()
	defer client.Close()
	go h.NewConnectionEx(t.Context(), server, M.Socksaddr{}, M.SocksaddrFromNetIP(dst), nil)
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 5)
	if _, err := io.ReadFull(client, p); err != nil || string(p) != "hello" {
		t.Fatalf("relay reply %q: %v", p, err)
	}
}
