//go:build !android

package netmux

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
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

// TestTUNBridgeExitTCPNonBlockingUDPAndDNSFallback verifies three Desktop
// Privileged Fusion TUN bridge invariants:
//  1. TCP traffic to an arbitrary internet exit IP (1.1.1.1:80) completes a
//     full 3-way handshake and data echo through gVisor + exit backend.
//  2. A stalled UDP upstream dial never blocks TUNBridge.readTUN for other packets.
//  3. UDP port-53 DNS queries transparently fall back to RFC 1035 TCP port-53
//     when the chosen exit backend is TCP-only (EasyTier socks5_proxy).
func TestTUNBridgeExitTCPNonBlockingUDPAndDNSFallback(t *testing.T) {
	// Start a fake backend TCP-only server that handles both HTTP-like echo
	// on :80 and RFC 1035 2-byte length-prefixed DNS over TCP on :53.
	blockUDP := make(chan struct{})
	defer close(blockUDP)

	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:     "et-exit",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network == "udp" {
				return nil, ErrUDPNotSupported
			}
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				if addr == "8.8.8.8:53" {
					var lb [2]byte
					if _, err := io.ReadFull(c2, lb[:]); err != nil {
						return
					}
					q := make([]byte, int(binary.BigEndian.Uint16(lb[:])))
					if _, err := io.ReadFull(c2, q); err != nil {
						return
					}
					// Echo query back with QR response bit set.
					resp := slices.Clone(q)
					resp[2] |= 0x80
					out := make([]byte, 2+len(resp))
					binary.BigEndian.PutUint16(out[:2], uint16(len(resp)))
					copy(out[2:], resp)
					_, _ = c2.Write(out)
					return
				}
				buf := make([]byte, 64)
				n, err := c2.Read(buf)
				if err != nil {
					return
				}
				_, _ = c2.Write(append([]byte("EXIT:"), buf[:n]...))
			}()
			return c1, nil
		},
	})
	m.UpsertBackend(BackendSpec{
		ID:     "slow-udp",
		SelfV4: netip.MustParseAddr("10.200.0.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.200.0.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.200.0.9")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.200.0.0/24")},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network == "udp" {
				select {
				case <-blockUDP:
				case <-ctx.Done():
				}
				return nil, context.DeadlineExceeded
			}
			return nil, ErrNoRoute
		},
	})
	m.SetExit("et-exit")

	dev := newFakeWGDevice()
	br, err := newTUNBridgeWithDevice(m, dev, "fake0", &fakeTUNSystem{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()

	// 1. Trigger a stalled UDP dial on slow-udp, then immediately send a UDP-53
	// DNS query through et-exit: readTUN must not stall, and UDP-53 must succeed
	// via RFC 1035 TCP fallback!
	dev.in <- makeUDP4Packet(FusionIPv4.String(), "10.200.0.9", 40001, 9999, []byte("stall"))

	dnsQuery := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	dev.in <- makeUDP4Packet(FusionIPv4.String(), "8.8.8.8", 45353, 53, dnsQuery)

	select {
	case rep := <-dev.out:
		u, ok := parseUDP4(rep)
		if !ok {
			t.Fatalf("DNS reply is not IPv4 UDP: %x", rep)
		}
		want := slices.Clone(dnsQuery)
		want[2] |= 0x80
		if u.src != netip.MustParseAddr("8.8.8.8") || u.dst != FusionIPv4 || !bytes.Equal(u.payload, want) {
			t.Fatalf("unexpected DNS fallback reply: src=%s dst=%s payload=%x want=%x", u.src, u.dst, u.payload, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for non-blocking UDP-53 -> TCP-53 DNS fallback reply")
	}

	// 2. Stand up a minimal client gVisor stack connected to dev.in / dev.out
	// and open a real TCP connection to public exit IP 1.1.1.1:80.
	clientStack := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	defer clientStack.Close()
	cep := channel.New(64, MTU, "")
	if e := clientStack.CreateNIC(1, cep); e != nil {
		t.Fatalf("client CreateNIC: %v", e)
	}
	if e := clientStack.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4(FusionIPv4.As4()).WithPrefix(),
	}, stack.AddressProperties{}); e != nil {
		t.Fatalf("client AddProtocolAddress: %v", e)
	}
	clientStack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})

	pumpCtx, pumpCancel := context.WithCancel(context.Background())
	defer pumpCancel()
	go func() {
		for {
			pb := cep.ReadContext(pumpCtx)
			if pb == nil {
				return
			}
			v := pb.ToView()
			pkt := slices.Clone(v.AsSlice())
			v.Release()
			pb.DecRef()
			select {
			case dev.in <- pkt:
			case <-pumpCtx.Done():
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-pumpCtx.Done():
				return
			case pkt := <-dev.out:
				pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(pkt)})
				cep.InjectInbound(ipv4.ProtocolNumber, pb)
				pb.DecRef()
			}
		}
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dialCancel()
	conn, err := gonet.DialContextTCP(dialCtx, clientStack, tcpip.FullAddress{
		NIC:  1,
		Addr: tcpip.AddrFrom4([4]byte{1, 1, 1, 1}),
		Port: 80,
	}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("TCP dial 1.1.1.1:80 through TUNBridge failed: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("TCP write: %v", err)
	}
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("TCP read: %v", err)
	}
	if got := string(buf[:n]); got != "EXIT:ping" {
		t.Fatalf("TCP exit reply = %q, want %q", got, "EXIT:ping")
	}
}
