//go:build !android

package netmux

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// fakeTUNSystem records route additions and deletions for unit tests.
type fakeTUNSystem struct {
	mu    sync.Mutex
	added []netip.Prefix
	del   []netip.Prefix
}

func (f *fakeTUNSystem) adapterName() string { return "fake0" }
func (f *fakeTUNSystem) cleanup()            {}
func (f *fakeTUNSystem) up(string) error     { return nil }
func (f *fakeTUNSystem) addRoute(_ string, p netip.Prefix) error {
	f.mu.Lock()
	f.added = append(f.added, p)
	f.mu.Unlock()
	return nil
}
func (f *fakeTUNSystem) delRoute(_ string, p netip.Prefix) error {
	f.mu.Lock()
	f.del = append(f.del, p)
	f.mu.Unlock()
	return nil
}

// fakeWGDevice is a minimal in-memory wireguard/tun.Device for bridge tests.
type fakeWGDevice struct {
	events chan tun.Event
	in     chan []byte
	out    chan []byte
	done   chan struct{}
	once   sync.Once
}

func newFakeWGDevice() *fakeWGDevice {
	d := &fakeWGDevice{
		events: make(chan tun.Event, 1),
		in:     make(chan []byte, 32),
		out:    make(chan []byte, 32),
		done:   make(chan struct{}),
	}
	d.events <- tun.EventUp
	return d
}

func (d *fakeWGDevice) File() *os.File           { return nil }
func (d *fakeWGDevice) MTU() (int, error)        { return MTU, nil }
func (d *fakeWGDevice) Name() (string, error)    { return "fake0", nil }
func (d *fakeWGDevice) Events() <-chan tun.Event { return d.events }
func (d *fakeWGDevice) BatchSize() int           { return 1 }
func (d *fakeWGDevice) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	select {
	case <-d.done:
		return 0, io.EOF
	case pkt := <-d.in:
		n := copy(bufs[0][offset:], pkt)
		sizes[0] = n
		return 1, nil
	}
}
func (d *fakeWGDevice) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		cp := slices.Clone(b[offset:])
		select {
		case d.out <- cp:
		case <-d.done:
			return 0, io.EOF
		default:
		}
	}
	return len(bufs), nil
}
func (d *fakeWGDevice) Close() error {
	d.once.Do(func() { close(d.done); close(d.events) })
	return nil
}

// TestTUNBridgeSyncRoutesAndUDP verifies non-default OS route reconciliation
// (never installing 0.0.0.0/0 or ::/0 directly), clean route teardown on Close,
// and end-to-end gVisor UDP forwarding through a backend SOCKS5 UDP relay.
func TestTUNBridgeSyncRoutesAndUDP(t *testing.T) {
	sockB := startFakeBackendSOCKS5(t, "TS")
	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:       "ts1",
		SelfV4:   netip.MustParseAddr("100.64.0.1"),
		Addrs:    []netip.Prefix{netip.MustParsePrefix("100.64.0.1/10")},
		Peers:    []netip.Addr{netip.MustParseAddr("100.64.0.9")},
		Routes:   []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("0.0.0.0/0")},
		SOCKS5:   sockB,
		UDPAssoc: true,
	})

	sys := &fakeTUNSystem{}
	dev := newFakeWGDevice()
	br, err := newTUNBridgeWithDevice(m, dev, "fake0", sys, t.Logf)
	if err != nil {
		t.Fatal(err)
	}

	// SyncRoutes must install 100.64.0.0/10 and skip 0.0.0.0/0 + DNSAddr/32.
	if err := br.SyncRoutes([]netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("0.0.0.0/0"),
		netip.MustParsePrefix("::/0"),
		netip.PrefixFrom(DNSAddr, 32),
	}); err != nil {
		t.Fatal(err)
	}
	sys.mu.Lock()
	gotAdded := slices.Clone(sys.added)
	sys.mu.Unlock()
	if !slices.Equal(gotAdded, []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")}) {
		t.Fatalf("added routes = %v, want [100.64.0.0/10]", gotAdded)
	}

	// Inject a raw IPv4 UDP packet from FusionIPv4 -> 100.64.0.9:5555 into TUN
	// and verify gVisor forwards it via SOCKS5 UDP and writes the reply back!
	pkt := makeUDP4Packet(FusionIPv4.String(), "100.64.0.9", 45000, 5555, []byte("hello"))
	dev.in <- pkt

	select {
	case rep := <-dev.out:
		u, ok := parseUDP4(rep)
		if !ok {
			t.Fatalf("reply is not IPv4 UDP: %x", rep)
		}
		if u.src != netip.MustParseAddr("100.64.0.9") || u.dst != FusionIPv4 || string(u.payload) != "TS:hello" {
			t.Fatalf("unexpected UDP reply: src=%s dst=%s payload=%q", u.src, u.dst, string(u.payload))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for gVisor UDP reply through SOCKS5")
	}

	// Close must delete all installed routes cleanly.
	if err := br.Close(); err != nil {
		t.Fatal(err)
	}
	sys.mu.Lock()
	gotDel := slices.Clone(sys.del)
	sys.mu.Unlock()
	if !slices.Equal(gotDel, []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")}) {
		t.Fatalf("deleted routes on Close = %v, want [100.64.0.0/10]", gotDel)
	}

	// Also ensure DialBackend works for TCP through Mux.DialBackend.
	c, err := m.DialBackend(context.Background(), "ts1", "tcp", net.JoinHostPort("100.64.0.9", "8080"))
	if err != nil {
		t.Fatalf("Mux.DialBackend: %v", err)
	}
	_ = c.Close()
}
