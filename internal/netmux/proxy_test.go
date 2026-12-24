package netmux

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// startFakeBackendSOCKS5 starts a tiny loopback SOCKS5 server (TCP CONNECT +
// UDP ASSOCIATE) that echoes "<tag>:<target>" back so tests verify end-to-end
// SOCKS5 client/server chaining through Proxy.
func startFakeBackendSOCKS5(t *testing.T, tag string) netip.AddrPort {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				var h [2]byte
				if _, err := io.ReadFull(br, h[:]); err != nil {
					return
				}
				m := make([]byte, int(h[1]))
				if _, err := io.ReadFull(br, m); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x00})

				var req [4]byte
				if _, err := io.ReadFull(br, req[:]); err != nil {
					return
				}
				var host string
				switch req[3] {
				case 0x01:
					var a [4]byte
					_, _ = io.ReadFull(br, a[:])
					host = netip.AddrFrom4(a).String()
				case 0x03:
					var l [1]byte
					_, _ = io.ReadFull(br, l[:])
					dom := make([]byte, int(l[0]))
					_, _ = io.ReadFull(br, dom)
					host = string(dom)
				case 0x04:
					var a [16]byte
					_, _ = io.ReadFull(br, a[:])
					host = netip.AddrFrom16(a).String()
				}
				var pb [2]byte
				_, _ = io.ReadFull(br, pb[:])
				port := uint16(pb[0])<<8 | uint16(pb[1])

				switch req[1] {
				case 0x01:
					writeSOCKS5Reply(c, 0x00, netip.MustParseAddrPort("127.0.0.1:1"))
					_, _ = io.WriteString(c, tag+":"+host+":"+net.JoinHostPort("", stringFromUint16(port))[1:]+"\n")
				case 0x03:
					u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
					if err != nil {
						writeSOCKS5Reply(c, 0x01, netip.AddrPort{})
						return
					}
					defer u.Close()
					writeSOCKS5Reply(c, 0x00, u.LocalAddr().(*net.UDPAddr).AddrPort())
					done := make(chan struct{})
					go func() {
						defer close(done)
						buf := make([]byte, 2048)
						for {
							n, src, err := u.ReadFromUDP(buf)
							if err != nil {
								return
							}
							ip, _, up, payload, err := parseSOCKS5UDPFrame(buf[:n])
							if err != nil {
								continue
							}
							resp, _ := encodeSOCKS5UDPHeader(ip, "", up, append([]byte(tag+":"), payload...))
							_, _ = u.WriteToUDP(resp, src)
						}
					}()
					var tmp [1]byte
					_, _ = br.Read(tmp[:])
					_ = u.Close()
					<-done
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).AddrPort()
}

func stringFromUint16(p uint16) string {
	return net.JoinHostPort("0", string([]byte{
		byte('0' + (p/10000)%10),
	}))
}

// TestFusionProxySOCKS5HTTPAndDNSHint verifies auto-detection of SOCKS5 TCP,
// SOCKS5 UDP Associate, HTTP CONNECT, DNS-network-hint disambiguation on
// colliding IPs, private NXDOMAIN non-leakage, and Same Computer spreading.
func TestFusionProxySOCKS5HTTPAndDNSHint(t *testing.T) {
	sA := startFakeBackendSOCKS5(t, "A")
	sB := startFakeBackendSOCKS5(t, "B")

	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:       "net-a",
		SelfV4:   netip.MustParseAddr("10.126.126.1"),
		Addrs:    []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:    []netip.Addr{netip.MustParseAddr("10.126.126.5")},
		Routes:   []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		SOCKS5:   sA,
		UDPAssoc: true,
	})
	m.UpsertBackend(BackendSpec{
		ID:       "net-b",
		SelfV4:   netip.MustParseAddr("10.126.126.1"),
		Addrs:    []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:    []netip.Addr{netip.MustParseAddr("10.126.126.5")},
		Routes:   []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		SOCKS5:   sB,
		UDPAssoc: true,
	})
	m.SetPriority([]string{"net-a", "net-b"})

	var directCalls sync.Mutex
	var directDialed []string
	proxy := &Proxy{
		Mux: m,
		Resolve: func(_ context.Context, host string) ([]netip.Addr, string, bool) {
			switch host {
			case "nas.net-b.mygo.internal":
				return []netip.Addr{netip.MustParseAddr("10.126.126.5")}, "net-b", true
			case "missing.net-b.mygo.internal":
				return nil, "", true // private NXDOMAIN: must NOT leak!
			default:
				return nil, "", false
			}
		},
		DirectDial: func(_ context.Context, _, addr string) (net.Conn, error) {
			directCalls.Lock()
			directDialed = append(directDialed, addr)
			directCalls.Unlock()
			c1, c2 := net.Pipe()
			go func() {
				_, _ = io.WriteString(c2, "DIRECT:"+addr+"\n")
				_ = c2.Close()
			}()
			return c1, nil
		},
	}
	listenAddr, err := proxy.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	ap := netip.MustParseAddrPort(listenAddr)

	// 1. SOCKS5 TCP to colliding IP 10.126.126.5 -> priority winner net-a ("A").
	c, err := DialSOCKS5TCP(context.Background(), ap, "10.126.126.5", 8080)
	if err != nil {
		t.Fatalf("SOCKS5 TCP IP: %v", err)
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	_ = c.Close()
	if !strings.HasPrefix(line, "A:10.126.126.5:") {
		t.Fatalf("SOCKS5 colliding IP got %q, want prefix A:10.126.126.5:", line)
	}

	// 2. SOCKS5 TCP to domain nas.net-b.mygo.internal -> DNS hint overrides priority and hits net-b ("B")!
	c, err = DialSOCKS5TCP(context.Background(), ap, "nas.net-b.mygo.internal", 8080)
	if err != nil {
		t.Fatalf("SOCKS5 TCP DNS hint: %v", err)
	}
	line, _ = bufio.NewReader(c).ReadString('\n')
	_ = c.Close()
	if !strings.HasPrefix(line, "B:10.126.126.5:") {
		t.Fatalf("SOCKS5 DNS hint got %q, want prefix B:10.126.126.5:", line)
	}

	// 3. Unknown private name must fail without hitting DirectDial!
	if c, err := DialSOCKS5TCP(context.Background(), ap, "missing.net-b.mygo.internal", 80); err == nil {
		_ = c.Close()
		t.Fatal("private NXDOMAIN unexpectedly succeeded")
	}
	directCalls.Lock()
	leaked := len(directDialed)
	directCalls.Unlock()
	if leaked != 0 {
		t.Fatalf("private NXDOMAIN leaked to DirectDial: %v", directDialed)
	}

	// 4. HTTP CONNECT on the exact same port routes via DNS hint to net-b ("B").
	hc, err := net.Dial("tcp", listenAddr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(hc, "CONNECT nas.net-b.mygo.internal:443 HTTP/1.1\r\nHost: nas.net-b.mygo.internal:443\r\n\r\n")
	hbr := bufio.NewReader(hc)
	resp, err := http.ReadResponse(hbr, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("HTTP CONNECT resp = (%v, %v), want 200", resp, err)
	}
	line, _ = hbr.ReadString('\n')
	_ = hc.Close()
	if !strings.HasPrefix(line, "B:10.126.126.5:") {
		t.Fatalf("HTTP CONNECT got %q, want prefix B:10.126.126.5:", line)
	}

	// 5. SOCKS5 UDP Associate relays datagrams to priority winner net-a ("A").
	uc, err := DialSOCKS5UDP(context.Background(), ap, netip.MustParseAddrPort("10.126.126.5:5353"))
	if err != nil {
		t.Fatalf("DialSOCKS5UDP: %v", err)
	}
	defer uc.Close()
	_ = uc.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := uc.Write([]byte("ping")); err != nil {
		t.Fatalf("UDP write: %v", err)
	}
	rbuf := make([]byte, 128)
	n, err := uc.Read(rbuf)
	if err != nil {
		t.Fatalf("UDP read: %v", err)
	}
	if string(rbuf[:n]) != "A:ping" {
		t.Fatalf("UDP reply = %q, want A:ping", string(rbuf[:n]))
	}
}

// TestFusionProxySameComputerTCPFailoverAndUDPSafety verifies that Proxy:
//  1. Automatically fails over TCP to a working Same Computer path when the
//     weighted primary path refuses.
//  2. Never drops Tailscale UDP by spreading onto a TCP-only EasyTier sibling.
func TestFusionProxySameComputerTCPFailoverAndUDPSafety(t *testing.T) {
	sTS := startFakeBackendSOCKS5(t, "TS")

	// Bind and immediately close a loopback listener so sDead reliably refuses.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().(*net.TCPAddr).AddrPort()
	_ = deadLn.Close()

	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:       "et",
		Engine:   "easytier",
		SelfV4:   netip.MustParseAddr("10.126.126.1"),
		Peers:    []netip.Addr{netip.MustParseAddr("10.126.126.2")},
		SOCKS5:   deadAddr,
		UDPAssoc: false,
	})
	m.UpsertBackend(BackendSpec{
		ID:       "ts",
		Engine:   "tailscale",
		SelfV4:   netip.MustParseAddr("100.64.0.1"),
		Peers:    []netip.Addr{netip.MustParseAddr("100.64.0.15")},
		SOCKS5:   sTS,
		UDPAssoc: true,
	})
	m.SetComputers([]ComputerTarget{{
		ID: "peer-box",
		Paths: []SamePath{
			{Network: "et", Dst: netip.MustParseAddr("10.126.126.2"), Weight: 100},
			{Network: "ts", Dst: netip.MustParseAddr("100.64.0.15"), Weight: 1},
		},
	}})

	proxy := &Proxy{Mux: m}
	listenAddr, err := proxy.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	ap := netip.MustParseAddrPort(listenAddr)

	// TCP to et's IP fails over from dead et to live ts!
	c, err := DialSOCKS5TCP(context.Background(), ap, "10.126.126.2", 8080)
	if err != nil {
		t.Fatalf("Proxy TCP failover failed: %v", err)
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	_ = c.Close()
	if !strings.HasPrefix(line, "TS:100.64.0.15:") {
		t.Fatalf("Proxy TCP failover got %q, want prefix TS:100.64.0.15:", line)
	}

	// UDP to ts's IP never spreads onto TCP-only et!
	uc, err := DialSOCKS5UDP(context.Background(), ap, netip.MustParseAddrPort("100.64.0.15:5353"))
	if err != nil {
		t.Fatalf("DialSOCKS5UDP: %v", err)
	}
	defer uc.Close()
	_ = uc.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 128)
	for range 5 {
		if _, err := uc.Write([]byte("u")); err != nil {
			t.Fatalf("UDP write: %v", err)
		}
		n, err := uc.Read(buf)
		if err != nil {
			t.Fatalf("UDP read failed (misrouted to TCP-only et?): %v", err)
		}
		if string(buf[:n]) != "TS:u" {
			t.Fatalf("UDP reply = %q, want TS:u", string(buf[:n]))
		}
	}
}
