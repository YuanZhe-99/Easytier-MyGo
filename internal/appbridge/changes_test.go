package appbridge

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// TestWakeScopeNegotiation requires scoped service and lease requests on the release dependency.
func TestWakeScopeNegotiation(t *testing.T) {
	p := newFakeProvider()
	p.nets = []NetworkSnapshot{{ID: "one"}, {ID: "two"}}
	h := New(p, localipc.Permissions{}, t.Logf)
	client := pipeClient(t.Context(), h, bridge.Caller{TrustedAndroid: true, AppID: "fixture"})
	st, err := client.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.Capabilities, bridge.CapabilityScopedWake) {
		t.Fatal("missing scoped wake advertisement")
	}
	lease, err := client.AcquireLeaseForNetwork(t.Context(), bridge.LeaseRequest{AppID: "fixture"}, "one")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	service, err := client.RegisterServiceSessionForNetwork(t.Context(), bridge.ServiceRegistration{AppID: "fixture", Service: "test", Port: 4132}, "two")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	demand := h.WakeDemand()
	activeOne, passiveOne := demand.ForNetwork("one")
	activeTwo, passiveTwo := demand.ForNetwork("two")
	if !activeOne || passiveOne || activeTwo || !passiveTwo {
		t.Fatal("service or lease widened to a second network")
	}
}

// TestServiceScopeReplacement ensures a superseded global service cannot keep every network up.
func TestServiceScopeReplacement(t *testing.T) {
	p := newFakeProvider()
	p.nets = []NetworkSnapshot{{ID: "one"}}
	h := New(p, localipc.Permissions{}, t.Logf)
	reg := bridge.ServiceRegistration{AppID: "fixture", Service: "test", Port: 4212}
	if err := h.RegisterService(t.Context(), bridge.Caller{}, "old", reg); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterServiceForNetwork(t.Context(), bridge.Caller{}, "new", reg, "one"); err != nil {
		t.Fatal(err)
	}
	if _, passive := h.WakeDemand().ForNetwork("two"); passive {
		t.Fatal("old registration leaked wake demand")
	}
	h.OnDisconnect("new")
	if _, passive := h.WakeDemand().ForNetwork("two"); !passive {
		t.Fatal("remaining live registration lost its demand")
	}
}

// TestScopedWakeAuthorization checks the caller boundary, unknown scope and pause visibility.
func TestScopedWakeAuthorization(t *testing.T) {
	p := newFakeProvider()
	p.nets = []NetworkSnapshot{{ID: "one"}}
	h := New(p, localipc.Permissions{}, t.Logf)
	caller := bridge.Caller{TrustedAndroid: true, AppID: "app"}
	for _, tc := range []struct{ app, id string }{{"other", "one"}, {"app", ""}, {"app", "missing"}} {
		if h.AcquireLeaseForNetwork(t.Context(), caller, "id", bridge.LeaseRequest{AppID: tc.app}, tc.id) == nil ||
			h.RegisterServiceForNetwork(t.Context(), caller, "id", bridge.ServiceRegistration{AppID: tc.app, Service: "test", Port: 1234}, tc.id) == nil || h.HasRegisteredServices() || h.HasActiveLeases() {
			t.Fatal("invalid scope or caller obtained demand")
		}
	}
	before, err := h.Status(t.Context(), caller)
	if err != nil {
		t.Fatal(err)
	}
	p.rt.TrustedWiFi = true
	after, err := h.Status(t.Context(), caller)
	if err != nil || !slices.Contains(after.Capabilities, "android.trusted_wifi") || after.Networks[0].Connected || watchDigest(before, nil) == watchDigest(after, nil) {
		t.Fatal("pause was hidden or projected as a connected engine")
	}
}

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
