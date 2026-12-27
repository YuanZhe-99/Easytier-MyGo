//go:build linux

package phonehost

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// newPowerFixture uses the real control socket on Linux. Android's shell test
// directory disallows socket files, so the same handler runs in memory there.
func newPowerFixture(t *testing.T) (*host, *phoneFixture) {
	t.Helper()
	if runtime.GOOS != "android" {
		return newPhoneFixture(t)
	}
	h, f := newPhoneState(t)
	h.do = func(ctx context.Context, req localapi.Request) (*localapi.Response, error) {
		resp := f.Handle(ctx, req, localapi.AccessWrite)
		if !resp.OK {
			return &resp, &localapi.RequestError{Code: resp.Code, Message: resp.Error}
		}
		return &resp, nil
	}
	return h, f
}

// TestTrustedHubEntry exercises startup without a VPN and revocation during a handoff.
func TestTrustedHubEntry(t *testing.T) {
	for _, event := range []string{"mode", "revoke", "start"} {
		t.Run(event, func(t *testing.T) {
			h, f := newPowerFixture(t)
			f.permission = false
			h.appBridgeEnabled.Store(true)
			h.userspaceHub.Store(event == "mode")
			if !h.savePolicy(Policy{TrustedWiFi: []string{"Lab"}}) {
				t.Fatal("save policy")
			}
			h.handleEvent(androidvpn.Event{Kind: event, Detail: "system"})
			if len(f.granted) != 0 || f.profiles[0].Run || !slices.Equal(h.loadPolicy().Paused, []string{"one"}) {
				t.Fatalf("engine granted on router Wi-Fi: grants %v, changes %v", f.granted, f.changes)
			}
			f.link.SSID = "Elsewhere"
			h.handleEvent(androidvpn.Event{Kind: "settled"})
			if !f.profiles[0].Run || len(h.loadPolicy().Paused) != 0 {
				t.Fatal("never restored on departure")
			}
		})
	}
}

// TestTrafficWakePolicy checks queued DNS and packet requests against the current policy.
func TestTrafficWakePolicy(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		policy                  Policy
		offline, stale, allowed bool
	}{
		{name: "allowed", allowed: true},
		{name: "trusted", policy: Policy{TrustedWiFi: []string{"Lab"}}},
		{name: "offline", offline: true},
		{name: "earlier link", stale: true},
		{name: "manual stop", policy: Policy{StopPending: true}},
		{name: "hold", policy: Policy{Slept: []string{"one"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := newPowerFixture(t)
			h.ready.Store(true)
			addIdleRoute(h, "one")
			h.mux.Sleep("one")
			f.profiles[0].State = localapi.StateStandby
			if !h.savePolicy(tc.policy) {
				t.Fatal("save policy")
			}
			if tc.offline {
				f.link = androidvpn.Underlying{}
			}
			req := wakeReq{id: "one", reason: "dns", epoch: h.wakeEpoch.Load()}
			if tc.stale {
				h.event(androidvpn.Event{Kind: "network"})
				h.handleEvent(androidvpn.Event{Kind: "settled"})
			}
			h.wakeForTraffic(req)
			stats := h.powerStats()
			if slices.Contains(f.changes, localapi.RequestWake) != tc.allowed || (stats.DNSWakes == 1) != tc.allowed || stats.BlockedWakes+stats.DNSWakes != 1 {
				t.Fatalf("wake requests %v, counters %+v", f.changes, stats)
			}
		})
	}
}

// powerProvider exposes two networks to authenticated scoped bridge callers.
type powerProvider struct{ noopBridgeProvider }

// Networks supplies the two profiles whose wake demand is tested independently.
func (powerProvider) Networks() []appbridge.NetworkSnapshot {
	return []appbridge.NetworkSnapshot{{ID: "one"}, {ID: "two"}}
}

// TestIndependentAppWake checks scoped demand, user exclusions, active transfers and client death.
func TestIndependentAppWake(t *testing.T) {
	h, f := newPowerFixture(t)
	hub := appbridge.New(powerProvider{}, localipc.Permissions{}, t.Logf)
	h.setBridgeHub(hub)
	caller := bridge.Caller{AppID: "fixture", TrustedAndroid: true}
	service := bridge.ServiceRegistration{AppID: caller.AppID, Service: "test", Port: 4000}
	lease := bridge.LeaseRequest{AppID: caller.AppID}
	f.profiles = []localapi.NetworkStatus{{ID: "one", Run: true, State: localapi.StateStandby}, {ID: "two", Run: true, State: localapi.StateStandby}}
	addIdleRoute(h, "one")
	addIdleRoute(h, "two")
	now := time.Now()
	check := func(one, two localapi.State) {
		t.Helper()
		now = now.Add(10 * time.Minute)
		h.reconcileIdle(now)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.profiles[0].State != one || f.profiles[1].State != two {
			t.Fatalf("got %s/%s, want %s/%s", f.profiles[0].State, f.profiles[1].State, one, two)
		}
	}
	const awake, asleep = localapi.StateConnected, localapi.StateStandby
	if err := hub.RegisterServiceForNetwork(t.Context(), caller, "service", service, "one"); err != nil {
		t.Fatal(err)
	}
	check(awake, asleep)
	if !h.savePolicy(Policy{NoPassiveInbound: []string{"one"}}) {
		t.Fatal("save policy")
	}
	check(asleep, asleep)
	if err := hub.AcquireLeaseForNetwork(t.Context(), caller, "lease", lease, "two"); err != nil {
		t.Fatal(err)
	}
	check(asleep, awake)
	hub.OnDisconnect("lease")
	check(asleep, asleep)
	if err := hub.RegisterService(t.Context(), caller, "legacy", service); err != nil {
		t.Fatal(err)
	}
	check(asleep, awake)
	if err := hub.AcquireLeaseForNetwork(t.Context(), caller, "transfer", lease, "one"); err != nil {
		t.Fatal(err)
	}
	check(awake, awake)
	hub.OnDisconnect("transfer")
	hub.OnDisconnect("legacy")
	hub.OnDisconnect("service")
	check(asleep, asleep)
	if stats := h.powerStats(); stats.IdleSleeps != 4 || stats.BridgeWakes != 4 {
		t.Fatalf("wrong transitions %+v", stats)
	}
}

// TestPendingLinkDefersBoot waits for the settled policy before opening any engine.
func TestPendingLinkDefersBoot(t *testing.T) {
	h, f := newPowerFixture(t)
	h.userspaceHub.Store(true)
	if !h.savePolicy(Policy{TrustedWiFi: []string{"Lab"}}) {
		t.Fatal("setup")
	}
	f.link.SSID = ""
	h.event(androidvpn.Event{Kind: "network"})
	h.handleEvent(androidvpn.Event{Kind: "mode"})
	f.link.SSID = "Lab"
	h.handleEvent(androidvpn.Event{Kind: "settled", Detail: "1"})
	if len(f.granted) != 0 || f.profiles[0].Run {
		t.Fatal("started before the trusted link settled")
	}
}

// TestUnchangedPhonePolicy avoids notifications and disk replacement for an identical edit.
func TestUnchangedPhonePolicy(t *testing.T) {
	h, f := newPowerFixture(t)
	p := Policy{NoPassiveInbound: []string{"one"}}
	if !h.savePolicy(p) || !h.setPolicy(p) {
		t.Fatal("could not save policy")
	}
	if len(f.notifications) > 0 || len(h.eventKick) > 0 || len(h.kick) > 0 {
		t.Fatal("unchanged policy triggered background work")
	}
}

// TestLinkProbeCoalescing skips old callbacks, disconnected links and router holds.
func TestLinkProbeCoalescing(t *testing.T) {
	h, f := newPowerFixture(t)
	h.ready.Store(true)
	count := 0
	h.linkChanged = func() { count++ }
	h.event(androidvpn.Event{Kind: "network"})
	h.event(androidvpn.Event{Kind: "network"})
	h.handleEvent(androidvpn.Event{Kind: "settled", Detail: "1"})
	if count != 0 {
		t.Fatal("old link was probed")
	}
	h.handleEvent(androidvpn.Event{Kind: "settled", Detail: "2"})
	if count != 1 {
		t.Fatalf("probe count %d", count)
	}
	f.link = androidvpn.Underlying{}
	h.handleEvent(androidvpn.Event{Kind: "settled"})
	f.link = androidvpn.Underlying{Connected: true, WiFi: true, SSID: "Lab"}
	if !h.savePolicy(Policy{TrustedWiFi: []string{"Lab"}}) {
		t.Fatal("save policy")
	}
	h.handleEvent(androidvpn.Event{Kind: "settled"})
	if count != 1 || h.powerStats().LinkRefreshes != 1 {
		t.Fatal("unnecessary link probes")
	}
}
