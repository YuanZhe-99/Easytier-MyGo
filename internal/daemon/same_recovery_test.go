package daemon

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// TestSameRecoveryBudget checks that only explicit intent can reach silent peers.
func TestSameRecoveryBudget(t *testing.T) {
	now := time.Now()
	n := sameNet{id: "a", keyOK: true, tun: true}
	s := sameState{peers: map[samePeerKey]*samePeer{}}
	for i := 1; i <= 12; i++ {
		a := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
		n.peers = append(n.peers, localapi.PeerInfo{IPv4: a.String()})
		s.peers[samePeerKey{n.id, a}] = &samePeer{asked: now.Add(-time.Hour), askFails: len(unverifiedBackoffs) + 1}
	}
	plan := func(q bridge.ResolveQuery, force bool) []sameTask { return s.refreshTasks(now, []sameNet{n}, q, force) }
	id, err := nodeid.Parse("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	q := bridge.ResolveQuery{NodeID: id}
	if len(plan(q, false)) != 0 || len(plan(bridge.ResolveQuery{}, true)) != 0 {
		t.Fatal("unscoped retry bypassed silence")
	}
	q.Refresh = true
	first := plan(q, true)
	if got := len(first); got == 0 || got > refreshSweepConcurrency {
		t.Fatalf("unknown target dispatched %d", got)
	}
	// Dropping the queue before dispatch must leave the same batch available.
	retry := plan(q, true)
	if len(retry) != len(first) || retry[0].key != first[0].key || !s.admitScan(retry[0].scan, now) || s.admitScan(first[0].scan, now) {
		t.Fatal("scan charged before dispatch or admitted twice")
	}
	q.Service = "other"
	if len(plan(q, true)) != 0 {
		t.Fatal("filter variation bypassed scan cooldown")
	}
	now = now.Add(refreshMinAgeImplicit)
	if next := plan(q, true); len(next) == 0 || next[0].key == first[0].key {
		t.Fatal("scan failed to rotate")
	}
	q = bridge.ResolveQuery{Host: n.peers[0].IPv4, Refresh: true}
	tasks := plan(q, true)
	if len(tasks) != 1 || tasks[0].key.addr.String() != q.Host {
		t.Fatal("explicit address did not isolate one peer")
	}
	sp := tasks[0].owner
	sp.asked = now
	if len(plan(q, true)) != 0 || sp.dueAsk(now.Add(time.Hour)) {
		t.Fatal("manual retry reopened automatic budget")
	}
}

// TestSameMissScope checks that fresh candidates require intent and respect network scope.
func TestSameMissScope(t *testing.T) {
	now := time.Now()
	s := sameState{peers: map[samePeerKey]*samePeer{}}
	nets := []sameNet{
		{id: "a", publicID: "first", peers: []localapi.PeerInfo{{IPv4: "192.0.2.1"}}},
		{id: "b", publicID: "second", peers: []localapi.PeerInfo{{IPv4: "192.0.2.2"}}},
	}
	q := bridge.ResolveQuery{Service: "echo", PublicNetID: "second"}
	if len(s.refreshTasks(now, nets, q, false)) != 0 {
		t.Fatal("implicit miss scanned fresh peers")
	}
	q.Refresh = true
	tasks := s.refreshTasks(now, nets, q, true)
	if len(tasks) != 1 || tasks[0].key.network != "b" {
		t.Fatal("explicit fallback escaped requested network")
	}
	q.Host = "192.0.2.1"
	if len(s.refreshTasks(now, nets, q, true)) != 0 {
		t.Fatal("address miss contacted another peer")
	}
}

// TestSameCanceledAndReplacedAsk protects the next retry and the new path's proof.
func TestSameCanceledAndReplacedAsk(t *testing.T) {
	now := time.Now()
	k := samePeerKey{"a", netip.MustParseAddr("192.0.2.1")}
	d := &Daemon{same: sameState{peers: map[samePeerKey]*samePeer{}}}
	n := sameNet{id: k.network}
	p := localapi.PeerInfo{IPv4: k.addr.String()}
	sp := d.same.observePeer(now, n, k, p)
	sp.askFails = len(unverifiedBackoffs)
	sp.asked = now.Add(-time.Hour)
	prev := d.same.beginAsk(sp, now)
	d.finishAsk(k, sp, prev, samehost.Found{}, context.Canceled, true)
	if !sp.dueAsk(now) {
		t.Fatal("cancellation consumed the last retry")
	}
	prev = d.same.beginAsk(sp, now)
	n.started = now.Add(time.Second)
	next := d.same.observePeer(n.started, n, k, p)
	prevNext := d.same.beginAsk(next, n.started)
	d.finishAsk(k, next, prevNext, samehost.Found{ID: "current", Extended: true, Services: []samehost.ServiceInfo{{Service: "echo", Port: 8000}}}, nil, false)
	d.finishAsk(k, sp, prev, samehost.Found{ID: "old"}, nil, false)
	if len(d.verifiedServices(k, "current")) != 1 {
		t.Fatal("late result replaced current services")
	}
}

// TestSameIdleMultipath checks that each traffic observation funds at most one probe per path.
func TestSameIdleMultipath(t *testing.T) {
	now := time.Now()
	d := &Daemon{settings: localapi.Settings{NetworkMode: localapi.ModeFusion}, same: sameState{peers: map[samePeerKey]*samePeer{}}}
	d.fusion.mux = netmux.New(netmux.Options{TrackActivity: true})
	target := netmux.ComputerTarget{ID: "peer"}
	for _, id := range []string{"a", "b"} {
		a := netip.MustParseAddr("192.0.2.1")
		d.fusion.mux.UpsertBackend(netmux.BackendSpec{ID: id, Peers: []netip.Addr{a}})
		target.Paths = append(target.Paths, netmux.SamePath{Network: id, Dst: a, Weight: 1})
		d.same.peers[samePeerKey{network: id, addr: a}] = &samePeer{found: samehost.Found{ID: "peer"}, up: true}
	}
	d.fusion.mux.SetComputers([]netmux.ComputerTarget{target})
	if got := d.sameNextTick(nil); got != askVerified {
		t.Fatalf("idle paths woke in %v", got)
	}
	for _, id := range []string{"a", "b"} {
		d.same.peers[samePeerKey{network: id, addr: netip.MustParseAddr("192.0.2.2")}] = &samePeer{found: samehost.Found{ID: "other"}, up: true}
	}
	activity := func(id string) time.Time {
		if id == "peer" {
			return now
		}
		return time.Time{}
	}
	demand := d.same.probeDemand(activity, nil)
	if len(d.same.probeDemand(activity, []string{"peer"})) != 0 {
		t.Fatal("excluded device probed")
	}
	if len(demand) != 2 {
		t.Fatal("traffic did not activate both paths")
	}
	for sp, active := range demand {
		if !active || sp.found.ID != "peer" || !sp.probed.Before(now) {
			t.Fatal("missing active path")
		}
		sp.probed = now
	}
	if len(d.same.probeDemand(activity, nil)) != 0 {
		t.Fatal("same traffic triggered repeated probes")
	}
}
