//go:build linux

package phonehost

import (
	"context"
	"net"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// phoneFixture substitutes the OS and daemon at opposite ends of the real control socket.
type phoneFixture struct {
	androidvpn.VPN
	localapi.Handler
	mu                       sync.Mutex
	profiles                 []localapi.NetworkStatus
	deny                     localapi.RequestType
	permission, always, auto bool
	link                     androidvpn.Underlying
	onPrepare                func()
	granted                  []string
	changes                  []localapi.RequestType
	controller               *host
	notifications            []bool
}

// Prepared can deliver a later lifecycle event while an earlier start is pending.
func (f *phoneFixture) Prepared() bool {
	if fn := f.onPrepare; fn != nil {
		f.onPrepare = nil
		fn()
	}
	return f.permission
}

// AlwaysOn supplies the current VPN setting.
func (f *phoneFixture) AlwaysOn() androidvpn.AlwaysOn { return androidvpn.AlwaysOn{On: f.always} }

// Underlying supplies a controlled link without device dependencies.
func (f *phoneFixture) Underlying() androidvpn.Underlying { return f.link }

// SetAutoStart records whether a future boot should attempt restoration.
func (f *phoneFixture) SetAutoStart(on bool) { f.auto = on }

// SetStatusNotification records only changes issued by the policy editor.
func (f *phoneFixture) SetStatusNotification(show bool) {
	f.notifications = append(f.notifications, show)
}

// TestPolicyEditKeepsHostRecords checks edits from a stale view and refuses to overwrite a corrupt policy.
func TestPolicyEditKeepsHostRecords(t *testing.T) {
	h, f := newPhoneFixture(t)
	old := Policy{Paused: []string{"one"}, Slept: []string{"two"}, Resume: []string{"three"}, AwaitConsent: []string{"four"}, StopPending: true}
	if !h.savePolicy(old) {
		t.Fatal("setup")
	}
	h.setPolicy(Policy{HideStatusNotification: true, Resume: []string{"stale"}})
	old.HideStatusNotification = true
	if !reflect.DeepEqual(h.loadPolicy(), old) || !slices.Equal(f.notifications, []bool{false}) {
		t.Fatal("settings edit lost pending transitions")
	}
	if err := os.WriteFile(h.policyPath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	h.setPolicy(Policy{})
	if data, err := os.ReadFile(h.policyPath()); err != nil || string(data) != "{" || len(f.notifications) != 1 {
		t.Fatal("unreadable policy was applied or overwritten")
	}
}

// Stop ends the simulated foreground service.
func (f *phoneFixture) Stop() {}

// TestPolicyWriteFailure checks that a readable but unwritable policy cannot affect Android.
func TestPolicyWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission failure requires an unprivileged process")
	}
	h, f := newPhoneFixture(t)
	if err := os.WriteFile(h.policyPath(), []byte(`{"keep_awake":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.state, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(h.state, 0700)
	if !h.loadPolicy().KeepAwake {
		t.Fatal("setup: policy unreadable")
	}
	h.setPolicy(Policy{HideStatusNotification: true})
	if !h.loadPolicy().KeepAwake || len(f.notifications) > 0 || len(h.kick) != 0 || len(h.eventKick) != 0 {
		t.Fatal("failed save applied changes")
	}
}

// Handle mirrors durable intent and records which profiles the consent gate lets run.
func (f *phoneFixture) Handle(_ context.Context, req localapi.Request, _ localapi.Access) localapi.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny == req.Type {
		return localapi.Fail(localapi.CodeForbidden, "simulated write failure")
	}
	switch req.Type {
	case localapi.RequestNetworkChanged, localapi.RequestNodeIDChanged, localapi.RequestDisconnect, localapi.RequestRestore, localapi.RequestConnect, localapi.RequestSleep, localapi.RequestWake:
		f.changes = append(f.changes, req.Type)
	}
	for i := range f.profiles {
		p := &f.profiles[i]
		if req.Type == localapi.RequestVPNAccess && f.controller.ready.Load() && p.Run {
			f.granted = append(f.granted, p.ID)
		}
		if p.ID != req.Network {
			continue
		}
		switch req.Type {
		case localapi.RequestDisconnect:
			p.Run = false
		case localapi.RequestRestore, localapi.RequestConnect:
			p.Run = true
		case localapi.RequestSleep:
			p.State = localapi.StateStandby
		case localapi.RequestWake:
			p.State = localapi.StateConnected
		}
	}
	return localapi.Response{OK: true, Networks: slices.Clone(f.profiles)}
}

// newPhoneState supplies an isolated phone policy and daemon state for transport tests.
func newPhoneState(t *testing.T) (*host, *phoneFixture) {
	t.Helper()
	dir, err := os.MkdirTemp("", "phone-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &phoneFixture{permission: true, link: androidvpn.Underlying{Connected: true, WiFi: true, SSID: "Lab"}, profiles: []localapi.NetworkStatus{{ID: "one", Run: true}}}
	h := &host{state: dir, sock: controlSocket(dir), vpn: f, mux: netmux.New(netmux.Options{}), logf: t.Logf, kick: make(chan struct{}, 1), eventKick: make(chan struct{}, 1)}
	f.controller = h
	return h, f
}

// newPhoneFixture starts an isolated daemon endpoint and closes it before removing its files.
func newPhoneFixture(t *testing.T) (*host, *phoneFixture) {
	t.Helper()
	h, f := newPhoneState(t)
	h.do = localapi.NewClient(h.sock).Do
	ln, err := localapi.Listen(h.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- localapi.Serve(ctx, ln, f) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return h, f
}

// TestStopDuringPrepare verifies a delayed start cannot reopen a revoked permission gate.
func TestStopDuringPrepare(t *testing.T) {
	for _, reason := range []string{"revoke", "stop"} {
		h, f := newPhoneFixture(t)
		f.onPrepare = func() { h.event(androidvpn.Event{Kind: reason}) }
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
		f.mu.Lock()
		if len(f.granted) != 0 || h.ready.Load() {
			t.Errorf("%s superseded by earlier boot, enabled %v", reason, f.granted)
		}
		f.mu.Unlock()
	}
}

// TestRestoreAfterAccessFailure retries only after another policy or link event.
func TestRestoreAfterAccessFailure(t *testing.T) {
	for _, kind := range []localapi.RequestType{localapi.RequestVPNAccess, localapi.RequestRestore} {
		h, f := newPhoneFixture(t)
		h.suspend("revoke")
		f.mu.Lock()
		f.deny = kind
		f.mu.Unlock()
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "consent"})
		f.mu.Lock()
		if len(f.granted) != 0 {
			t.Errorf("%s: unauthorized start", kind)
		}
		f.deny = ""
		f.mu.Unlock()
		if kind == localapi.RequestRestore && h.loadPolicy().stopEmptyService(false, true, false) {
			t.Error("lost the link observer while restore was pending")
		}
		h.handleEvent(androidvpn.Event{Kind: "settled"})
		f.mu.Lock()
		if !h.ready.Load() || !f.profiles[0].Run || len(h.loadPolicy().AwaitConsent) != 0 {
			t.Errorf("%s: next link did not retry the failed restoration", kind)
		}
		f.mu.Unlock()
	}
}

// TestQueuedStopPrecedesRestore protects durable intent while an old start checks permission.
func TestQueuedStopPrecedesRestore(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.suspend("revoke")
	f.onPrepare = func() { h.event(androidvpn.Event{Kind: "stop"}) }
	h.startNetworks("consent")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].Run || len(h.loadPolicy().AwaitConsent) != 1 {
		t.Error("stale start changed the profile before the queued stop was handled")
	}
}

// TestManualRequest checks the real control socket after an interrupted user action.
func TestManualRequest(t *testing.T) {
	for _, kind := range []string{"disk", "corrupt", "pending", "stopped-during-prompt", "new-action", "stop-when-unwritable"} {
		t.Run(kind, func(t *testing.T) {
			h, f := newPhoneFixture(t)
			if !h.savePolicy(Policy{Resume: []string{"one", "two"}, StopPending: kind == "pending"}) {
				t.Fatal("setup")
			}
			manual := h.manualRequest()
			wantRun := kind == "new-action"
			req := localapi.Request{Type: localapi.RequestConnect, Network: "one"}
			f.profiles[0].Run = false
			switch kind {
			case "corrupt":
				if err := os.WriteFile(h.policyPath(), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "disk", "stop-when-unwritable":
				if os.Geteuid() == 0 {
					t.Skip("requires an unprivileged process")
				}
				if err := os.Chmod(h.state, 0500); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(h.state, 0700)
				if kind == "stop-when-unwritable" {
					req.Type = localapi.RequestDisconnect
					f.profiles[0].Run = true
				}
			case "stopped-during-prompt":
				h.event(androidvpn.Event{Kind: "stop"})
				h.eventMu.Lock()
				h.pendingStops--
				h.eventMu.Unlock()
				h.handleEvent(androidvpn.Event{Kind: "stop"})
			}
			err := manual(t.Context(), localapi.NewClient(h.sock), req)
			f.mu.Lock()
			defer f.mu.Unlock()
			if (err == nil) != wantRun || f.profiles[0].Run != wantRun {
				t.Errorf("run=%t, reported success=%t", f.profiles[0].Run, err == nil)
			}
			if kind != "corrupt" {
				p := h.loadPolicy()
				if !slices.Contains(p.Resume, "two") || slices.Contains(p.Resume, "one") == wantRun {
					t.Error("unexpected pending intent")
				}
			}
		})
	}
}

// TestMasterStopHeld proves the stop shared by the UI and notification covers unlisted holds.
func TestMasterStopHeld(t *testing.T) {
	h, f := newPhoneFixture(t)
	if !h.savePolicy(Policy{AwaitConsent: []string{"two"}, Paused: []string{"three"}, Slept: []string{"four"}}) {
		t.Fatal("setup")
	}
	h.handleEvent(androidvpn.Event{Kind: "stop"})
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "package-replaced"})
	p := h.loadPolicy()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].Run || f.auto || len(p.resumeAfter("system", true)) != 0 || len(p.Paused)+len(p.Slept) != 0 || len(p.resumeAfter("tile", true)) != 4 {
		t.Fatal("manual stop left a network eligible for automatic recovery")
	}
}

// TestPendingManualStop covers interruption between recording Disconnect and clearing a profile.
func TestPendingManualStop(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.deny, f.always = localapi.RequestDisconnect, true
	h.suspend("stop")
	if h.ready.Load() || f.auto {
		t.Error("unfinished stop re-enabled access")
	}
	f.mu.Lock()
	f.deny = ""
	f.mu.Unlock()
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].Run || len(f.granted) > 0 {
		t.Errorf("automatic start overrode manual stop: %v", f.granted)
	}
}

// TestPolicyUnavailableAtBoot checks that a broken policy file never grants unrestricted access.
func TestPolicyUnavailableAtBoot(t *testing.T) {
	h, f := newPhoneFixture(t)
	if err := os.WriteFile(h.policyPath(), []byte(`{"trusted_wifi":[`), 0600); err != nil {
		t.Fatal(err)
	}
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if h.ready.Load() || len(f.granted) > 0 {
		t.Errorf("ran without trusted Wi-Fi policy: %v", f.granted)
	}
}

// TestHoldDisconnectDenied checks that failing a policy stop cannot start the held network.
func TestHoldDisconnectDenied(t *testing.T) {
	h, f := newPhoneFixture(t)
	if !h.savePolicy(Policy{TrustedWiFi: []string{"Lab"}}) {
		t.Fatal("policy setup")
	}
	f.deny = localapi.RequestDisconnect
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if h.ready.Load() || len(f.granted) > 0 {
		t.Errorf("ran on trusted Wi-Fi: %v", f.granted)
	}
	if !slices.Equal(h.loadPolicy().Paused, []string{"one"}) {
		t.Error("lost pending intent")
	}
}

// TestHoldKeepsObserver protects the link callback while a service waits without routes.
func TestHoldKeepsObserver(t *testing.T) {
	for _, p := range []Policy{{Paused: []string{"one"}}, {Slept: []string{"one"}}} {
		if p.stopEmptyService(false, true, false) {
			t.Errorf("stopped observer for %+v", p)
		}
	}
	if !(Policy{Resume: []string{"one"}}).stopEmptyService(false, true, false) {
		t.Error("manual stop kept observer alive")
	}
}

// TestStopBeforeList preserves Disconnect when the first daemon read fails.
func TestStopBeforeList(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.deny = localapi.RequestNetworks
	h.suspend("stop")
	f.mu.Lock()
	f.deny = ""
	f.mu.Unlock()
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "package-replaced"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].Run || len(f.granted) != 0 {
		t.Error("replacement forgot the manual stop")
	}
}

// TestRevokeAfterFailedStop makes manual intent win even across two interrupted operations.
func TestRevokeAfterFailedStop(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.deny = localapi.RequestDisconnect
	h.suspend("stop")
	f.mu.Lock()
	f.deny = ""
	f.mu.Unlock()
	h.suspend("revoke")
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "consent"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles[0].Run || len(f.granted) != 0 {
		t.Error("renewed consent overrode Disconnect")
	}
}

// TestBootWithoutSnapshot protects workers when the link policy cannot inspect a profile.
func TestBootWithoutSnapshot(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.deny = localapi.RequestNetworks
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	if h.ready.Load() {
		t.Error("opened access without a profile snapshot")
	}
	f.mu.Lock()
	f.deny = ""
	f.mu.Unlock()
	h.handleEvent(androidvpn.Event{Kind: "settled"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if !h.ready.Load() || !slices.Equal(f.granted, []string{"one"}) {
		t.Errorf("missing single successful recovery: %v", f.granted)
	}
}

// TestSettledLinkPolicy exercises the Android host's requests over the control socket
// as a Wi-Fi-only profile loses its link, switches to mobile data and returns.
func TestSettledLinkPolicy(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.profiles = append(f.profiles,
		localapi.NetworkStatus{ID: "sleeping", Run: true, State: localapi.StateStandby},
		localapi.NetworkStatus{ID: "off"})
	if !h.savePolicy(Policy{WiFiOnly: []string{"one"}}) {
		t.Fatal("policy setup")
	}
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	settle := func(link androidvpn.Underlying, run bool, want ...localapi.RequestType) {
		t.Helper()
		f.link = link
		h.handleEvent(androidvpn.Event{Kind: "settled"})
		f.mu.Lock()
		defer f.mu.Unlock()
		if !slices.Equal(f.changes, want) || f.profiles[0].Run != run || f.profiles[1].State != localapi.StateStandby || f.profiles[2].Run {
			t.Fatalf("link %+v: actions %v, want %v, profiles %+v", link, f.changes, want, f.profiles)
		}
		f.changes = nil
	}
	wifi := f.link
	settle(androidvpn.Underlying{}, true)
	settle(androidvpn.Underlying{Connected: true}, false, localapi.RequestDisconnect, localapi.RequestNetworkChanged)
	settle(androidvpn.Underlying{}, false)
	settle(wifi, true, localapi.RequestRestore, localapi.RequestNetworkChanged)
	f.permission = false
	settle(wifi, false, localapi.RequestDisconnect, localapi.RequestDisconnect)
	f.permission = true
	settle(wifi, false)
}

// TestHoldRoundTrip checks loss, return and manual stops during a trusted Wi-Fi pause.
func TestHoldRoundTrip(t *testing.T) {
	for _, always := range []bool{false, true} {
		h, f := newPhoneFixture(t)
		f.always = always
		if !h.savePolicy(Policy{TrustedWiFi: []string{"Lab"}}) {
			t.Fatal("policy setup")
		}
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
		f.link = androidvpn.Underlying{}
		h.handleEvent(androidvpn.Event{Kind: "settled"})
		f.mu.Lock()
		if p := f.profiles[0]; p.Run && p.State != localapi.StateStandby {
			t.Error("woke during loss")
		}
		f.mu.Unlock()
		f.link = androidvpn.Underlying{Connected: true, WiFi: true, SSID: "Elsewhere"}
		h.handleEvent(androidvpn.Event{Kind: "settled"})
		f.mu.Lock()
		if p := f.profiles[0]; !p.Run || p.State == localapi.StateStandby {
			t.Error("failed to return after hold")
		}
		f.mu.Unlock()
		h.suspend("stop")
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
		f.mu.Lock()
		if f.profiles[0].Run {
			t.Error("manual stop overridden")
		}
		f.mu.Unlock()
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "tile"})
		f.mu.Lock()
		if !f.profiles[0].Run {
			t.Error("tile could not explicitly resume")
		}
		f.mu.Unlock()
	}
}

// TestAndroidDualDataplaneUserspaceFallbackAndToggle verifies Mode B
// (android_userspace):
//  1. When AppBridge is enabled and another VPN revokes VpnService, networks stay
//     connected without disconnecting, UserspaceStack becomes Mux's sole ingress,
//     dataplane reports DataplaneAndroidUserspace with revokedFallback=true, and
//     granting consent restores Mode A.
//  2. Enabling Settings.AndroidUserspaceHub switches cleanly to Mode B without
//     requiring VpnService consent or tun0.
func TestAndroidDualDataplaneUserspaceFallbackAndToggle(t *testing.T) {
	h, f := newPhoneFixture(t)
	us, err := netmux.NewUserspaceStack(t.Logf)
	if err != nil {
		t.Fatalf("NewUserspaceStack: %v", err)
	}
	t.Cleanup(func() { _ = us.Close() })
	h.userspace = us
	h.appBridgeEnabled.Store(true)

	// Start in Mode A (VPN prepared).
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "boot"})
	if !h.ready.Load() || h.effectiveUserspaceMode() {
		t.Fatalf("expected Mode A ready, got ready=%v userspace=%v", h.ready.Load(), h.effectiveUserspaceMode())
	}

	// Third-party VPN (e.g. Clash) revokes VpnService -> automatic fallback to Mode B!
	f.permission = false
	h.handleEvent(androidvpn.Event{Kind: "revoke", Detail: "revoked"})
	if !h.ready.Load() || !h.effectiveUserspaceMode() {
		t.Fatalf("expected Mode B fallback after revoke, got ready=%v userspace=%v", h.ready.Load(), h.effectiveUserspaceMode())
	}
	f.mu.Lock()
	stillRunning := f.profiles[0].Run
	f.mu.Unlock()
	if !stillRunning {
		t.Fatal("onRevoke disconnected profiles instead of keeping them alive in android_userspace mode")
	}
	dp, fallback := h.dataplane()
	if dp != localapi.DataplaneAndroidUserspace || !fallback {
		t.Fatalf("dataplane = (%q, %v), want (android_userspace, true)", dp, fallback)
	}
	if h.callerRouted("com.yuanzhe.kyokai") {
		t.Fatal("CallerRouted must be false in android_userspace mode")
	}
	if h.mux.HasIngress() {
		t.Fatal("Mode B must not mount UserspaceStack on OS ingress (would close on Mode A switch)")
	}
	if h.mux.LocalStack() != us {
		t.Fatal("expected UserspaceStack mounted persistently on Mux.LocalStack in Mode B")
	}

	// Re-granting VPN consent returns cleanly to Mode A without closing UserspaceStack.
	f.permission = true
	h.handleEvent(androidvpn.Event{Kind: "start", Detail: "consent"})
	if h.effectiveUserspaceMode() {
		t.Fatal("consent did not leave automatic revoked fallback")
	}

	// Explicit AndroidUserspaceHub=true -> Mode B -> Mode A -> Mode B keeps UserspaceStack alive.
	h.onAssistantSettings(true, true)
	h.handleEvent(androidvpn.Event{Kind: "mode"})
	dp, fallback = h.dataplane()
	if dp != localapi.DataplaneAndroidUserspace || fallback {
		t.Fatalf("explicit userspace hub dataplane = (%q, %v), want (android_userspace, false)", dp, fallback)
	}
	h.onAssistantSettings(true, false)
	h.handleEvent(androidvpn.Event{Kind: "mode"})
	if h.effectiveUserspaceMode() || h.mux.LocalStack() != us {
		t.Fatalf("returning to Mode A lost LocalStack: userspace=%v stack=%v", h.effectiveUserspaceMode(), h.mux.LocalStack() == us)
	}
	if pc, err := us.OpenUDP(false); err != nil {
		t.Fatalf("UserspaceStack was closed during Mode B -> Mode A transition: %v", err)
	} else {
		_ = pc.Close()
	}
}

type noopBridgeProvider struct{}

func (noopBridgeProvider) RuntimeState() appbridge.RuntimeState {
	return appbridge.RuntimeState{Enabled: true, Dataplane: localapi.DataplaneAndroidVPN}
}
func (noopBridgeProvider) Networks() []appbridge.NetworkSnapshot                      { return nil }
func (noopBridgeProvider) Peers() []appbridge.PeerSnapshot                            { return nil }
func (noopBridgeProvider) CallerRouted(bridge.Caller) bool                            { return true }
func (noopBridgeProvider) ServeSOCKS5(context.Context, bridge.Caller, net.Conn) error { return nil }
func (noopBridgeProvider) BindInboundTCP(uint16, func(net.Conn, netip.AddrPort)) error {
	return nil
}
func (noopBridgeProvider) OnStateChanged() {}

// TestStandbyLeaseWakesSleepingNetworksAndPreventsSleep verifies that
// acquiring a bridge standby lease immediately wakes networks already in
// StateStandby and blocks idle sleep until the lease is released.
func TestStandbyLeaseWakesSleepingNetworksAndPreventsSleep(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.idleKick = make(chan struct{}, 1)
	f.profiles = []localapi.NetworkStatus{
		{ID: "sleeping", Run: true, State: localapi.StateStandby},
		{ID: "active", Run: true, State: localapi.StateConnected, StartedAt: time.Now().Add(-10 * time.Minute)},
	}
	h.mux.UpsertBackend(netmux.BackendSpec{
		ID:     "active",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
	})

	hub := appbridge.New(noopBridgeProvider{}, localipc.Permissions{}, t.Logf)
	h.setBridgeHub(hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go hub.ServeConn(ctx, c2, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.androfuse", TrustedAndroid: true})
		return c1, nil
	})
	leaseSess, err := cli.AcquireLease(ctx, bridge.LeaseRequest{
		AppID:  "com.yuanzhe.androfuse",
		Reason: "inbound-ready",
	})
	if err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	// With active lease: sleeping network wakes immediately and idle active network stays awake.
	h.reconcileIdle(time.Now())
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateConnected {
		t.Fatalf("standby network did not wake on active lease: %+v", f.profiles[0])
	}
	if f.profiles[1].State != localapi.StateConnected {
		t.Fatalf("active network slept while lease was held: %+v", f.profiles[1])
	}
	f.profiles[0].State = localapi.StateStandby
	f.deny = localapi.RequestWake
	f.mu.Unlock()

	// A negative daemon response must leave the network asleep until the retry.
	now := time.Now()
	due := h.reconcileIdle(now)
	if due.Before(now.Add(time.Second)) {
		t.Fatal("missing wake cooldown")
	}
	f.mu.Lock()
	f.deny = ""
	f.mu.Unlock()
	if next := h.reconcileIdle(now.Add(time.Millisecond)); !next.Equal(due) {
		t.Fatal("event bypassed wake cooldown")
	}
	if next := h.reconcileIdle(due); !next.IsZero() {
		t.Fatal("successful wake left a retry armed")
	}
	f.mu.Lock()
	woke := f.profiles[0].State == localapi.StateConnected
	f.mu.Unlock()
	if !woke {
		t.Fatal("wake did not recover while lease was held")
	}

	// Releasing lease allows the idle active network to sleep normally on the next pass.
	_ = leaseSess.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && hub.HasActiveLeases() {
		time.Sleep(10 * time.Millisecond)
	}
	h.reconcileIdle(time.Now().Add(10 * time.Minute))
	f.mu.Lock()
	if f.profiles[1].State != localapi.StateStandby {
		t.Fatalf("idle network did not sleep after lease released: %+v", f.profiles[1])
	}
	f.mu.Unlock()
}

// TestNodeIDConvergenceEventHotUpdatesHost verifies that receiving an
// androidvpn "nodeid" event updates host's live NodeID, fires onNodeIDUpdate,
// notifies appbridge watchers, and sends RequestNodeIDChanged to the daemon,
// while safely ignoring malformed or duplicate NodeIDs.
func TestNodeIDConvergenceEventHotUpdatesHost(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.seedNodeID("1111222233334444")

	var updated []string
	h.onNodeIDUpdate = func(nid nodeid.NodeID) {
		updated = append(updated, nid.Hex())
	}

	// Malformed or zero NodeIDs are ignored.
	h.handleEvent(androidvpn.Event{Kind: "nodeid", Detail: "not-hex"})
	h.handleEvent(androidvpn.Event{Kind: "nodeid", Detail: "0000000000000000"})
	if h.currentNodeID() != "1111222233334444" || len(updated) != 0 {
		t.Fatalf("invalid nodeid mutated state: cur=%q updated=%v", h.currentNodeID(), updated)
	}

	// Converged earlier NodeID hot-updates host and notifies daemon.
	h.handleEvent(androidvpn.Event{Kind: "nodeid", Detail: "0000 1111 2222 3333"})
	if h.currentNodeID() != "0000111122223333" {
		t.Fatalf("currentNodeID = %q, want 0000111122223333", h.currentNodeID())
	}
	if !slices.Equal(updated, []string{"0000111122223333"}) {
		t.Fatalf("onNodeIDUpdate = %v, want [0000111122223333]", updated)
	}
	f.mu.Lock()
	changes := slices.Clone(f.changes)
	f.mu.Unlock()
	if !slices.Contains(changes, localapi.RequestNodeIDChanged) {
		t.Fatalf("expected RequestNodeIDChanged sent to daemon, got %v", changes)
	}

	// Duplicate event is idempotent and does not re-notify.
	h.handleEvent(androidvpn.Event{Kind: "nodeid", Detail: "0000111122223333"})
	if len(updated) != 1 {
		t.Fatalf("duplicate nodeid fired redundant update: %v", updated)
	}
}

// TestInboundPowerTransitionsWiFiChargingCellular exercises the Android host's
// 3-tier power transitions under InboundPowerWiFiOrCharging, InboundPowerAlways,
// and InboundPowerSleep across Wi-Fi, cellular+unplugged, and charger plug-in.
func TestInboundPowerTransitionsWiFiChargingCellular(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.idleKick = make(chan struct{}, 1)
	now := time.Now()
	f.profiles = []localapi.NetworkStatus{
		{ID: "net1", Run: true, State: localapi.StateConnected, StartedAt: now.Add(-10 * time.Minute)},
	}
	h.mux.UpsertBackend(netmux.BackendSpec{
		ID:     "net1",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
	})

	hub := appbridge.New(noopBridgeProvider{}, localipc.Permissions{}, t.Logf)
	h.setBridgeHub(hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go hub.ServeConn(ctx, c2, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.androfuse", TrustedAndroid: true})
		return c1, nil
	})
	regSess, err := cli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.androfuse",
		AppName: "AndroFuse",
		Service: "androfuse",
		Port:    2222,
		Protos:  []string{"tcp"},
	})
	if err != nil {
		t.Fatalf("RegisterServiceSession: %v", err)
	}
	defer regSess.Close()

	// 1. Default policy (wifi_or_charging) on Wi-Fi, unplugged -> stays Tier-2 PassiveInbound (does NOT sleep).
	f.link = androidvpn.Underlying{Connected: true, WiFi: true, SSID: "Home"}
	h.handleEvent(androidvpn.Event{Kind: "power", Detail: "battery"})
	h.reconcileIdle(now)
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateConnected {
		t.Fatalf("default policy on Wi-Fi slept unexpectedly: %+v", f.profiles[0])
	}
	f.mu.Unlock()
	if got := h.powerTier(); got != localapi.PowerTierPassiveInbound {
		t.Fatalf("powerTier on Wi-Fi = %q, want %q", got, localapi.PowerTierPassiveInbound)
	}

	// 2. Move to cellular mobile data while unplugged -> sleeps into Tier-3 StateStandby once idle.
	f.link = androidvpn.Underlying{Connected: true, WiFi: false}
	h.reconcileIdle(now.Add(10 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateStandby {
		t.Fatalf("cellular unplugged did not sleep into Tier-3 standby: %+v", f.profiles[0])
	}
	f.mu.Unlock()
	if got := h.powerTier(); got != localapi.PowerTierStandby {
		t.Fatalf("powerTier on cellular unplugged = %q, want %q", got, localapi.PowerTierStandby)
	}

	// 3. Plug in charger while still on cellular -> wakes automatically back to Tier-2 PassiveInbound!
	h.handleEvent(androidvpn.Event{Kind: "power", Detail: "charging"})
	h.reconcileIdle(now.Add(11 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateConnected {
		t.Fatalf("plugging in charger did not wake standby network back to Tier-2: %+v", f.profiles[0])
	}
	f.mu.Unlock()
	if got := h.powerTier(); got != localapi.PowerTierPassiveInbound {
		t.Fatalf("powerTier while charging = %q, want %q", got, localapi.PowerTierPassiveInbound)
	}

	// 4. Unplug charger -> sleeps again -> reconnect Wi-Fi -> wakes automatically back to Tier-2!
	h.handleEvent(androidvpn.Event{Kind: "power", Detail: "battery"})
	h.reconcileIdle(now.Add(20 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateStandby {
		t.Fatalf("unplugging charger on cellular did not re-enter standby: %+v", f.profiles[0])
	}
	f.mu.Unlock()

	f.link = androidvpn.Underlying{Connected: true, WiFi: true, SSID: "Office"}
	h.reconcileIdle(now.Add(21 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateConnected {
		t.Fatalf("returning to Wi-Fi did not wake standby network back to Tier-2: %+v", f.profiles[0])
	}
	f.mu.Unlock()

	// 5. Switch to InboundPowerSleep -> sleeps even on Wi-Fi!
	if !h.savePolicy(Policy{InboundPower: InboundPowerSleep}) {
		t.Fatal("save sleep policy")
	}
	h.reconcileIdle(now.Add(30 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateStandby {
		t.Fatalf("InboundPowerSleep did not sleep on Wi-Fi: %+v", f.profiles[0])
	}
	f.mu.Unlock()

	// 6. Switch to InboundPowerAlways on cellular unplugged -> wakes and stays awake!
	f.link = androidvpn.Underlying{Connected: true, WiFi: false}
	if !h.savePolicy(Policy{InboundPower: InboundPowerAlways}) {
		t.Fatal("save always policy")
	}
	h.reconcileIdle(now.Add(31 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateConnected {
		t.Fatalf("InboundPowerAlways did not wake on cellular: %+v", f.profiles[0])
	}
	f.mu.Unlock()

	// 7. Trusted Wi-Fi dormant Slept network must NEVER be woken by PassiveInbound.
	f.mu.Lock()
	f.profiles[0].State = localapi.StateStandby
	f.mu.Unlock()
	f.link = androidvpn.Underlying{Connected: true, WiFi: true, SSID: "TrustedHome"}
	if !h.savePolicy(Policy{TrustedWiFi: []string{"TrustedHome"}, Slept: []string{"net1"}, InboundPower: InboundPowerAlways}) {
		t.Fatal("save trusted policy")
	}
	h.reconcileIdle(now.Add(32 * time.Minute))
	f.mu.Lock()
	if f.profiles[0].State != localapi.StateStandby {
		t.Fatalf("reconcileIdle erroneously woke Trusted Wi-Fi Slept network: %+v", f.profiles[0])
	}
	f.mu.Unlock()
}
