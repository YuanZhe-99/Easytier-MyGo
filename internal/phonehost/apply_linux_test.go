//go:build linux

package phonehost

import (
	"net/netip"
	"os"
	"syscall"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// fakeVPN records calls from one pass through the real VPN apply loop.
type fakeVPN struct {
	*phoneFixture
	establish     func(androidvpn.Config) (int, error)
	starts, stops int
	status        string
}

// Establish returns a descriptor supplied by the test.
func (v *fakeVPN) Establish(c androidvpn.Config) (int, error) { return v.establish(c) }

// StartService observes a foreground start before routes exist.
func (v *fakeVPN) StartService() error { v.starts++; return nil }

// UpdateStatus records changes that should not require a new tunnel.
func (v *fakeVPN) UpdateStatus(s string) { v.status = s }

// Stop records a foreground service shutdown.
func (v *fakeVPN) Stop() { v.stops++ }

// TestVPNAddressChange verifies that failed establishment preserves the old address and DNS selection.
func TestVPNAddressChange(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.ready.Store(true)
	h.mux.UpsertBackend(netmux.BackendSpec{ID: "one", SelfV4: netip.MustParseAddr("10.0.0.4")})
	h.mux.SetDNS("127.0.0.1:53", nil)
	defer h.mux.CloseVPN()
	var attempts, retries int
	var applied androidvpn.Config
	h.vpn = &fakeVPN{phoneFixture: f, establish: func(c androidvpn.Config) (int, error) {
		attempts++
		if attempts == 2 {
			return -1, syscall.EBUSY
		}
		pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_NONBLOCK, 0)
		if err != nil {
			return -1, err
		}
		t.Cleanup(func() { _ = syscall.Close(pair[1]) })
		applied = c
		return pair[0], nil
	}}
	var plan vpnPlan
	apply := func() { h.applyVPN(&plan, func() { retries++ }) }
	apply()
	old := h.mux.Addresses()
	f.link.Prefixes = []string{"100.100.100.15/24"}
	apply()
	if retries != 1 || !h.mux.HasVPN() || h.mux.Addresses() != old || netmux.SavedAddresses(h.state) != old {
		t.Fatal("failed replacement changed live VPN")
	}
	apply()
	a := h.mux.Addresses()
	if a.IPv4 == old.IPv4 || a.DNS == old.DNS || a.IPv6 != old.IPv6 || len(applied.Addresses) != 1 || applied.Addresses[0] != a.IPv4.String() || len(applied.DNS) != 1 || applied.DNS[0] != a.DNS.String() || netmux.SavedAddresses(h.state) != a {
		t.Fatalf("replacement mismatch %v %+v", a, applied)
	}
	f.link.Prefixes = nil
	apply()
	if attempts != 3 || h.mux.Addresses() != a {
		t.Fatal("reconnected a safe VPN unnecessarily")
	}
}

// TestVPNApplyHandshake checks that loss of daemon evidence cannot release a live service.
func TestVPNApplyHandshake(t *testing.T) {
	h, f := newPhoneFixture(t)
	v := &fakeVPN{phoneFixture: f}
	h.vpn = v
	f.profiles[0].Name = "Test"
	h.ready.Store(true)
	var plan vpnPlan
	retries := 0
	apply := func() { h.applyVPN(&plan, func() { retries++ }) }
	apply()
	if v.starts != 1 || !f.auto || v.status != "Test" || v.stops != 0 {
		t.Errorf("handshake starts %d stops %d auto %t status %q", v.starts, v.stops, f.auto, v.status)
	}
	f.mu.Lock()
	f.deny = localapi.RequestNetworks
	f.mu.Unlock()
	apply()
	if retries != 1 || v.stops != 0 || !f.auto {
		t.Error("lost service while daemon unavailable")
	}
	f.mu.Lock()
	f.deny = ""
	f.profiles[0].Run = false
	f.mu.Unlock()
	if !h.savePolicy(Policy{Paused: []string{"one"}}) {
		t.Fatal("policy setup")
	}
	apply()
	if v.stops != 0 || !f.auto || v.status != "" {
		t.Error("held profile lost observer")
	}
	if !h.savePolicy(Policy{Resume: []string{"one"}}) {
		t.Fatal("manual setup")
	}
	apply()
	if v.stops != 1 || f.auto {
		t.Error("manual disconnect did not release foreground")
	}
}

// TestVPNApplyPermissionCycle makes the returned fd obsolete before Establish returns.
func TestVPNApplyPermissionCycle(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.always = true
	h.ready.Store(true)
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pair[1])
	defer h.mux.CloseVPN()
	h.vpn = &fakeVPN{phoneFixture: f, establish: func(cfg androidvpn.Config) (int, error) {
		if len(cfg.Routes)+len(cfg.DNS) != 0 {
			t.Error("empty shell intercepted traffic")
		}
		h.suspend("revoke")
		h.handleEvent(androidvpn.Event{Kind: "start", Detail: "consent"})
		return pair[0], nil
	}}
	h.applyVPN(&vpnPlan{}, func() {})
	if !h.ready.Load() {
		t.Fatal("later authorization failed")
	}
	if h.mux.HasVPN() {
		t.Error("old permission's descriptor installed after revoke and reauthorization")
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(pair[0], &st); err != syscall.EBADF {
		t.Errorf("stale descriptor still open: %v", err)
	}
}

// TestVPNApplyAfterStop prevents a delayed snapshot from undoing the recorded manual stop.
func TestVPNApplyAfterStop(t *testing.T) {
	h, f := newPhoneFixture(t)
	f.deny = localapi.RequestDisconnect
	h.suspend("stop")
	h.applyVPN(&vpnPlan{}, func() {})
	if f.auto {
		t.Error("stale run flag replaced manual stop")
	}
}

// TestVPNAppScopeChange verifies that old app permissions cannot survive a committed policy edit.
func TestVPNAppScopeChange(t *testing.T) {
	for _, during := range []bool{true, false} {
		h, f := newPhoneFixture(t)
		f.always = true
		h.ready.Store(true)
		pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.Close(pair[1])
		defer h.mux.CloseVPN()
		edit := func() { h.setPolicy(Policy{Outside: []string{"app.example"}}) }
		h.vpn = &fakeVPN{phoneFixture: f, establish: func(cfg androidvpn.Config) (int, error) {
			if during {
				edit()
			}
			return pair[0], nil
		}}
		var plan vpnPlan
		h.applyVPN(&plan, func() {})
		if !during {
			h.setPolicy(Policy{HideStatusNotification: true})
			if !h.mux.HasVPN() {
				t.Fatal("notification edit dropped tunnel")
			}
			edit()
		}
		if h.mux.HasVPN() {
			t.Errorf("previous app scope still active, edit during establish=%t", during)
		}
	}
}

// TestVPNApplyBadPolicy refuses to establish with empty app lists on a read error.
func TestVPNApplyBadPolicy(t *testing.T) {
	h, f := newPhoneFixture(t)
	h.ready.Store(true)
	v := &fakeVPN{phoneFixture: f}
	h.vpn = v
	if err := os.WriteFile(h.policyPath(), []byte(`{"inside":[`), 0600); err != nil {
		t.Fatal(err)
	}
	h.applyVPN(&vpnPlan{}, func() {})
	if v.starts != 0 || f.auto {
		t.Error("service started with invalid policy")
	}
}
