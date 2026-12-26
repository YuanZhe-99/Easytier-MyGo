package appbridge

import (
	"context"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"testing"
	"testing/synctest"
)

// TestLoopbackWatchWithdrawal makes a port-only withdrawal visible without changing virtual accept support.
func TestLoopbackWatchWithdrawal(t *testing.T) {
	s := bridge.Status{Networks: []bridge.NetworkStatus{{ID: "one", Connected: true, CapabilitiesKnown: true, ScopedSOCKS5: true, LoopbackTCPPorts: "41527"}}}
	before := watchDigest(s, nil)
	s.Networks[0].LoopbackTCPPorts = ""
	if watchDigest(s, nil) == before {
		t.Fatal("native port withdrawal suppressed")
	}
}

// TestPassiveCapabilityWatch checks that a passive subscriber never creates a topology watcher.
func TestPassiveCapabilityWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFakeProvider()
		p.rt.SupportsInboundForward = true
		h := New(p, localipc.Permissions{}, t.Logf)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		updates := make(chan bridge.Status, 4)
		go h.WatchCapabilities(ctx, bridge.Caller{}, func(st bridge.Status) error { updates <- st; return nil })
		if first := <-updates; h.HasWatchers() || !bridge.SupportsInboundTCP(first) {
			t.Fatalf("unexpected initial capability %v", first)
		}
		h.Notify()
		synctest.Wait()
		if len(updates) != 0 {
			t.Fatal("unchanged capability emitted")
		}
		p.mu.Lock()
		p.routed = true
		p.mu.Unlock()
		h.Notify()
		if !(<-updates).CallerRouted {
			t.Fatal("missing route change")
		}
	})
}

// TestResolveSharesInFlight checks that a cooldown never returns an obsolete response mid-refresh.
func TestResolveSharesInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFakeProvider()
		wait := make(chan struct{})
		p.refreshFn = func(context.Context, bool) { <-wait }
		h := New(p, localipc.Permissions{}, t.Logf)
		finished := make(chan bool, 2)
		for range 2 {
			go func() {
				_, err := h.Resolve(t.Context(), bridge.Caller{}, bridge.ResolveQuery{Refresh: true})
				finished <- err == nil
			}()
			synctest.Wait()
		}
		if len(finished) != 0 || p.refreshCall != 1 {
			t.Error("concurrent caller bypassed active refresh")
		}
		close(wait)
		if !<-finished || !<-finished {
			t.Fatal("failed resolve")
		}
	})
}
