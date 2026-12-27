//go:build !android

package daemon

import (
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// recordingBridge stands in for a helper-owned OS device during transactional settings tests.
type recordingBridge struct {
	closed     bool
	failRoutes bool
	routes     []netip.Prefix
}

// Name returns the fixture's device name.
func (*recordingBridge) Name() string { return "test-fusion" }

// SyncRoutes simulates installation or refusal of system routes.
func (b *recordingBridge) SyncRoutes(p []netip.Prefix) error {
	if b.closed || b.failRoutes {
		return errors.New("route unavailable")
	}
	b.routes = slices.Clone(p)
	return nil
}

// Close records withdrawal of the device and its routes.
func (b *recordingBridge) Close() error { b.closed = true; b.routes = nil; return nil }

// TestFusionAdapterRollback checks activation, conflict avoidance, failure rollback and independent teardown.
func TestFusionAdapterRollback(t *testing.T) {
	d := storeDaemon(t)
	d.ctx = t.Context()
	d.opts.Host = localapi.HostHelper
	d.opts.Privileged = true
	d.workers = map[string]*workerEntry{}
	var devices []*recordingBridge
	refuse := false
	d.fusion.hooks.openBridge = func(_ *netmux.Mux, a localapi.FusionAdapter) (fusionBridge, error) {
		if len(devices) > 0 && !devices[len(devices)-1].closed {
			t.Fatal("two simultaneous Fusion adapters")
		}
		dev := &recordingBridge{failRoutes: refuse && a.Backend == "sing-tun"}
		devices = append(devices, dev)
		return dev, nil
	}
	t.Cleanup(d.stopFusion)
	apply := func(s localapi.Settings, want bool) {
		t.Helper()
		r := d.Handle(t.Context(), localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, localapi.AccessWrite)
		if r.OK != want {
			t.Fatalf("apply %+v: %+v", s, r.Error)
		}
	}
	s := localapi.Settings{NetworkMode: localapi.ModeFusion}
	apply(s, true)
	initial := d.fusionStatus()
	if initial.Backend != "native" || initial.Stack != "gvisor" || initial.IPv4 == "" {
		t.Fatal(initial)
	}
	s.FusionAdapter = localapi.FusionAdapter{Backend: "native", Stack: "gvisor"}
	apply(s, true)
	if len(devices) != 1 {
		t.Fatal("saving unchanged defaults interrupted the adapter")
	}
	peer := netip.MustParsePrefix(initial.IPv4)
	d.fusion.mux.UpsertBackend(netmux.BackendSpec{ID: "et", Peers: []netip.Addr{peer.Addr()}})
	d.lifecycle.Lock()
	err := d.replaceAdapter(s.FusionAdapter)
	d.lifecycle.Unlock()
	if err != nil || len(devices) != 2 || d.fusionStatus().IPv4 == initial.IPv4 || !slices.Contains(devices[1].routes, peer) {
		t.Fatalf("peer collision: %v %+v", err, d.fusionStatus())
	}
	stable := d.fusionStatus().IPv4
	s.IPv4 = peer.Addr().String()
	s.IPv6 = "fd42::1"
	apply(s, false)
	if len(devices) != 2 || devices[1].closed {
		t.Fatal("invalid manual choice disturbed active adapter")
	}
	s.FusionAdapter = localapi.FusionAdapter{Backend: "sing-tun", Stack: "gvisor"}
	refuse = true
	apply(s, false)
	var saved localapi.Settings
	if ok, err := fsutil.ReadJSON(d.settingsPath(), &saved); !ok || err != nil || saved.Backend == "sing-tun" {
		t.Fatalf("rollback on disk %+v: %v", saved, err)
	}
	if got := d.fusionStatus(); len(devices) != 4 || !devices[2].closed || got.Backend != "native" || got.IPv4 != stable || got.Error != "" {
		t.Fatalf("rollback %+v, devices %d", got, len(devices))
	}
	refuse = false
	apply(s, true)
	if got := d.fusionStatus(); got.Backend != "sing-tun" || got.IPv4 != stable {
		t.Fatalf("switch: %+v", got)
	}
	s.NetworkMode = localapi.ModeIndependent
	apply(s, true)
	if !devices[len(devices)-1].closed || d.fusionStatus().Active {
		t.Fatal("Fusion device survived mode change")
	}
}
