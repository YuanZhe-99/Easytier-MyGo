package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// sleepEngine runs the test binary itself as the "core": with
// MYGO_TEST_SLEEP set, TestMain only sleeps. It records rollbacks.
type sleepEngine struct {
	bin        string
	rolledBack []string
}

func (e *sleepEngine) Kind() string                                  { return "tailscale" }
func (e *sleepEngine) Binary() string                                { return e.bin }
func (e *sleepEngine) SetBinaries(core, cli string) bool             { return true }
func (e *sleepEngine) Preflight(ctx context.Context, p string) error { return nil }
func (e *sleepEngine) Prepare(path string) error                     { return nil }
func (e *sleepEngine) Args(path string) []string                     { return []string{"-test.run=^$"} }
func (e *sleepEngine) env() []string                                 { return []string{"MYGO_TEST_SLEEP=1"} }
func (e *sleepEngine) Started(path string)                           {}
func (e *sleepEngine) Stopped()                                      {}
func (e *sleepEngine) Withdraw()                                     {}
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
