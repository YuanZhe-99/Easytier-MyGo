package daemon

import (
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// TestSameComputers verifies that a computer proven on two networks inside
// Fusion Mode is listed with both paths, marked on its peers, pushed into
// netmux.RouteTable for spreading & failover, and records path-down events.
func TestSameComputers(t *testing.T) {
	events, err := newEventStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{
		opts:     Options{Host: localapi.HostUser, Privileged: false, Logf: t.Logf},
		events:   events,
		workers:  map[string]*workerEntry{},
		changed:  make(chan struct{}, 1),
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion, NoBalance: true},
	}
	d.fusion.mux = netmux.New(netmux.Options{})
	d.fusion.mux.UpsertBackend(netmux.BackendSpec{ID: "et", SelfV4: netip.MustParseAddr("10.126.126.1")})
	d.fusion.mux.UpsertBackend(netmux.BackendSpec{ID: "ts", SelfV4: netip.MustParseAddr("100.64.0.1")})
	d.same = sameState{id: samehost.NewIdentity(), peers: map[samePeerKey]*samePeer{}, keys: map[string]sameKeyCache{}}
	x, y, z := netip.MustParseAddr("10.126.126.2"), netip.MustParseAddr("100.64.0.2"), netip.MustParseAddr("10.126.126.3")
	now := time.Now()
	a := samehost.Found{ID: "aaaa", Name: "nas"}
	d.same.peers[samePeerKey{"et", x}] = &samePeer{found: a, up: true, seen: now, networkName: "Home", rtt: 5 * time.Millisecond}
	d.same.peers[samePeerKey{"ts", y}] = &samePeer{found: a, up: true, seen: now, networkName: "Tailnet", relayed: true}
	d.same.peers[samePeerKey{"et", z}] = &samePeer{found: samehost.Found{ID: "bbbb"}, up: true, seen: now, networkName: "Home"}
	count := map[string]int{"aaaa": 2, "bbbb": 1}

	d.setSameView(count)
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
	et, ts := d.same.peers[samePeerKey{"et", x}], d.same.peers[samePeerKey{"ts", y}]
	et.label, et.alias = peerLabel(localapi.PeerInfo{Hostname: "Maya's NAS"})
	ts.label, ts.alias = peerLabel(localapi.PeerInfo{Hostname: "nas.local", NodeName: "office-nas.mesh.test."})
	d.setSameView(count)
	named := d.computers()
	if sameViews(*v, *named) || named.List[0].DisplayName != "office-nas" || named.List[0].Name != "nas" || named.List[0].ID != "aaaa" {
		t.Fatal("expected the chosen alias without changing the reported name or ID", named.List)
	}
	ts.label, ts.alias = peerLabel(localapi.PeerInfo{Hostname: "nas.local", NodeName: "nas-2.mesh.test."})
	d.setSameView(count)
	if got := d.computers().List[0].DisplayName; got != "Maya's NAS" {
		t.Fatal("an automatic DNS label displaced the device name", got)
	}

	// Enable balancing in No-Privileges Fusion Mode: targets enter netmux and fail over when ts drops!
	d.settings.NoBalance = false
	d.same.peers[samePeerKey{"ts", y}].up = false
	d.setSameView(count)
	v = d.computers()
	if v.Balance != localapi.BalanceOn || !v.List[0].Balanced {
		t.Fatalf("enabled Fusion Same computer view = %+v", v)
	}
	if b, dialIP, ok := d.fusion.mux.Table().ResolveRoute(y, ""); !ok || b.ID != "et" || dialIP != x {
		t.Fatalf("down path failover = (%v, %v, %v), want (et, %s, true)", b, dialIP, ok, x)
	}

	evs := events.recent(10)
	if len(evs) != 1 || evs[0].Kind != health.EventPathChanged || evs[0].Reason != "down" || evs[0].Component.Kind != health.KindComputer {
		t.Fatalf("events %+v", evs)
	}
	if w := weight(d.same.peers[samePeerKey{"ts", y}]); w != 0 {
		t.Fatalf("a down path weighs %v", w)
	}
	if fast, relayed := weight(&samePeer{up: true, rtt: 5 * time.Millisecond}), weight(&samePeer{up: true, rtt: 5 * time.Millisecond, relayed: true}); relayed >= fast {
		t.Fatalf("relayed %v >= direct %v", relayed, fast)
	}

	// Independent Mode reports BalanceNeedsFusion when enabled, and BalanceOff when disabled.
	d.settings.NetworkMode = localapi.ModeIndependent
	if got := d.computers().Balance; got != localapi.BalanceNeedsFusion {
		t.Fatalf("independent mode Balance (enabled) = %q, want %q", got, localapi.BalanceNeedsFusion)
	}
	d.settings.NoBalance = true
	if got := d.computers().Balance; got != localapi.BalanceOff {
		t.Fatalf("independent mode Balance (disabled) = %q, want %q", got, localapi.BalanceOff)
	}
}

// TestSameNextTickDisarmedWhenIdle verifies that runSame disarms its 2-second
// polling timer in Independent Mode, when balancing is off, or when fewer than
// two networks are active with no pending peer state.
func TestSameNextTickDisarmedWhenIdle(t *testing.T) {
	d := &Daemon{
		opts:     Options{Host: localapi.HostUser, Privileged: false, Logf: t.Logf},
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion, NoBalance: true},
		same:     sameState{peers: map[samePeerKey]*samePeer{}},
	}
	two := []sameNet{{id: "n1"}, {id: "n2"}}
	one := []sameNet{{id: "n1"}}

	if got := d.sameNextTick(two); got != 0 {
		t.Fatalf("NoBalance=true: got %v, want 0", got)
	}
	d.settings.NoBalance = false
	if got := d.sameNextTick(nil); got != 0 {
		t.Fatalf("0 networks: got %v, want 0", got)
	}
	if got := d.sameNextTick(one); got != 0 {
		t.Fatalf("1 network: got %v, want 0", got)
	}
	if got := d.sameNextTick(two); got != sameTick {
		t.Fatalf("2 networks active in Fusion Mode: got %v, want %v", got, sameTick)
	}
	// Lingering peer during keepGone keeps timer armed even with 1 network.
	d.same.peers[samePeerKey{"n2", netip.MustParseAddr("10.0.0.2")}] = &samePeer{}
	if got := d.sameNextTick(one); got != sameTick {
		t.Fatalf("1 network with lingering peer: got %v, want %v", got, sameTick)
	}
	// Independent Mode never arms a periodic timer.
	d.settings.NetworkMode = localapi.ModeIndependent
	if got := d.sameNextTick(two); got != 0 {
		t.Fatalf("independent mode: got %v, want 0", got)
	}
}
