package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
)

// sleepEngine runs the test binary itself as the "core": with
// MYGO_TEST_SLEEP set, TestMain only sleeps. It records rollbacks and starts.
type sleepEngine struct {
	bin             string
	rolledBack      []string
	failPrepareLeft int
	startedPaths    []string
	observeFn       func(starting bool) Round
}

func (e *sleepEngine) Kind() string                                  { return "tailscale" }
func (e *sleepEngine) Binary() string                                { return e.bin }
func (e *sleepEngine) SetBinaries(core, cli string) error            { return nil }
func (e *sleepEngine) Preflight(ctx context.Context, p string) error { return nil }
func (e *sleepEngine) Prepare(path string) error {
	if e.failPrepareLeft > 0 {
		e.failPrepareLeft--
		return errors.New("transient prepare failure")
	}
	return nil
}
func (e *sleepEngine) Args(path string) []string { return []string{"-test.run=^$"} }
func (e *sleepEngine) env() []string             { return []string{"MYGO_TEST_SLEEP=1"} }
func (e *sleepEngine) Started(path string)       { e.startedPaths = append(e.startedPaths, path) }
func (e *sleepEngine) Stopped()                  {}
func (e *sleepEngine) Withdraw()                 {}
func (e *sleepEngine) Observe(ctx context.Context, starting bool) Round {
	if e.observeFn != nil {
		return e.observeFn(starting)
	}
	return Round{}
}
func (e *sleepEngine) Finish(r *Round, run, alive bool) {}

// TestWakePreservesRecoveryBudget ensures an automatic wake cannot authorize extra restarts.
func TestWakePreservesRecoveryBudget(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	cfg := Config{ID: "w", Dir: t.TempDir(), Engine: &sleepEngine{failPrepareLeft: 1}, Policy: health.DefaultPolicy(), Now: func() time.Time { return now }}
	w := New(cfg)
	w.engine.SeedAttempts(w.core, []time.Time{now.Add(-time.Second)})
	w.saveAttempts()
	w = New(cfg)
	if len(w.engine.Attempts()) != 1 {
		t.Fatal("missing saved attempt")
	}
	_ = w.handle(t.Context(), command{kind: "wake", rev: revision{Path: "applied"}})
	if len(w.engine.Attempts()) != 1 {
		t.Error("automatic wake erased the saved budget")
	}
}

// RollBack records the binaries it was asked to return to.
func (e *sleepEngine) RollBack(core, cli string) error {
	e.rolledBack = append(e.rolledBack, core)
	return nil
}

// TestWorkerAfterExit ensures a stale reference never stalls a mode switch or a rollback.
func TestWorkerAfterExit(t *testing.T) {
	w := New(Config{ID: "done", Dir: t.TempDir()})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w.Run(ctx)
	deadline, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := w.Disconnect(deadline); !errors.Is(err, context.Canceled) {
		t.Fatalf("command after worker exit: %v", err)
	}
}

// TestMain lets the test binary stand in for a core process.
func TestMain(m *testing.M) {
	if os.Getenv("MYGO_TEST_SLEEP") == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A rollback after a failed core update starts the earlier version even
// though the new one had already exited (regression: the network stayed
// failed until a recovery restart, found in the M2.10 live check).
func TestRollBackStartsAfterExit(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rev := filepath.Join(dir, "rev.toml")
	if err := os.WriteFile(rev, []byte("mode = \"userspace\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := &sleepEngine{bin: bin}
	w := New(Config{ID: "net1", Dir: dir, Engine: eng})
	ctx := context.Background()
	defer func() { _ = w.proc.Stop(5 * time.Second) }()

	if err := w.handle(ctx, command{kind: "connect", rev: revision{Path: rev, Rev: "r1"}}); err != nil {
		t.Fatal(err)
	}
	if alive, _ := w.proc.Alive(); !alive {
		t.Fatal("the core did not start")
	}
	_ = w.proc.Stop(5 * time.Second) // the new version exits
	if alive, _ := w.proc.Alive(); alive {
		t.Fatal("the core is still running")
	}

	if err := w.handle(ctx, command{kind: "rollback", core: "old-core", cli: "old-cli"}); err != nil {
		t.Fatal(err)
	}
	if len(eng.rolledBack) != 1 || eng.rolledBack[0] != "old-core" {
		t.Fatalf("RollBack calls = %v", eng.rolledBack)
	}
	if alive, _ := w.proc.Alive(); !alive {
		t.Fatal("the rollback did not start the earlier version")
	}
	if !w.recoveryAt.IsZero() {
		t.Fatal("a recovery restart is still scheduled after the rollback")
	}
}

// TestRecoverRetriesTargetAfterFailedConnect verifies that when an initial
// Connect fails in Prepare (leaving w.current empty), scheduled recovery
// retries w.target instead of failing with "open : no such file or directory",
// calls Engine.Started, and clears the stale startup error.
func TestRecoverRetriesTargetAfterFailedConnect(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rev := filepath.Join(dir, "rev.toml")
	if err := os.WriteFile(rev, []byte("mode = \"userspace\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := health.DefaultPolicy()
	policy.FailThreshold = 1
	policy.GracePeriod = 0
	policy.BackoffBase = time.Millisecond
	policy.BackoffMax = 5 * time.Millisecond
	policy.Jitter = 0
	policy.RecoveryEnabled = true

	eng := &sleepEngine{bin: bin, failPrepareLeft: 1}
	w := New(Config{
		ID:      "net1",
		Dir:     dir,
		Engine:  eng,
		Policy:  policy,
		Project: func(text string) (string, bool, error) { return text, false, nil },
	})
	ctx := context.Background()
	defer func() { _ = w.proc.Stop(5 * time.Second) }()

	if err := w.handle(ctx, command{kind: "connect", rev: revision{Path: rev, Rev: "r1"}}); err == nil {
		t.Fatal("expected initial connect to fail in Prepare")
	}
	if w.current.Path != "" {
		t.Fatalf("w.current = %+v, want empty after failed initial start", w.current)
	}
	// Trigger health observation so recovery is scheduled, then run recover.
	w.check(ctx)
	if w.recoveryAt.IsZero() {
		t.Fatal("expected recovery to be scheduled after failed initial start")
	}
	w.recover()
	if alive, why := w.proc.Alive(); !alive {
		t.Fatalf("recovered core not alive: %s (err=%q)", why, w.Status().Error)
	}
	if w.current.Rev != "r1" || len(eng.startedPaths) != 1 || eng.startedPaths[0] != rev {
		t.Fatalf("recovery did not record current/Started: current=%+v started=%v", w.current, eng.startedPaths)
	}
	if gotErr := w.Status().Error; gotErr != "" {
		t.Fatalf("stale error remained after recovery: %q", gotErr)
	}
}

// TestWorkerCancelsScheduledRecoveryOnHealthy verifies that if a worker
// schedules recovery after confirmed timeouts and the core recovers to healthy
// before the backoff deadline, w.recoveryAt is cleared and a later single
// transient timeout does not restart the core.
func TestWorkerCancelsScheduledRecoveryOnHealthy(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rev := filepath.Join(dir, "rev.toml")
	if err := os.WriteFile(rev, []byte("mode = \"userspace\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	policy := health.DefaultPolicy()
	policy.FailThreshold = 3
	policy.OKThreshold = 2
	policy.GracePeriod = 0
	policy.BackoffBase = 10 * time.Second
	policy.Jitter = 0
	policy.RecoveryEnabled = true

	var nextRound Round
	eng := &sleepEngine{
		bin:       bin,
		observeFn: func(bool) Round { return nextRound },
	}
	w := New(Config{
		ID:     "net1",
		Dir:    dir,
		Engine: eng,
		Policy: policy,
		Now:    func() time.Time { return now },
	})
	ctx := context.Background()
	defer func() { _ = w.proc.Stop(5 * time.Second) }()

	if err := w.handle(ctx, command{kind: "connect", rev: revision{Path: rev, Rev: "r1"}}); err != nil {
		t.Fatal(err)
	}
	startsBefore := len(eng.startedPaths)

	timeoutRound := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelFailed, Cause: health.CauseUnresponsive, Reason: "rpc-timeout"},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelUnknown, Reason: "core-not-answering"},
	}
	healthyRound := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Answered: true,
	}

	nextRound = timeoutRound
	for range 3 {
		now = now.Add(time.Second)
		w.check(ctx)
	}
	if w.recoveryAt.IsZero() {
		t.Fatal("expected recovery to be scheduled after 3 timeouts")
	}

	// Recover to healthy before the 10s backoff expires.
	nextRound = healthyRound
	for range 2 {
		now = now.Add(time.Second)
		w.check(ctx)
	}
	if !w.recoveryAt.IsZero() {
		t.Fatalf("w.recoveryAt = %v, want cleared after recovering to healthy", w.recoveryAt)
	}

	// Advance past the old deadline with a single transient timeout: must NOT restart.
	now = now.Add(15 * time.Second)
	nextRound = timeoutRound
	w.check(ctx)
	if len(eng.startedPaths) != startsBefore {
		t.Fatalf("core restarted spuriously after recovering: starts=%d want %d", len(eng.startedPaths), startsBefore)
	}
}

// TestOverlayPeersExcludedFromCountAndDetail ensures v2.7.2 addressless DERP
// overlay peers do not inflate peer counts or appear as nameless device rows,
// while their ring/tunnel counters remain included in traffic samples.
func TestOverlayPeersExcludedFromCountAndDetail(t *testing.T) {
	ownerLocal := uint32(1)
	ownerRemote := uint32(2)
	node := &coreadapter.NodeInfo{PeerID: 1, Hostname: "laptop", IPv4Addr: "10.144.44.1/24"}
	pairs := []coreadapter.PeerRoutePair{
		{
			Route: coreadapter.PeerRoute{
				PeerID:      101,
				FeatureFlag: coreadapter.FeatureFlags{OverlayOwnerPeerID: &ownerLocal},
			},
			Peer: coreadapter.PeerConnInfo{
				PeerID: 101,
				Conns: []coreadapter.PeerConn{{
					ConnID: "ring-1",
					PeerID: 101,
					Stats:  coreadapter.ConnStats{RxBytes: 1200, TxBytes: 800, RxPackets: 10, TxPackets: 8},
				}},
			},
		},
		{
			Route: coreadapter.PeerRoute{
				PeerID:      202,
				FeatureFlag: coreadapter.FeatureFlags{OverlayOwnerPeerID: &ownerRemote},
			},
		},
		{
			Route: coreadapter.PeerRoute{
				PeerID:   2,
				Hostname: "server",
				IPv4Addr: &coreadapter.IPCIDR{Address: coreadapter.IPAddr{Addr: 10<<24 | 144<<16 | 44<<8 | 2}, NetworkLength: 24},
				Cost:     3,
			},
		},
	}
	if got := remotePeers(node, pairs[:1]); got != 0 {
		t.Fatalf("remotePeers(local overlay only) = %d, want 0", got)
	}
	if got := remotePeers(node, pairs); got != 1 {
		t.Fatalf("remotePeers(with real peer) = %d, want 1", got)
	}
	det := detailOf(node, pairs, "")
	if len(det.Peers) != 2 || det.Peers[0].Hostname != "laptop" || det.Peers[1].Hostname != "server" {
		t.Fatalf("detailOf peers = %+v, want [laptop, server]", det.Peers)
	}
	samples := connSamples(pairs)
	if len(samples) != 1 || samples[0].RxBytes != 1200 || samples[0].TxBytes != 800 {
		t.Fatalf("connSamples = %+v, want overlay ring traffic preserved", samples)
	}
}
