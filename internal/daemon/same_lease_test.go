package daemon

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// TestSameListenerGeneration checks overlapping addresses, rotation and signed withdrawal.
func TestSameListenerGeneration(t *testing.T) {
	now := time.Now()
	a := samePeerKey{"a", netip.AddrFrom4([4]byte{192, 0, 2, 9})}
	b := samePeerKey{"b", a.addr}
	d := &Daemon{same: sameState{peers: map[samePeerKey]*samePeer{a: {}, b: {}}}}
	snapshot := func(port uint16, version string) samehost.Found {
		return samehost.Found{ID: "peer", Extended: true, Services: []samehost.ServiceInfo{{AppID: "demo", Service: "echo", Port: port, Meta: map[string]string{"version": version}}}}
	}
	ask := func(k samePeerKey, at time.Time) func(samehost.Found) {
		sp := d.same.peers[k]
		prev := d.same.beginAsk(sp, at)
		return func(f samehost.Found) { d.finishAsk(k, sp, prev, f, nil, false) }
	}
	old, current := snapshot(8000, "one"), snapshot(8001, "two")
	ask(a, now.Add(-time.Minute))(old)
	late := ask(a, now.Add(-time.Minute))
	ask(b, now)(current)
	late(old)
	d.setSameView()
	view := d.computers()
	if got := view.Peers[0].Services; len(got) != 1 || got[0].Port != 8001 {
		t.Fatal("stale listener in aggregate")
	}
	detail := localapi.NetworkDetail{Peers: []localapi.PeerInfo{{IPv4: a.addr.String()}}}
	d.decorateSame(&detail, a.network)
	if len(detail.Peers[0].Computer.Services) != 0 || len(d.verifiedServices(a, "peer")) != 0 || len(d.verifiedServices(b, "peer")) != 1 {
		t.Fatal("listener crossed networks")
	}
	ask(a, now)(snapshot(8001, "three"))
	d.setSameView()
	if sameViews(*view, *d.computers()) || len(d.verifiedServices(b, "peer")) != 0 {
		t.Fatal("metadata update lost")
	}
	late = ask(b, now)
	ask(a, now)(samehost.Found{ID: "peer", Extended: true})
	delete(d.same.peers, a)
	late(current)
	if len(d.verifiedServices(b, "peer")) != 0 || len(d.computers().Peers[0].Services) != 0 {
		t.Fatal("withdrawn listener returned")
	}
	d.same.peers[a] = &samePeer{}
	ask(a, now)(current)
	late = ask(b, now)
	ask(a, now)(samehost.Found{ID: "peer", Extended: true})
	ask(a, now)(current)
	late(current)
	if len(d.verifiedServices(b, "peer")) != 0 || len(d.verifiedServices(a, "peer")) != 1 {
		t.Fatal("old reply renewed a restarted listener")
	}
	ask(b, now)(current)
	ask(a, now)(samehost.Found{ID: "peer"})
	if len(d.verifiedServices(a, "peer")) != 0 || len(d.verifiedServices(b, "peer")) != 1 {
		t.Fatal("legacy proof revoked a sibling path")
	}
}

// TestSameServiceLease bounds transient failure even when no periodic timer runs.
func TestSameServiceLease(t *testing.T) {
	now := time.Now()
	k := samePeerKey{"a", netip.AddrFrom4([4]byte{192, 0, 2, 8})}
	sp := &samePeer{}
	d := &Daemon{same: sameState{peers: map[samePeerKey]*samePeer{k: sp}}}
	prev := d.same.beginAsk(sp, now.Add(-askVerified))
	d.finishAsk(k, sp, prev, samehost.Found{ID: "peer", Extended: true, Services: []samehost.ServiceInfo{{Service: "echo", Port: 8000}}}, nil, false)
	d.setSameView()
	prev = d.same.beginAsk(sp, now)
	d.finishAsk(k, sp, prev, samehost.Found{}, context.DeadlineExceeded, false)
	if wait := d.sameNextTick(nil); len(d.verifiedServices(k, "peer")) != 1 || wait <= 0 || wait > serviceGrace {
		t.Fatal("missing bounded grace period")
	}
	sp.serviceUntil = now
	prev = d.same.beginAsk(sp, now.Add(-time.Second))
	if len(d.verifiedServices(k, "peer")) != 0 || len(d.computers().Peers[0].Services) != 0 {
		t.Fatal("expired path still advertises")
	}
	late := sp.found
	d.setSameView()
	d.finishAsk(k, sp, prev, late, nil, false)
	if len(d.verifiedServices(k, "peer")) != 0 {
		t.Fatal("late renewal revived expired lease")
	}
	prev = d.same.beginAsk(sp, time.Now())
	d.finishAsk(k, sp, prev, late, nil, false)
	if len(d.verifiedServices(k, "peer")) != 1 {
		t.Fatal("fresh proof failed to restore listener")
	}
}

// TestSameIdentityUnavailableAndRecovery exercises reentrant startup and concurrent reads.
func TestSameIdentityUnavailableAndRecovery(t *testing.T) {
	d := &Daemon{opts: Options{Host: localapi.HostAndroid, StateDir: t.TempDir(), Logf: t.Logf}}
	d.same.platformID = func() string { return "" }
	d.opts.AndroidNodeID = func() string { d.wakeSame(); return "" }
	done := make(chan bool, 1)
	go func() { done <- d.initSame() && d.computers().Self == "" }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("unavailable identity was substituted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("identity provider deadlocked")
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var slow atomic.Bool
	var recovered atomic.Bool
	d.opts.AndroidNodeID = func() string {
		if slow.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		if recovered.Load() {
			return "fedcba9876543210"
		}
		return ""
	}
	defer close(release)
	go d.computers()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("provider was skipped")
	}
	go func() { d.refreshNodeID("0123456789abcdef"); done <- d.computers().Self == "0123456789abcdef" }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("live identity unavailable")
		}
	case <-time.After(time.Second):
		t.Fatal("slow provider held discovery lock")
	}
	recovered.Store(true)
	d.refreshNodeID("")
	if d.computers().Self != "fedcba9876543210" {
		t.Fatal("recovered provider did not replace override")
	}
}

// TestSameIndependentRecognition checks discovery and decoration without Fusion routes.
func TestSameIndependentRecognition(t *testing.T) {
	d := &Daemon{settings: localapi.Settings{NetworkMode: localapi.ModeIndependent}, same: sameState{peers: map[samePeerKey]*samePeer{}}}
	a := netip.AddrFrom4([4]byte{192, 0, 2, 7})
	for _, id := range []string{"a", "b"} {
		n := sameNet{id: id, tun: true, keyOK: true, peers: []localapi.PeerInfo{{IPv4: a.String()}}}
		if !d.recognizesOn(n) || d.sameNextTick([]sameNet{n}) == 0 {
			t.Fatal("independent discovery disabled")
		}
		k := samePeerKey{id, a}
		sp := d.same.observePeer(time.Now(), n, k, n.peers[0])
		prev := d.same.beginAsk(sp, time.Now())
		d.finishAsk(k, sp, prev, samehost.Found{ID: "peer", Extended: true, Services: []samehost.ServiceInfo{{Service: "echo", Port: 8000}}}, nil, false)
	}
	d.setSameView()
	v := d.computers()
	if v.Balance != localapi.BalanceNeedsFusion || len(v.Peers) != 1 || len(v.Peers[0].Paths) != 2 || v.Peers[0].Balanced || len(v.Peers[0].Services) != 1 {
		t.Fatal("independent recognition or balance state incorrect")
	}
}
