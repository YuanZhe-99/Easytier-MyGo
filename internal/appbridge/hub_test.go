package appbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/dialer"
	"github.com/YuanZhe-99/MyGo-Network/netkey"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

type fakeProvider struct {
	mu       sync.Mutex
	rt       RuntimeState
	nets     []NetworkSnapshot
	peers    []PeerSnapshot
	routed   bool
	socksFn  func(ctx context.Context, caller bridge.Caller, conn net.Conn) error
	inbound  map[uint16]func(conn net.Conn, remote netip.AddrPort)
	changes  int
	changeCh chan struct{}
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{
		rt: RuntimeState{
			Enabled:     true,
			NodeID:      "e4a91c087b3d2f10",
			NetworkMode: string(localapi.ModeFusion),
			Dataplane:   localapi.DataplaneUserspaceSOCKS5,
			Socks5Addr:  "127.0.0.1:10808",
			DNSAddr:     "100.100.100.53",
		},
		inbound:  map[uint16]func(conn net.Conn, remote netip.AddrPort){},
		changeCh: make(chan struct{}, 16),
	}
}

func (p *fakeProvider) RuntimeState() RuntimeState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rt
}

func (p *fakeProvider) Networks() []NetworkSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]NetworkSnapshot(nil), p.nets...)
}

func (p *fakeProvider) Peers() []PeerSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]PeerSnapshot(nil), p.peers...)
}

func (p *fakeProvider) CallerRouted(bridge.Caller) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.routed
}

func (p *fakeProvider) ServeSOCKS5(ctx context.Context, caller bridge.Caller, conn net.Conn) error {
	if p.socksFn != nil {
		return p.socksFn(ctx, caller, conn)
	}
	return errors.ErrUnsupported
}

func (p *fakeProvider) BindInboundTCP(port uint16, fn func(conn net.Conn, remote netip.AddrPort)) error {
	p.mu.Lock()
	if fn == nil {
		delete(p.inbound, port)
	} else {
		p.inbound[port] = fn
	}
	p.mu.Unlock()
	return nil
}

func (p *fakeProvider) OnStateChanged() {
	p.mu.Lock()
	p.changes++
	p.mu.Unlock()
	select {
	case p.changeCh <- struct{}{}:
	default:
	}
}

func pipeClient(ctx context.Context, hub *Hub, caller bridge.Caller) *bridge.Client {
	return bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go hub.ServeConn(ctx, c2, caller)
		return c1, nil
	})
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "etb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestStatusPeersResolveAndZeroSecretLeak verifies bridge status, peer lookup,
// resolve filters, and strict zero-secret isolation (only non-reversible
// PublicNetID is published—never network_secret or raw NetKey bytes).
func TestStatusPeersResolveAndZeroSecretLeak(t *testing.T) {
	const secret = "super-top-secret-passphrase-999"
	nk := netkey.EasyTierKey("home-mesh", secret)
	pubID := nk.PublicID()
	peerNID := "aabbccdd11223344"

	tsPubID := netkey.TailscaleKey("example.ts.net").PublicID()
	fp := newFakeProvider()
	fp.nets = []NetworkSnapshot{
		{
			ID:             "n1",
			Kind:           "easytier",
			Name:           "Home",
			PublicNetID:    pubID,
			Connected:      true,
			SelfIPv4:       "10.126.126.1",
			ScopedDomain:   "laptop.home.mygo.internal",
			MagicDNSDomain: "laptop.et.net",
			PeerCount:      1,
		},
		{
			ID:             "n2",
			Kind:           "tailscale",
			Name:           "Office",
			PublicNetID:    tsPubID,
			Connected:      true,
			SelfIPv4:       "100.64.0.10",
			ScopedDomain:   "laptop.office.mygo.internal",
			MagicDNSDomain: "laptop.tail12345.ts.net",
			PeerCount:      1,
		},
	}
	fp.peers = []PeerSnapshot{{
		NodeID:           peerNID,
		ComputerID:       "1111222233334444",
		DisplayName:      "workstation",
		SameHostVerified: true,
		IPv4s:            []string{"10.126.126.2"},
		ScopedDomain:     "workstation.home.mygo.internal",
		NetworkIDs:       []string{"n1"},
		PublicNetIDs:     []string{pubID},
		RTTMs:            7,
		Services: []localapi.PeerService{{
			AppID:   "com.yuanzhe.kyokai",
			AppName: "Kyokai",
			Service: "kyokai",
			Port:    47310,
			Protos:  []string{"tcp", "udp"},
			Meta:    map[string]string{"kyokai_legacy_id": "482916735"},
		}},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := New(fp, localipc.Permissions{}, t.Logf)
	cli := pipeClient(ctx, hub, bridge.Caller{PID: 4242, UID: 1000})

	st, err := cli.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.NodeID.Hex() != "e4a91c087b3d2f10" || st.NodeIDFormatted != "e4a9 1c08 7b3d 2f10" {
		t.Fatalf("unexpected NodeID: %+v", st)
	}
	if len(st.Networks) != 2 ||
		st.Networks[0].PublicNetID != pubID ||
		st.Networks[0].MagicDNSDomain != "laptop.et.net" ||
		st.Networks[0].ScopedDomain != "laptop.home.mygo.internal" ||
		st.Networks[1].PublicNetID != tsPubID ||
		st.Networks[1].MagicDNSDomain != "laptop.tail12345.ts.net" ||
		st.Networks[1].ScopedDomain != "laptop.office.mygo.internal" {
		t.Fatalf("unexpected Networks: %+v", st.Networks)
	}
	rawJSON, _ := json.Marshal(st)
	if strings.Contains(string(rawJSON), secret) || strings.Contains(string(rawJSON), "network_secret") || strings.Contains(string(rawJSON), "tailscaled.state") {
		t.Fatalf("secret leaked in bridge.Status JSON: %s", rawJSON)
	}

	// Resolve by NodeID, Service, Meta (kyokai_legacy_id), PublicNetID, and Host.
	parsedPeerNID, _ := nodeid.Parse(peerNID)
	cases := []struct {
		name  string
		query bridge.ResolveQuery
		want  int
	}{
		{"by NodeID", bridge.ResolveQuery{NodeID: parsedPeerNID}, 1},
		{"by Service", bridge.ResolveQuery{Service: "kyokai"}, 1},
		{"by legacy Meta", bridge.ResolveQuery{MetaKey: "kyokai_legacy_id", MetaValue: "482916735"}, 1},
		{"by PublicNetID", bridge.ResolveQuery{PublicNetID: pubID}, 1},
		{"by Host", bridge.ResolveQuery{Host: "workstation.home.mygo.internal"}, 1},
		{"non-matching Meta", bridge.ResolveQuery{MetaKey: "kyokai_legacy_id", MetaValue: "000000000"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cli.Resolve(ctx, tc.query)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("Resolve len = %d, want %d (%+v)", len(got), tc.want, got)
			}
		})
	}
}

// TestServiceLeaseAutoCleanupAndSecurityBoundaries verifies:
// - Service registration & standby lease automatically clear on socket EOF.
// - Reserved samehost port 25880 cannot be registered or listened on.
// - Android caller AppID spoofing is rejected.
// - Disabling the hub refuses requests with CodeDisabled.
// - Unknown/admin operations (e.g. config.get, shutdown) are forbidden.
func TestServiceLeaseAutoCleanupAndSecurityBoundaries(t *testing.T) {
	fp := newFakeProvider()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := New(fp, localipc.Permissions{}, t.Logf)

	cli := pipeClient(ctx, hub, bridge.Caller{PID: 1001, UID: 1000})
	svcSess, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.androfuse",
		AppName: "AndroFuse",
		Service: "companion",
		Port:    5555,
		Protos:  []string{"tcp"},
	})
	if err != nil {
		t.Fatalf("RegisterServiceSession: %v", err)
	}
	leaseSess, err := cli.AcquireLease(ctx, bridge.LeaseRequest{
		AppID:   "com.yuanzhe.androfuse",
		AppName: "AndroFuse",
		Reason:  "wireless-wake",
	})
	if err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	if !hub.HasActiveLeases() || hub.ActiveLeaseCount() != 1 {
		t.Fatalf("expected 1 active lease, got %d", hub.ActiveLeaseCount())
	}
	if svcs := hub.RegisteredServices(); len(svcs) != 1 || svcs[0].Port != 5555 {
		t.Fatalf("unexpected registered services: %+v", svcs)
	}
	as := hub.AssistantStatus()
	if !as.Enabled || as.ConnectedCount != 1 || as.ActiveLeases != 1 || len(as.Apps) != 1 || !as.Apps[0].ActiveLease {
		t.Fatalf("unexpected AssistantStatus: %+v", as)
	}

	// Reserved port 25880 must be rejected.
	if _, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.evil",
		Service: "hijack",
		Port:    samehost.Port,
	}); err == nil {
		t.Fatal("reserved samehost port 25880 was unexpectedly accepted")
	}

	// Android caller cannot spoof another package's AppID.
	androidCli := pipeClient(ctx, hub, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.siblinga", TrustedAndroid: true})
	if _, err := androidCli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.siblingb",
		Service: "spoof",
		Port:    9090,
	}); err == nil {
		t.Fatal("Android AppID spoofing was unexpectedly accepted")
	}

	// Unknown/admin operation over raw stream is rejected with CodeForbidden.
	c1, c2 := net.Pipe()
	go hub.ServeConn(ctx, c2, bridge.Caller{PID: 1001, UID: 1000})
	_, _ = c1.Write([]byte(`{"protocol":"mygo-netbridge/v1","version":1,"op":"config.get"}` + "\n"))
	line, err := bufio.NewReader(c1).ReadBytes('\n')
	_ = c1.Close()
	if err != nil {
		t.Fatalf("read forbidden resp: %v", err)
	}
	var resp bridge.Response
	if err := json.Unmarshal(line, &resp); err != nil || resp.OK || resp.Code != bridge.CodeForbidden {
		t.Fatalf("admin op resp = %+v (%v), want CodeForbidden", resp, err)
	}

	// Closing sessions auto-cleans services and leases on EOF.
	_ = svcSess.Close()
	_ = leaseSess.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !hub.HasActiveLeases() && len(hub.RegisteredServices()) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hub.HasActiveLeases() || len(hub.RegisteredServices()) != 0 {
		t.Fatalf("cleanup after EOF incomplete: leases=%d svcs=%d", hub.ActiveLeaseCount(), len(hub.RegisteredServices()))
	}

	// Disabling the hub refuses requests with CodeDisabled.
	hub.SetEnabled(false)
	_, err = cli.Status(ctx)
	var apiErr *bridge.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != bridge.CodeDisabled {
		t.Fatalf("disabled hub err = %v, want CodeDisabled", err)
	}
}

// TestDesktopSocketAuthAndSOCKS5Stream verifies real AF_UNIX bridge.sock peer
// authorization plus hijacked SOCKS5 TCP+UDP stream bridging and inbound
// listen.accept virtual forwarding.
func TestDesktopSocketAuthAndSOCKS5Stream(t *testing.T) {
	// Echo TCP server for SOCKS5 CONNECT test.
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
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
	tcpPort := uint16(tcpLn.Addr().(*net.TCPAddr).Port)

	// Echo UDP server for portless stream-framed SOCKS5 UDP ASSOCIATE test.
	udpSrv, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udpSrv.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := udpSrv.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = udpSrv.WriteToUDP(buf[:n], from)
		}
	}()
	udpPort := uint16(udpSrv.LocalAddr().(*net.UDPAddr).Port)

	mux := netmux.New(netmux.Options{Logf: t.Logf})
	proxy := &netmux.Proxy{Mux: mux, Logf: t.Logf}

	fp := newFakeProvider()
	fp.peers = []PeerSnapshot{{
		NodeID: "1234567890abcdef",
		IPv4s:  []string{"10.126.126.9"},
	}}
	fp.socksFn = func(ctx context.Context, _ bridge.Caller, conn net.Conn) error {
		proxy.ServeSOCKS5Stream(ctx, conn, true)
		return nil
	}

	dir := shortTempDir(t)
	sock := filepath.Join(dir, "bridge.sock")
	selfPerms := localipc.Permissions{
		OwnerUID: uint32(os.Getuid()),
		OwnerSID: localapi.CurrentSID(),
		Private:  true,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := New(fp, selfPerms, t.Logf)
	if err := hub.StartListener(ctx, bridge.ListenOptions{
		Path:        sock,
		Mode:        0o600,
		Permissions: selfPerms,
	}); err != nil {
		t.Fatalf("StartListener: %v", err)
	}
	t.Cleanup(hub.StopListener)

	cli := bridge.NewSocketClient(sock)
	if st, err := cli.Status(ctx); err != nil || !st.NodeID.IsZero() && st.NodeID.Hex() != "e4a91c087b3d2f10" {
		t.Fatalf("socket Status = (%+v, %v)", st, err)
	}

	// 1. SOCKS5 TCP CONNECT over bridge.sock.
	tc, err := dialer.DialSOCKS5TCP(ctx, cli.OpenSOCKS5, "127.0.0.1", tcpPort)
	if err != nil {
		t.Fatalf("DialSOCKS5TCP over bridge.sock: %v", err)
	}
	want := []byte("bridge-socks5-tcp")
	_, _ = tc.Write(want)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(tc, got); err != nil {
		t.Fatalf("tcp echo read: %v", err)
	}
	_ = tc.Close()
	if !bytes.Equal(got, want) {
		t.Fatalf("tcp echo = %q, want %q", got, want)
	}

	// 2. Portless stream-framed SOCKS5 UDP ASSOCIATE over bridge.sock.
	uc, err := dialer.DialSOCKS5UDP(ctx, cli.OpenSOCKS5, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), udpPort))
	if err != nil {
		t.Fatalf("DialSOCKS5UDP over bridge.sock: %v", err)
	}
	if !uc.StreamMode() {
		t.Fatal("expected StreamMode()=true over bridge.sock")
	}
	uwant := []byte("bridge-socks5-udp")
	_, _ = uc.Write(uwant)
	ubuf := make([]byte, 256)
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := uc.ReadFromAddr(ubuf)
	_ = uc.Close()
	if err != nil || !bytes.Equal(ubuf[:n], uwant) || from.Port() != udpPort {
		t.Fatalf("udp echo = (%q, %v, %v)", ubuf[:n], from, err)
	}

	// 3. Inbound listen.accept virtual forwarding.
	accepted := make(chan bridge.ForwardHeader, 1)
	go func() {
		conn, hdr, err := cli.AcceptInbound(ctx, bridge.ListenRequest{
			AppID:   "com.yuanzhe.androfuse",
			Service: "companion",
			Port:    7777,
			Proto:   "tcp",
		})
		if err != nil {
			return
		}
		defer conn.Close()
		accepted <- hdr
		buf := make([]byte, 16)
		k, _ := conn.Read(buf)
		_, _ = conn.Write([]byte("ok:" + string(buf[:k])))
	}()

	// Wait until BindInboundTCP registered port 7777.
	var handler func(net.Conn, netip.AddrPort)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fp.mu.Lock()
		handler = fp.inbound[7777]
		fp.mu.Unlock()
		if handler != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if handler == nil {
		t.Fatal("BindInboundTCP was not invoked for port 7777")
	}

	r1, r2 := net.Pipe()
	go handler(r2, netip.MustParseAddrPort("10.126.126.9:44321"))
	_, _ = r1.Write([]byte("hello"))
	reply := make([]byte, 8)
	if _, err := io.ReadFull(r1, reply); err != nil {
		t.Fatalf("inbound forward read: %v", err)
	}
	_ = r1.Close()
	if string(reply) != "ok:hello" {
		t.Fatalf("inbound reply = %q, want ok:hello", reply)
	}
	select {
	case hdr := <-accepted:
		if hdr.Service != "companion" || hdr.LocalPort != 7777 || hdr.RemoteNodeID.Hex() != "1234567890abcdef" {
			t.Fatalf("unexpected ForwardHeader: %+v", hdr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ForwardHeader")
	}

	// 4. Unauthorized socket peer receives no response.
	denySock := filepath.Join(dir, "deny.sock")
	denyPerms := localipc.Permissions{
		OwnerUID: ^uint32(0) - 1,
		OwnerSID: "S-1-5-21-0-999999",
		Private:  true,
	}
	denyHub := New(fp, denyPerms, t.Logf)
	if err := denyHub.StartListener(ctx, bridge.ListenOptions{
		Path:        denySock,
		Mode:        0o600,
		Permissions: denyPerms,
	}); err != nil {
		t.Fatalf("StartListener deny: %v", err)
	}
	t.Cleanup(denyHub.StopListener)
	if _, err := bridge.NewSocketClient(denySock).Status(ctx); err == nil {
		t.Fatal("unauthorized desktop peer unexpectedly succeeded on bridge.sock")
	}
}
