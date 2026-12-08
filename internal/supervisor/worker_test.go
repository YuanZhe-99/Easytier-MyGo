package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
)

// sleepEngine runs the test binary itself as the "core": with
// MYGO_TEST_SLEEP set, TestMain only sleeps. It records rollbacks and starts.
type sleepEngine struct {
	bin             string
	rolledBack      []string
	failPrepareLeft int
	startedPaths    []string
}

func (e *sleepEngine) Kind() string                                  { return "tailscale" }
func (e *sleepEngine) Binary() string                                { return e.bin }
func (e *sleepEngine) SetBinaries(core, cli string) bool             { return true }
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
	return Round{}
}
func (e *sleepEngine) Finish(r *Round, run, alive bool) {}

// RollBack records the binaries it was asked to return to.
func (e *sleepEngine) RollBack(core, cli string) error {
	e.rolledBack = append(e.rolledBack, core)
	return nil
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
