package supervisor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A worker without an explicit engine runs EasyTier and says so in the
// local API, so clients can tell engines apart from the first status.
func TestDefaultEngineIsEasyTier(t *testing.T) {
	w := New(Config{ID: "net1", Dir: t.TempDir()})
	if got := w.Status().Engine; got != "easytier" {
		t.Fatalf("Status().Engine = %q, want easytier", got)
	}
}

// Refresh checks at once instead of at the slow cadence, so a sign-out
// takes a network's names away immediately (regression: they stayed until
// the next 10 s check).
func TestRefreshChecksNow(t *testing.T) {
	var rounds atomic.Int32
	w := New(Config{ID: "net1", Dir: t.TempDir(), SlowInterval: time.Hour, FastInterval: time.Hour,
		OnChange: func() { rounds.Add(1) }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	wait := func(n int32) bool {
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if rounds.Load() >= n {
				return true
			}
		}
		return false
	}
	if !wait(1) {
		t.Fatal("no first check")
	}
	w.Refresh()
	if !wait(2) {
		t.Fatal("Refresh did not check before the cadence")
	}
}
