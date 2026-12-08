package exitroute

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestEvaluate(t *testing.T) {
	physGW := netip.MustParseAddr("192.168.1.1")
	cases := []struct {
		name           string
		routes         []OSRoute
		tunIdx         int
		wantRouted     bool
		wantPhysGW     netip.Addr
		wantPhysIdx    int
		wantHasPhysDef bool
	}{
		{
			name: "physical default only",
			routes: []OSRoute{
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 2, IfName: "eth0", Metric: 25},
			},
			tunIdx:         5,
			wantRouted:     false,
			wantPhysGW:     physGW,
			wantPhysIdx:    2,
			wantHasPhysDef: true,
		},
		{
			name: "easytier manual 0.0.0.0/0 with worse metric loses",
			routes: []OSRoute{
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 2, IfName: "eth0", Metric: 25},
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), IfIndex: 5, IfName: "etm0", Metric: 9000},
			},
			tunIdx:         5,
			wantRouted:     false,
			wantPhysGW:     physGW,
			wantPhysIdx:    2,
			wantHasPhysDef: true,
		},
		{
			name: "manual 0.0.0.0/0 with better metric wins",
			routes: []OSRoute{
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 2, IfName: "eth0", Metric: 50},
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), IfIndex: 5, IfName: "etm0", Metric: 10},
			},
			tunIdx:         5,
			wantRouted:     true,
			wantPhysGW:     physGW,
			wantPhysIdx:    2,
			wantHasPhysDef: true,
		},
		{
			name: "split /1 routes beat physical /0 regardless of metric",
			routes: []OSRoute{
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 2, IfName: "eth0", Metric: 5},
				{Prefix: netip.MustParsePrefix("0.0.0.0/1"), IfIndex: 5, IfName: "etm0", Metric: 500},
				{Prefix: netip.MustParsePrefix("128.0.0.0/1"), IfIndex: 5, IfName: "etm0", Metric: 500},
			},
			tunIdx:         5,
			wantRouted:     true,
			wantPhysGW:     physGW,
			wantPhysIdx:    2,
			wantHasPhysDef: true,
		},
		{
			name: "only half split installed does not count as routed",
			routes: []OSRoute{
				{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 2, IfName: "eth0", Metric: 25},
				{Prefix: netip.MustParsePrefix("0.0.0.0/1"), IfIndex: 5, IfName: "etm0", Metric: 50},
			},
			tunIdx:         5,
			wantRouted:     false,
			wantPhysGW:     physGW,
			wantPhysIdx:    2,
			wantHasPhysDef: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := Evaluate(tc.routes, tc.tunIdx)
			if ev.SystemRouted != tc.wantRouted {
				t.Errorf("SystemRouted = %v, want %v", ev.SystemRouted, tc.wantRouted)
			}
			if ev.HasPhysDefault != tc.wantHasPhysDef || ev.PhysGateway != tc.wantPhysGW || ev.PhysIfIndex != tc.wantPhysIdx {
				t.Errorf("phys = (%v, %v, %d), want (%v, %v, %d)",
					ev.HasPhysDefault, ev.PhysGateway, ev.PhysIfIndex,
					tc.wantHasPhysDef, tc.wantPhysGW, tc.wantPhysIdx)
			}
		})
	}
}

func TestNeedsBypass(t *testing.T) {
	routes := []OSRoute{
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, Metric: 25},
		{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 2, Metric: 25},
		{Prefix: netip.MustParsePrefix("10.144.144.0/24"), IfIndex: 5, Metric: 10},
	}
	tunPrefix := netip.MustParsePrefix("10.144.144.2/24")
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"203.0.113.10", true},
		{"192.168.1.50", false}, // covered by LAN /24
		{"10.144.144.1", false}, // covered by TUN subnet
		{"127.0.0.1", false},    // loopback
		{"169.254.1.1", false},  // link-local
		{"224.0.0.1", false},    // multicast
		{"2001:db8::1", false},  // IPv6
	} {
		if got := NeedsBypass(routes, netip.MustParseAddr(tc.ip), 5, tunPrefix); got != tc.want {
			t.Errorf("NeedsBypass(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

type fakeBackend struct {
	mu          sync.Mutex
	tunIP       netip.Addr
	tunIdx      int
	tunName     string
	routes      []OSRoute
	ipv6Default bool
	calls       []string
}

func (f *fakeBackend) FindTUN(tunIP netip.Addr) (int, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tunIP == tunIP && f.tunIdx > 0 {
		return f.tunIdx, f.tunName, true
	}
	return 0, "", false
}

func (f *fakeBackend) ListIPv4Routes() ([]OSRoute, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.routes), nil
}

func (f *fakeBackend) HasNonTUNIPv6Default(tunIfIndex int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ipv6Default
}

func (f *fakeBackend) AddSplitDefault(tunIfIndex int, tunIfName string, _ netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "add-split:"+tunIfName)
	f.routes = append(f.routes,
		OSRoute{Prefix: splitLow, IfIndex: tunIfIndex, IfName: tunIfName, Metric: 50},
		OSRoute{Prefix: splitHigh, IfIndex: tunIfIndex, IfName: tunIfName, Metric: 50},
	)
	return nil
}

func (f *fakeBackend) DelSplitDefault(tunIfIndex int, tunIfName string, _ netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "del-split:"+tunIfName)
	f.routes = slices.DeleteFunc(f.routes, func(r OSRoute) bool {
		return r.IfIndex == tunIfIndex && (r.Prefix == splitLow || r.Prefix == splitHigh)
	})
	return nil
}

func (f *fakeBackend) AddBypassHost(dst, gw netip.Addr, physIfIndex int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "add-bypass:"+dst.String()+"@"+gw.String())
	f.routes = append(f.routes, OSRoute{Prefix: netip.PrefixFrom(dst, 32), Gateway: gw, IfIndex: physIfIndex, Metric: 10})
	return nil
}

func (f *fakeBackend) DelBypassHost(dst, gw netip.Addr, _ int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "del-bypass:"+dst.String()+"@"+gw.String())
	f.routes = slices.DeleteFunc(f.routes, func(r OSRoute) bool {
		return r.Prefix == netip.PrefixFrom(dst, 32)
	})
	return nil
}

type fakeLease struct {
	mu    sync.Mutex
	owner string
}

func (l *fakeLease) Acquire(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner == "" || l.owner == id {
		l.owner = id
		return true
	}
	return false
}

func (l *fakeLease) Release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner == id {
		l.owner = ""
	}
}

func (l *fakeLease) Owner() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.owner
}

func TestManagerLifecycleAndFailOpen(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	fb := &fakeBackend{
		tunIP:   netip.MustParseAddr("10.144.144.2"),
		tunIdx:  5,
		tunName: "etm0",
		routes: []OSRoute{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, IfName: "eth0", Metric: 25},
			{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 2, IfName: "eth0", Metric: 25},
		},
		ipv6Default: true,
	}
	lease := &fakeLease{}
	mgr := NewManager(ManagerConfig{
		NetworkID:    "net1",
		Dir:          dir,
		Backend:      fb,
		Lease:        lease,
		OfflineGrace: 8 * time.Second,
		Now:          func() time.Time { return now },
		Resolve: func(host string) ([]netip.Addr, error) {
			if host == "relay.example" {
				return []netip.Addr{netip.MustParseAddr("198.51.100.2")}, nil
			}
			return nil, nil
		},
	})

	in := SyncInput{
		Active:          true,
		Privileged:      true,
		AutoRoute:       true,
		TUNPrefix:       netip.MustParsePrefix("10.144.144.2/24"),
		ConfiguredExits: []string{"10.144.144.1"},
		ExitPeerOnline:  true,
		PeerURIs:        []string{"tcp://relay.example:11010"},
		RemoteAddrs:     []string{"udp://203.0.113.10:11010", "udp://192.168.1.50:11010"},
	}

	// 1. Install bypasses + split routes.
	out := mgr.Sync(in)
	if !out.SystemRouted || !out.IPv6Bypassed || out.Conflict || out.Error != "" {
		t.Fatalf("unexpected first sync output: %+v", out)
	}
	if lease.Owner() != "net1" {
		t.Fatalf("lease owner = %q, want net1", lease.Owner())
	}
	if _, err := os.Stat(filepath.Join(dir, stateFileName)); err != nil {
		t.Fatalf("expected exitroute.json persisted: %v", err)
	}
	// LAN peer 192.168.1.50 must not get a bypass /32.
	for _, c := range fb.calls {
		if c == "add-bypass:192.168.1.50@192.168.1.1" {
			t.Fatalf("unexpected bypass for LAN IP: %v", fb.calls)
		}
	}

	// 2. Second network cannot steal lease.
	mgr2 := NewManager(ManagerConfig{
		NetworkID: "net2",
		Dir:       t.TempDir(),
		Backend:   fb,
		Lease:     lease,
	})
	out2 := mgr2.Sync(in)
	if !out2.Conflict {
		t.Fatalf("expected conflict on second network, got %+v", out2)
	}

	// 3. Exit peer goes offline: keep routes during 8s grace window.
	in.ExitPeerOnline = false
	now = now.Add(4 * time.Second)
	out = mgr.Sync(in)
	if !out.SystemRouted {
		t.Fatalf("expected routes kept during grace period, got %+v", out)
	}

	// 4. Grace expires: fail open (withdraw split + bypasses, release lease).
	now = now.Add(9 * time.Second)
	out = mgr.Sync(in)
	if out.SystemRouted {
		t.Fatalf("expected fail-open withdrawal after grace, got %+v", out)
	}
	if lease.Owner() != "" {
		t.Fatalf("expected lease released, still %q", lease.Owner())
	}
	if _, err := os.Stat(filepath.Join(dir, stateFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected exitroute.json removed after clear")
	}

	// 5. Peer returns online -> re-acquires and re-installs.
	in.ExitPeerOnline = true
	out = mgr.Sync(in)
	if !out.SystemRouted {
		t.Fatalf("expected re-install when peer comes back online: %+v", out)
	}

	// 6. Disabling AutoRoute immediately withdraws routes.
	in.AutoRoute = false
	out = mgr.Sync(in)
	if out.SystemRouted {
		t.Fatalf("expected routes cleared when AutoRoute=false: %+v", out)
	}
}

func TestCleanupAllOrphans(t *testing.T) {
	runDir := t.TempDir()
	netDir := filepath.Join(runDir, "net9")
	fb := &fakeBackend{
		tunIdx:  5,
		tunName: "etm0",
	}
	mgr := NewManager(ManagerConfig{
		NetworkID: "net9",
		Dir:       netDir,
		Backend:   fb,
	})
	fb.tunIP = netip.MustParseAddr("10.144.144.2")
	fb.routes = []OSRoute{
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 2, IfName: "eth0", Metric: 25},
	}
	out := mgr.Sync(SyncInput{
		Active:          true,
		Privileged:      true,
		AutoRoute:       true,
		TUNPrefix:       netip.MustParsePrefix("10.144.144.2/24"),
		ConfiguredExits: []string{"10.144.144.1"},
		ExitPeerOnline:  true,
		RemoteAddrs:     []string{"udp://203.0.113.10:11010"},
	})
	if !out.SystemRouted {
		t.Fatalf("setup failed: %+v", out)
	}
	fb.calls = nil

	// Simulate daemon restart calling CleanupAll before workers start.
	if err := CleanupAll(runDir, fb); err != nil {
		t.Fatalf("CleanupAll: %v", err)
	}
	if _, err := os.Stat(filepath.Join(netDir, stateFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected state file removed")
	}
	if !slices.Contains(fb.calls, "del-split:etm0") || !slices.Contains(fb.calls, "del-bypass:203.0.113.10@192.168.1.1") {
		t.Fatalf("expected split and bypass cleanup calls, got %v", fb.calls)
	}
}

func TestDarwinNetstatParsing(t *testing.T) {
	v4Sample := `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
0/1                link#17            UCS                   utun4
default            192.168.1.1        UGScg                 en0
128.0/1            link#17            UCS                   utun4
127                127.0.0.1          UCS                   lo0
192.168.1          link#6             UCS                   en0
203.0.113.10       192.168.1.1        UGHS                  en0
`
	idx := map[string]int{"en0": 6, "utun4": 17}
	routes := parseDarwinNetstatIPv4(v4Sample, idx)
	ev := Evaluate(routes, 17)
	if !ev.SystemRouted {
		t.Fatalf("expected SystemRouted=true from darwin netstat sample, routes=%+v", routes)
	}
	if ev.PhysGateway != netip.MustParseAddr("192.168.1.1") || ev.PhysIfName != "en0" {
		t.Fatalf("unexpected phys gateway: %+v", ev)
	}

	v6Sample := `Internet6:
Destination                             Gateway                         Flags         Netif Expire
default                                 fe80::1%en0                     UGcg            en0
::1                                     ::1                             UHL             lo0
`
	if !parseDarwinIPv6HasDefault(v6Sample, "utun4") {
		t.Fatal("expected IPv6 default detected on en0")
	}

	// Interface-scoped (I) and blackhole (B) default routes appearing before
	// en0 must never shadow the real global physical default gateway.
	scopedSample := `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            link#14            UCSIg                 en1
default            10.0.0.1           UGScB                 en2
default            192.168.1.1        UGScg                 en0
`
	scopedRoutes := parseDarwinNetstatIPv4(scopedSample, map[string]int{"en0": 6, "en1": 14, "en2": 15, "utun4": 17})
	scopedEv := Evaluate(scopedRoutes, 17)
	if !scopedEv.HasPhysDefault || scopedEv.PhysIfName != "en0" || scopedEv.PhysGateway != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("scoped default routes polluted PhysGateway: %+v (routes=%+v)", scopedEv, scopedRoutes)
	}
}

func TestProbeWithURLs(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203.0.113.77\n"))
	}))
	defer good.Close()

	res := probeWithURLs(context.Background(), []string{bad.URL, good.URL}, nil)
	if !res.OK || res.PublicIP != "203.0.113.77" {
		t.Fatalf("unexpected probe result: %+v", res)
	}
}

func TestDefaultBackendListSmoke(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unsupported OS")
	}
	b := DefaultBackend()
	if b == nil {
		t.Fatal("DefaultBackend returned nil")
	}
	routes, err := b.ListIPv4Routes()
	if err != nil {
		t.Fatalf("ListIPv4Routes: %v", err)
	}
	t.Logf("listed %d IPv4 routes on %s", len(routes), runtime.GOOS)
	if runtime.GOOS == "linux" && len(routes) == 0 {
		t.Fatal("expected at least one IPv4 route on Linux")
	}
}

// TestManagerConcurrentSyncAndClear verifies that concurrent Sync and Clear
// calls (as occur in Desktop Privileged Fusion Mode across worker callbacks
// and API exit switches) never race on Manager.resolved or route state.
func TestManagerConcurrentSyncAndClear(t *testing.T) {
	physGW := netip.MustParseAddr("192.168.1.1")
	tunIP := netip.MustParseAddr("100.64.254.254")
	b := &fakeBackend{
		tunIdx:  17,
		tunName: "utun0",
		tunIP:   tunIP,
		routes: []OSRoute{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: physGW, IfIndex: 6, IfName: "en0", Metric: 25},
			{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 6, IfName: "en0"},
			{Prefix: netip.MustParsePrefix("192.168.156.0/24"), IfIndex: 17, IfName: "utun0"},
		},
	}
	m := NewManager(ManagerConfig{
		NetworkID: "_fusion",
		Dir:       t.TempDir(),
		Backend:   b,
		Resolve: func(host string) ([]netip.Addr, error) {
			switch host {
			case "controlplane.tailscale.com":
				return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
			case "log.tailscale.io":
				return []netip.Addr{netip.MustParseAddr("198.51.100.11")}, nil
			default:
				return []netip.Addr{netip.MustParseAddr("203.0.113.20")}, nil
			}
		},
	})
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				if (id+i)%5 == 0 {
					_ = m.Clear()
					continue
				}
				m.Sync(SyncInput{
					Active:          true,
					Privileged:      true,
					AutoRoute:       true,
					TUNPrefix:       netip.PrefixFrom(tunIP, 32),
					ConfiguredExits: []string{"nExit"},
					ExitPeerOnline:  (id+i)%3 != 0,
					PeerURIs:        []string{"https://controlplane.tailscale.com", "https://log.tailscale.io", "tcp://public.example.net:11010"},
					RemoteAddrs:     []string{"198.51.100.55:41641", "192.168.156.137:41641"},
				})
			}
		}(g)
	}
	wg.Wait()
	if err := m.Clear(); err != nil {
		t.Fatalf("final Clear: %v", err)
	}
}

// TestNeedsBypassSkipsFusionMeshRoutes verifies that destinations covered by
// non-default routes on the Fusion TUN (such as another network's EasyTier
// subnet or Tailscale CGNAT range) are never bypassed out the physical gateway,
// while public underlay endpoints still require a /32 bypass even if an earlier
// /32 bypass already exists on the physical interface.
func TestNeedsBypassSkipsFusionMeshRoutes(t *testing.T) {
	routes := []OSRoute{
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 6, IfName: "en0"},
		{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 6, IfName: "en0"},
		{Prefix: netip.MustParsePrefix("198.51.100.55/32"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 6, IfName: "en0"},
		{Prefix: netip.MustParsePrefix("0.0.0.0/1"), IfIndex: 17, IfName: "utun0"},
		{Prefix: netip.MustParsePrefix("128.0.0.0/1"), IfIndex: 17, IfName: "utun0"},
		{Prefix: netip.MustParsePrefix("192.168.156.0/24"), IfIndex: 17, IfName: "utun0"},
		{Prefix: netip.MustParsePrefix("100.64.0.0/10"), IfIndex: 17, IfName: "utun0"},
		{Prefix: netip.MustParsePrefix("10.99.99.5/32"), IfIndex: 17, IfName: "utun0"},
	}
	tunPfx := netip.MustParsePrefix("100.64.254.254/32")
	cases := []struct {
		ip   string
		want bool
	}{
		{"192.168.156.137", false}, // EasyTier mesh subnet on Fusion TUN
		{"100.73.207.15", false},   // Tailscale CGNAT on Fusion TUN
		{"10.99.99.5", false},      // /32 peer route on Fusion TUN
		{"192.168.1.50", false},    // local physical LAN
		{"198.51.100.55", true},    // existing /32 bypass on en0 must remain planned
		{"203.0.113.44", true},     // public DERP / relay endpoint
	}
	for _, tc := range cases {
		if got := NeedsBypass(routes, netip.MustParseAddr(tc.ip), 17, tunPfx); got != tc.want {
			t.Errorf("NeedsBypass(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}
