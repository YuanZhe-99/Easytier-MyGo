//go:build darwin

package balancer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

func TestDarwinSystemCommands(t *testing.T) {
	var calls []string
	ds := &darwinSystem{run: func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil, nil
	}}

	if err := ds.up("utun9"); err != nil {
		t.Fatal(err)
	}
	if err := ds.scoped(true, netip.MustParseAddr("10.1.1.2"), "utun4"); err != nil {
		t.Fatal(err)
	}
	if err := ds.route(true, "utun9", netip.MustParseAddr("10.1.1.2")); err != nil {
		t.Fatal(err)
	}
	if err := ds.route(false, "utun9", netip.MustParseAddr("10.1.1.2")); err != nil {
		t.Fatal(err)
	}
	if err := ds.scoped(false, netip.MustParseAddr("10.1.1.2"), "utun4"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"/sbin/ifconfig utun9 inet 169.254.83.1 169.254.83.1 mtu 1280 up",
		"/sbin/route -n add -host 10.1.1.2 -interface utun4 -ifscope utun4",
		"/sbin/route -n add -host 10.1.1.2 -interface utun9",
		"/sbin/route -n delete -host 10.1.1.2 -interface utun9",
		"/sbin/route -n delete -host 10.1.1.2 -interface utun4 -ifscope utun4",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls:\ngot:  %v\nwant: %v", calls, want)
	}
}

func TestDarwinSystemErrors(t *testing.T) {
	dst := netip.MustParseAddr("10.1.1.2")

	// Delete ignores "not in table".
	dsNotInTable := &darwinSystem{run: func(string, ...string) ([]byte, error) {
		return []byte("route: writing to routing socket: not in table\n"), errors.New("exit status 1")
	}}
	if err := dsNotInTable.route(false, "utun9", dst); err != nil {
		t.Fatalf("route delete not in table: %v", err)
	}
	if err := dsNotInTable.scoped(false, dst, "utun4"); err != nil {
		t.Fatalf("scoped delete not in table: %v", err)
	}

	// Add succeeds on File exists only if route -n get matches our interface.
	dsSameIf := &darwinSystem{run: func(_ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "get" {
			return []byte("   route to: 10.1.1.2\n  interface: utun9\n"), nil
		}
		return []byte("route: writing to routing socket: File exists\n"), errors.New("exit status 1")
	}}
	if err := dsSameIf.route(true, "utun9", dst); err != nil {
		t.Fatalf("route add matching existing: %v", err)
	}
	if err := dsSameIf.scoped(true, dst, "utun4"); err != nil {
		t.Fatalf("scoped add file exists: %v", err)
	}

	// Add fails when File exists points to a different interface.
	dsOtherIf := &darwinSystem{run: func(_ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "get" {
			return []byte("   route to: 10.1.1.2\n  interface: utun1\n"), nil
		}
		return []byte("route: writing to routing socket: File exists\n"), errors.New("exit status 1")
	}}
	if err := dsOtherIf.route(true, "utun9", dst); err == nil {
		t.Fatal("expected error when existing route belongs to another interface")
	}

	// macOS /sbin/route can exit 0 even when writing to the routing socket fails.
	dsExitZeroOtherIf := &darwinSystem{run: func(_ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "get" {
			return []byte("   route to: 10.1.1.2\n  interface: utun1\n"), nil
		}
		return []byte("route: writing to routing socket: File exists\n"), nil
	}}
	if err := dsExitZeroOtherIf.route(true, "utun9", dst); err == nil {
		t.Fatal("expected error on exit-0 File exists pointing to another interface")
	}

	dsExitZeroSameIf := &darwinSystem{run: func(_ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "get" {
			return []byte("   route to: 10.1.1.2\n  interface: utun9\n"), nil
		}
		return []byte("route: writing to routing socket: File exists\n"), nil
	}}
	if err := dsExitZeroSameIf.route(true, "utun9", dst); err != nil {
		t.Fatalf("exit-0 File exists matching existing interface: %v", err)
	}

	dsExitZeroNotInTable := &darwinSystem{run: func(string, ...string) ([]byte, error) {
		return []byte("route: writing to routing socket: not in table\n"), nil
	}}
	if err := dsExitZeroNotInTable.route(false, "utun9", dst); err != nil {
		t.Fatalf("exit-0 route delete not in table: %v", err)
	}
	if err := dsExitZeroNotInTable.scoped(false, dst, "utun4"); err != nil {
		t.Fatalf("exit-0 scoped delete not in table: %v", err)
	}

	dsExitZeroUnreachable := &darwinSystem{run: func(string, ...string) ([]byte, error) {
		return []byte("route: writing to routing socket: Network is unreachable\n"), nil
	}}
	if err := dsExitZeroUnreachable.scoped(true, dst, "utun4"); err == nil {
		t.Fatal("expected error on exit-0 routing socket failure in scoped add")
	}
}

func TestPrepareRawIPv4(t *testing.T) {
	pkt := make([]byte, 40)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], 40)
	binary.BigEndian.PutUint16(pkt[6:8], 0x4000) // DF bit in wire order
	pkt[10], pkt[11] = 0x12, 0x34

	raw := prepareRawIPv4(pkt)
	if got := binary.NativeEndian.Uint16(raw[2:4]); got != 40 {
		t.Fatalf("ip_len host order = %d, want 40", got)
	}
	if got := binary.NativeEndian.Uint16(raw[6:8]); got != 0x4000 {
		t.Fatalf("ip_off host order = %#x, want 0x4000", got)
	}
	if raw[10] != 0 || raw[11] != 0 {
		t.Fatalf("ip_sum = %02x%02x, want 0000", raw[10], raw[11])
	}
	// Original packet bytes are untouched.
	if pkt[10] != 0x12 || binary.BigEndian.Uint16(pkt[2:4]) != 40 {
		t.Fatal("prepareRawIPv4 mutated input slice")
	}
}

func makeIPv4Packet(src, dst netip.Addr, proto byte) []byte {
	pkt := make([]byte, 28)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = proto
	s, d := src.As4(), dst.As4()
	copy(pkt[12:16], s[:])
	copy(pkt[16:20], d[:])
	return pkt
}

func TestPassthrough(t *testing.T) {
	origFind := findInterface
	t.Cleanup(func() { findInterface = origFind })

	ownIP := netip.MustParseAddr("10.144.0.2")
	fallbackIP := netip.MustParseAddr("100.64.0.2")
	unknownIP := netip.MustParseAddr("192.0.2.55")
	peerIP := netip.MustParseAddr("10.144.0.9")

	findInterface = func(a netip.Addr) (int, string, bool) {
		switch a {
		case fallbackIP:
			return 22, "utun22", true
		case netip.MustParseAddr("169.254.83.2"):
			return 99, "utun99", true // matches balIfIndex: must not loop
		default:
			return 0, "", false
		}
	}

	type sentPkt struct {
		ifIndex int
		dst     netip.Addr
		raw     []byte
	}
	var sent []sentPkt
	b := &Balancer{
		balIfIndex: 99,
		ownIfs:     map[netip.Addr]int{ownIP: 15},
		raw: rawForwarder{
			sendFn: func(ifIndex int, dst netip.Addr, raw []byte) error {
				sent = append(sent, sentPkt{ifIndex: ifIndex, dst: dst, raw: raw})
				return nil
			},
		},
	}

	// 1. Balancer source address stays in the balancer (returns false).
	if handled := b.passthrough(makeIPv4Packet(adapterIP, peerIP, 6)); handled || len(sent) != 0 {
		t.Fatalf("adapterIP passthrough = %v, sent = %d; want false, 0", handled, len(sent))
	}

	// 2. Known local network source forwards over its interface and returns true.
	if handled := b.passthrough(makeIPv4Packet(ownIP, peerIP, 6)); !handled || len(sent) != 1 || sent[0].ifIndex != 15 || sent[0].dst != peerIP {
		t.Fatalf("ownIP passthrough = %v, sent = %+v; want true, ifIndex=15", handled, sent)
	}
	if binary.NativeEndian.Uint16(sent[0].raw[2:4]) != 28 {
		t.Fatalf("raw ip_len = %d, want 28", binary.NativeEndian.Uint16(sent[0].raw[2:4]))
	}

	// 3. Fallback FindInterface resolves a recently removed network's source.
	if handled := b.passthrough(makeIPv4Packet(fallbackIP, peerIP, 17)); !handled || len(sent) != 2 || sent[1].ifIndex != 22 {
		t.Fatalf("fallbackIP passthrough = %v, sent = %+v; want true, ifIndex=22", handled, sent)
	}

	// 4. Interface matching balIfIndex never re-injects, and unknown sources drop safely.
	if handled := b.passthrough(makeIPv4Packet(netip.MustParseAddr("169.254.83.2"), peerIP, 6)); !handled || len(sent) != 2 {
		t.Fatalf("balIfIndex guard failed: handled=%v sent=%d", handled, len(sent))
	}
	if handled := b.passthrough(makeIPv4Packet(unknownIP, peerIP, 6)); !handled || len(sent) != 2 {
		t.Fatalf("unknownIP guard failed: handled=%v sent=%d", handled, len(sent))
	}
}

// TestDarwinLiveBalancer verifies real XNU utun balancing, -ifscope routing,
// SOCK_RAW+IP_HDRINCL inbound reply passthrough, ICMP echo, failover, and
// clean teardown. Requires root and MYGO_LIVE_MACOS_BALANCER=1.
func TestDarwinLiveBalancer(t *testing.T) {
	if os.Getenv("MYGO_LIVE_MACOS_BALANCER") != "1" {
		t.Skip("set MYGO_LIVE_MACOS_BALANCER=1 (as root) to run live macOS balancer test")
	}
	if os.Geteuid() != 0 {
		t.Fatal("MYGO_LIVE_MACOS_BALANCER=1 requires root")
	}

	type simPeer struct {
		name    string
		ifIndex int
		localIP netip.Addr
		peerIP  netip.Addr
		hits    atomic.Int64
		dev     tun.Device
		stack   *stack.Stack
	}
	startSimPeer := func(localIP, peerIP, netCIDR string) *simPeer {
		dev, err := tun.CreateTUN("utun", 1280)
		if err != nil {
			t.Fatalf("CreateTUN: %v", err)
		}
		name, _ := dev.Name()
		if out, err := exec.Command("/sbin/ifconfig", name, "inet", localIP, localIP, "netmask", "255.255.255.0", "mtu", "1280", "up").CombinedOutput(); err != nil {
			dev.Close()
			t.Fatalf("ifconfig %s: %v: %s", name, err, out)
		}
		if out, err := exec.Command("/sbin/route", "-n", "add", "-net", netCIDR, "-interface", name).CombinedOutput(); err != nil {
			dev.Close()
			t.Fatalf("route add %s: %v: %s", netCIDR, err, out)
		}
		ifc, err := net.InterfaceByName(name)
		if err != nil {
			dev.Close()
			t.Fatal(err)
		}

		s := stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
		})
		ep := channel.New(512, 1280, "")
		if e := s.CreateNIC(1, ep); e != nil {
			dev.Close()
			t.Fatalf("CreateNIC: %v", e)
		}
		pIP := netip.MustParseAddr(peerIP)
		pa := tcpip.ProtocolAddress{
			Protocol: ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   tcpip.AddrFrom4(pIP.As4()),
				PrefixLen: 24,
			},
		}
		if e := s.AddProtocolAddress(1, pa, stack.AddressProperties{}); e != nil {
			dev.Close()
			t.Fatalf("AddProtocolAddress: %v", e)
		}
		s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		sp := &simPeer{
			name:    name,
			ifIndex: ifc.Index,
			localIP: netip.MustParseAddr(localIP),
			peerIP:  pIP,
			dev:     dev,
			stack:   s,
		}

		wg.Add(2)
		go func() {
			defer wg.Done()
			const off = 16
			bufs := make([][]byte, dev.BatchSize())
			for i := range bufs {
				bufs[i] = make([]byte, 65535+off)
			}
			sizes := make([]int, len(bufs))
			for {
				n, err := dev.Read(bufs, sizes, off)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					continue
				}
				for i := 0; i < n; i++ {
					pkt := bufs[i][off : off+sizes[i]]
					if len(pkt) < 20 || pkt[0]>>4 != 4 {
						continue
					}
					pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(slices.Clone(pkt))})
					ep.InjectInbound(header.IPv4ProtocolNumber, pb)
					pb.DecRef()
				}
			}
		}()
		go func() {
			defer wg.Done()
			const off = 16
			for {
				pb := ep.ReadContext(ctx)
				if pb == nil {
					return
				}
				pkt := make([]byte, off, off+pb.Size())
				for _, seg := range pb.AsSlices() {
					pkt = append(pkt, seg...)
				}
				pb.DecRef()
				_, _ = dev.Write([][]byte{pkt}, off)
			}
		}()

		ln, err := gonet.ListenTCP(s, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(pIP.As4()), Port: 18080}, ipv4.ProtocolNumber)
		if err != nil {
			cancel()
			dev.Close()
			t.Fatalf("ListenTCP: %v", err)
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				sp.hits.Add(1)
				go func(conn net.Conn) {
					defer conn.Close()
					_, _ = io.Copy(conn, conn)
				}(c)
			}
		}()

		t.Cleanup(func() {
			ln.Close()
			cancel()
			_ = exec.Command("/sbin/route", "-n", "delete", "-net", netCIDR, "-interface", name).Run()
			dev.Close()
			ep.Close()
			s.Close()
			wg.Wait()
		})
		return sp
	}

	p1 := startSimPeer("10.199.1.2", "10.199.1.1", "10.199.1.0/24")
	p2 := startSimPeer("10.199.2.2", "10.199.2.1", "10.199.2.0/24")

	bal, err := Start(t.Logf)
	if err != nil {
		t.Fatalf("balancer.Start: %v", err)
	}
	t.Cleanup(bal.Close)

	targets := []Target{{
		ID: "peer",
		Paths: []Path{
			{Network: "n1", Dst: p1.peerIP, Src: p1.localIP, IfIndex: p1.ifIndex, IfName: p1.name, Weight: 100},
			{Network: "n2", Dst: p2.peerIP, Src: p2.localIP, IfIndex: p2.ifIndex, IfName: p2.name, Weight: 100},
		},
	}}
	if err := bal.Set(targets); err != nil {
		t.Fatalf("bal.Set: %v", err)
	}
	if rOut, rErr := exec.Command("/sbin/route", "-n", "get", p1.peerIP.String()).CombinedOutput(); rErr != nil {
		t.Logf("bal=%s p1=%s p2=%s route -n get %s err=%v out=%s", bal.Name(), p1.name, p2.name, p1.peerIP, rErr, strings.TrimSpace(string(rOut)))
	} else {
		t.Logf("bal=%s p1=%s p2=%s route -n get %s:\n%s", bal.Name(), p1.name, p2.name, p1.peerIP, strings.TrimSpace(string(rOut)))
	}

	// 1. Outbound TCP balancing distributes across both simulated peers.
	for i := range 20 {
		conn, err := net.DialTimeout("tcp", "10.199.1.1:18080", 3*time.Second)
		if err != nil {
			t.Fatalf("outbound dial #%d: %v", i, err)
		}
		msg := fmt.Sprintf("hello-%d", i)
		if _, err := conn.Write([]byte(msg)); err != nil {
			conn.Close()
			t.Fatalf("write #%d: %v", i, err)
		}
		_ = conn.(*net.TCPConn).CloseWrite()
		got, err := io.ReadAll(conn)
		conn.Close()
		if err != nil || string(got) != msg {
			t.Fatalf("echo #%d: got=%q err=%v", i, got, err)
		}
	}
	counts, active := bal.Counts()
	t.Logf("outbound hits: n1=%d n2=%d counts=%v active=%d", p1.hits.Load(), p2.hits.Load(), counts, active)
	if p1.hits.Load() == 0 || p2.hits.Load() == 0 {
		t.Fatalf("expected traffic across both paths, got n1=%d n2=%d", p1.hits.Load(), p2.hits.Load())
	}

	// 2. Inbound connection from peer1 -> local Mac listener on 10.199.1.2 preserves peer1 source and delivers replies.
	hostLn, err := net.Listen("tcp4", "10.199.1.2:0")
	if err != nil {
		t.Fatalf("local Listen: %v", err)
	}
	defer hostLn.Close()
	port := hostLn.Addr().(*net.TCPAddr).Port
	remoteSeen := make(chan string, 1)
	go func() {
		c, err := hostLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		remoteSeen <- c.RemoteAddr().(*net.TCPAddr).IP.String()
		_, _ = io.Copy(c, c)
	}()
	inCtx, inCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer inCancel()
	inConn, err := gonet.DialContextTCP(inCtx, p1.stack, tcpip.FullAddress{
		NIC:  1,
		Addr: tcpip.AddrFrom4(p1.localIP.As4()),
		Port: uint16(port),
	}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("inbound DialContextTCP: %v", err)
	}
	if _, err := inConn.Write([]byte("inbound-ping")); err != nil {
		inConn.Close()
		t.Fatalf("inbound write: %v", err)
	}
	_ = inConn.CloseWrite()
	inResp, err := io.ReadAll(inConn)
	inConn.Close()
	if err != nil || string(inResp) != "inbound-ping" {
		t.Fatalf("inbound echo: got=%q err=%v", inResp, err)
	}
	if seen := <-remoteSeen; seen != p1.peerIP.String() {
		t.Fatalf("local listener saw remote IP %q, want %q", seen, p1.peerIP)
	}

	// 3. Outbound ICMP echo through the balancer adapter.
	if out, err := exec.Command("/sbin/ping", "-c", "1", "-W", "2000", p1.peerIP.String()).CombinedOutput(); err != nil {
		t.Fatalf("ping %s: %v: %s", p1.peerIP, err, out)
	}

	// 4. Failover: path 1 down -> all 10 new connections to 10.199.1.1:18080 go over path 2.
	targets[0].Paths[0].Weight = 0
	if err := bal.Set(targets); err != nil {
		t.Fatalf("bal.Set failover: %v", err)
	}
	before1, before2 := p1.hits.Load(), p2.hits.Load()
	for i := range 10 {
		conn, err := net.DialTimeout("tcp", "10.199.1.1:18080", 3*time.Second)
		if err != nil {
			t.Fatalf("failover dial #%d: %v", i, err)
		}
		var b [4]byte
		_, _ = conn.Write([]byte("ping"))
		_ = conn.(*net.TCPConn).CloseWrite()
		_, _ = io.ReadFull(conn, b[:])
		conn.Close()
		if !bytes.Equal(b[:], []byte("ping")) {
			t.Fatalf("failover echo = %q", b)
		}
	}
	if p1.hits.Load() != before1 || p2.hits.Load() != before2+10 {
		t.Fatalf("failover hits delta: n1=%d n2=%d, want 0 and 10", p1.hits.Load()-before1, p2.hits.Load()-before2)
	}

	// 5. Teardown removes all balancer routes from netstat.
	balName := bal.Name()
	bal.Close()
	out, err := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet").CombinedOutput()
	if err != nil {
		t.Fatalf("netstat: %v", err)
	}
	if strings.Contains(string(out), p1.peerIP.String()) || strings.Contains(string(out), p2.peerIP.String()) || strings.Contains(string(out), balName) {
		t.Fatalf("stale balancer routes remained in netstat:\n%s", out)
	}
}
