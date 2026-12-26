//go:build linux

package phonehost

import (
	"context"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// addIdleRoute gives the fixture a retained packet wake route.
func addIdleRoute(h *host, id string) {
	h.mux.UpsertBackend(netmux.BackendSpec{ID: id, Routes: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}})
}

// TestIdleLoopTimeout exercises the real timer with a single initial kick.
func TestIdleLoopTimeout(t *testing.T) {
	for _, failed := range []localapi.RequestType{localapi.RequestNetworks, localapi.RequestSleep} {
		t.Run(string(failed), func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				h := &host{state: dir, vpn: &phoneFixture{}, mux: netmux.New(netmux.Options{}),
					idleKick: make(chan struct{}, 1), logf: t.Logf, doze: true}
				addIdleRoute(h, "one")
				var failedAt, sleptAt time.Time
				var attempts int
				do := func(ctx context.Context, req localapi.Request) (*localapi.Response, error) {
					if req.Type == failed && failedAt.IsZero() {
						<-ctx.Done()
						failedAt = time.Now()
						return nil, ctx.Err()
					}
					if req.Type == localapi.RequestSleep {
						attempts++
						sleptAt = time.Now()
					}
					return &localapi.Response{OK: true, Networks: []localapi.NetworkStatus{
						{ID: "one", Run: true, State: localapi.StateConnected},
					}}, nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go h.idleLoop(ctx, func(now time.Time) time.Time { return h.reconcileIdleWith(now, do) })
				h.pokeIdle()
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if failedAt.IsZero() || attempts != 1 || sleptAt.Sub(failedAt) != time.Second {
					t.Fatalf("successful sleeps %d, delay after timeout %v", attempts, sleptAt.Sub(failedAt))
				}
			})
		})
	}
}

// TestIdleRefusalCooldown checks daemon error responses and independent network deadlines.
func TestIdleRefusalCooldown(t *testing.T) {
	h, f := newPhoneFixture(t)
	addIdleRoute(h, "one")
	addIdleRoute(h, "two")
	now := time.Now().Add(10 * time.Minute)
	f.mu.Lock()
	f.profiles[0].State = localapi.StateConnected
	f.deny = localapi.RequestNetworks
	f.mu.Unlock()
	listDue := h.reconcileIdle(now)
	if listDue.Before(now.Add(time.Second)) {
		t.Fatal("list refusal disarmed timer")
	}
	f.mu.Lock()
	f.deny = localapi.RequestSleep
	f.mu.Unlock()
	if next := h.reconcileIdle(now.Add(time.Millisecond)); !next.Equal(listDue) {
		t.Fatal("early kick bypassed list cooldown")
	}
	sleepDue := h.reconcileIdle(listDue)
	if sleepDue.Before(listDue.Add(time.Second)) {
		t.Fatal("sleep refusal disarmed timer")
	}
	f.mu.Lock()
	f.deny = ""
	f.profiles = append(f.profiles, localapi.NetworkStatus{ID: "two", Run: true, State: localapi.StateConnected})
	f.mu.Unlock()
	if next := h.reconcileIdle(listDue.Add(time.Millisecond)); !next.Equal(sleepDue) {
		t.Fatal("unrelated network moved retry")
	}
	f.mu.Lock()
	first, second := f.profiles[0].State, f.profiles[1].State
	f.mu.Unlock()
	if first != localapi.StateConnected || second != localapi.StateStandby {
		t.Fatalf("during cooldown: %s, %s", first, second)
	}
	if next := h.reconcileIdle(sleepDue); !next.IsZero() {
		t.Fatal("successful retry did not disarm timer")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].State != localapi.StateStandby {
		t.Fatal("failed network never slept")
	}
}

// TestIdleRetryRechecksIntent guards against replaying a stale sleep after policy changes.
func TestIdleRetryRechecksIntent(t *testing.T) {
	for _, tc := range []struct {
		name               string
		keepAwake, stopped bool
		exit               *localapi.ExitNodeStatus
	}{
		{name: "keep awake", keepAwake: true},
		{name: "manual stop", stopped: true},
		{name: "active exit", exit: &localapi.ExitNodeStatus{State: localapi.ExitNodeActive}},
		{name: "serving exit", exit: &localapi.ExitNodeStatus{ActingAsExit: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := newPhoneFixture(t)
			h.revokedFallback.Store(true)
			h.appBridgeEnabled.Store(true)
			addIdleRoute(h, "one")
			f.mu.Lock()
			f.profiles[0].State = localapi.StateConnected
			f.deny = localapi.RequestSleep
			f.mu.Unlock()
			now := time.Now().Add(10 * time.Minute)
			due := h.reconcileIdle(now)
			if !due.After(now) {
				t.Fatal("missing retry in userspace mode")
			}
			if !h.savePolicy(Policy{KeepAwake: tc.keepAwake}) {
				t.Fatal("save policy")
			}
			f.mu.Lock()
			f.deny = ""
			f.profiles[0].Run = !tc.stopped
			f.profiles[0].ExitNode = tc.exit
			f.mu.Unlock()
			if !h.reconcileIdle(due).IsZero() {
				t.Fatal("obsolete retry still armed")
			}
			if plane, fallback := h.dataplane(); plane != localapi.DataplaneAndroidUserspace || !fallback {
				t.Fatal("idle reconciliation changed VPN coexistence")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.changes) != 0 {
				t.Fatal("replayed stale sleep")
			}
		})
	}
}

// TestIdleReadinessBackoff keeps packet wake available even during Doze.
func TestIdleReadinessBackoff(t *testing.T) {
	for _, tc := range []struct {
		name           string
		state          localapi.State
		initial, limit time.Duration
	}{
		{"no routes", localapi.StateConnected, time.Minute, 5 * time.Minute},
		{"connecting", localapi.StateConnecting, 15 * time.Second, time.Minute},
		{"waking", localapi.StateConnected, 5 * time.Second, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := newPhoneFixture(t)
			h.doze = true
			f.mu.Lock()
			f.profiles[0].State = tc.state
			f.mu.Unlock()
			if tc.name != "no routes" {
				addIdleRoute(h, "one")
			}
			if tc.name == "waking" {
				h.mux.Sleep("one")
				h.mux.AttachLink("one", nil)
			}
			now := time.Now().Add(time.Minute)
			for i := range 6 {
				next := h.reconcileIdle(now)
				if got := next.Sub(now); got != min(tc.initial<<i, tc.limit) {
					t.Fatalf("check %d after %v", i, got)
				}
				if !h.reconcileIdle(now.Add(time.Second)).Equal(next) {
					t.Fatal("unrelated kick moved readiness check")
				}
				now = next
			}
			// A replacement backend with usable routes must take effect before the fallback check.
			h.mux.RemoveBackend("one")
			addIdleRoute(h, "one")
			f.mu.Lock()
			f.profiles[0].State = localapi.StateConnected
			f.mu.Unlock()
			if !h.reconcileIdle(now.Add(-time.Second)).IsZero() {
				t.Fatal("ready network retained fallback timer")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.profiles[0].State != localapi.StateStandby || len(f.changes) != 1 {
				t.Fatal("expected one sleep after readiness")
			}
		})
	}
}
