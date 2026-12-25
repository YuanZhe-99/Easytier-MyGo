package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/netaddr"
)

func shortDaemonDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "etd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestDaemonAppBridgeIntegration verifies end-to-end daemon integration of the
// unified NodeID, App Network Assistant (bridge.sock), RequestAppAssistant,
// Info.NodeID / Info.AppAssistant, live Settings.AppBridge toggle, and
// automatic cleanup on sibling app disconnect.
func TestDaemonAppBridgeIntegration(t *testing.T) {
	dir := shortDaemonDir(t)
	stateDir := filepath.Join(dir, "state")
	ctlSock := filepath.Join(dir, "ctl.sock")
	bridgeSock := filepath.Join(dir, "bridge.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Host:             localapi.HostUser,
			Version:          "0.7.3-test",
			StateDir:         stateDir,
			SocketPath:       ctlSock,
			BridgeSocketPath: bridgeSock,
			Authorizer:       localapi.Authorizer{OwnerUID: uint32(os.Getuid()), OwnerSID: localapi.CurrentSID(), Private: true},
			Logf:             t.Logf,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	ctl := localapi.NewClient(ctlSock)
	var info *localapi.Info
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err == nil && r.Info != nil {
			info = r.Info
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if info == nil {
		t.Fatal("daemon did not become ready in time")
	}
	if localapi.NormalizeNodeID(info.NodeID) == "" {
		t.Fatalf("Info.NodeID is not a valid 16-hex NodeID: %q", info.NodeID)
	}
	if info.AppAssistant == nil || !info.AppAssistant.Enabled || !info.AppAssistant.Ready {
		t.Fatalf("unexpected Info.AppAssistant: %+v", info.AppAssistant)
	}

	// Computers.Self must align 1:1 with Info.NodeID.
	compResp, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestComputers})
	if err != nil {
		t.Fatalf("RequestComputers: %v", err)
	}
	if compResp.Computers.Self != info.NodeID {
		t.Fatalf("Computers.Self = %q, want Info.NodeID = %q", compResp.Computers.Self, info.NodeID)
	}

	// Sibling app connects over bridge.sock, registers a service and acquires a lease.
	bcli := bridge.NewSocketClient(bridgeSock)
	bst, err := bcli.Status(ctx)
	if err != nil {
		t.Fatalf("bridge.Status: %v", err)
	}
	if bst.NodeID.Hex() != info.NodeID {
		t.Fatalf("bridge NodeID = %q, want %q", bst.NodeID.Hex(), info.NodeID)
	}

	svcSess, err := bcli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.kyokai",
		AppName: "Kyokai",
		Service: "kyokai",
		Port:    47310,
		Protos:  []string{"tcp", "udp"},
	})
	if err != nil {
		t.Fatalf("RegisterServiceSession: %v", err)
	}
	leaseSess, err := bcli.AcquireLease(ctx, bridge.LeaseRequest{
		AppID:   "com.yuanzhe.kyokai",
		AppName: "Kyokai",
		Reason:  "remote-session",
	})
	if err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	ar, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
	if err != nil {
		t.Fatalf("RequestAppAssistant: %v", err)
	}
	if ar.AppAssistant.ConnectedCount != 1 || ar.AppAssistant.ActiveLeases != 1 || len(ar.AppAssistant.Apps) != 1 {
		t.Fatalf("unexpected RequestAppAssistant: %+v", ar.AppAssistant)
	}
	if ar.AppAssistant.Apps[0].AppID != "com.yuanzhe.kyokai" || len(ar.AppAssistant.Apps[0].Services) != 1 {
		t.Fatalf("unexpected connected app entry: %+v", ar.AppAssistant.Apps[0])
	}

	// Closing sibling app sessions clears ConnectedCount and ActiveLeases automatically.
	_ = svcSess.Close()
	_ = leaseSess.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ar, err = ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
		if err == nil && ar.AppAssistant.ConnectedCount == 0 && ar.AppAssistant.ActiveLeases == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ar.AppAssistant.ConnectedCount != 0 || ar.AppAssistant.ActiveLeases != 0 {
		t.Fatalf("expected cleanup on disconnect, got %+v", ar.AppAssistant)
	}

	// Toggling Settings.AppBridge off stops bridge.sock live and reports DataplaneOff.
	sr, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsGet})
	if err != nil {
		t.Fatalf("SettingsGet: %v", err)
	}
	if !sr.Settings.AppBridgeEnabled() {
		t.Fatal("expected AppBridgeEnabled() == true by default")
	}
	s := *sr.Settings
	s.SetAppBridge(false)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}); err != nil {
		t.Fatalf("SettingsSet AppBridge=false: %v", err)
	}
	ar, err = ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
	if err != nil || ar.AppAssistant.Enabled || ar.AppAssistant.Dataplane != localapi.DataplaneOff {
		t.Fatalf("after disabling AppBridge: (%+v, %v)", ar.AppAssistant, err)
	}
	if _, err := bcli.Status(ctx); err == nil {
		t.Fatal("bridge.sock remained reachable after Settings.AppBridge=false")
	}

	// Re-enabling brings bridge.sock right back online.
	s.SetAppBridge(true)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}); err != nil {
		t.Fatalf("SettingsSet AppBridge=true: %v", err)
	}
	if _, err := bcli.Status(ctx); err != nil {
		t.Fatalf("bridge.sock did not recover after re-enabling: %v", err)
	}

	// Non-Android hosts must reject RequestNodeIDChanged.
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestNodeIDChanged, Text: "0011223344556677"}); localapi.CodeOf(err) != localapi.CodeForbidden {
		t.Fatalf("HostUser RequestNodeIDChanged err = %v, want CodeForbidden", err)
	}
}

// TestDaemonLiveNodeIDHotUpdate verifies that when Android NodeID consensus
// converges to an earlier NodeID without restarting the daemon, Info.NodeID,
// Computers.Self, active GUI Push streams, and BridgeService Status/Watch all
// reflect the converged 4x4 NodeID immediately.
func TestDaemonLiveNodeIDHotUpdate(t *testing.T) {
	dir := shortDaemonDir(t)
	stateDir := filepath.Join(dir, "state")
	ctlSock := filepath.Join(dir, "ctl.sock")

	var liveID atomic.Value
	liveID.Store("1111222233334444")

	hubCh := make(chan *appbridge.Hub, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Host:          localapi.HostAndroid,
			Version:       "0.8.1-test",
			StateDir:      stateDir,
			SocketPath:    ctlSock,
			Authorizer:    localapi.Authorizer{OwnerUID: uint32(os.Getuid()), OwnerSID: localapi.CurrentSID(), Private: true},
			AndroidReady:  func() bool { return false },
			AndroidNodeID: func() string { s, _ := liveID.Load().(string); return s },
			OnBridgeReady: func(h *appbridge.Hub) { hubCh <- h },
			Logf:          t.Logf,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	var hub *appbridge.Hub
	select {
	case hub = <-hubCh:
	case <-time.After(5 * time.Second):
		t.Fatal("appbridge hub not ready in time")
	}

	ctl := localapi.NewClient(ctlSock)
	var info *localapi.Info
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err == nil && r.Info != nil {
			info = r.Info
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if info == nil || info.NodeID != "1111222233334444" {
		t.Fatalf("initial Info.NodeID = %+v, want 1111222233334444", info)
	}

	// Start GUI session stream and BridgeService watch stream concurrently.
	pushCh := make(chan string, 16)
	go func() {
		_ = ctl.Attach(ctx, nil, func(p *localapi.Push) error {
			select {
			case pushCh <- p.NodeID:
			default:
			}
			return nil
		})
	}()

	bcli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go hub.ServeConn(ctx, c2, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.kyokai", TrustedAndroid: true})
		return c1, nil
	})
	watchCh := make(chan string, 16)
	go func() {
		_ = bcli.Watch(ctx, func(ev bridge.WatchEvent) {
			if ev.Status != nil {
				select {
				case watchCh <- ev.Status.NodeID.Hex():
				default:
				}
			}
		})
	}()

	waitFor := func(name string, ch <-chan string, want string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case got := <-ch:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for %s to deliver %s", name, want)
			}
		}
	}

	waitFor("initial GUI push", pushCh, "1111222233334444")
	waitFor("initial bridge watch", watchCh, "1111222233334444")

	// Simulate Android MyGoIdentityConsensus converging to an earlier NodeID.
	const converged = "0000111122223333"
	liveID.Store(converged)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestNodeIDChanged, Text: converged}); err != nil {
		t.Fatalf("RequestNodeIDChanged: %v", err)
	}

	if r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo}); err != nil || r.Info.NodeID != converged {
		t.Fatalf("updated Info.NodeID = (%+v, %v), want %s", r, err, converged)
	}
	if r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestComputers}); err != nil || r.Computers.Self != converged {
		t.Fatalf("updated Computers.Self = (%+v, %v), want %s", r, err, converged)
	}
	if bst, err := bcli.Status(ctx); err != nil || bst.NodeID.Hex() != converged || bst.NodeIDFormatted != "0000 1111 2222 3333" {
		t.Fatalf("updated bridge.Status = (%+v, %v), want %s", bst, err, converged)
	}
	waitFor("converged GUI push", pushCh, converged)
	waitFor("converged bridge watch", watchCh, converged)
}

type fakeBridgeDNSSystem struct{}

func (fakeBridgeDNSSystem) Name() string                       { return "fake" }
func (fakeBridgeDNSSystem) Supported() error                   { return nil }
func (fakeBridgeDNSSystem) Prepare() (string, error)           { return "127.0.0.1:0", nil }
func (fakeBridgeDNSSystem) Route(string, []string, bool) error { return nil }
func (fakeBridgeDNSSystem) Clear() error                       { return nil }
func (fakeBridgeDNSSystem) Upstreams() []netip.AddrPort        { return nil }

type fakeBridgeTailscaleHost struct {
	mu     sync.Mutex
	status ts.Status
	suffix string
	srv    *httptest.Server
}

func newFakeBridgeTailscaleHost(t *testing.T, st ts.Status, suffix string) *fakeBridgeTailscaleHost {
	t.Helper()
	h := &fakeBridgeTailscaleHost{status: st, suffix: suffix}
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		_ = json.NewEncoder(w).Encode(h.status)
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ts.Prefs{WantRunning: true})
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		suf := h.suffix
		h.mu.Unlock()
		cfg := map[string]any{
			"Routes":  map[string]any{suf + ".": nil},
			"Domains": []string{suf + "."},
			"Proxied": true,
		}
		_ = json.NewEncoder(w).Encode(cfg)
	})
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeBridgeTailscaleHost) Start(_ string, _ string, _ string, _ tsdoc.Settings) (func(context.Context) (net.Conn, error), int, error) {
	addr := h.srv.Listener.Addr().String()
	dial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	return dial, -1, nil
}

func (h *fakeBridgeTailscaleHost) Stop(string) {}

// TestDaemonBridgeProviderNetworksFullFQDNs verifies that daemonBridgeProvider.Networks
// decorates MyGo DNS names and emits this node's complete connectable host FQDNs
// (never bare zone suffixes such as "et.net", "<tailnet>.ts.net", or "<net>.mygo.internal")
// across both Tailscale and EasyTier networks.
func TestDaemonBridgeProviderNetworksFullFQDNs(t *testing.T) {
	dir := t.TempDir()
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	d := &Daemon{
		opts: Options{
			Host:       localapi.HostHelper,
			Privileged: true,
			StateDir:   dir,
			DNSSystem:  fakeBridgeDNSSystem{},
			Logf:       t.Logf,
		},
		store:   store,
		workers: map[string]*workerEntry{},
		changed: make(chan struct{}, 1),
		ctx:     ctx,
		cancel:  cancel,
		docMeta: map[string]docSummary{},
	}
	d.openDNS()
	dnsDone := make(chan struct{})
	go func() {
		d.dns.Run(ctx)
		close(dnsDone)
	}()
	t.Cleanup(func() {
		cancel()
		<-dnsDone
	})

	// 1. Tailscale network with full peer.Local.NodeName ("workstation.tail12345.ts.net.")
	tsProf, err := store.CreateEngine("Office", tsdoc.Template(), profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	tsRevPath, tsRev, err := store.Freeze(tsProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	tsHost := newFakeBridgeTailscaleHost(t, ts.Status{
		BackendState: ts.StateRunning,
		Version:      "1.106.6",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.10"), netip.MustParseAddr("fd7a:115c:a1e0::10")},
		CurrentTailnet: &ts.TailnetStatus{
			Name:            "example.ts.net",
			MagicDNSEnabled: true,
			MagicDNSSuffix:  "tail12345.ts.net",
		},
		Self: &ts.PeerStatus{
			HostName:     "workstation",
			DNSName:      "workstation.tail12345.ts.net.",
			PublicKey:    "nodekey:self1",
			Online:       true,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.10"), netip.MustParseAddr("fd7a:115c:a1e0::10")},
		},
		Peer: map[string]*ts.PeerStatus{
			"nodekey:peer1": {
				HostName:     "laptop",
				DNSName:      "laptop.tail12345.ts.net.",
				NodeID:       7,
				Online:       true,
				TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.11")},
			},
		},
	}, "tail12345.ts.net")
	tsCfg := supervisor.Config{
		ID:                tsProf.ID,
		Dir:               filepath.Join(dir, "run", tsProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	tsCfg.Engine = supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:       tsProf.ID,
		Identity: tsstate.Identity{Root: filepath.Join(dir, "ts", tsProf.ID)},
		Host:     tsHost,
		Logf:     t.Logf,
	})
	tsWorker := supervisor.New(tsCfg)
	tsWctx, tsWcancel := context.WithCancel(ctx)
	defer stopTestWorker(tsWorker, tsWcancel)
	d.workers[tsProf.ID] = &workerEntry{w: tsWorker, cancel: tsWcancel, engine: profiles.EngineTailscale, running: true}
	go tsWorker.Run(tsWctx)
	if err := tsWorker.Connect(ctx, tsRevPath, tsRev); err != nil {
		t.Fatal(err)
	}

	// 2. Tailscale network with empty peer.Local.NodeName (fallback to Hostname + Suffix)
	tsFallbackProf, err := store.CreateEngine("Fallback", tsdoc.Template(), profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	tsFallbackRevPath, tsFallbackRev, err := store.Freeze(tsFallbackProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	tsFallbackHost := newFakeBridgeTailscaleHost(t, ts.Status{
		BackendState: ts.StateRunning,
		Version:      "1.106.6",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.20")},
		CurrentTailnet: &ts.TailnetStatus{
			Name:            "fallback.ts.net",
			MagicDNSEnabled: true,
			MagicDNSSuffix:  "tail99999.ts.net.",
		},
		Self: &ts.PeerStatus{
			HostName:     "My Workstation",
			DNSName:      "",
			PublicKey:    "nodekey:self2",
			Online:       true,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.20")},
		},
		Peer: map[string]*ts.PeerStatus{
			"nodekey:peer2": {
				HostName:     "phone",
				DNSName:      "phone.tail99999.ts.net.",
				NodeID:       8,
				Online:       true,
				TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.21")},
			},
		},
	}, "tail99999.ts.net")
	tsFallbackCfg := supervisor.Config{
		ID:                tsFallbackProf.ID,
		Dir:               filepath.Join(dir, "run", tsFallbackProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	tsFallbackCfg.Engine = supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:       tsFallbackProf.ID,
		Identity: tsstate.Identity{Root: filepath.Join(dir, "ts", tsFallbackProf.ID)},
		Host:     tsFallbackHost,
		Logf:     t.Logf,
	})
	tsFallbackWorker := supervisor.New(tsFallbackCfg)
	tsFBctx, tsFBcancel := context.WithCancel(ctx)
	defer stopTestWorker(tsFallbackWorker, tsFBcancel)
	d.workers[tsFallbackProf.ID] = &workerEntry{w: tsFallbackWorker, cancel: tsFBcancel, engine: profiles.EngineTailscale, running: true}
	go tsFallbackWorker.Run(tsFBctx)
	if err := tsFallbackWorker.Connect(ctx, tsFallbackRevPath, tsFallbackRev); err != nil {
		t.Fatal(err)
	}

	// 3. EasyTier network with accept_dns = true (default et.net zone)
	etProf, err := store.Create("Home", "instance_name = \"home\"\n[network_identity]\nnetwork_name = \"home\"\nnetwork_secret = \"secret\"\n[flags]\naccept_dns = true\n")
	if err != nil {
		t.Fatal(err)
	}
	etRevPath, etRev, err := store.Freeze(etProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	etLib := &fakeStatefulLib{}
	etLib.set(map[string]string{
		"mygo-" + etProf.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"workstation","version":"2.7.2","virtual_ipv4":{"address":{"addr":176062977},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":176062978},"network_length":24},"hostname":"nas"}}]}`,
	})
	etCfg := supervisor.Config{
		ID:                etProf.ID,
		Dir:               filepath.Join(dir, "run", etProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	etCfg.Engine = supervisor.NewEasyTierLib(etCfg, etLib, nil)
	etWorker := supervisor.New(etCfg)
	etWctx, etWcancel := context.WithCancel(ctx)
	defer stopTestWorker(etWorker, etWcancel)
	d.workers[etProf.ID] = &workerEntry{w: etWorker, cancel: etWcancel, engine: profiles.EngineEasyTier, running: true}
	go etWorker.Run(etWctx)
	if err := etWorker.Connect(ctx, etRevPath, etRev); err != nil {
		t.Fatal(err)
	}

	// 4. EasyTier network with accept_dns = true but empty hostname (must emit "" rather than bare zones)
	etEmptyProf, err := store.Create("EmptyHost", "instance_name = \"empty\"\n[network_identity]\nnetwork_name = \"empty\"\nnetwork_secret = \"secret\"\n[flags]\naccept_dns = true\n")
	if err != nil {
		t.Fatal(err)
	}
	etEmptyRevPath, etEmptyRev, err := store.Freeze(etEmptyProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	etEmptyLib := &fakeStatefulLib{}
	etEmptyLib.set(map[string]string{
		"mygo-" + etEmptyProf.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"","version":"2.7.2","virtual_ipv4":{"address":{"addr":176063233},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":176063234},"network_length":24},"hostname":"peer2"}}]}`,
	})
	etEmptyCfg := supervisor.Config{
		ID:                etEmptyProf.ID,
		Dir:               filepath.Join(dir, "run", etEmptyProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	etEmptyCfg.Engine = supervisor.NewEasyTierLib(etEmptyCfg, etEmptyLib, nil)
	etEmptyWorker := supervisor.New(etEmptyCfg)
	etEWctx, etEWcancel := context.WithCancel(ctx)
	defer stopTestWorker(etEmptyWorker, etEWcancel)
	d.workers[etEmptyProf.ID] = &workerEntry{w: etEmptyWorker, cancel: etEWcancel, engine: profiles.EngineEasyTier, running: true}
	go etEmptyWorker.Run(etEWctx)
	if err := etEmptyWorker.Connect(ctx, etEmptyRevPath, etEmptyRev); err != nil {
		t.Fatal(err)
	}

	// 5. EasyTier network with default accept_dns omitted (MyGo DNS active):
	// must still publish BOTH <host>.et.net (for remote standalone EasyTier peers)
	// AND <host>.<label>.mygo.internal alongside SelfIPv4.
	etDefaultProf, err := store.Create("MeshOnly", "instance_name = \"meshonly\"\n[network_identity]\nnetwork_name = \"meshonly\"\nnetwork_secret = \"secret\"\n[flags]\nno_tun = true\n")
	if err != nil {
		t.Fatal(err)
	}
	etDefaultRevPath, etDefaultRev, err := store.Freeze(etDefaultProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	etDefaultLib := &fakeStatefulLib{}
	etDefaultLib.set(map[string]string{
		"mygo-" + etDefaultProf.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"workstation","version":"2.7.2","virtual_ipv4":{"address":{"addr":176063489},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":176063490},"network_length":24},"hostname":"peer3"}}]}`,
	})
	etDefaultCfg := supervisor.Config{
		ID:                etDefaultProf.ID,
		Dir:               filepath.Join(dir, "run", etDefaultProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	etDefaultCfg.Engine = supervisor.NewEasyTierLib(etDefaultCfg, etDefaultLib, nil)
	etDefaultWorker := supervisor.New(etDefaultCfg)
	etNMctx, etNMcancel := context.WithCancel(ctx)
	defer stopTestWorker(etDefaultWorker, etNMcancel)
	d.workers[etDefaultProf.ID] = &workerEntry{w: etDefaultWorker, cancel: etNMcancel, engine: profiles.EngineEasyTier, running: true}
	go etDefaultWorker.Run(etNMctx)
	if err := etDefaultWorker.Connect(ctx, etDefaultRevPath, etDefaultRev); err != nil {
		t.Fatal(err)
	}

	// 6. Disconnected EasyTier network with accept_dns = true (must emit "" for both FQDNs)
	etStoppedProf, err := store.Create("Stopped", "instance_name = \"stopped\"\n[network_identity]\nnetwork_name = \"stopped\"\nnetwork_secret = \"secret\"\n[flags]\naccept_dns = true\n")
	if err != nil {
		t.Fatal(err)
	}
	etStoppedCfg := supervisor.Config{
		ID:   etStoppedProf.ID,
		Dir:  filepath.Join(dir, "run", etStoppedProf.ID),
		Logf: t.Logf,
	}
	etStoppedCfg.Engine = supervisor.NewEasyTierLib(etStoppedCfg, &fakeStatefulLib{}, nil)
	etStoppedWorker := supervisor.New(etStoppedCfg)
	etSWctx, etSWcancel := context.WithCancel(ctx)
	defer stopTestWorker(etStoppedWorker, etSWcancel)
	d.workers[etStoppedProf.ID] = &workerEntry{w: etStoppedWorker, cancel: etSWcancel, engine: profiles.EngineEasyTier, running: false}
	go etStoppedWorker.Run(etSWctx)

	// Wait until all workers connect and report their self peer + DNS config.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tsWorker.Status().State == localapi.StateConnected && tsWorker.Detail().Tailnet != nil &&
			tsFallbackWorker.Status().State == localapi.StateConnected && tsFallbackWorker.Detail().Tailnet != nil &&
			etWorker.Status().State == localapi.StateConnected &&
			etEmptyWorker.Status().State == localapi.StateConnected &&
			etDefaultWorker.Status().State == localapi.StateConnected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	for _, id := range []string{tsProf.ID, tsFallbackProf.ID, etProf.ID, etEmptyProf.ID, etDefaultProf.ID} {
		if st := d.workers[id].w.Status(); st.State != localapi.StateConnected {
			t.Fatalf("network %s did not connect: %+v", id, st)
		}
		d.dnsFeed(id)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && d.dns.State() != dnsmanager.StateActive {
		time.Sleep(10 * time.Millisecond)
	}
	if d.dns.State() != dnsmanager.StateActive {
		t.Fatalf("MyGo DNS state = %s, want active", d.dns.State())
	}

	prov := &daemonBridgeProvider{d: d}
	byID := map[string]appbridge.NetworkSnapshot{}
	for _, n := range prov.Networks() {
		byID[n.ID] = n
	}

	tsNet := byID[tsProf.ID]
	if tsNet.SelfIPv4 != "100.64.0.10" || tsNet.SelfIPv6 != "fd7a:115c:a1e0::10" {
		t.Errorf("Tailscale SelfIPs = (%q, %q), want (100.64.0.10, fd7a:115c:a1e0::10)", tsNet.SelfIPv4, tsNet.SelfIPv6)
	}
	if tsNet.MagicDNSDomain != "workstation.tail12345.ts.net" {
		t.Errorf("Tailscale MagicDNSDomain = %q, want %q", tsNet.MagicDNSDomain, "workstation.tail12345.ts.net")
	}
	if tsNet.ScopedDomain != "workstation.office.mygo.internal" {
		t.Errorf("Tailscale ScopedDomain = %q, want %q", tsNet.ScopedDomain, "workstation.office.mygo.internal")
	}

	tsFBNet := byID[tsFallbackProf.ID]
	if tsFBNet.MagicDNSDomain != "my-workstation.tail99999.ts.net" {
		t.Errorf("Tailscale fallback MagicDNSDomain = %q, want %q", tsFBNet.MagicDNSDomain, "my-workstation.tail99999.ts.net")
	}
	if tsFBNet.ScopedDomain != "my-workstation.fallback.mygo.internal" {
		t.Errorf("Tailscale fallback ScopedDomain = %q, want %q", tsFBNet.ScopedDomain, "my-workstation.fallback.mygo.internal")
	}

	etNet := byID[etProf.ID]
	if etNet.MagicDNSDomain != "workstation.et.net" {
		t.Errorf("EasyTier MagicDNSDomain = %q, want %q", etNet.MagicDNSDomain, "workstation.et.net")
	}
	if etNet.ScopedDomain != "workstation.home.mygo.internal" {
		t.Errorf("EasyTier ScopedDomain = %q, want %q", etNet.ScopedDomain, "workstation.home.mygo.internal")
	}

	etEmptyNet := byID[etEmptyProf.ID]
	if etEmptyNet.MagicDNSDomain != "" {
		t.Errorf("EasyTier empty-host MagicDNSDomain = %q, want empty (never bare zone)", etEmptyNet.MagicDNSDomain)
	}
	if etEmptyNet.ScopedDomain != "" {
		t.Errorf("EasyTier empty-host ScopedDomain = %q, want empty (never bare subzone)", etEmptyNet.ScopedDomain)
	}

	etDefaultNet := byID[etDefaultProf.ID]
	if etDefaultNet.SelfIPv4 != "10.126.132.1" {
		t.Errorf("EasyTier default SelfIPv4 = %q, want 10.126.132.1", etDefaultNet.SelfIPv4)
	}
	if etDefaultNet.MagicDNSDomain != "workstation.et.net" {
		t.Errorf("EasyTier default MagicDNSDomain = %q, want %q", etDefaultNet.MagicDNSDomain, "workstation.et.net")
	}
	if etDefaultNet.ScopedDomain != "workstation.meshonly.mygo.internal" {
		t.Errorf("EasyTier default ScopedDomain = %q, want %q", etDefaultNet.ScopedDomain, "workstation.meshonly.mygo.internal")
	}

	etStoppedNet := byID[etStoppedProf.ID]
	if etStoppedNet.Connected || etStoppedNet.MagicDNSDomain != "" || etStoppedNet.ScopedDomain != "" {
		t.Errorf("disconnected EasyTier network = %+v, want Connected=false and empty FQDNs", etStoppedNet)
	}

	// End-to-end Channel 1 + Channel 3 verification with MyGo-Network v0.1.4:
	// bridge.Status produced by Hub + daemonBridgeProvider must yield real overlay
	// IPs and full universal FQDNs (*.ts.net, *.et.net) alongside *.mygo.internal,
	// with zero bare zones or Fusion sentinels.
	hub := appbridge.New(prov, localipc.Permissions{}, t.Logf)
	bst, err := hub.Status(ctx, bridge.Caller{PID: 1001, UID: 1000})
	if err != nil {
		t.Fatalf("hub.Status: %v", err)
	}
	merged := netaddr.MergeBridgeStatus(nil, "47310", &bst)
	gotAddrs := map[string]bool{}
	for _, ep := range merged {
		gotAddrs[ep.Addr] = true
		host, _, _ := net.SplitHostPort(ep.Addr)
		if netaddr.IsBareOverlayZone(host) || netaddr.IsInvalidProxyOrReservedAddress(ep.Addr) {
			t.Errorf("MergeBridgeStatus emitted invalid/bare endpoint: %+v", ep)
		}
	}
	for _, want := range []string{
		"100.64.0.10:47310",
		"workstation.tail12345.ts.net:47310",
		"workstation.office.mygo.internal:47310",
		"my-workstation.tail99999.ts.net:47310",
		"10.126.130.1:47310",
		"workstation.et.net:47310",
		"workstation.home.mygo.internal:47310",
		"10.126.132.1:47310",
		"workstation.meshonly.mygo.internal:47310",
	} {
		if !gotAddrs[want] {
			t.Errorf("MergeBridgeStatus missing %q; got %+v", want, merged)
		}
	}
	for _, forbid := range []string{
		"et.net:47310",
		"tail12345.ts.net:47310",
		"tail99999.ts.net:47310",
		"office.mygo.internal:47310",
		"home.mygo.internal:47310",
		"emptyhost.mygo.internal:47310",
		"stopped.mygo.internal:47310",
	} {
		if gotAddrs[forbid] {
			t.Errorf("MergeBridgeStatus leaked bare/stopped endpoint %q; got %+v", forbid, merged)
		}
	}

	// Verify Peers() also resolves Tailscale remote peer ScopedDomain to .mygo.internal (not .ts.net).
	var foundLaptop bool
	for _, peer := range prov.Peers() {
		if peer.DisplayName == "laptop" {
			foundLaptop = true
			if peer.ScopedDomain != "laptop.office.mygo.internal" {
				t.Errorf("Tailscale peer ScopedDomain = %q, want %q", peer.ScopedDomain, "laptop.office.mygo.internal")
			}
		}
	}
	if !foundLaptop {
		t.Errorf("expected Tailscale remote peer laptop in Peers(): %+v", prov.Peers())
	}

	// Verify disabling MyGo DNS clears ScopedDomain while keeping explicit MagicDNS
	// (Tailscale *.ts.net and EasyTier accept_dns=true *.et.net) intact, and drops
	// the default fallback on EasyTier profiles without accept_dns=true.
	if err := d.dns.SetSettings(dnsmanager.Settings{Off: true}); err != nil {
		t.Fatal(err)
	}
	byIDOff := map[string]appbridge.NetworkSnapshot{}
	for _, n := range prov.Networks() {
		byIDOff[n.ID] = n
	}
	if byIDOff[tsProf.ID].MagicDNSDomain != "workstation.tail12345.ts.net" || byIDOff[tsProf.ID].ScopedDomain != "" {
		t.Errorf("Tailscale with MyGo DNS off = (%q, %q), want (workstation.tail12345.ts.net, \"\")", byIDOff[tsProf.ID].MagicDNSDomain, byIDOff[tsProf.ID].ScopedDomain)
	}
	if byIDOff[etProf.ID].MagicDNSDomain != "workstation.et.net" || byIDOff[etProf.ID].ScopedDomain != "" {
		t.Errorf("EasyTier accept_dns=true with MyGo DNS off = (%q, %q), want (workstation.et.net, \"\")", byIDOff[etProf.ID].MagicDNSDomain, byIDOff[etProf.ID].ScopedDomain)
	}
	if byIDOff[etDefaultProf.ID].MagicDNSDomain != "" || byIDOff[etDefaultProf.ID].ScopedDomain != "" {
		t.Errorf("EasyTier accept_dns=false with MyGo DNS off = (%q, %q), want (\"\", \"\")", byIDOff[etDefaultProf.ID].MagicDNSDomain, byIDOff[etDefaultProf.ID].ScopedDomain)
	}
}

// TestBridgeFQDNHelpersRejectBareZones verifies unit edge cases for Tailscale,
// EasyTier, and MyGo DNS host FQDN construction so bare zone suffixes are never returned.
func TestBridgeFQDNHelpersRejectBareZones(t *testing.T) {
	// validHostFQDN rejects bare zone suffixes and accepts complete host FQDNs.
	badFQDNs := [][2]string{
		{"", ""},
		{"workstation", ""},
		{"et.net", "et.net"},
		{"et.net.", ""},
		{"tail12345.ts.net", "tail12345.ts.net"},
		{"tail12345.ts.net.", ""},
		{"mygo.internal", ""},
		{"home.mygo.internal", "home.mygo.internal"},
		{"home.mygo.internal.", ""},
		{"custom.lan", "custom.lan"},
		{"bad..et.net", "et.net"},
	}
	for _, tc := range badFQDNs {
		if got := validHostFQDN(tc[0], tc[1]); got != "" {
			t.Errorf("validHostFQDN(%q, %q) = %q, want empty", tc[0], tc[1], got)
		}
	}
	goodFQDNs := []struct {
		in, zone, want string
	}{
		{"Workstation.Tail12345.ts.net.", "tail12345.ts.net", "workstation.tail12345.ts.net"},
		{"workstation.et.net.", "et.net", "workstation.et.net"},
		{"workstation.home.lan", "home.lan", "workstation.home.lan"},
		{"workstation.home.mygo.internal.", "home.mygo.internal", "workstation.home.mygo.internal"},
	}
	for _, tc := range goodFQDNs {
		if got := validHostFQDN(tc.in, tc.zone); got != tc.want {
			t.Errorf("validHostFQDN(%q, %q) = %q, want %q", tc.in, tc.zone, got, tc.want)
		}
	}

	// Tailscale: bare zone in NodeName with empty Hostname must return "" (never tail12345.tail12345.ts.net).
	if got := tailscaleLocalMagicDNS(
		&localapi.PeerInfo{Local: true, NodeName: "tail12345.ts.net"},
		localapi.NetworkStatus{},
		"tail12345.ts.net",
	); got != "" {
		t.Errorf("tailscale bare NodeName without Hostname = %q, want empty", got)
	}
	// Tailscale: bare zone in NodeName falls back to Hostname + Suffix.
	if got := tailscaleLocalMagicDNS(
		&localapi.PeerInfo{Local: true, Hostname: "Workstation", NodeName: "tail12345.ts.net"},
		localapi.NetworkStatus{},
		"tail12345.ts.net",
	); got != "workstation.tail12345.ts.net" {
		t.Errorf("tailscale bare NodeName with Hostname = %q, want workstation.tail12345.ts.net", got)
	}
	// EasyTier: custom tld_dns_zone + valid hostname vs empty/non-label hostname vs disabled accept_dns.
	if got := easyTierLocalMagicDNS(&localapi.PeerInfo{Local: true, Hostname: "NAS_1"}, localapi.NetworkStatus{}, "Home.Lan."); got != "nas_1.home.lan" {
		t.Errorf("easyTier custom zone = %q, want nas_1.home.lan", got)
	}
	if got := easyTierLocalMagicDNS(&localapi.PeerInfo{Local: true, Hostname: "My PC"}, localapi.NetworkStatus{}, "et.net"); got != "" {
		t.Errorf("easyTier space hostname = %q, want empty", got)
	}
	if got := easyTierLocalMagicDNS(&localapi.PeerInfo{Local: true, Hostname: "workstation"}, localapi.NetworkStatus{}, ""); got != "" {
		t.Errorf("easyTier disabled MagicDNS = %q, want empty", got)
	}

	// localScopedDomain with MyGo DNS enabled but inactive OS routing (HostUser mode)
	// still emits the full <host>.<label>.mygo.internal FQDN from the registry or label.
	dUser := &Daemon{dns: dnsmanager.New(dnsmanager.Options{})}
	if got := dUser.localScopedDomain("n1", "home", &localapi.PeerInfo{Local: true, Hostname: "Workstation"}, localapi.NetworkStatus{}, ""); got != "workstation.home.mygo.internal" {
		t.Errorf("localScopedDomain (HostUser inactive OS DNS) = %q, want workstation.home.mygo.internal", got)
	}

	// localScopedDomain with MyGo DNS disabled returns "".
	d := &Daemon{dns: dnsmanager.New(dnsmanager.Options{})}
	if err := d.dns.SetSettings(dnsmanager.Settings{Off: true}); err != nil {
		t.Fatal(err)
	}
	if got := d.localScopedDomain("n1", "home", &localapi.PeerInfo{Local: true, Hostname: "workstation"}, localapi.NetworkStatus{}, ""); got != "" {
		t.Errorf("localScopedDomain with DNS off = %q, want empty", got)
	}
}
