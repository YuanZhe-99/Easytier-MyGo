package appbridge

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// missProvider records scoped misses separately from explicit and legacy discovery.
type missProvider struct {
	*projectionProvider
	misses []bridge.ResolveQuery
	gate   chan struct{}
}

// RefreshMiss records the requested scope without performing I/O.
func (p *missProvider) RefreshMiss(_ context.Context, q bridge.ResolveQuery) {
	p.misses = append(p.misses, q)
	if p.gate != nil {
		<-p.gate
	}
}

// TestExplicitWaitsForScopedMiss ensures a miss cannot hide an in-flight result
// or consume the explicit recovery budget before the first lookup completes.
func TestExplicitWaitsForScopedMiss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &missProvider{projectionProvider: &projectionProvider{fakeProvider: newFakeProvider()}, gate: make(chan struct{})}
		h := New(p, localipc.Permissions{}, t.Logf)
		done := make(chan error, 2)
		for _, force := range []bool{false, true} {
			go func() {
				_, err := h.Resolve(t.Context(), bridge.Caller{}, bridge.ResolveQuery{Service: "echo", Refresh: force})
				done <- err
			}()
			synctest.Wait()
		}
		if len(done) != 0 || len(p.targets) != 0 {
			t.Error("explicit request raced the scoped miss")
		}
		close(p.gate)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if len(p.targets) != 1 {
			t.Fatal("explicit intent was lost")
		}
	})
}

// TestScopedMissNeverSweeps checks normalized scope and independent explicit recovery.
func TestScopedMissNeverSweeps(t *testing.T) {
	p := &missProvider{projectionProvider: &projectionProvider{fakeProvider: newFakeProvider()}}
	h := New(p, localipc.Permissions{}, t.Logf)
	q := bridge.ResolveQuery{Host: " Peer. ", Service: " Echo "}
	for _, force := range []bool{false, false, true} {
		q.Refresh = force
		if _, err := h.Resolve(t.Context(), bridge.Caller{}, q); err != nil {
			t.Fatal(err)
		}
	}
	if p.refreshCall != 0 || len(p.misses) != 1 || p.misses[0].Refresh || p.misses[0].Host != "peer" || p.misses[0].Service != "echo" || len(p.targets) != 1 || !p.targets[0].Refresh {
		t.Fatal("lost scoped refresh intent")
	}
}
