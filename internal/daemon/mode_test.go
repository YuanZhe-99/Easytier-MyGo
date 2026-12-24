//go:build !android

package daemon

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// TestFusionModeExitAndConflicts verifies that in Fusion Mode:
//  1. macOS Tailscale exit candidates ARE selectable (unlike Independent Mode).
//  2. Two same-subnet networks merge without false conflicts, while exact peer
//     IP conflicts resolve by NetworkPriority and surface in FusionStatus.
func TestFusionModeExitAndConflicts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"BackendState":"Running","Self":{"ID":"self","HostName":"me","Online":true,"TailscaleIPs":["100.64.0.1"]},"Peer":{"nodekey:2":{"ID":"nExit","HostName":"exit-box","Online":true,"ExitNodeOption":true,"TailscaleIPs":["100.64.0.9"]}}}`))
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"WantRunning":true,"CorpDNS":true,"AutoUpdate":{"Check":false,"Apply":false}}`))
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	d := storeDaemon(t)
	d.targetOS = "darwin"
	d.opts.Host = localapi.HostUser
	d.opts.Privileged = false
	d.settings.NetworkMode = localapi.ModeFusion
	d.settings.FusionProxy = "127.0.0.1:0"
	d.workers = map[string]*workerEntry{}
	d.changed = make(chan struct{}, 1)
	d.initFusion()
	defer d.stopFusion()

	p, err := d.store.CreateEngine("tailnet", "mode = \"userspace\"\n", profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	d.store.SetRun(p.ID, true)
	revPath := filepath.Join(d.opts.StateDir, "rev.toml")
	if err := os.WriteFile(revPath, []byte("mode = \"userspace\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:       p.ID,
		Identity: tsstate.Identity{Root: filepath.Join(d.opts.StateDir, "ts", p.ID)},
		Fusion:   true,
		Host:     &fakeExitTSHost{addr: ln.Addr().String()},
		Logf:     t.Logf,
	})
	w := supervisor.New(supervisor.Config{
		ID:                p.ID,
		Dir:               filepath.Join(d.opts.StateDir, "run", p.ID),
		Engine:            eng,
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	})
	wctx, wcancel := context.WithCancel(context.Background())
	defer stopTestWorker(w, wcancel)
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Status()
		if st.Tailscale != nil && st.Tailscale.State == "Running" && len(w.Detail().Peers) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineTailscale, running: true}

	// On macOS in Fusion Mode, Tailscale userspace exit node IS selectable!
	page := d.exitPage()
	if len(page.Candidates) != 1 || !page.Candidates[0].Selectable || page.Candidates[0].Reason != "" {
		t.Fatalf("darwin fusion exit candidate = %+v, want selectable", page.Candidates)
	}

	// Verify FusionStatus conflict enrichment using priority list.
	a, _ := d.store.Create("Home", "instance_name = \"a\"\n")
	b, _ := d.store.Create("Office", "instance_name = \"b\"\n")
	d.fusion.mux.UpsertBackend(backendSpecFromDetail(a, localapi.NetworkStatus{State: localapi.StateConnected}, localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{
			{Local: true, IPv4: "10.126.126.1/24"},
			{IPv4: "10.126.126.5/24"},
		},
	}, 0, true))
	d.fusion.mux.UpsertBackend(backendSpecFromDetail(b, localapi.NetworkStatus{State: localapi.StateConnected}, localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{
			{Local: true, IPv4: "10.126.126.1/24"},
			{IPv4: "10.126.126.5/24"},
		},
	}, 0, true))
	d.syncPriority([]string{b.ID, a.ID})
	fs := d.fusionStatus()
	if !fs.Active || fs.Mode != localapi.ModeFusion || len(fs.Conflicts) != 1 {
		t.Fatalf("fusionStatus = %+v, want 1 conflict", fs)
	}
	if fs.Conflicts[0].Target != "10.126.126.5" || fs.Conflicts[0].WinnerName != "Office" || !slices.Equal(fs.Conflicts[0].ShadowedNames, []string{"Home"}) {
		t.Fatalf("enriched conflict = %+v", fs.Conflicts[0])
	}
	// Verify TUN privilege check is relaxed in Fusion Mode even without helper.
	if err := d.checkPrivilege(a.ID); err != nil {
		t.Fatalf("Fusion checkPrivilege rejected TUN config: %v", err)
	}
	// Verify peer prefix parsing helper handles bare IPs and CIDRs.
	if pfx, ok := parsePeerPrefix("10.126.126.2", 24); !ok || pfx != netip.MustParsePrefix("10.126.126.2/24") {
		t.Fatalf("parsePeerPrefix = (%v, %v)", pfx, ok)
	}
}

// TestFusionProjectEasyTier verifies that Desktop Fusion Mode projects
// flags.no_tun=true, flags.use_smoltcp=true, flags.accept_dns=false, and a
// loopback socks5_proxy onto the started copy without touching the saved doc.
func TestFusionProjectEasyTier(t *testing.T) {
	d := storeDaemon(t)
	d.opts.Host = localapi.HostUser
	d.settings.NetworkMode = localapi.ModeFusion
	d.settings.FusionProxy = "127.0.0.1:0"
	d.initFusion()
	defer d.stopFusion()

	raw := "instance_name = \"home\"\nipv4 = \"10.126.126.1\"\n[flags]\nno_tun = false\naccept_dns = true\n"
	p, err := d.store.Create("Home", raw)
	if err != nil {
		t.Fatal(err)
	}
	out, changed, err := d.projectFusionEasyTier(p.ID, raw)
	if err != nil || !changed {
		t.Fatalf("projectFusionEasyTier = (changed=%v, err=%v)", changed, err)
	}
	sum, err := configdoc.Parse(out)
	if err != nil {
		t.Fatalf("parse projected doc: %v\n%s", err, out)
	}
	if !sum.NoTun {
		t.Fatalf("projected doc did not enable no_tun:\n%s", out)
	}
	for _, want := range []string{"socks5_proxy = \"socks5://127.0.0.1:", "use_smoltcp = true", "accept_dns = false"} {
		if !strings.Contains(out, want) {
			t.Fatalf("projected doc missing %q:\n%s", want, out)
		}
	}
	// Saved document on disk must remain untouched.
	saved, _, err := d.store.Config(p.ID)
	if err != nil || saved != raw {
		t.Fatalf("saved document mutated: %q", saved)
	}
}

// TestFusionUnderlayApplyDecorateAndOverlaps verifies:
//  1. fusionUnderlay collects Tailscale controlplane, log host, DERPMap IPv4s,
//     CurAddr, PeerRelay, and exit peer Addrs.
//  2. Tailscale mode="tun" passes checkTailscaleFusion without privileged helper.
//  3. decorate sets NoTUN=false in Privileged Fusion Mode and true in Proxy mode.
//  4. decorateOverlaps suppresses inter-network KindNetwork overlaps in Fusion Mode.
func TestFusionUnderlayApplyDecorateAndOverlaps(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"BackendState":"Running",
			"Self":{"ID":"self","HostName":"me","Online":true,"Relay":"sjc","TailscaleIPs":["100.64.0.1"]},
			"ExitNodeStatus":{"ID":"nExit","Online":true},
			"Peer":{
				"nodekey:2":{
					"ID":"nExit","HostName":"exit-box","Online":true,"Active":true,
					"ExitNodeOption":true,"ExitNode":true,"Relay":"sjc",
					"CurAddr":"198.51.100.20:41641",
					"PeerRelay":"203.0.113.5:40000:12",
					"Addrs":["198.51.100.21:41641"],
					"TailscaleIPs":["100.64.0.9"]
				}
			}
		}`))
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"WantRunning":true,"CorpDNS":true,"ExitNodeID":"nExit","AutoUpdate":{"Check":false,"Apply":false}}`))
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/localapi/v0/derpmap", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Regions":{"1":{"RegionID":1,"RegionCode":"sjc","Nodes":[{"Name":"1a","RegionID":1,"HostName":"derp1.tailscale.com","IPv4":"198.51.100.99"}]}}}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	d := storeDaemon(t)
	d.targetOS = "darwin"
	d.opts.Host = localapi.HostUser
	d.opts.Privileged = false
	d.settings.NetworkMode = localapi.ModeFusion
	d.settings.FusionProxy = "127.0.0.1:0"
	d.workers = map[string]*workerEntry{}
	d.changed = make(chan struct{}, 1)
	d.initFusion()
	defer d.stopFusion()

	tsProf, err := d.store.CreateEngine("tailnet", "mode = \"tun\"\n", profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	// Fusion Mode allows Tailscale mode="tun" even without the privileged helper.
	if err := d.checkTailscaleFusion(tsProf.ID, "mode = \"tun\"\n"); err != nil {
		t.Fatalf("checkTailscaleFusion rejected mode=tun: %v", err)
	}

	d.store.SetRun(tsProf.ID, true)
	revPath := filepath.Join(d.opts.StateDir, "rev-ts.toml")
	if err := os.WriteFile(revPath, []byte("mode = \"tun\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:       tsProf.ID,
		Identity: tsstate.Identity{Root: filepath.Join(d.opts.StateDir, "ts", tsProf.ID)},
		Fusion:   true,
		ExitNode: "nExit",
		Host:     &fakeExitTSHost{addr: ln.Addr().String()},
		Logf:     t.Logf,
	})
	w := supervisor.New(supervisor.Config{
		ID:                tsProf.ID,
		Dir:               filepath.Join(d.opts.StateDir, "run", tsProf.ID),
		Engine:            eng,
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	})
	wctx, wcancel := context.WithCancel(context.Background())
	defer stopTestWorker(w, wcancel)
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	d.workers[tsProf.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineTailscale, running: true}

	// The engine caches addresses before the worker publishes its first
	// status. Wait for the daemon to see both parts of that observation.
	deadline := time.Now().Add(2 * time.Second)
	uris, addrs := d.fusionUnderlay()
	for (len(uris) < 2 || len(addrs) < 4) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		uris, addrs = d.fusionUnderlay()
	}
	for _, want := range []string{"https://controlplane.tailscale.com", "https://log.tailscale.io"} {
		if !slices.Contains(uris, want) {
			t.Fatalf("fusionUnderlay uris = %v, missing %q", uris, want)
		}
	}
	for _, want := range []string{"198.51.100.99", "198.51.100.20:41641", "203.0.113.5", "198.51.100.21:41641"} {
		if !slices.Contains(addrs, want) {
			t.Fatalf("fusionUnderlay addrs = %v, missing %q", addrs, want)
		}
	}

	// Effective NoTUN reflects Fusion ingress: true in No-Privileges Proxy, false in Privileged TUN.
	stProxy := localapi.NetworkStatus{ID: tsProf.ID, State: localapi.StateConnected, Run: true}
	d.decorate(&stProxy, tsProf)
	if !stProxy.NoTUN {
		t.Fatal("No-Privileges Fusion Mode should mark NoTUN=true")
	}
	d.opts.Privileged = true
	stPriv := localapi.NetworkStatus{ID: tsProf.ID, State: localapi.StateConnected, Run: true}
	d.decorate(&stPriv, tsProf)
	if stPriv.NoTUN {
		t.Fatal("Privileged Fusion Mode should mark NoTUN=false")
	}

	// Same-subnet networks in Privileged Fusion Mode must NOT emit KindNetwork overlaps.
	et1, _ := d.store.Create("NetA", "ipv4 = \"10.126.126.1/24\"\n")
	et2, _ := d.store.Create("NetB", "ipv4 = \"10.126.126.2/24\"\n")
	statuses := []localapi.NetworkStatus{
		{ID: et1.ID, State: localapi.StateConnected, VirtualIPv4: "10.126.126.1/24"},
		{ID: et2.ID, State: localapi.StateConnected, VirtualIPv4: "10.126.126.2/24"},
	}
	// Stub workers with minimal details so routeNetwork picks up their 10.126.126.0/24 ranges.
	w1 := supervisor.New(supervisor.Config{ID: et1.ID, Dir: filepath.Join(d.opts.StateDir, "run", et1.ID)})
	w2 := supervisor.New(supervisor.Config{ID: et2.ID, Dir: filepath.Join(d.opts.StateDir, "run", et2.ID)})
	d.workers[et1.ID] = &workerEntry{w: w1}
	d.workers[et2.ID] = &workerEntry{w: w2}
	d.decorateOverlaps(statuses)
	for _, st := range statuses {
		for _, o := range st.Overlaps {
			if o.Kind == "network" {
				t.Fatalf("Fusion Mode emitted inter-network overlap %+v", o)
			}
		}
	}
}

type fakeFusionExitBackend struct {
	mu      sync.Mutex
	tunIdx  int
	tunName string
	tunIP   netip.Addr
	routes  []exitroute.OSRoute
}

func (f *fakeFusionExitBackend) FindTUN(ip netip.Addr) (int, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ip == f.tunIP {
		return f.tunIdx, f.tunName, true
	}
	return 0, "", false
}

func (f *fakeFusionExitBackend) ListIPv4Routes() ([]exitroute.OSRoute, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.routes), nil
}

func (f *fakeFusionExitBackend) HasNonTUNIPv6Default(int) bool { return false }

func (f *fakeFusionExitBackend) AddSplitDefault(idx int, name string, _ netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append(f.routes,
		exitroute.OSRoute{Prefix: netip.MustParsePrefix("0.0.0.0/1"), IfIndex: idx, IfName: name, Metric: 10},
		exitroute.OSRoute{Prefix: netip.MustParsePrefix("128.0.0.0/1"), IfIndex: idx, IfName: name, Metric: 10},
	)
	return nil
}

func (f *fakeFusionExitBackend) DelSplitDefault(idx int, _ string, _ netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	low := netip.MustParsePrefix("0.0.0.0/1")
	high := netip.MustParsePrefix("128.0.0.0/1")
	f.routes = slices.DeleteFunc(f.routes, func(r exitroute.OSRoute) bool {
		return r.IfIndex == idx && (r.Prefix == low || r.Prefix == high)
	})
	return nil
}

func (f *fakeFusionExitBackend) AddBypassHost(dst, gw netip.Addr, idx int, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append(f.routes, exitroute.OSRoute{Prefix: netip.PrefixFrom(dst, 32), Gateway: gw, IfIndex: idx, IfName: name})
	return nil
}

func (f *fakeFusionExitBackend) DelBypassHost(dst, _ netip.Addr, _ int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	pfx := netip.PrefixFrom(dst, 32)
	f.routes = slices.DeleteFunc(f.routes, func(r exitroute.OSRoute) bool { return r.Prefix == pfx })
	return nil
}

// TestFusionExitSwitchWithdrawsImmediatelyAndSerializes verifies that:
//  1. Concurrent syncFusionExit / wakeFusionExit calls never race or crash.
//  2. Switching exit choice to another network whose peer is not yet online
//     immediately withdraws split defaults instead of holding an 8s blackhole.
func TestFusionExitSwitchWithdrawsImmediatelyAndSerializes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"BackendState":"Running",
			"Self":{"ID":"self","HostName":"me","Online":true,"Relay":"sjc","TailscaleIPs":["100.64.0.1"]},
			"ExitNodeStatus":{"ID":"nExit","Online":true},
			"Peer":{"nodekey:2":{"ID":"nExit","HostName":"exit-box","Online":true,"Active":true,"ExitNodeOption":true,"ExitNode":true,"Relay":"sjc","TailscaleIPs":["100.64.0.9"]}}
		}`))
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"WantRunning":true,"CorpDNS":true,"ExitNodeID":"nExit","AutoUpdate":{"Check":false,"Apply":false}}`))
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/localapi/v0/derpmap", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Regions":{"1":{"RegionID":1,"RegionCode":"sjc","Nodes":[{"Name":"1a","RegionID":1,"IPv4":"198.51.100.99"}]}}}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	d := storeDaemon(t)
	d.targetOS = "darwin"
	d.opts.Host = localapi.HostHelper
	d.opts.Privileged = true
	d.settings.NetworkMode = localapi.ModeFusion
	d.workers = map[string]*workerEntry{}
	d.changed = make(chan struct{}, 1)

	fb := &fakeFusionExitBackend{
		tunIdx:  17,
		tunName: "utun0",
		tunIP:   netmux.FusionIPv4,
		routes: []exitroute.OSRoute{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.168.1.1"), IfIndex: 6, IfName: "en0", Metric: 10},
			{Prefix: netip.MustParsePrefix("192.168.1.0/24"), IfIndex: 6, IfName: "en0"},
		},
	}
	ectx, ecancel := context.WithCancel(context.Background())
	ft := &fusionTUN{
		exitMgr: exitroute.NewManager(exitroute.ManagerConfig{
			NetworkID: "_fusion",
			Dir:       filepath.Join(d.opts.StateDir, "run", "_fusion"),
			Backend:   fb,
			Resolve: func(string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("198.51.100.50")}, nil
			},
		}),
		exitWake:   make(chan struct{}, 1),
		exitCancel: ecancel,
	}
	ft.exitWG.Add(1)
	go func() {
		defer ft.exitWG.Done()
		d.runFusionExitLoop(ectx, ft)
	}()
	d.fusion.tun = ft
	defer func() {
		d.fusion.mu.Lock()
		det := d.detachFusionTUNLocked()
		d.fusion.mu.Unlock()
		closeFusionTUN(det)
	}()

	tsProf, _ := d.store.CreateEngine("tailnet", "mode = \"tun\"\n", profiles.EngineTailscale)
	etProf, _ := d.store.Create("easytier", "instance_name = \"et\"\n[network_identity]\nnetwork_name = \"n\"\n")
	revPath := filepath.Join(d.opts.StateDir, "rev-ts.toml")
	if err := os.WriteFile(revPath, []byte("mode = \"tun\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:              tsProf.ID,
		Identity:        tsstate.Identity{Root: filepath.Join(d.opts.StateDir, "ts", tsProf.ID)},
		Helper:          true,
		Fusion:          true,
		ExitNode:        "nExit",
		FusionExitState: func() (bool, bool, string) { return d.fusionExitState(tsProf.ID) },
		Host:            &fakeExitTSHost{addr: ln.Addr().String()},
		Logf:            t.Logf,
	})
	w := supervisor.New(supervisor.Config{
		ID:                tsProf.ID,
		Dir:               filepath.Join(d.opts.StateDir, "run", tsProf.ID),
		Engine:            eng,
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	})
	wctx, wcancel := context.WithCancel(context.Background())
	defer stopTestWorker(w, wcancel)
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := w.Status(); st.ExitNode != nil && st.ExitNode.State != localapi.ExitNodePeerOffline {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.workers[tsProf.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineTailscale, running: true}
	etW := supervisor.New(supervisor.Config{ID: etProf.ID, Dir: filepath.Join(d.opts.StateDir, "run", etProf.ID)})
	d.workers[etProf.ID] = &workerEntry{w: etW, engine: profiles.EngineEasyTier, running: true}

	// Activate Tailscale exit and hammer syncFusionExit + wakeFusionExit concurrently.
	d.exit.mu.Lock()
	d.exit.choice = localapi.ExitChoice{Network: tsProf.ID, Node: "nExit"}
	d.exit.mu.Unlock()

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				d.wakeFusionExit()
				d.syncFusionExit()
			}
		}()
	}
	wg.Wait()

	if routed, _, errMsg := d.fusionExitState(tsProf.ID); !routed || errMsg != "" {
		t.Fatalf("Tailscale exit state = (routed=%v, err=%q), want (true, \"\")", routed, errMsg)
	}

	// Switch to EasyTier peer whose core is restarting (not online yet):
	// split default routes must withdraw immediately (no 8s grace blackhole).
	d.exit.mu.Lock()
	d.exit.choice = localapi.ExitChoice{Network: etProf.ID, Node: "192.168.156.137"}
	d.exit.mu.Unlock()
	d.syncFusionExit()

	routes, _ := fb.ListIPv4Routes()
	if ev := exitroute.Evaluate(routes, 17); ev.SystemRouted {
		t.Fatalf("split defaults stayed installed during exit-node switch: routes=%+v", routes)
	}
}

// TestFusionBackendSpecExactPeersAndAcceptRoutes verifies that Desktop Fusion
// projects only exact online remote peer IPs and explicitly accepted shared
// subnets—never blanket 100.64.0.0/10, fd7a:115c:a1e0::/48, or local /24 mesh
// subnets—so userspace engines cannot loop unmatched IPs back into Fusion TUN.
func TestFusionBackendSpecExactPeersAndAcceptRoutes(t *testing.T) {
	tsProf := profiles.Profile{ID: "ts1", Name: "Tailscale", Engine: profiles.EngineTailscale}
	tsDetail := localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{
			{Local: true, IPv4: "100.64.0.1", IPv6: "fd7a:115c:a1e0::1"},
			{Hostname: "peer-a", IPv4: "100.64.0.15", IPv6: "fd7a:115c:a1e0::15", Subnets: []string{"10.20.0.0/16", "0.0.0.0/0", "::/0"}},
			{Hostname: "off", IPv4: "100.64.0.99", Offline: true, Subnets: []string{"10.30.0.0/16"}},
		},
	}
	running := localapi.NetworkStatus{State: localapi.StateConnected, Tailscale: &localapi.TailscaleAccount{State: "Running"}}

	// Tailscale with acceptRoutes=false: exact online peer IPs only, zero CIDR Routes.
	specNoAccept := backendSpecFromDetail(tsProf, running, tsDetail, 16001, false)
	if len(specNoAccept.Routes) != 0 {
		t.Fatalf("Tailscale acceptRoutes=false emitted blanket/subnet routes: %v", specNoAccept.Routes)
	}
	wantPeers := []netip.Addr{netip.MustParseAddr("100.64.0.15"), netip.MustParseAddr("fd7a:115c:a1e0::15")}
	if !slices.Equal(specNoAccept.Peers, wantPeers) {
		t.Fatalf("Tailscale peers = %v, want %v", specNoAccept.Peers, wantPeers)
	}

	// Tailscale with acceptRoutes=true: adds non-default PrimaryRoutes, still no blanket /10 or /48.
	specAccept := backendSpecFromDetail(tsProf, running, tsDetail, 16001, true)
	wantTSRoutes := []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}
	if !slices.Equal(specAccept.Routes, wantTSRoutes) {
		t.Fatalf("Tailscale acceptRoutes=true routes = %v, want %v", specAccept.Routes, wantTSRoutes)
	}

	// Signed-out Tailscale emits zero peers and zero routes.
	needsLogin := localapi.NetworkStatus{State: localapi.StateConnecting, Tailscale: &localapi.TailscaleAccount{State: "NeedsLogin"}}
	specOut := backendSpecFromDetail(tsProf, needsLogin, tsDetail, 16001, true)
	if len(specOut.Peers) != 0 || len(specOut.Routes) != 0 {
		t.Fatalf("signed-out Tailscale emitted peers=%v routes=%v, want empty", specOut.Peers, specOut.Routes)
	}

	// EasyTier emits exact online peer IPs + shared proxy_network subnets, never blanket SelfV4/24.
	etProf := profiles.Profile{ID: "et1", Name: "EasyTier", Engine: profiles.EngineEasyTier}
	etDetail := localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{
			{Local: true, IPv4: "10.126.126.1/24"},
			{Hostname: "peer-a", IPv4: "10.126.126.2/24"},
			{Hostname: "router", IPv4: "10.126.126.3/24", Subnets: []string{"10.50.0.0/26"}},
			{Hostname: "pub", IPv4: "10.126.126.250/24", PublicServer: true},
		},
	}
	specET := backendSpecFromDetail(etProf, localapi.NetworkStatus{State: localapi.StateConnected}, etDetail, 16002, true)
	wantETPeers := []netip.Addr{netip.MustParseAddr("10.126.126.2"), netip.MustParseAddr("10.126.126.3")}
	wantETRoutes := []netip.Prefix{netip.MustParsePrefix("10.50.0.0/26")}
	if !slices.Equal(specET.Peers, wantETPeers) {
		t.Fatalf("EasyTier peers = %v, want %v", specET.Peers, wantETPeers)
	}
	if !slices.Equal(specET.Routes, wantETRoutes) {
		t.Fatalf("EasyTier routes = %v, want %v (must not include blanket SelfV4/24)", specET.Routes, wantETRoutes)
	}

	// Pushing both into netmux produces exact /32+/128 peer routes + accepted subnets only.
	mux := netmux.New(netmux.Options{})
	mux.UpsertBackend(specNoAccept)
	mux.UpsertBackend(specET)
	osRoutes := mux.Table().OSRoutes()
	for _, forbidden := range []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48", "10.126.126.0/24"} {
		if slices.Contains(osRoutes, netip.MustParsePrefix(forbidden)) {
			t.Fatalf("Desktop Fusion OSRoutes contains forbidden blanket prefix %s: %v", forbidden, osRoutes)
		}
	}
	for _, expected := range []string{"100.64.0.15/32", "fd7a:115c:a1e0::15/128", "10.126.126.2/32", "10.126.126.3/32", "10.50.0.0/26"} {
		if !slices.Contains(osRoutes, netip.MustParsePrefix(expected)) {
			t.Fatalf("Desktop Fusion OSRoutes missing %s: %v", expected, osRoutes)
		}
	}
}
