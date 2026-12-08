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
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// TestValidateModeSettings verifies safe validation of NetworkMode, loopback
// restriction on FusionProxy, Android Fusion lock-in, and priority deduplication.
func TestValidateModeSettings(t *testing.T) {
	bad := []struct {
		host localapi.Host
		s    localapi.Settings
	}{
		{localapi.HostUser, localapi.Settings{NetworkMode: "bogus"}},
		{localapi.HostAndroid, localapi.Settings{NetworkMode: localapi.ModeIndependent}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "0.0.0.0:10808"}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "192.168.1.5:10808"}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "not-a-host-port"}},
	}
	for _, tc := range bad {
		s := tc.s
		if err := validateModeSettings(tc.host, &s); err == nil {
			t.Errorf("validateModeSettings(%s, %+v) succeeded, want error", tc.host, tc.s)
		}
	}

	good := localapi.Settings{
		NetworkMode:     localapi.ModeFusion,
		FusionProxy:     "127.0.0.1:10809",
		NetworkPriority: []string{"b", "a", "b", " ", "c"},
	}
	if err := validateModeSettings(localapi.HostUser, &good); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(good.NetworkPriority, []string{"b", "a", "c"}) {
		t.Fatalf("deduplicated priority = %v, want [b a c]", good.NetworkPriority)
	}
}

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
	defer wcancel()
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
	}, 0))
	d.fusion.mux.UpsertBackend(backendSpecFromDetail(b, localapi.NetworkStatus{State: localapi.StateConnected}, localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{
			{Local: true, IPv4: "10.126.126.1/24"},
			{IPv4: "10.126.126.5/24"},
		},
	}, 0))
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
	defer wcancel()
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, addrs := w.Underlay(); len(addrs) >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.workers[tsProf.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineTailscale, running: true}

	uris, addrs := d.fusionUnderlay()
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
