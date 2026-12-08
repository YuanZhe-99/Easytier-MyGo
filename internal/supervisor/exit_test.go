package supervisor

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

type stubBackend struct {
	mu          sync.Mutex
	tunIP       netip.Addr
	tunIdx      int
	tunName     string
	routes      []exitroute.OSRoute
	ipv6Default bool
	addErr      error
}

func (b *stubBackend) FindTUN(ip netip.Addr) (int, string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tunIP == ip && b.tunIdx > 0 {
		return b.tunIdx, b.tunName, true
	}
	return 0, "", false
}

func (b *stubBackend) ListIPv4Routes() ([]exitroute.OSRoute, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.routes), nil
}

func (b *stubBackend) HasNonTUNIPv6Default(tunIdx int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ipv6Default
}

func (b *stubBackend) AddSplitDefault(tunIdx int, tunName string, _ netip.Addr) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.addErr != nil {
		return b.addErr
	}
	b.routes = append(b.routes,
		exitroute.OSRoute{Prefix: netip.MustParsePrefix("0.0.0.0/1"), IfIndex: tunIdx, IfName: tunName, Metric: 50},
		exitroute.OSRoute{Prefix: netip.MustParsePrefix("128.0.0.0/1"), IfIndex: tunIdx, IfName: tunName, Metric: 50},
	)
	return nil
}

func (b *stubBackend) DelSplitDefault(tunIdx int, _ string, _ netip.Addr) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.routes = slices.DeleteFunc(b.routes, func(r exitroute.OSRoute) bool {
		return r.IfIndex == tunIdx && r.Prefix.Bits() == 1
	})
	return nil
}

func (b *stubBackend) AddBypassHost(dst, gw netip.Addr, physIdx int, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.routes = append(b.routes, exitroute.OSRoute{Prefix: netip.PrefixFrom(dst, 32), Gateway: gw, IfIndex: physIdx, Metric: 10})
	return nil
}

func (b *stubBackend) DelBypassHost(dst, _ netip.Addr, _ int, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.routes = slices.DeleteFunc(b.routes, func(r exitroute.OSRoute) bool {
		return r.Prefix == netip.PrefixFrom(dst, 32)
	})
	return nil
}

type stubLease struct {
	owner string
}

func (l *stubLease) Acquire(id string) bool {
	if l.owner == "" || l.owner == id {
		l.owner = id
		return true
	}
	return false
}

func (l *stubLease) Release(id string) {
	if l.owner == id {
		l.owner = ""
	}
}

func (l *stubLease) Owner() string { return l.owner }

func TestEvaluateExitNodeStates(t *testing.T) {
	node := &coreadapter.NodeInfo{
		PeerID:   1,
		IPv4Addr: "10.144.144.2/24",
		Hostname: "laptop",
	}
	onlinePairs := []coreadapter.PeerRoutePair{
		{
			Route: coreadapter.PeerRoute{
				PeerID:   2,
				Hostname: "home-exit",
				IPv4Addr: &coreadapter.IPCIDR{
					Address:       coreadapter.IPAddr{Addr: 10<<24 | 144<<16 | 144<<8 | 1},
					NetworkLength: 24,
				},
				STUNInfo: coreadapter.STUNInfo{PublicIP: []string{"203.0.113.5"}},
			},
			Peer: coreadapter.PeerConnInfo{
				Conns: []coreadapter.PeerConn{
					{Tunnel: coreadapter.TunnelInfo{ResolvedRemoteAddr: &coreadapter.URLBox{URL: "udp://203.0.113.5:11010"}}},
				},
			},
		},
	}

	makeWorker := func(sum configdoc.Summary, mini, priv, auto bool, b exitroute.Backend, l exitroute.Lease) *Worker {
		w := New(Config{
			ID:            "net1",
			Dir:           t.TempDir(),
			Mini:          mini,
			Privileged:    priv,
			ExitAutoRoute: auto,
			ExitBackend:   b,
			ExitLease:     l,
		})
		w.run = true
		w.eng.(*easyTier).applied = sum
		return w
	}

	// 1. Active with managed split routes and IPv6 bypass warning.
	fb := &stubBackend{
		tunIP:   netip.MustParseAddr("10.144.144.2"),
		tunIdx:  5,
		tunName: "etm0",
		routes: []exitroute.OSRoute{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, Metric: 25},
		},
		ipv6Default: true,
	}
	w := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}}, false, true, true, fb, &stubLease{})
	st, activeIP := w.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st == nil || st.State != localapi.ExitNodeActive || activeIP != "10.144.144.1" || st.ActiveHostname != "home-exit" || st.ActivePublicIP != "203.0.113.5" || !st.SystemRouted || !st.IPv6Bypassed {
		t.Fatalf("active state mismatch: st=%+v activeIP=%q", st, activeIP)
	}
	detail := detailOf(node, onlinePairs, activeIP)
	if len(detail.Peers) != 2 || !detail.Peers[1].ExitNode {
		t.Fatalf("expected PeerInfo.ExitNode set on exit peer: %+v", detail.Peers)
	}

	// 2. Peer offline.
	st, _ = w.eng.(*easyTier).evaluateExitNode(node, nil, true)
	if st.State != localapi.ExitNodePeerOffline {
		t.Fatalf("expected peer-offline, got %+v", st)
	}

	// 3. NoTUN.
	wNoTun := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}, NoTun: true}, false, false, true, fb, &stubLease{})
	st, _ = wNoTun.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st.State != localapi.ExitNodeNoTUN {
		t.Fatalf("expected no-tun, got %+v", st)
	}

	// 4. Mini.
	wMini := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}, EnableExitNode: true}, true, true, true, fb, &stubLease{})
	st, _ = wMini.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st.State != localapi.ExitNodeMini || st.ActingAsExit {
		t.Fatalf("expected mini with ActingAsExit=false, got %+v", st)
	}

	// 5. NoRoute when unprivileged or auto-route disabled.
	fbNoSplit := &stubBackend{
		tunIP:   netip.MustParseAddr("10.144.144.2"),
		tunIdx:  5,
		tunName: "etm0",
		routes:  []exitroute.OSRoute{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, Metric: 25}},
	}
	wNoPriv := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}}, false, false, true, fbNoSplit, &stubLease{})
	st, _ = wNoPriv.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st.State != localapi.ExitNodeNoRoute {
		t.Fatalf("expected no-route when unprivileged, got %+v", st)
	}

	// 6. Conflict when another network owns lease.
	wConflict := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}}, false, true, true, fbNoSplit, &stubLease{owner: "other"})
	st, _ = wConflict.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st.State != localapi.ExitNodeConflict {
		t.Fatalf("expected conflict, got %+v", st)
	}

	// 7. RouteFailed when backend refuses route add.
	fbErr := &stubBackend{
		tunIP:   netip.MustParseAddr("10.144.144.2"),
		tunIdx:  5,
		tunName: "etm0",
		routes:  []exitroute.OSRoute{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, Metric: 25}},
		addErr:  errors.New("permission denied"),
	}
	wFail := makeWorker(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}}, false, true, true, fbErr, &stubLease{})
	st, _ = wFail.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st.State != localapi.ExitNodeRouteFailed || st.Error == "" {
		t.Fatalf("expected route-failed, got %+v", st)
	}

	// 8. Acting as exit only (no exit_nodes).
	wAct := makeWorker(configdoc.Summary{EnableExitNode: true}, false, true, true, fbNoSplit, &stubLease{})
	st, _ = wAct.eng.(*easyTier).evaluateExitNode(node, onlinePairs, true)
	if st == nil || !st.ActingAsExit || st.State != localapi.ExitNodeNone {
		t.Fatalf("expected ActingAsExit with State='', got %+v", st)
	}

	// 9. SetExitAutoRoute command updates worker flag.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	if err := w.SetExitAutoRoute(ctx, false); err != nil {
		t.Fatalf("SetExitAutoRoute: %v", err)
	}
}

// While this network routes the computer through its exit node, the other
// running networks' underlay addresses get /32 routes on the physical path
// like its own peers (PLAN.md M3.3): their remote addresses and resolved
// peer host names; one inside a more specific route (a LAN or another
// network's range) keeps that route. A network without an exit node does
// not ask for them.
func TestExitBypassesOtherNetworks(t *testing.T) {
	node := &coreadapter.NodeInfo{PeerID: 1, IPv4Addr: "10.144.144.2/24"}
	pairs := []coreadapter.PeerRoutePair{{
		Route: coreadapter.PeerRoute{PeerID: 2, IPv4Addr: &coreadapter.IPCIDR{
			Address: coreadapter.IPAddr{Addr: 10<<24 | 144<<16 | 144<<8 | 1}, NetworkLength: 24}},
		Peer: coreadapter.PeerConnInfo{Conns: []coreadapter.PeerConn{
			{Tunnel: coreadapter.TunnelInfo{ResolvedRemoteAddr: &coreadapter.URLBox{URL: "udp://203.0.113.5:11010"}}}}},
	}}
	fb := &stubBackend{
		tunIP: netip.MustParseAddr("10.144.144.2"), tunIdx: 5, tunName: "etm0",
		routes: []exitroute.OSRoute{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, Metric: 25},
			{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 2},
			{Prefix: netip.MustParsePrefix("10.88.0.0/24"), IfIndex: 7}, // another network's TUN
		},
	}
	calls := 0
	underlay := func() ([]string, []string) {
		calls++
		return []string{"tcp://relay.example:11010"},
			[]string{"tcp://198.51.100.7:11010", "198.51.100.8:41641", "tcp://192.168.1.20:11010", "tcp://10.88.0.9:11010"}
	}
	resolved := map[string][]netip.Addr{"relay.example": {netip.MustParseAddr("198.51.100.9")}}
	mk := func(sum configdoc.Summary) *easyTier {
		w := New(Config{ID: "net1", Dir: t.TempDir(), Privileged: true, ExitAutoRoute: true,
			ExitBackend: fb, ExitLease: &stubLease{}, Underlay: underlay})
		w.run = true
		e := w.eng.(*easyTier)
		e.applied = sum
		e.exitMgr = exitroute.NewManager(exitroute.ManagerConfig{NetworkID: "net1", Dir: t.TempDir(), Backend: fb, Lease: &stubLease{},
			Resolve: func(h string) ([]netip.Addr, error) { return resolved[h], nil }})
		return e
	}

	mk(configdoc.Summary{}).evaluateExitNode(node, pairs, true)
	if calls != 0 {
		t.Fatalf("a network without an exit node asked for the others' addresses")
	}

	st, _ := mk(configdoc.Summary{ExitNodes: []string{"10.144.144.1"}}).evaluateExitNode(node, pairs, true)
	if st == nil || st.State != localapi.ExitNodeActive {
		t.Fatalf("exit not active: %+v", st)
	}
	var hosts []string
	for _, r := range fb.routes {
		if r.Prefix.Bits() == 32 {
			hosts = append(hosts, r.Prefix.Addr().String())
		}
	}
	slices.Sort(hosts)
	want := []string{"198.51.100.7", "198.51.100.8", "198.51.100.9", "203.0.113.5"}
	if !slices.Equal(hosts, want) {
		t.Fatalf("bypass routes %v, want %v", hosts, want)
	}
}

// TestEvaluateExitNodeFusion verifies that Desktop Fusion Mode never reports
// ExitNodeNoTUN when easytier-core runs with projected no_tun=true, and
// instead reflects Fusion's exit-route state (Privileged TUN) or active proxy
// mode (No-Privileges).
func TestEvaluateExitNodeFusion(t *testing.T) {
	node := &coreadapter.NodeInfo{PeerID: 1, IPv4Addr: "10.144.144.2/24", Hostname: "mac"}
	pairs := []coreadapter.PeerRoutePair{{
		Route: coreadapter.PeerRoute{
			PeerID: 2, Hostname: "exit-gw",
			IPv4Addr: &coreadapter.IPCIDR{
				Address:       coreadapter.IPAddr{Addr: 10<<24 | 144<<16 | 144<<8 | 1},
				NetworkLength: 24,
			},
		},
		Peer: coreadapter.PeerConnInfo{Conns: []coreadapter.PeerConn{
			{Tunnel: coreadapter.TunnelInfo{
				RemoteAddr:         &coreadapter.URLBox{URL: "udp://exit.example:11010"},
				ResolvedRemoteAddr: &coreadapter.URLBox{URL: "udp://203.0.113.9:11010"},
			}},
		}},
	}}
	// Projected Fusion TOML always has NoTun=true.
	projected := configdoc.Summary{ExitNodes: []string{"10.144.144.1"}, NoTun: true}

	// 1. No-Privileges Fusion Proxy: active with SystemRouted=false, never ExitNodeNoTUN.
	wProxy := New(Config{ID: "net1", Dir: t.TempDir(), Privileged: false, Fusion: true})
	wProxy.eng.(*easyTier).applied = projected
	st, ip := wProxy.eng.(*easyTier).evaluateExitNode(node, pairs, true)
	if st == nil || st.State != localapi.ExitNodeActive || st.SystemRouted || ip != "10.144.144.1" {
		t.Fatalf("unprivileged fusion exit = (%+v, %q), want active SystemRouted=false", st, ip)
	}

	// 2. Privileged Fusion TUN: reflects FusionExitState (active, route-failed, pending).
	routed, v6b, errMsg := true, true, ""
	wTun := New(Config{
		ID:         "net1",
		Dir:        t.TempDir(),
		Privileged: true,
		Fusion:     true,
		FusionExitState: func() (bool, bool, string) {
			return routed, v6b, errMsg
		},
	})
	wTun.eng.(*easyTier).applied = projected
	st, _ = wTun.eng.(*easyTier).evaluateExitNode(node, pairs, true)
	if st.State != localapi.ExitNodeActive || !st.SystemRouted || !st.IPv6Bypassed {
		t.Fatalf("privileged fusion active = %+v", st)
	}
	routed, v6b, errMsg = false, false, "route add failed"
	st, _ = wTun.eng.(*easyTier).evaluateExitNode(node, pairs, true)
	if st.State != localapi.ExitNodeRouteFailed || st.Error != "route add failed" {
		t.Fatalf("privileged fusion route-failed = %+v", st)
	}
	routed, v6b, errMsg = false, false, ""
	st, _ = wTun.eng.(*easyTier).evaluateExitNode(node, pairs, true)
	if st.State != localapi.ExitNodeNoRoute {
		t.Fatalf("privileged fusion pending = %+v, want no-route", st)
	}
	// detailOf should prefer ResolvedRemoteAddr over unresolved domain RemoteAddr.
	det := detailOf(node, pairs, "10.144.144.1")
	if len(det.Peers) < 2 || len(det.Peers[1].Conns) != 1 || det.Peers[1].Conns[0].Remote != "udp://203.0.113.9:11010" {
		t.Fatalf("detailOf did not prefer ResolvedRemoteAddr: %+v", det.Peers)
	}
}
