package daemon

import (
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// A computer proven on two networks is listed with both paths and marked
// on its peers; one seen on a single network is not. A path going down is
// an event; a down path takes no connections.
func TestSameComputers(t *testing.T) {
	events, err := newEventStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{opts: Options{Host: localapi.HostHelper, Privileged: true, Logf: t.Logf}, events: events,
		workers: map[string]*workerEntry{}, changed: make(chan struct{}, 1)}
	d.settings.NoBalance = true // no adapter in a test
	d.same = sameState{id: samehost.NewIdentity(), peers: map[samePeerKey]*samePeer{}, keys: map[string]sameKeyCache{}}
	x, y, z := netip.MustParseAddr("10.126.126.2"), netip.MustParseAddr("100.64.0.2"), netip.MustParseAddr("10.126.126.3")
	now := time.Now()
	a := samehost.Found{ID: "aaaa", Name: "nas"}
	d.same.peers[samePeerKey{"et", x}] = &samePeer{found: a, up: true, seen: now, networkName: "Home", rtt: 5 * time.Millisecond}
	d.same.peers[samePeerKey{"ts", y}] = &samePeer{found: a, up: true, seen: now, networkName: "Tailnet", relayed: true}
	d.same.peers[samePeerKey{"et", z}] = &samePeer{found: samehost.Found{ID: "bbbb"}, up: true, seen: now, networkName: "Home"}
	count := map[string]int{"aaaa": 2, "bbbb": 1}
	nets := []sameNet{{id: "et", name: "Home"}, {id: "ts", name: "Tailnet"}}

	d.setSameView(count, nets)
	v := d.computers()
	if v.Balance != localapi.BalanceOff || len(v.List) != 1 || v.List[0].ID != "aaaa" || len(v.List[0].Paths) != 2 {
		t.Fatalf("view %+v", v)
	}
	if p := v.List[0].Paths[1]; p.Network != "ts" || !p.Relayed || !p.Up {
		t.Fatalf("path %+v", p)
	}
	detail := localapi.NetworkDetail{Peers: []localapi.PeerInfo{{IPv4: "10.126.126.2/24"}, {IPv4: "10.126.126.3/24"}}}
	d.decorateSame(&detail, "et")
	if c := detail.Peers[0].Computer; c == nil || c.Name != "nas" || len(c.Others) != 1 || c.Others[0] != "Tailnet" {
		t.Fatalf("marked peer %+v", detail.Peers[0].Computer)
	}
	if detail.Peers[1].Computer != nil {
		t.Fatal("a computer seen on one network is marked")
	}
	if n := len(events.recent(10)); n != 0 {
		t.Fatalf("paths that start up are not events: %d", n)
	}

	d.same.peers[samePeerKey{"ts", y}].up = false
	d.setSameView(count, nets)
	evs := events.recent(10)
	if len(evs) != 1 || evs[0].Kind != health.EventPathChanged || evs[0].Reason != "down" || evs[0].Component.Kind != health.KindComputer {
		t.Fatalf("events %+v", evs)
	}
	if w := weight(d.same.peers[samePeerKey{"ts", y}]); w != 0 {
		t.Fatalf("a down path weighs %v", w)
	}
	if fast, relayed := weight(&samePeer{up: true, rtt: 5 * time.Millisecond}), weight(&samePeer{up: true, rtt: 5 * time.Millisecond, relayed: true}); relayed >= fast {
		t.Fatalf("relayed %v ≥ direct %v", relayed, fast)
	}
}
