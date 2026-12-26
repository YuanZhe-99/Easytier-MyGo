//go:build !android

package daemon

import (
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// TestFusionExitEvidence checks lifecycle precedence even if a snapshot still contains a peer.
func TestFusionExitEvidence(t *testing.T) {
	d := &Daemon{}
	ch := localapi.ExitChoice{Network: "a", Node: "192.0.2.1"}
	for _, tc := range []struct {
		state                    localapi.State
		lifecycle                health.Lifecycle
		running, online, unknown bool
	}{
		{localapi.StateUnknown, health.LifecycleRunning, true, false, true},
		{localapi.StateFailed, health.LifecycleRunning, true, false, false},
		{localapi.StateUnknown, health.LifecycleStopped, true, false, false},
		{localapi.StateStopped, health.LifecycleStopped, false, false, false},
		{localapi.StateStandby, health.LifecycleRunning, false, false, false},
		{localapi.StateConnected, health.LifecycleRunning, true, true, false},
	} {
		st := localapi.NetworkStatus{Run: true, State: tc.state, Lifecycle: tc.lifecycle}
		if st.State == localapi.StateUnknown {
			st.Cause = health.CauseCollector
		}
		detail := localapi.NetworkDetail{Status: st, Peers: []localapi.PeerInfo{{IPv4: ch.Node}}}
		in := d.fusionExitPeerState(ch, profiles.EngineEasyTier, detail)
		if in.running != tc.running || in.online != tc.online || in.unknown != tc.unknown {
			t.Fatalf("unexpected exit evidence for %s / %v", tc.state, tc.lifecycle)
		}
	}
}

// TestFusionExitUnknown checks publication deduplication, direct wakes and offline grace without a live TUN.
func TestFusionExitUnknown(t *testing.T) {
	now := time.Unix(1, 0)
	b := &fakeFusionExitBackend{tunIdx: 2, tunName: "test", tunIP: netmux.FusionIPv4,
		routes: []exitroute.OSRoute{{Prefix: netip.PrefixFrom(netip.IPv4Unspecified(), 0), IfIndex: 1, Gateway: netip.MustParseAddr("198.51.100.1")}}}
	ft := &fusionTUN{exitMgr: exitroute.NewManager(exitroute.ManagerConfig{Backend: b, Now: func() time.Time { return now }})}
	d := &Daemon{opts: Options{Logf: t.Logf}}
	f := &d.fusion
	f.tun = ft
	on := fusionExitInput{network: "a", node: "one", running: true, online: true, remotes: []string{"203.0.113.1"}}
	unknown := fusionExitInput{network: on.network, node: on.node, running: true, unknown: true}
	off := fusionExitInput{network: on.network, node: on.node, running: true}
	apply := func(in fusionExitInput) {
		t.Helper()
		d.exit.choice = localapi.ExitChoice{Network: in.network, Node: in.node}
		if !f.exitDue(in, now) {
			t.Fatal("missed exit change or deadline")
		}
		// The coalesced wake reads the latest publication after checkFusionExit.
		if f.exitDue(in, now) {
			t.Fatal("duplicate wake changed the exit deadline")
		}
		d.reconcileFusionExit(ft, f.exitInput)
	}
	check := func(routed bool) {
		t.Helper()
		routes, _ := b.ListIPv4Routes()
		if exitroute.Evaluate(routes, b.tunIdx).SystemRouted != routed || f.exitRouted != routed {
			t.Fatal("unexpected split defaults")
		}
	}
	apply(unknown)
	check(false)
	apply(on)
	check(true)
	before := len(b.routes)
	if before != 4 {
		t.Fatal("missing underlay bypass before observation loss")
	}
	apply(unknown)
	now = now.Add(time.Hour)
	d.reconcileFusionExit(ft, unknown)
	if f.exitDue(unknown, now) || !f.exitDeadline.IsZero() || len(b.routes) != before || f.exitNet != on.network || f.exitNode != on.node {
		t.Fatal("unknown sample changed the selected exit, bypasses or refresh schedule")
	}
	check(true)
	apply(on)
	apply(off)
	deadline := f.exitDeadline
	now = now.Add(time.Second)
	if f.exitDue(unknown, now) || f.exitDeadline != deadline {
		t.Fatal("unknown sample restarted offline grace")
	}
	check(true)
	now = deadline
	apply(unknown)
	check(false)
	for _, next := range []fusionExitInput{
		{network: on.network, node: "two", running: true, unknown: true},
		{network: "b", node: on.node, running: true, unknown: true},
		{network: on.network, node: on.node}, {},
	} {
		apply(on)
		apply(unknown)
		apply(next)
		check(false)
		if next.network != on.network || next.node != on.node {
			if _, due := d.scheduleFusionExit(nil, on); due {
				t.Fatal("late publication rescheduled the previous selection")
			}
			d.reconcileFusionExit(ft, on)
			d.recordFusionExit(on.network, on.node, true, false, "")
			check(false)
			if f.exitNet != next.network || f.exitNode != next.node {
				t.Fatal("late route result replaced the current choice")
			}
		}
	}
}
