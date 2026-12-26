package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// fakeTailscaled answers status and prefs on a Unix socket.
type fakeTailscaled struct {
	mu      sync.Mutex
	status  ts.Status
	prefs   ts.Prefs
	reject  bool
	patches []ts.MaskedPrefs
}

func (f *fakeTailscaled) serve(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "ts.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		json.NewEncoder(w).Encode(f.status)
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPatch {
			var mp ts.MaskedPrefs
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &mp)
			if f.reject {
				w.WriteHeader(400)
				w.Write([]byte(`{"Error":"bad route"}`))
				return
			}
			f.patches = append(f.patches, mp)
			f.prefs = mp.Prefs
		}
		json.NewEncoder(w).Encode(f.prefs)
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Routes":{"tail1.ts.net.":null,"corp.example.":[{"Addr":"10.1.0.53"},{"Addr":"http://100.64.0.9:8080/dns-query","UseWithExitNode":true}]},` +
			`"Domains":["tail1.ts.net."],"ExtraRecords":[{"Name":"printer.corp.example.","Value":"10.9.0.5"}],"Proxied":true}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func newTestTailscale(t *testing.T, sock string) *tailscale {
	t.Helper()
	e := NewTailscale(TailscaleConfig{ID: "n1", Daemon: "tailscaled", Socket: sock,
		Identity: tsstate.Identity{Root: t.TempDir()}}).(*tailscale)
	s, err := tsdoc.Parse("hostname = \"nas\"\nadvertise_routes = [\"10.0.0.0/24\"]")
	if err != nil {
		t.Fatal(err)
	}
	e.next = s
	e.Started("")
	return e
}

func running(online bool) ts.Status {
	return ts.Status{BackendState: ts.StateRunning, Version: "1.104.7-t0",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("fd7a:115c:a1e0::1")},
		Self:         &ts.PeerStatus{HostName: "nas", PublicKey: "nodekey:1", Online: true},
		Peer: map[string]*ts.PeerStatus{"nodekey:2": {HostName: "laptop", NodeID: 7, Online: online, CurAddr: "192.0.2.1:41641",
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.2")}, RxBytes: 10, TxBytes: 20}}}
}

// The backend state maps to waits (never a restart) except a connected
// node with an online peer, which is healthy.
func TestTailscaleInstanceStates(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	expired := running(true)
	expired.Self = &ts.PeerStatus{KeyExpiry: &past}
	cases := []struct {
		st     ts.Status
		level  health.Level
		cause  health.Cause
		reason string
	}{
		{running(true), health.LevelHealthy, health.CauseNone, ""},
		{running(false), health.LevelDegraded, health.CauseAwaiting, "no-peers"},
		{expired, health.LevelDegraded, health.CauseAwaiting, "key-expired"},
		{ts.Status{BackendState: ts.StateNeedsLogin}, health.LevelDegraded, health.CauseAwaiting, "needs-login"},
		{ts.Status{BackendState: ts.StateNeedsMachineAuth}, health.LevelDegraded, health.CauseAwaiting, "needs-approval"},
		{ts.Status{BackendState: ts.StateInUseOtherUser}, health.LevelDegraded, health.CauseExternal, "in-use-other-user"},
		{ts.Status{BackendState: ts.StateStarting}, health.LevelDegraded, health.CauseAwaiting, "connecting"},
	}
	for _, tc := range cases {
		var inst health.Observation
		observeTSInstance(&inst, &tc.st, now)
		if inst.Level != tc.level || inst.Cause != tc.cause || inst.Reason != tc.reason {
			t.Errorf("%s: got %v/%v/%q", tc.st.BackendState, inst.Level, inst.Cause, inst.Reason)
		}
		if inst.Cause == health.CauseLocalFault || inst.Cause == health.CauseUnresponsive {
			t.Errorf("%s: an instance state must never cause a restart", tc.st.BackendState)
		}
	}
}

// A socket that is missing during the startup window is "starting"; after
// it, a local fault; a timeout is an unresponsive tailscaled; other
// failures blame the collector.
func TestTailscaleCoreErrors(t *testing.T) {
	cases := []struct {
		kind     ts.ErrorKind
		starting bool
		level    health.Level
		cause    health.Cause
	}{
		{ts.ErrUnavailable, true, health.LevelDegraded, health.CauseAwaiting},
		{ts.ErrUnavailable, false, health.LevelFailed, health.CauseLocalFault},
		{ts.ErrUnreachable, false, health.LevelFailed, health.CauseLocalFault},
		{ts.ErrTimeout, false, health.LevelFailed, health.CauseUnresponsive},
		{ts.ErrDenied, false, health.LevelUnknown, health.CauseCollector},
		{ts.ErrParse, true, health.LevelUnknown, health.CauseCollector},
	}
	for _, tc := range cases {
		var core, inst health.Observation
		observeTSError(&core, &inst, &ts.Error{Kind: tc.kind, Op: "status", Err: errors.New("x tskey-" + "auth-SECRET")}, tc.starting)
		if core.Level != tc.level || core.Cause != tc.cause {
			t.Errorf("%v starting=%v: %v/%v", tc.kind, tc.starting, core.Level, core.Cause)
		}
		if strings.Contains(core.Detail, "SECRET") {
			t.Errorf("detail leaks a key: %q", core.Detail)
		}
	}
}

// The enforced preferences are written once after a start and only when
// they drift; a refused change marks the core failed (a local fault, so a
// new revision rolls back).
func TestTailscaleEnforcesPrefs(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	e := newTestTailscale(t, f.serve(t))
	ctx := context.Background()
	r := e.Observe(ctx, false)
	if !r.Answered || r.Core.Level != health.LevelHealthy || len(f.patches) != 1 {
		t.Fatalf("first round: %+v, %d patches", r.Core, len(f.patches))
	}
	p := f.patches[0]
	if !p.HostnameSet || p.Hostname != "nas" || !p.CorpDNS || p.AutoUpdate.Check || !slices.Contains(p.AdvertiseRoutes, netip.MustParsePrefix("10.0.0.0/24")) {
		t.Fatalf("patch: %+v", p)
	}
	e.Observe(ctx, false)
	if len(f.patches) != 1 {
		t.Fatal("prefs that hold are not written again")
	}
	// Someone ran `tailscale down` on the instance: it comes back up.
	f.mu.Lock()
	f.status.BackendState = ts.StateStopped
	f.mu.Unlock()
	e.Observe(ctx, false)
	if len(f.patches) != 2 || !f.patches[1].WantRunningSet || !f.patches[1].WantRunning {
		t.Fatalf("stopped backend: %+v", f.patches)
	}

	g := &fakeTailscaled{status: running(true), reject: true}
	e2 := newTestTailscale(t, g.serve(t))
	r = e2.Observe(ctx, false)
	if r.Core.Level != health.LevelFailed || r.Core.Cause != health.CauseLocalFault || r.Core.Reason != "prefs-rejected" {
		t.Fatalf("refused prefs: %+v", r.Core)
	}
}

// A custom control server is set only while the node is signed out; a
// signed-in node keeps its server and reports the pending change.
func TestTailscaleControlServer(t *testing.T) {
	f := &fakeTailscaled{status: ts.Status{BackendState: ts.StateNeedsLogin}}
	e := newTestTailscale(t, f.serve(t))
	e.settings.ControlURL = "https://hs.example"
	ctx := context.Background()
	r := e.Observe(ctx, false)
	e.Finish(&r, true, true)
	if len(f.patches) != 1 || !f.patches[0].ControlURLSet || f.patches[0].ControlURL != "https://hs.example" {
		t.Fatalf("signed out: %+v", f.patches)
	}
	if a := r.Facts.Tailscale; a == nil || a.State != "NeedsLogin" || a.LoginName != "" || a.ControlChanged {
		t.Fatalf("account while signed out: %+v", a)
	}

	g := &fakeTailscaled{status: running(true)}
	g.status.CurrentTailnet = &ts.TailnetStatus{Name: "example.org"}
	g.status.Self.UserID, g.status.Self.DNSName = 9, "nas.tail1234.ts.net."
	g.status.User = map[int64]ts.UserProfile{9: {LoginName: "someone@example.org"}}
	e2 := newTestTailscale(t, g.serve(t))
	e2.settings.ControlURL = "https://hs.example"
	r = e2.Observe(ctx, false)
	e2.Finish(&r, true, true)
	if len(g.patches) != 1 || g.patches[0].ControlURLSet {
		t.Fatalf("signed in: the control server must not change: %+v", g.patches)
	}
	a := r.Facts.Tailscale
	if a == nil || a.Tailnet != "example.org" || a.LoginName != "someone@example.org" || a.NodeName != "nas.tail1234.ts.net" ||
		!a.ControlChanged || a.ControlHost != "" {
		t.Fatalf("account: %+v", a)
	}
}

// A running node's DNS config reaches the detail (exit-node resolvers
// left for later) and goes away at once when the node signs out.
func TestTailscaleDNSConfig(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	f.status.CurrentTailnet = &ts.TailnetStatus{MagicDNSEnabled: true, MagicDNSSuffix: "tail1.ts.net"}
	f.status.Peer["nodekey:2"].DNSName = "laptop.tail1.ts.net."
	e := newTestTailscale(t, f.serve(t))
	ctx := context.Background()
	r := e.Observe(ctx, false)
	e.Finish(&r, true, true)
	d := r.Detail.Tailnet
	if d == nil || d.Suffix != "tail1.ts.net" || len(d.Routes) != 2 || len(d.ExtraRecords) != 1 || d.Domains[0] != "tail1.ts.net" {
		t.Fatalf("dns: %+v", d)
	}
	for _, rt := range d.Routes {
		if rt.Suffix == "corp.example" && (len(rt.Servers) != 1 || rt.Servers[0] != "10.1.0.53") {
			t.Fatalf("split route: %+v", rt)
		}
	}
	if r.Detail.Peers[1].NodeName != "laptop.tail1.ts.net" {
		t.Fatalf("node name: %+v", r.Detail.Peers[1])
	}
	f.mu.Lock()
	f.status.BackendState = ts.StateNeedsLogin
	f.mu.Unlock()
	r = e.Observe(ctx, false)
	e.Finish(&r, true, true)
	if r.Detail.Tailnet != nil {
		t.Fatal("a signed-out node keeps no DNS")
	}
}

// The computer's exit node reaches tailscaled only in TUN mode (a
// userspace instance's is cleared: it would carry the proxy alone); in use,
// its DNS proxy is offered for other names.
func TestTailscaleExitNode(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	f.prefs.ExitNodeID = "nStray" // set by hand from outside
	exitPeer := f.status.Peer["nodekey:2"]
	exitPeer.ID, exitPeer.ExitNodeOption = "nExit", true
	exitPeer.PeerAPIURL = []string{"http://100.64.0.2:41000", "http://198.51.100.7:41000"}
	f.status.ExitNodeStatus = &ts.ExitNodeStatus{ID: "nExit", Online: true}
	e := newTestTailscale(t, f.serve(t))
	e.goos = "linux"
	e.SetExitNode("nExit", true)
	ctx := context.Background()
	e.Observe(ctx, false)
	if n := len(f.patches); n != 1 || !f.patches[0].ExitNodeIDSet || f.patches[0].ExitNodeID != "" {
		t.Fatalf("userspace: the exit node must be cleared, got %+v", f.patches)
	}
	e.settings.Mode = tsdoc.ModeTUN
	e.SetExitNode("nExit", true)
	r := e.Observe(ctx, false)
	e.Finish(&r, true, true)
	last := f.patches[len(f.patches)-1]
	if last.ExitNodeID != "nExit" || !last.ExitNodeAllowLANAccess || !last.ExitNodeIPSet {
		t.Fatalf("TUN: %+v", last.Prefs)
	}
	ex := r.Facts.Exit
	if ex == nil || ex.State != "active" || ex.ActiveIP != "100.64.0.2" || !ex.SystemRouted {
		t.Fatalf("exit status: %+v", ex)
	}
	if r.Detail.Tailnet == nil {
		// No DNS config in this fake round: the proxy rides on it.
		f.mu.Lock()
		f.status.CurrentTailnet = &ts.TailnetStatus{MagicDNSEnabled: true, MagicDNSSuffix: "tail1.ts.net"}
		f.mu.Unlock()
	}
	e.dnsAt = time.Time{}
	r = e.Observe(ctx, false)
	e.Finish(&r, true, true)
	if r.Detail.Tailnet == nil || !slices.Equal(r.Detail.Tailnet.ExitDNS, []string{"http://100.64.0.2:41000/dns-query"}) {
		t.Fatalf("exit DNS (tailnet addresses only): %+v", r.Detail.Tailnet)
	}
	// The exit node goes offline: no longer active, no DNS proxy.
	f.mu.Lock()
	f.status.ExitNodeStatus.Online = false
	f.mu.Unlock()
	r = e.Observe(ctx, false)
	e.Finish(&r, true, true)
	if r.Facts.Exit.State != "peer-offline" || len(r.Detail.Tailnet.ExitDNS) != 0 {
		t.Fatalf("offline exit: %+v %+v", r.Facts.Exit, r.Detail.Tailnet)
	}
}

// TestTailscaleMacOSExitGuard verifies that standalone macOS tailscaled TUN
// never receives ExitNodeID in Independent mode, while Fusion userspace mode
// allows it safely without touching OS routes.
func TestTailscaleMacOSExitGuard(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	f.prefs.ExitNodeID = "nStray"
	exitPeer := f.status.Peer["nodekey:2"]
	exitPeer.ID, exitPeer.ExitNodeOption = "nExit", true
	f.status.ExitNodeStatus = &ts.ExitNodeStatus{ID: "nExit", Online: true}

	e := newTestTailscale(t, f.serve(t))
	e.goos = "darwin"
	e.settings.Mode = tsdoc.ModeTUN
	e.SetExitNode("nExit", true)

	ctx := context.Background()
	e.Observe(ctx, false)
	if n := len(f.patches); n != 1 || !f.patches[0].ExitNodeIDSet || f.patches[0].ExitNodeID != "" {
		t.Fatalf("darwin independent TUN must never push ExitNodeID, got %+v", f.patches)
	}

	// Fusion userspace mode on macOS allows ExitNodeID safely.
	e.fusion = true
	e.fusionSOCKS5 = netip.MustParseAddrPort("127.0.0.1:15999")
	e.settings.Mode = tsdoc.ModeTUN // saved document says tun; Fusion projects userspace
	e.next = e.settings
	args := e.Args("")
	if !slices.Contains(args, "--tun=userspace-networking") || !slices.Contains(args, "--socks5-server=127.0.0.1:15999") {
		t.Fatalf("fusion Args = %v, want userspace-networking and socks5-server", args)
	}
	e.SetExitNode("nExit", true)
	r := e.Observe(ctx, false)
	e.Finish(&r, true, true)
	last := f.patches[len(f.patches)-1]
	if last.ExitNodeID != "nExit" || !last.ExitNodeAllowLANAccess || !last.CorpDNS {
		t.Fatalf("darwin fusion userspace should push ExitNodeID + CorpDNS=true, got %+v", last.Prefs)
	}
}

// TestTailscaleWatchIPNBusPush verifies that WatchIPNBus notifications push
// immediate wakeups to onNotify and shut down cleanly on Stopped.
func TestTailscaleWatchIPNBusPush(t *testing.T) {
	pushCh := make(chan string, 2)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/watch-ipn-bus", func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-pushCh:
				_, _ = w.Write([]byte(msg + "\n"))
				if fl != nil {
					fl.Flush()
				}
			}
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	e := newTestTailscale(t, "")
	e.client.SetDial(func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	})
	woken := make(chan struct{}, 4)
	e.SetNotify(func() {
		select {
		case woken <- struct{}{}:
		default:
		}
	})
	e.Started("")
	defer e.Stopped()

	pushCh <- `{"State":6}`
	select {
	case <-woken:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WatchIPNBus push wake")
	}
}

// The identity is backed up the first time a node key runs and again
// after it changes.
func TestTailscaleBacksUpIdentity(t *testing.T) {
	f := &fakeTailscaled{status: ts.Status{BackendState: ts.StateNeedsLogin}}
	e := newTestTailscale(t, f.serve(t))
	_ = e.ident.Ensure()
	os.WriteFile(e.ident.StateFile(), []byte(`{"_machinekey":"YQ=="}`), 0o600)
	ctx := context.Background()
	e.Observe(ctx, false)
	if names, _ := e.ident.Backups(); len(names) != 0 {
		t.Fatalf("no backup before sign-in: %v", names)
	}
	f.mu.Lock()
	f.status = running(true)
	f.mu.Unlock()
	os.WriteFile(e.ident.StateFile(), []byte(`{"_machinekey":"YQ==","profile-1":"Yg=="}`), 0o600)
	e.Observe(ctx, false)
	e.Observe(ctx, false)
	names, _ := e.ident.Backups()
	if len(names) != 1 || !strings.Contains(names[0], "signed-in") {
		t.Fatalf("after sign-in: %v", names)
	}
	f.mu.Lock()
	f.status.Self.PublicKey = "nodekey:new"
	f.mu.Unlock()
	os.WriteFile(e.ident.StateFile(), []byte(`{"_machinekey":"YQ==","profile-1":"Yw=="}`), 0o600)
	e.Observe(ctx, false)
	if names, _ := e.ident.Backups(); len(names) != 2 || !strings.Contains(names[0], "key-changed") {
		t.Fatalf("after a key change: %v", names)
	}
}

// A failed core update goes back to the identity as it was before the
// change, even when it was already backed up (no new backup is written),
// and the rollback itself writes no backup of the state it replaces.
func TestTailscaleRollBackRestoresIdentity(t *testing.T) {
	for _, backedUp := range []bool{false, true} {
		f := &fakeTailscaled{status: running(true)}
		e := newTestTailscale(t, f.serve(t))
		_ = e.ident.Ensure()
		before := `{"_machinekey":"YQ==","profile-1":"Yg=="}`
		os.WriteFile(e.ident.StateFile(), []byte(before), 0o600)
		if backedUp {
			if _, err := e.ident.Backup("signed-in", time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.SetBinaries("/new/tailscaled", "/new/tailscale"); err != nil {
			t.Fatal(err)
		}
		// The new version rewrites the state.
		os.WriteFile(e.ident.StateFile(), []byte(`{"_machinekey":"YQ==","profile-1":"Yg==","new":"eA=="}`), 0o600)
		n, _ := e.ident.Backups()
		if err := e.RollBack("/old/tailscaled", "/old/tailscale"); err != nil {
			t.Fatal(err)
		}
		if e.daemon != "/old/tailscaled" || e.cli != "/old/tailscale" {
			t.Fatalf("binaries: %s %s", e.daemon, e.cli)
		}
		b, _ := os.ReadFile(e.ident.StateFile())
		if string(b) != before {
			t.Fatalf("backed up %v: identity %s", backedUp, b)
		}
		if m, _ := e.ident.Backups(); len(m) != len(n) {
			t.Fatalf("a rollback wrote a backup: %v", m)
		}
	}
}

// finalWriteRunner simulates tailscaled persisting its final state as it exits.
type finalWriteRunner struct {
	*fakeStandbyRunner
	write func()
}

// Stop persists a last revision only on a successful stop.
func (r finalWriteRunner) Stop(time.Duration) error { r.write(); return nil }

// TestTailscaleUpgradeIOFailure rejects an unprotected upgrade and retries a failed restore.
func TestTailscaleUpgradeIOFailure(t *testing.T) {
	for _, phase := range []string{"backup", "restore", "same-state", "unchanged", "failed-stop", "invalid", "exit-write"} {
		t.Run(phase, func(t *testing.T) {
			e := newTestTailscale(t, "")
			w := New(Config{ID: "n1", Dir: t.TempDir(), Engine: e, Logf: t.Logf})
			if err := e.ident.Ensure(); err != nil {
				t.Fatal(err)
			}
			before := `{"profile-1":"Yg=="}`
			after := `{"profile-1":"Yw=="}`
			write := func(data string) {
				t.Helper()
				if err := os.WriteFile(e.ident.StateFile(), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(before)
			dir := filepath.Join(e.ident.Root, "backups")
			block := func() {
				t.Helper()
				if err := os.Rename(dir, dir+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "backup" {
				block()
			}
			old := command{kind: "rollback", core: e.daemon, cli: e.cli}
			next := command{kind: "binaries", core: "next", cli: "next-cli"}
			if phase == "failed-stop" {
				original := w.proc
				w.proc = failedStopRunner{&fakeStandbyRunner{running: true}}
				if err := w.handle(t.Context(), next); !errors.Is(err, os.ErrPermission) {
					t.Fatal(err)
				}
				w.proc = original
				before = `{"profile-1":"ZA=="}`
				write(before)
			}
			if phase == "invalid" {
				write("{broken")
			}
			if phase == "exit-write" {
				before = `{"profile-1":"ZA=="}`
				w.proc = finalWriteRunner{&fakeStandbyRunner{running: true}, func() { write(before) }}
			}
			err := w.handle(t.Context(), next)
			if phase == "backup" || phase == "invalid" {
				if err == nil || e.daemon != old.core {
					t.Fatal("changed version after failed backup")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if phase == "same-state" {
				if err := w.handle(t.Context(), old); err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(e.ident.StateFile()); err != nil || string(b) != before {
					t.Fatal("same-state rollback changed the identity")
				}
				return
			}
			write(after)
			if phase == "unchanged" {
				next.kind = "rollback"
				if err := w.handle(t.Context(), next); err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(e.ident.StateFile()); err != nil || string(b) != after {
					t.Fatal("no-op rollback restored an unrelated backup")
				}
				return
			}
			block()
			if err := w.handle(t.Context(), old); err == nil || e.daemon != next.core {
				t.Error("failed restore reported success or changed binaries")
			}
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dir+".saved", dir); err != nil {
				t.Fatal(err)
			}
			if err := w.handle(t.Context(), old); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(e.ident.StateFile()); err != nil || string(b) != before {
				t.Fatal("retry lost the original identity")
			}
		})
	}
}

func TestTailscaleFacts(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	e := newTestTailscale(t, f.serve(t))
	r := e.Observe(context.Background(), false)
	e.Finish(&r, true, true)
	if r.Facts.VirtualIPv4 != "100.64.0.1/32" || r.Facts.PeerCount != 1 || r.Facts.Hostname != "nas" || r.Facts.NATType != "" {
		t.Fatalf("facts: %+v", r.Facts)
	}
	if len(r.Detail.Peers) != 2 || !r.Detail.Peers[0].Local || r.Detail.Peers[1].Tunnel != "direct" || r.Detail.Peers[1].IPv4 != "100.64.0.2" {
		t.Fatalf("peers: %+v", r.Detail.Peers)
	}
	if len(r.Conns) != 1 || r.Conns[0].RxBytes != 10 {
		t.Fatalf("traffic: %+v", r.Conns)
	}
	idle := e.observe(t.Context(), false, false)
	e.Finish(&idle, true, true)
	if !idle.Answered || idle.Facts.PeerCount != 1 || idle.Counted || len(idle.Conns) != 0 {
		t.Fatal("idle check lost topology or collected traffic")
	}
}

// tailscaled runs with the network's own state, socket and port, never
// with an encrypted or TPM-bound state.
func TestTailscaleArgs(t *testing.T) {
	e := newTestTailscale(t, "/run/ts.sock")
	s, _ := tsdoc.Parse("port = 41700\nsocks5 = \"127.0.0.1:1055\"")
	e.next = s
	e.flags = daemonFlags{encrypt: true, attest: true, socks5: true}
	args := e.Args("")
	for _, want := range []string{"--state=" + e.ident.StateFile(), "--statedir=" + e.ident.DataDir(), "--socket=/run/ts.sock",
		"--port=41700", "--tun=userspace-networking", "--socks5-server=127.0.0.1:1055", "--encrypt-state=false", "--hardware-attestation=false"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %s in %v", want, args)
		}
	}
	if slices.Contains(args, "--windows-mode=dev") != (runtime.GOOS == "windows") {
		t.Errorf("--windows-mode=dev only on Windows: %v", args)
	}
}

// A second tailscaled must never run the same identity: a start is refused
// while an earlier one still answers on the network's socket.
func TestTailscalePrepareRefusesSecondInstance(t *testing.T) {
	f := &fakeTailscaled{status: running(true)}
	e := newTestTailscale(t, f.serve(t))
	bin, _ := os.Executable()
	e.daemon = bin
	flagCache.Store(flagKey(t, bin), daemonFlags{})
	doc := filepath.Join(t.TempDir(), "rev.toml")
	os.WriteFile(doc, []byte(tsdoc.Template()), 0o600)
	if err := e.Prepare(doc); !errors.Is(err, errStillRunning) {
		t.Fatalf("Prepare with a live socket: %v", err)
	}
	e.socket = filepath.Join(t.TempDir(), "none.sock")
	e.client = &ts.Client{Socket: e.socket}
	if err := e.Prepare(doc); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
}

func flagKey(t *testing.T, bin string) string {
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s|%d|%d", bin, fi.Size(), fi.ModTime().UnixNano())
}

// Sign-in URLs and keys never reach the log file.
func TestTailscaleLogFilter(t *testing.T) {
	f := (&tailscale{}).logFilter()
	// Made-up keys are split ("tskey-" + "auth-…") so secret scanners do not report them.
	in := "To authenticate, visit:\n\thttps://login.tailscale.com/a/1a2b3c4d\nkey tskey-" + "auth-kX1-SECRET used\nhttps://hs.example/register/nodekey:abc\n"
	var out []byte
	for _, line := range strings.SplitAfter(in, "\n") {
		out = append(out, f([]byte(line), nil)...)
	}
	s := string(out)
	if strings.Contains(s, "1a2b3c4d") || strings.Contains(s, "SECRET") || strings.Contains(s, "nodekey:abc") || !strings.Contains(s, "To authenticate") {
		t.Fatalf("filtered log: %q", s)
	}
}

// A node offers its own name for Let's Encrypt only while the tailnet
// lists it among its certificate domains (trailing dots and case aside).
func TestCertDomain(t *testing.T) {
	cases := []struct {
		node    string
		domains []string
		want    string
	}{
		{"laptop.tail1234.ts.net", []string{"laptop.tail1234.ts.net"}, "laptop.tail1234.ts.net"},
		{"laptop.tail1234.ts.net.", []string{"Laptop.tail1234.ts.net."}, "laptop.tail1234.ts.net"},
		{"laptop.tail1234.ts.net", nil, ""},
		{"laptop.tail1234.ts.net", []string{"other.tail1234.ts.net"}, ""},
		{"", []string{""}, ""},
	}
	for _, c := range cases {
		if got := certDomain(c.node, c.domains); got != c.want {
			t.Errorf("certDomain(%q, %q) = %q, want %q", c.node, c.domains, got, c.want)
		}
	}
}

// TestTailscaleFusionUnderlayAndExitState verifies that a Fusion Tailscale
// worker collects controlplane, active DERP server IPv4s, PeerRelay IPs,
// CurAddr, and exit-peer candidate Addrs for underlay bypasses, and reflects
// FusionExitState accurately in Privileged Fusion Mode.
func TestTailscaleFusionUnderlayAndExitState(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"BackendState":"Running",
			"Self":{"ID":"self","HostName":"mac","Online":true,"Relay":"hkg","TailscaleIPs":["100.64.0.1"]},
			"ExitNodeStatus":{"ID":"nExit","Online":true},
			"Peer":{
				"nodekey:exit":{
					"ID":"nExit","HostName":"exit-jp","Online":true,"Active":true,"ExitNodeOption":true,"ExitNode":true,
					"TailscaleIPs":["100.64.0.9"],"Relay":"tok","PeerRelay":"203.0.113.44:40000:7",
					"Addrs":["198.51.100.77:41641","192.168.1.9:41641","192.168.156.137:41641","100.73.207.15:41641"],
					"PeerAPIURL":["http://100.64.0.9:55555"]
				},
				"nodekey:dir":{
					"ID":"nDir","HostName":"nas","Online":true,
					"TailscaleIPs":["100.64.0.2"],"CurAddr":"203.0.113.88:41641"
				}
			}
		}`))
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"WantRunning":true,"CorpDNS":true,"ExitNodeID":"nExit","AutoUpdate":{"Check":false,"Apply":false}}`))
	})
	mux.HandleFunc("/localapi/v0/derpmap", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Regions":{
			"1":{"RegionID":1,"RegionCode":"nyc","Nodes":[{"Name":"1a","HostName":"derp1a.tailscale.com","IPv4":"192.0.2.1"}]},
			"2":{"RegionID":2,"RegionCode":"hkg","Nodes":[{"Name":"2a","HostName":"derp2a.tailscale.com","IPv4":"192.0.2.20"}]},
			"3":{"RegionID":3,"RegionCode":"tok","Nodes":[{"Name":"3a","HostName":"derp3a.tailscale.com","IPv4":"192.0.2.30"}]},
			"4":{"RegionID":4,"RegionCode":"sin","Nodes":[{"Name":"4a","IPv4":"192.0.2.40"}]},
			"5":{"RegionID":5,"RegionCode":"fra","Nodes":[{"Name":"5a","IPv4":"192.0.2.50"}]},
			"6":{"RegionID":6,"RegionCode":"lon","Nodes":[{"Name":"6a","IPv4":"192.0.2.60"}]},
			"7":{"RegionID":7,"RegionCode":"sfo","Nodes":[{"Name":"7a","IPv4":"192.0.2.70"}]},
			"8":{"RegionID":8,"RegionCode":"ord","Nodes":[{"Name":"8a","IPv4":"192.0.2.80"}]},
			"9":{"RegionID":9,"RegionCode":"dfw","Nodes":[{"Name":"9a","IPv4":"192.0.2.90"}]}
		}}`))
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	routed, v6b, errMsg := false, false, ""
	e := NewTailscale(TailscaleConfig{
		ID:       "ts1",
		Identity: tsstate.Identity{Root: t.TempDir()},
		Helper:   true,
		Fusion:   true,
		ExitNode: "nExit",
		FusionExitState: func() (bool, bool, string) {
			return routed, v6b, errMsg
		},
		Logf: t.Logf,
	}).(*tailscale)
	e.client.SetDial(func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	})

	r := e.Observe(context.Background(), false)
	e.Finish(&r, true, true)

	// Underlay must contain active DERP regions (hkg + tok), PeerRelay IP, CurAddr, exit Addrs, and controlplane.
	uris, addrs := e.Underlay()
	for _, wantURI := range []string{"https://controlplane.tailscale.com", "https://log.tailscale.io"} {
		if !slices.Contains(uris, wantURI) {
			t.Errorf("Underlay URIs %v missing %q", uris, wantURI)
		}
	}
	for _, wantAddr := range []string{"192.0.2.20", "192.0.2.30", "203.0.113.44", "203.0.113.88:41641", "198.51.100.77:41641"} {
		if !slices.Contains(addrs, wantAddr) {
			t.Errorf("Underlay addrs %v missing %q", addrs, wantAddr)
		}
	}
	// Unused DERP region (nyc) and non-public candidate Addrs (RFC1918/CGNAT)
	// must not pollute bypass routes.
	for _, unwanted := range []string{"192.0.2.1", "192.168.1.9:41641", "192.168.156.137:41641", "100.73.207.15:41641"} {
		if slices.Contains(addrs, unwanted) {
			t.Errorf("Underlay addrs unexpectedly included %q: %v", unwanted, addrs)
		}
	}

	// Before Fusion split route is installed: ExitNodeNoRoute (not fake green ExitNodeActive).
	if r.Facts.Exit == nil || r.Facts.Exit.State != localapi.ExitNodeNoRoute {
		t.Fatalf("pending fusion exit = %+v, want no-route", r.Facts.Exit)
	}
	// Once Fusion split route succeeds: ExitNodeActive with IPv6Bypassed.
	routed, v6b = true, true
	e.Finish(&r, true, true)
	if r.Facts.Exit.State != localapi.ExitNodeActive || !r.Facts.Exit.SystemRouted || !r.Facts.Exit.IPv6Bypassed {
		t.Fatalf("active fusion exit = %+v", r.Facts.Exit)
	}
	// On route failure: ExitNodeRouteFailed with exact error.
	routed, v6b, errMsg = false, false, "route add 0.0.0.0/1 failed"
	e.Finish(&r, true, true)
	if r.Facts.Exit.State != localapi.ExitNodeRouteFailed || r.Facts.Exit.Error != "route add 0.0.0.0/1 failed" {
		t.Fatalf("failed fusion exit = %+v", r.Facts.Exit)
	}
}
