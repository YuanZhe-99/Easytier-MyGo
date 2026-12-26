package appbridge

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// projectionProvider counts common work and varies routing by caller.
type projectionProvider struct {
	*fakeProvider
	networks, scans atomic.Int32
	targets         []bridge.ResolveQuery
}

// Networks counts network projections.
func (p *projectionProvider) Networks() []NetworkSnapshot {
	p.networks.Add(1)
	return p.fakeProvider.Networks()
}

// Peers counts peer projections.
func (p *projectionProvider) Peers() []PeerSnapshot { p.scans.Add(1); return p.fakeProvider.Peers() }

// CallerRouted distinguishes the two test callers.
func (p *projectionProvider) CallerRouted(c bridge.Caller) bool { return c.UID == 1 }

// RefreshTarget captures explicit refreshes.
func (p *projectionProvider) RefreshTarget(_ context.Context, q bridge.ResolveQuery) {
	p.targets = append(p.targets, q)
}

// TestSharedWatchProjection checks lazy sharing, caller isolation and legacy clearing.
func TestSharedWatchProjection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &projectionProvider{fakeProvider: newFakeProvider()}
		p.peers = []PeerSnapshot{{IPv4s: []string{"192.0.2.1"}}}
		h := New(p, localipc.Permissions{}, t.Logf)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go h.WatchCapabilities(ctx, bridge.Caller{}, func(bridge.Status) error { return nil })
		synctest.Wait()
		if p.scans.Load() != 0 {
			t.Fatal("passive scan")
		}
		events := make(chan bridge.WatchEvent, 4)
		for _, uid := range []uint32{1, 2} {
			go h.Watch(ctx, bridge.Caller{UID: uid}, func(ev bridge.WatchEvent) error { events <- ev; return nil })
			ev := <-events
			if ev.Status.CallerRouted != (uid == 1) || ev.Peers[0].IPv4s[0] != "192.0.2.1" {
				t.Fatal("cross-caller state")
			}
			ev.Peers[0].IPv4s[0] = "changed"
		}
		if p.networks.Load() != 1 || p.scans.Load() != 1 {
			t.Fatal("duplicate view")
		}
		p.mu.Lock()
		p.peers = nil
		p.mu.Unlock()
		h.Notify()
		for range 2 {
			ev := <-events
			if ev.Kind != "snapshot" || ev.Peers == nil || len(ev.Peers) != 0 {
				t.Fatal("missing explicit empty snapshot")
			}
		}
		if p.scans.Load() != 2 || p.networks.Load() != 2 {
			t.Fatal("duplicate notify work")
		}
	})
}

// TestPathPartition checks that filters and metadata cannot borrow another path's service.
func TestPathPartition(t *testing.T) {
	p := &projectionProvider{fakeProvider: newFakeProvider()}
	p.peers = []PeerSnapshot{{Paths: []bridge.PeerPath{
		{NetworkID: "a", PublicNetID: "one", IPv4: "192.0.2.1"},
		{NetworkID: "b", PublicNetID: "two", IPv4: "192.0.2.2", Services: []bridge.ServiceRegistration{
			{Service: "echo", Port: 8000, Meta: map[string]string{"k": "v"}, Protos: []string{"tcp"}},
		}},
	}}}
	h := New(p, localipc.Permissions{}, t.Logf)
	q := bridge.ResolveQuery{PublicNetID: "one", Service: "echo"}
	for range 2 {
		if got, err := h.Resolve(t.Context(), bridge.Caller{}, q); err != nil || len(got) != 0 {
			t.Fatal("cross-path match")
		}
	}
	if p.refreshCall != 1 || len(p.targets) != 0 || p.scans.Load() != 3 {
		t.Fatal("implicit refresh budget")
	}
	q.PublicNetID = "two"
	q.Refresh = true
	got, err := h.Resolve(t.Context(), bridge.Caller{}, q)
	if err != nil || len(got) != 1 || len(got[0].Paths) != 1 || len(got[0].IPv4s) != 1 || got[0].IPv4s[0] != "192.0.2.2" || len(p.targets) != 1 || p.targets[0] != q {
		t.Fatal("target projection")
	}
	peers, _ := h.Peers(t.Context(), bridge.Caller{})
	d := watchDigest(bridge.Status{}, peers)
	path := &peers[0].Paths[1]
	path.RTTMs++
	if watchDigest(bridge.Status{}, peers) != d {
		t.Fatal("RTT changed topology")
	}
	path.Services[0].Port++
	if watchDigest(bridge.Status{}, peers) == d {
		t.Fatal("missed port")
	}
	path.Services[0].Meta["k"] = "other"
	path.Services[0].Protos[0] = "udp"
	if s := p.peers[0].Paths[1].Services[0]; s.Meta["k"] != "v" || s.Protos[0] != "tcp" || s.Port != 8000 {
		t.Fatal("provider mutated")
	}
}

// TestResolveMissJoinsExplicit checks that a concurrent miss cannot start a second sweep.
func TestResolveMissJoinsExplicit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFakeProvider()
		gate := make(chan struct{})
		p.refreshFn = func(context.Context, bool) { <-gate }
		h := New(p, localipc.Permissions{}, t.Logf)
		done := make(chan error, 2)
		for _, force := range []bool{true, false} {
			go func() {
				_, err := h.Resolve(t.Context(), bridge.Caller{}, bridge.ResolveQuery{Service: "echo", Refresh: force})
				done <- err
			}()
			synctest.Wait()
		}
		if len(done) != 0 || p.refreshCall != 1 {
			t.Error("overlapping sweeps")
		}
		close(gate)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})
}
