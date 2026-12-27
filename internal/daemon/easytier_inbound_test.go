package daemon

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// TestEasyTierInboundProjections checks the platform transport without expanding explicit access rules.
func TestEasyTierInboundProjections(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rawNoTUN := "instance_name = \"home\"\n[network_identity]\nnetwork_name = \"mesh\"\nnetwork_secret = \"sec\"\n[flags]\nno_tun = true\nuse_smoltcp = true\n"
	prof, err := st.Create("Home", rawNoTUN)
	if err != nil {
		t.Fatal(err)
	}

	// 1. HostAndroid forces no_tun=false and use_smoltcp=false so libeasytier_ffi
	// delivers inbound packets through SetTunFD into netmux/UserspaceStack.
	dAndroid := &Daemon{
		opts:  Options{Host: localapi.HostAndroid, StateDir: dir, Logf: t.Logf},
		store: st,
	}
	out, changed, err := dAndroid.projectAndroidEasyTier(prof.ID, rawNoTUN)
	if err != nil || !changed {
		t.Fatalf("projectAndroidEasyTier: changed=%v err=%v", changed, err)
	}
	if !strings.Contains(out, "no_tun = false") || !strings.Contains(out, "use_smoltcp = false") {
		t.Fatalf("projectAndroidEasyTier output did not clear no_tun/use_smoltcp:\n%s", out)
	}

	if !strings.Contains(out, "lazy_p2p = true") {
		t.Fatal("default phone client would initiate unused peer links")
	}
	for _, setting := range []string{"lazy_p2p = false", "lazy_p2p = true", "disable_p2p = true", "p2p_only = true", "disable_relay_data = false", "enable_exit_node = true"} {
		text := "[flags]\n" + setting + "\n"
		if got, changed, err := dAndroid.projectAndroidEasyTier(prof.ID, text); err != nil || changed || got != text {
			t.Fatalf("unexpected override for %q: %q, %v", setting, got, err)
		}
	}
	if saved, _, err := st.Config(prof.ID); err != nil || saved != rawNoTUN {
		t.Fatal("mobile runtime defaults changed the document")
	}

	// 2. Desktop Independent no_tun=true enables use_smoltcp=true so inbound TCP
	// forwards cleanly to 127.0.0.1:<port>.
	rawDeskNoTUN := "instance_name = \"desk\"\n[network_identity]\nnetwork_name = \"mesh\"\n[flags]\nno_tun = true\n"
	dDesk := &Daemon{
		opts:     Options{Host: localapi.HostUser, StateDir: dir, Logf: t.Logf},
		settings: localapi.Settings{NetworkMode: localapi.ModeIndependent},
		store:    st,
	}
	outDesk, changedDesk, err := dDesk.projectDesktopNoTUN(prof.ID, rawDeskNoTUN)
	if err != nil || !changedDesk || !strings.Contains(outDesk, "use_smoltcp = true") {
		t.Fatalf("projectDesktopNoTUN = (%q, %v, %v), want use_smoltcp = true", outDesk, changedDesk, err)
	}

	// 3. Neither service registration nor recognition can authorize additional ports.
	dWL := &Daemon{
		opts:     Options{Host: localapi.HostUser, StateDir: dir, Logf: t.Logf},
		settings: localapi.Settings{NetworkMode: localapi.ModeIndependent},
		store:    st,
	}
	dWL.appBridge = appbridge.New(&daemonBridgeProvider{d: dWL}, localipc.Permissions{}, t.Logf)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go dWL.appBridge.ServeConn(ctx, c2, bridge.Caller{PID: 1, UID: 1000})
		return c1, nil
	})
	s1, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID: "com.yuanzhe.app1", Service: "svc1", Port: 48123, Protos: []string{"tcp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	s2, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID: "com.yuanzhe.app2", Service: "svc2", Port: 8050, Protos: []string{"tcp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	rawWL := "instance_name = \"wl\"\ntcp_whitelist = [\"22\", \"8000-8100\"]\n[network_identity]\nnetwork_name = \"mesh\"\n"
	outWL, _, err := dWL.project(prof.ID, rawWL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outWL, `tcp_whitelist = ["22", "8000-8100"]`) || strings.Contains(outWL, `"25880"`) || strings.Contains(outWL, `"48123"`) {
		t.Fatal("service registration expanded the configured TCP whitelist")
	}
	// Unset tcp_whitelist must remain untouched (allow-all default).
	if outUnset, _, err := dWL.project(prof.ID, rawDeskNoTUN); err != nil || strings.Contains(outUnset, "tcp_whitelist") {
		t.Fatalf("unset tcp_whitelist unexpectedly modified: %v", err)
	}
}

type daemonPeerLink struct {
	stack  *stack.Stack
	ep     *channel.Endpoint
	ctx    context.Context
	cancel context.CancelFunc
}

func newDaemonPeerLink(t *testing.T, peerIP netip.Addr) *daemonPeerLink {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	ep := channel.New(256, netmux.MTU, "")
	if e := s.CreateNIC(1, ep); e != nil {
		t.Fatalf("CreateNIC: %v", e)
	}
	a4 := peerIP.As4()
	if e := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4(a4).WithPrefix(),
	}, stack.AddressProperties{}); e != nil {
		t.Fatalf("AddProtocolAddress: %v", e)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	ctx, cancel := context.WithCancel(context.Background())
	p := &daemonPeerLink{stack: s, ep: ep, ctx: ctx, cancel: cancel}
	t.Cleanup(func() {
		cancel()
		ep.Close()
		s.Close()
	})
	return p
}

func (p *daemonPeerLink) ReadPacket(buf []byte) (int, error) {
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

func (p *daemonPeerLink) WritePacket(pkt []byte) error {
	pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(pkt)})
	p.ep.InjectInbound(ipv4.ProtocolNumber, pb)
	pb.DecRef()
	return nil
}

func (p *daemonPeerLink) Close() error {
	p.cancel()
	p.ep.Close()
	p.stack.Close()
	return nil
}

// TestAndroidDynamicServiceProxyInbound verifies end-to-end that registering a
// sibling app's OS-assigned dynamic TCP port over appbridge on Android Mode B
// automatically forwards inbound EasyTier/Tailscale overlay TCP connections
// through UserspaceStack to the local loopback listener, and tears down cleanly
// on session close.
func TestAndroidDynamicServiceProxyInbound(t *testing.T) {
	// Start a local sibling app listener on an OS-assigned dynamic loopback port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	portNum, _ := strconv.Atoi(portStr)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte("dynamic-ok"))
			}(c)
		}
	}()

	selfIP := netip.MustParseAddr("192.168.156.158")
	peerIP := netip.MustParseAddr("192.168.156.10")
	mux := netmux.New(netmux.Options{Logf: t.Logf})
	us, err := netmux.NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer us.Close()
	mux.SetLocalStack(us)

	peer := newDaemonPeerLink(t, peerIP)
	mux.AttachLink("et", peer)
	mux.SetRangesWithPeers("et",
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("192.168.156.0/24")},
		[]netip.Addr{peerIP},
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &Daemon{
		opts: Options{
			Host:                localapi.HostAndroid,
			UserspaceStack:      us,
			AndroidCallerRouted: func(string) bool { return false },
			Logf:                t.Logf,
		},
		ctx:     ctx,
		workers: map[string]*workerEntry{},
		changed: make(chan struct{}, 1),
	}
	d.appBridge = appbridge.New(&daemonBridgeProvider{d: d}, localipc.Permissions{}, t.Logf)

	cli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go d.appBridge.ServeConn(ctx, c2, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.androfuse", TrustedAndroid: true})
		return c1, nil
	})
	sess, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.androfuse",
		Service: "companion",
		Port:    uint16(portNum),
		Protos:  []string{"tcp"},
	})
	if err != nil {
		t.Fatalf("RegisterServiceSession: %v", err)
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dialCancel()
	c, err := gonet.DialContextTCP(dialCtx, peer.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(selfIP.As4()), Port: uint16(portNum)}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("remote peer dial registered dynamic port %d failed: %v", portNum, err)
	}
	got := make([]byte, 10)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read from dynamic service proxy: %v", err)
	}
	_ = c.Close()
	if string(got) != "dynamic-ok" {
		t.Fatalf("reply = %q, want dynamic-ok", got)
	}

	// Closing session unbinds the dynamic proxy port cleanly.
	_ = sess.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.serviceProxiesMu.Lock()
		n := len(d.serviceProxies)
		d.serviceProxiesMu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.serviceProxiesMu.Lock()
	rem := len(d.serviceProxies)
	d.serviceProxiesMu.Unlock()
	if rem != 0 {
		t.Fatalf("serviceProxies not cleaned up after session close: %d remaining", rem)
	}
}

// TestDaemonRefreshPeersOnDemandDiscovery verifies end-to-end over a live
// gVisor UserspaceStack + netmux EasyTier path that:
//  1. RefreshPeers discovers an unverified peer's signed NodeID and dynamic
//     service over TCP 25880 within the bounded sweep window.
//  2. daemonBridgeProvider.Peers populates Hostname, NodeID, Services, and
//     SameHostVerified=true for verified peers (and keeps SameHostVerified=false
//     while preserving raw Hostname for unverified peers).
//  3. Internal samehost TCP 25880 traffic does NOT bump netmux TrackActivity.
func TestDaemonRefreshPeersOnDemandDiscovery(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	etTOML := "instance_name = \"mesh\"\n[network_identity]\nnetwork_name = \"mesh\"\nnetwork_secret = \"secret123\"\n"
	prof, err := st.Create("Mesh", etTOML)
	if err != nil {
		t.Fatal(err)
	}
	revPath, rev, err := st.Freeze(prof.ID)
	if err != nil {
		t.Fatal(err)
	}

	selfIP := netip.MustParseAddr("192.168.156.158")
	peerIP := netip.MustParseAddr("192.168.156.10")
	unverifiedIP := netip.MustParseAddr("192.168.156.20")

	// Peer runs a real samehost.Server on peerIP:25880 inside its gVisor stack.
	peerID := samehost.NewIdentity()
	const wantNodeID = "a1b2c3d4e5f60718"
	peerSrv := samehost.NewServer(peerID, func() string { return "workstation" })
	peerSrv.SetNodeID(func() string { return wantNodeID })
	peerSrv.SetServices(func() []samehost.ServiceInfo {
		return []samehost.ServiceInfo{{
			AppID:   "com.yuanzhe.androfuse",
			AppName: "AndroFuse",
			Service: "companion",
			Port:    49222,
			Protos:  []string{"tcp"},
			Meta:    map[string]string{"platform": "windows/amd64"},
		}}
	})
	peerSrv.SetOwn([]samehost.Own{{Addr: peerIP, Key: samehost.EasyTierKey("mesh", "secret123")}})

	peerLink := newDaemonPeerLink(t, peerIP)
	ln, err := gonet.ListenTCP(peerLink.stack, tcpip.FullAddress{
		NIC:  1,
		Addr: tcpip.AddrFrom4(peerIP.As4()),
		Port: samehost.Port,
	}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer ListenTCP 25880: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go peerSrv.ServeConn(c)
		}
	}()

	mux := netmux.New(netmux.Options{TrackActivity: true, Logf: t.Logf})
	us, err := netmux.NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer us.Close()
	mux.SetLocalStack(us)
	mux.AttachLink(prof.ID, peerLink)
	mux.SetRangesWithPeers(prof.ID,
		[]netip.Prefix{netip.PrefixFrom(selfIP, 24)},
		[]netip.Prefix{netip.MustParsePrefix("192.168.156.0/24")},
		[]netip.Addr{peerIP, unverifiedIP},
	)

	// Record initial TrackActivity timestamp before any samehost exchange.
	time.Sleep(15 * time.Millisecond)
	actBefore := mux.LastActivity(prof.ID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Helper converts IPv4 string to uint32 (big-endian) for EasyTier libInfo JSON.
	ipU32 := func(ip netip.Addr) uint32 {
		b := ip.As4()
		return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	}
	etLib := &fakeStatefulLib{}
	etLib.set(map[string]string{
		"mygo-" + prof.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"fold","version":"2.7.2","virtual_ipv4":{"address":{"addr":` + strconv.FormatUint(uint64(ipU32(selfIP)), 10) + `},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":` + strconv.FormatUint(uint64(ipU32(peerIP)), 10) + `},"network_length":24},"hostname":"workstation"}},{"peer":{"peer_id":3},"route":{"peer_id":3,"ipv4_addr":{"address":{"addr":` + strconv.FormatUint(uint64(ipU32(unverifiedIP)), 10) + `},"network_length":24},"hostname":"af-0102030405060708-c03a"}}]}`,
	})
	ev, err := newEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{
		opts: Options{
			Host:           localapi.HostAndroid,
			StateDir:       dir,
			UserspaceStack: us,
			Tun:            mux,
			Logf:           t.Logf,
		},
		store:   st,
		events:  ev,
		workers: map[string]*workerEntry{},
		changed: make(chan struct{}, 1),
		ctx:     ctx,
		cancel:  cancel,
		docMeta: map[string]docSummary{},
	}
	if !d.initSame() {
		t.Fatal("initSame failed")
	}

	wCfg := supervisor.Config{
		ID:                prof.ID,
		Dir:               dir,
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	wCfg.Engine = supervisor.NewEasyTierLib(wCfg, etLib, nil)
	w := supervisor.New(wCfg)
	wctx, wcancel := context.WithCancel(ctx)
	defer stopTestWorker(w, wcancel)
	d.workers[prof.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineEasyTier, running: true}
	go w.Run(wctx)
	if err := w.Connect(ctx, revPath, rev); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if w.Status().State == localapi.StateConnected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if w.Status().State != localapi.StateConnected {
		t.Fatalf("worker did not connect: %+v", w.Status())
	}

	// Trigger bounded on-demand RefreshPeers sweep.
	d.RefreshPeers(ctx, true)

	// Confirm samehost TCP 25880 traffic NEVER updated TrackActivity.
	if actAfter := mux.LastActivity(prof.ID); !actAfter.Equal(actBefore) {
		t.Fatalf("samehost TCP 25880 bumped netmux TrackActivity: before=%v after=%v", actBefore, actAfter)
	}

	prov := &daemonBridgeProvider{d: d}
	peers := prov.Peers()
	var verifiedPeer, rawPeer *appbridge.PeerSnapshot
	for i := range peers {
		if len(peers[i].IPv4s) > 0 && peers[i].IPv4s[0] == peerIP.String() {
			verifiedPeer = &peers[i]
		}
		if len(peers[i].IPv4s) > 0 && peers[i].IPv4s[0] == unverifiedIP.String() {
			rawPeer = &peers[i]
		}
	}
	if verifiedPeer == nil || !verifiedPeer.SameHostVerified || verifiedPeer.NodeID != wantNodeID || verifiedPeer.Hostname != "workstation" || verifiedPeer.Platform != "windows" || len(verifiedPeer.Services) != 1 || verifiedPeer.Services[0].Port != 49222 {
		t.Fatalf("verified peer snapshot = %+v, want NodeID=%s Hostname=workstation Platform=windows ServicePort=49222", verifiedPeer, wantNodeID)
	}
	if rawPeer == nil || rawPeer.SameHostVerified || rawPeer.NodeID != "" || rawPeer.Hostname != "af-0102030405060708-c03a" {
		t.Fatalf("unverified peer snapshot = %+v, want SameHostVerified=false NodeID=\"\" Hostname=af-0102030405060708-c03a", rawPeer)
	}
}
