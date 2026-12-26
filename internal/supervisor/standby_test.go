package supervisor

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
)

type fakeStandbyEngine struct {
	readyCount   atomic.Int32
	stoppedCount int
	sleepCount   int
	online       bool
}

func (f *fakeStandbyEngine) Kind() string                            { return "easytier" }
func (f *fakeStandbyEngine) Binary() string                          { return "" }
func (f *fakeStandbyEngine) SetBinaries(string, string) error        { return nil }
func (f *fakeStandbyEngine) Preflight(context.Context, string) error { return nil }
func (f *fakeStandbyEngine) Args(p string) []string                  { return []string{p} }
func (f *fakeStandbyEngine) Prepare(string) error                    { return nil }
func (f *fakeStandbyEngine) Started(string)                          {}
func (f *fakeStandbyEngine) Stopped()                                { f.stoppedCount++ }
func (f *fakeStandbyEngine) Withdraw()                               {}
func (f *fakeStandbyEngine) Ready() bool                             { f.readyCount.Add(1); return true }
func (f *fakeStandbyEngine) newRunner(string) runner                 { return &fakeStandbyRunner{eng: f} }
func (f *fakeStandbyEngine) Observe(context.Context, bool) Round {
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Answered: true,
		Counted:  true,
		Facts: Facts{
			VirtualIPv4: "10.144.9.10/24",
			PeerCount:   1,
		},
	}
	if !f.online {
		r.Instance.Level = health.LevelDegraded
		r.Instance.Cause = health.CauseAwaiting
		r.Facts.PeerCount = 0
	}
	return r
}
func (f *fakeStandbyEngine) Finish(*Round, bool, bool) {}

type fakeStandbyRunner struct {
	eng     *fakeStandbyEngine
	running bool
	started time.Time
	exited  chan struct{}
}

func (r *fakeStandbyRunner) Start([]string) error {
	r.running = true
	r.started = time.Now()
	return nil
}
func (r *fakeStandbyRunner) Stop(time.Duration) error {
	r.running = false
	return nil
}
func (r *fakeStandbyRunner) Sleep(time.Duration) error {
	r.eng.sleepCount++
	r.running = false
	return nil
}
func (r *fakeStandbyRunner) Alive() (bool, string)   { return r.running, "" }
func (r *fakeStandbyRunner) StartedAt() time.Time    { return r.started }
func (r *fakeStandbyRunner) Exited() <-chan struct{} { return r.exited }

// TestRestartDropsOldFacts checks the status between a restart and its first answer.
func TestRestartDropsOldFacts(t *testing.T) {
	w := New(Config{ID: "n", Dir: t.TempDir(), Engine: &fakeStandbyEngine{online: true}})
	if err := w.handle(t.Context(), command{kind: "connect", rev: revision{Path: "first", Rev: "one"}}); err != nil {
		t.Fatal(err)
	}
	w.isIdle, w.isFast = false, true
	w.ring.Add(telemetry.Point{RxBytesPS: 42, TxBytesPS: 12})
	w.check(t.Context())
	if s := w.Status(); s.PeerCount == 0 || s.VirtualIPv4 == "" || s.RxRate != 42 {
		t.Fatal("missing first answer")
	}
	if err := w.start(revision{Path: "next", Rev: "two"}, revision{}); err != nil {
		t.Fatal(err)
	}
	// Two launches can have the same timestamp on a coarse clock.
	w.proc.(*fakeStandbyRunner).started = w.Status().StartedAt
	w.publish()
	if s := w.Status(); s.PeerCount != 0 || s.VirtualIPv4 != "" {
		t.Errorf("new core inherited %d old peers and address %q", s.PeerCount, s.VirtualIPv4)
	}
	w.check(t.Context())
	if s := w.Status(); s.RxRate != 0 || s.TxRate != 0 || s.PeerCount != 1 {
		t.Errorf("first answer included stale traffic: %v down, %v up, peers %d", s.RxRate, s.TxRate, s.PeerCount)
	}
}

// failedStopRunner holds the running process until a later stop succeeds.
type failedStopRunner struct{ *fakeStandbyRunner }

// Stop leaves the instance alive on a rejected stop.
func (r failedStopRunner) Stop(time.Duration) error { return os.ErrPermission }

// Sleep leaves the instance awake on a rejected suspend.
func (r failedStopRunner) Sleep(time.Duration) error { return os.ErrPermission }

// TestFailedEngineTransition prevents false standby and replacing a live process after a stop error.
func TestFailedEngineTransition(t *testing.T) {
	for _, kind := range []string{"sleep", "restart"} {
		eng := &fakeStandbyEngine{}
		w := New(Config{ID: "blocked", Dir: t.TempDir(), Engine: eng})
		r := failedStopRunner{&fakeStandbyRunner{eng: eng, running: true}}
		w.proc = r
		w.current = revision{Rev: "old", Path: "old.toml"}
		w.setRun(true)
		err := w.handle(t.Context(), command{kind: kind})
		if !errors.Is(err, os.ErrPermission) || !w.run || w.standby || !r.started.IsZero() {
			t.Errorf("%s after failure: err %v running %v standby %v replacement %v", kind, err, w.run, w.standby, !r.started.IsZero())
		}
	}
}

// TestSwitchRequiresStoppedEngine protects the installed binary pair and the running process.
func TestSwitchRequiresStoppedEngine(t *testing.T) {
	for _, kind := range []string{"binaries", "rollback"} {
		eng := &fakeStandbyEngine{}
		w := New(Config{ID: "blocked", Dir: t.TempDir(), Engine: eng})
		r := failedStopRunner{&fakeStandbyRunner{eng: eng, running: true}}
		w.proc = r
		w.eng = newEasyTier(Config{ID: "blocked", Dir: t.TempDir()})
		old := w.eng.Binary()
		err := w.handle(t.Context(), command{kind: kind, core: "new", cli: "new-cli"})
		if !errors.Is(err, os.ErrPermission) || w.proc != r || w.eng.Binary() != old {
			t.Errorf("%s: lost running process or changed binaries, err %v", kind, err)
		}
	}
}

// TestColdStandby exercises trusted Wi-Fi before the process has ever started a worker.
func TestColdStandby(t *testing.T) {
	eng := &fakeStandbyEngine{online: true}
	w := New(Config{ID: "cold", Dir: t.TempDir(), Engine: eng})
	if err := w.handle(t.Context(), command{kind: "sleep"}); err != nil {
		t.Fatal(err)
	}
	w.check(t.Context())
	if got := w.Status().State; got != localapi.StateStandby {
		t.Errorf("policy cannot wake cold worker in %s", got)
	}
	if eng.sleepCount != 0 {
		t.Error("touched an engine that has not started")
	}
}

func TestWorkerStandbyWakeAndIdleTimer(t *testing.T) {
	dir := t.TempDir()
	revPath := filepath.Join(dir, "rev1.toml")
	if err := os.WriteFile(revPath, []byte("instance_name = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := &fakeStandbyEngine{online: true}
	w := New(Config{
		ID:                "n1",
		Engine:            eng,
		Dir:               dir,
		FastInterval:      time.Second,
		SlowInterval:      60 * time.Second,
		StartPollInterval: 200 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go w.Run(ctx)

	eventually := func(label string, ok func() bool) {
		t.Helper()
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: timeout (status=%+v)", label, w.Status())
	}
	if err := w.Connect(ctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	eventually("connected", func() bool { return w.Status().State == localapi.StateConnected })

	// Sleep enters StateStandby and clears stale evidence.
	if err := w.Sleep(ctx); err != nil {
		t.Fatal(err)
	}
	if eng.sleepCount != 1 {
		t.Fatalf("sleepCount = %d, want 1", eng.sleepCount)
	}
	eventually("standby", func() bool {
		st := w.Status()
		return st.State == localapi.StateStandby && st.Level == health.LevelUnknown && st.VirtualIPv4 == "" && st.PeerCount == 0
	})

	// Wake starts core again and flushes Ready when connected.
	if err := w.Wake(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	eventually("woke", func() bool { return w.Status().State == localapi.StateConnected && eng.readyCount.Load() == 1 })

	// Disconnect from Standby still calls Stopped() to detach TUN ranges.
	if err := w.Sleep(ctx); err != nil {
		t.Fatal(err)
	}
	eventually("standby2", func() bool { return w.Status().State == localapi.StateStandby })
	if err := w.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	eventually("stopped", func() bool { return w.Status().State == localapi.StateStopped && eng.stoppedCount > 0 })
}

func TestWorkerNextWakeIntervals(t *testing.T) {
	now := time.Unix(1000, 0)
	eng := &fakeStandbyEngine{}
	w := New(Config{
		ID:                "n1",
		Engine:            eng,
		Dir:               t.TempDir(),
		FastInterval:      time.Second,
		SlowInterval:      60 * time.Second,
		StartPollInterval: 200 * time.Millisecond,
		StartupWindow:     15 * time.Second,
		Now:               func() time.Time { return now },
	})
	if d := w.nextWake(); d != 0 {
		t.Fatalf("stopped nextWake = %v, want 0", d)
	}
	w.standby = true
	if d := w.nextWake(); d != 0 {
		t.Fatalf("standby nextWake = %v, want 0", d)
	}
	w.standby = false
	w.run = true
	w.rawCore = health.Observation{Level: health.LevelUnknown}
	w.proc = &fakeStandbyRunner{running: true, started: now.Add(-2 * time.Second)}
	if d := w.nextWake(); d != 200*time.Millisecond {
		t.Fatalf("startup core-settling nextWake = %v, want 200ms", d)
	}
	w.rawCore = health.Observation{Level: health.LevelHealthy}
	w.rawInst = health.Observation{Level: health.LevelUnknown}
	if d := w.nextWake(); d != 500*time.Millisecond {
		t.Fatalf("startup peer-settling nextWake = %v, want 500ms", d)
	}
	w.rawInst = health.Observation{Level: health.LevelHealthy}
	if d := w.nextWake(); d != 500*time.Millisecond {
		t.Fatalf("early mesh-settling (<5s) nextWake = %v, want 500ms", d)
	}
	w.proc = &fakeStandbyRunner{running: true, started: now.Add(-8 * time.Second)}
	if d := w.nextWake(); d != time.Second {
		t.Fatalf("mesh-settling (5s..StartupWindow) nextWake = %v, want 1s", d)
	}
	w.proc = &fakeStandbyRunner{running: true, started: now.Add(-20 * time.Second)}
	if d := w.nextWake(); d != 60*time.Second {
		t.Fatalf("healthy background after StartupWindow nextWake = %v, want 60s", d)
	}
	// Android Tier-2 PassiveInbound (isPausePoll=true): once settled and healthy,
	// periodic polling disarms completely (0) so zero FFI Collect() timers wake.
	w.isPausePoll = true
	if d := w.nextWake(); d != 0 {
		t.Fatalf("paused healthy background nextWake = %v, want 0", d)
	}
	// While still unhealthy or during startup/confirmation, pausePoll never drops
	// the timer prematurely.
	w.rawInst = health.Observation{Level: health.LevelUnknown}
	if d := w.nextWake(); d != 60*time.Second {
		t.Fatalf("paused unhealthy background nextWake = %v, want 60s", d)
	}
	w.isPausePoll = false
	if d := w.nextWake(); d != 60*time.Second {
		t.Fatalf("offline background after StartupWindow nextWake = %v, want 60s", d)
	}
	// Desktop hidden-window IdleInterval stretches SlowInterval when idle.
	wDesk := New(Config{
		ID:           "n2",
		Engine:       eng,
		Dir:          t.TempDir(),
		FastInterval: time.Second,
		SlowInterval: 10 * time.Second,
		IdleInterval: 30 * time.Second,
		Now:          func() time.Time { return now },
	})
	wDesk.run = true
	wDesk.rawCore = health.Observation{Level: health.LevelHealthy}
	wDesk.proc = &fakeStandbyRunner{running: true, started: now.Add(-60 * time.Second)}
	if d := wDesk.nextWake(); d != 30*time.Second {
		t.Fatalf("headless worker wakes after %v", d)
	}
	wDesk.isIdle = false
	if d := wDesk.nextWake(); d != 10*time.Second {
		t.Fatalf("visible desktop nextWake = %v, want 10s", d)
	}
	wDesk.isIdle = true
	if d := wDesk.nextWake(); d != 30*time.Second {
		t.Fatalf("hidden desktop nextWake = %v, want 30s", d)
	}
	wDesk.isFast = true
	if d := wDesk.nextWake(); d != 30*time.Second {
		t.Fatalf("hidden worker with stale selection nextWake = %v, want 30s", d)
	}
	wDesk.isIdle = false
	if d := wDesk.nextWake(); d != time.Second {
		t.Fatalf("visible selection wakes after %v", d)
	}
}

type fakeMeshWakeEngine struct {
	fakeStandbyEngine
	mu    sync.Mutex
	peers []localapi.PeerInfo
}

// addPeer simulates a peer arriving during observation.
func (f *fakeMeshWakeEngine) addPeer(peer localapi.PeerInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.peers = append(f.peers, peer)
}

// TestConcurrentWakeObservation exercises concurrent peer delivery, observation and readiness.
func TestConcurrentWakeObservation(t *testing.T) {
	eng := &fakeMeshWakeEngine{peers: []localapi.PeerInfo{{Local: true}}}
	done := make(chan struct{})
	go func() { defer close(done); eng.addPeer(localapi.PeerInfo{Hostname: "peer"}); eng.Ready() }()
	_ = eng.Observe(t.Context(), false)
	if eng.readyCount.Load() > 1 {
		t.Error("duplicate ready")
	}
	<-done
	if got := eng.Observe(t.Context(), false); got.Facts.PeerCount != 1 || eng.readyCount.Load() != 1 {
		t.Fatal("missed an update")
	}
}

func (f *fakeMeshWakeEngine) Observe(context.Context, bool) Round {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Answered: true,
		Counted:  true,
		Facts: Facts{
			VirtualIPv4: "10.144.9.10/24",
			PeerCount:   len(f.peers) - 1,
		},
		Detail: localapi.NetworkDetail{Peers: slices.Clone(f.peers)},
	}
	return r
}

func (f *fakeMeshWakeEngine) newRunner(string) runner {
	return &fakeStandbyRunner{eng: &f.fakeStandbyEngine}
}

func TestWorkerWakeWaitsForRealMeshPeer(t *testing.T) {
	dir := t.TempDir()
	revPath := filepath.Join(dir, "rev1.toml")
	if err := os.WriteFile(revPath, []byte("instance_name = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := &fakeMeshWakeEngine{
		peers: []localapi.PeerInfo{
			{Hostname: "phone", IPv4: "10.144.9.10", Local: true},
			{Hostname: "public-relay", IPv4: "10.144.9.1", PublicServer: true},
		},
	}
	eng.online = true
	w := New(Config{
		ID:                "n1",
		Engine:            eng,
		Dir:               dir,
		FastInterval:      50 * time.Millisecond,
		SlowInterval:      time.Second,
		StartPollInterval: 20 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go w.Run(ctx)

	if err := w.Connect(ctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	dl := time.Now().Add(2 * time.Second)
	for time.Now().Before(dl) && w.Status().State != localapi.StateConnected {
		time.Sleep(5 * time.Millisecond)
	}
	if err := w.Sleep(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.Wake(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	// PublicServer alone must NOT trigger Ready prematurely.
	time.Sleep(150 * time.Millisecond)
	if count := eng.readyCount.Load(); count != 0 {
		t.Fatalf("PublicServer alone triggered Ready %d times", count)
	}

	// Real non-PublicServer mesh peer arrives -> Ready fires once.
	eng.addPeer(localapi.PeerInfo{Hostname: "nas", IPv4: "10.144.9.2"})
	w.Refresh()
	dl = time.Now().Add(2 * time.Second)
	for time.Now().Before(dl) && eng.readyCount.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if count := eng.readyCount.Load(); count != 1 {
		t.Fatalf("expected Ready after real mesh peer arrived, got %d", count)
	}
}

func TestSortedRanges(t *testing.T) {
	st := &ts.Status{
		Self: &ts.PeerStatus{
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::2"), netip.MustParseAddr("100.100.1.2")},
		},
		Peer: map[string]*ts.PeerStatus{
			"b": {PrimaryRoutes: []netip.Prefix{netip.MustParsePrefix("192.168.10.0/24")}},
			"a": {PrimaryRoutes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.10.0/24")}},
		},
	}
	addrs, routes := tsRanges(st, true)
	if !slices.IsSortedFunc(addrs, cmpPrefix) || !slices.IsSortedFunc(routes, cmpPrefix) {
		t.Fatalf("tsRanges unsorted: addrs=%v routes=%v", addrs, routes)
	}
	if len(routes) != 4 {
		t.Fatalf("expected deduplicated 4 routes, got %v", routes)
	}

	etRoutes := routesOf(netip.MustParsePrefix("10.144.9.10/24"), []coreadapter.PeerRoutePair{
		{Route: coreadapter.PeerRoute{ProxyCIDRs: []string{"192.168.2.5/24", "10.1.0.0/16", "192.168.2.0/24"}}},
	})
	if !slices.IsSortedFunc(etRoutes, cmpPrefix) || len(etRoutes) != 3 {
		t.Fatalf("routesOf = %v", etRoutes)
	}
}

func cmpPrefix(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	if a.Bits() < b.Bits() {
		return -1
	}
	if a.Bits() > b.Bits() {
		return 1
	}
	return 0
}
