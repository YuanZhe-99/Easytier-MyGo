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

// TestSameComputers verifies that:
//  1. A computer proven on two networks inside Fusion Mode is listed in Computers.List
//     with both paths, pushed into netmux.RouteTable for spreading & failover, and
//     records path-down events.
//  2. A single-network verified MyGo peer is populated on PeerInfo.Computer (with
//     NodeID and Services, Others empty, Balanced false) and in Computers.Peers,
//     without entering Computers.List or netmux multi-path spreading.
//  3. Key separation: two peers claiming the exact same NodeID under DIFFERENT
//     Ed25519 public keys never merge into one ComputerTarget in netmux!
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
	a := samehost.Found{
		ID:     "aaaa",
		NodeID: "e4a91c087b3d2f10",
		Name:   "nas",
		Services: []samehost.ServiceInfo{{
			AppID: "com.yuanzhe.kyokai", AppName: "Kyokai", Service: "kyokai", Port: 47310, Protos: []string{"tcp", "udp"},
		}},
	}
	b := samehost.Found{
		ID:     "bbbb",
		NodeID: "1122334455667788",
		Name:   "laptop",
		Services: []samehost.ServiceInfo{{
			AppID: "com.yuanzhe.media", AppName: "Media Sync", Service: "media", Port: 8096, Protos: []string{"tcp"},
		}},
	}
	d.same.peers[samePeerKey{"et", x}] = &samePeer{found: a, up: true, seen: now, networkName: "Home", rtt: 5 * time.Millisecond}
	d.same.peers[samePeerKey{"ts", y}] = &samePeer{found: a, up: true, seen: now, networkName: "Tailnet", relayed: true}
	d.same.peers[samePeerKey{"et", z}] = &samePeer{found: b, up: true, seen: now, networkName: "Home"}
	count := map[string]int{"aaaa": 2, "bbbb": 1}

	d.setSameView(count)
	v := d.computers()
	if v.Balance != localapi.BalanceOff || len(v.List) != 1 || v.List[0].ID != "aaaa" || v.List[0].NodeID != a.NodeID || len(v.List[0].Paths) != 2 {
		t.Fatalf("view %+v", v)
	}
	if len(v.Peers) != 2 {
		t.Fatalf("expected 2 verified peers in Computers.Peers, got %+v", v.Peers)
	}
	if p := v.List[0].Paths[1]; p.Network != "ts" || !p.Relayed || !p.Up {
		t.Fatalf("path %+v", p)
	}

	detail := localapi.NetworkDetail{Peers: []localapi.PeerInfo{{IPv4: "10.126.126.2/24"}, {IPv4: "10.126.126.3/24"}}}
	d.decorateSame(&detail, "et")
	if c := detail.Peers[0].Computer; c == nil || c.Name != "nas" || c.NodeID != a.NodeID || len(c.Others) != 1 || c.Others[0] != "Tailnet" || len(c.Services) != 1 {
		t.Fatalf("marked multi-net peer %+v", detail.Peers[0].Computer)
	}
	// Single-network verified peer gets NodeID & Services with Others==nil and Balanced==false.
	if c := detail.Peers[1].Computer; c == nil || c.ID != "bbbb" || c.NodeID != b.NodeID || len(c.Others) != 0 || c.Balanced || len(c.Services) != 1 || c.Services[0].Service != "media" {
		t.Fatalf("marked single-net peer %+v", detail.Peers[1].Computer)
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
	if bRef, dialIP, ok := d.fusion.mux.Table().ResolveRoute(y, ""); !ok || bRef.ID != "et" || dialIP != x {
		t.Fatalf("down path failover = (%v, %v, %v), want (et, %s, true)", bRef, dialIP, ok, x)
	}

	// Key separation: an attacker on "ts" claiming the SAME NodeID as "bbbb"
	// with a DIFFERENT Ed25519 key ("evil") MUST NOT merge with "bbbb" for balancing!
	attackerIP := netip.MustParseAddr("100.64.0.99")
	d.same.peers[samePeerKey{"ts", attackerIP}] = &samePeer{
		found:       samehost.Found{ID: "evil", NodeID: b.NodeID, Name: "spoof"},
		up:          true,
		seen:        now,
		networkName: "Tailnet",
	}
	count["evil"] = 1
	d.setSameView(count)
	v = d.computers()
	if len(v.List) != 1 || v.List[0].ID != "aaaa" {
		t.Fatalf("different Ed25519 keys claiming the same NodeID unexpectedly merged: %+v", v.List)
	}

	// Excluding by formatted 4x4 NodeID disables balancing for "aaaa".
	d.settings.NoBalanceComputers = []string{localapi.FormatNodeID(a.NodeID)}
	d.setSameView(count)
	v = d.computers()
	if !v.List[0].Excluded || v.List[0].Balanced {
		t.Fatalf("excluding by 4x4 NodeID failed: %+v", v.List[0])
	}
	d.settings.NoBalanceComputers = nil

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

	// Independent Mode reports BalanceNeedsFusion when enabled, BalanceOff when disabled,
	// and never pushes targets into netmux while keeping single/multi peer recognition active.
	d.settings.NetworkMode = localapi.ModeIndependent
	d.setSameView(count)
	if got := d.computers().Balance; got != localapi.BalanceNeedsFusion {
		t.Fatalf("independent mode Balance (enabled) = %q, want %q", got, localapi.BalanceNeedsFusion)
	}
	if d.computers().List[0].Balanced {
		t.Fatal("independent mode must never mark Balanced=true")
	}
	d.settings.NoBalance = true
	if got := d.computers().Balance; got != localapi.BalanceOff {
		t.Fatalf("independent mode Balance (disabled) = %q, want %q", got, localapi.BalanceOff)
	}
}

// TestSameNextTickDisarmedWhenIdle verifies that runSame disarms its background
// timer completely when no active networks/remote peers exist (including Android
// StateStandby), uses fast sameTick when multi-path Fusion balancing is active,
// and uses a gentle refresh interval when doing single-network/Independent discovery.
func TestSameNextTickDisarmedWhenIdle(t *testing.T) {
	d := &Daemon{
		opts:     Options{Host: localapi.HostUser, Privileged: false, Logf: t.Logf},
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion, NoBalance: true},
		same:     sameState{peers: map[samePeerKey]*samePeer{}},
	}
	peer := localapi.PeerInfo{IPv4: "10.126.126.2/24"}
	own := netip.MustParseAddr("10.126.126.1")
	n1 := sameNet{id: "n1", tun: true, own: own, keyOK: true, peers: []localapi.PeerInfo{peer}}
	n2 := sameNet{id: "n2", tun: true, own: netip.MustParseAddr("100.64.0.1"), keyOK: true, peers: []localapi.PeerInfo{{IPv4: "100.64.0.2"}}}

	// Zero active networks (or Android StateStandby): timer MUST be 0 (disarmed).
	if got := d.sameNextTick(nil); got != 0 {
		t.Fatalf("0 networks: got %v, want 0", got)
	}
	// Active network with zero remote peers: timer MUST be 0 (disarmed).
	if got := d.sameNextTick([]sameNet{{id: "n1", tun: true, own: own, keyOK: true}}); got != 0 {
		t.Fatalf("1 network with no remote peers: got %v, want 0", got)
	}
	// Active network with remote peer while NoBalance=true: gentle discovery interval (not 2s spin).
	if got := d.sameNextTick([]sameNet{n1}); got != 15*time.Second {
		t.Fatalf("single-net discovery with NoBalance=true: got %v, want 15s", got)
	}
	// 2 active networks with remote peers in Fusion Mode + NoBalance=false: fast 2s cadence.
	d.settings.NoBalance = false
	if got := d.sameNextTick([]sameNet{n1, n2}); got != sameTick {
		t.Fatalf("2 networks active in Fusion Mode: got %v, want %v", got, sameTick)
	}
	// Lingering peer during keepGone keeps timer armed even with 1 network.
	d.same.peers[samePeerKey{"n2", netip.MustParseAddr("10.0.0.2")}] = &samePeer{}
	if got := d.sameNextTick([]sameNet{n1}); got != sameTick {
		t.Fatalf("1 network with lingering peer: got %v, want %v", got, sameTick)
	}
	// Independent Mode with remote peers uses gentle discovery interval (never 2s balancing spin).
	d.settings.NetworkMode = localapi.ModeIndependent
	if got := d.sameNextTick([]sameNet{n1, n2}); got != 15*time.Second {
		t.Fatalf("independent mode with remote peers: got %v, want 15s", got)
	}
	// Android with 0 active networks (all StateStandby) and no peers: strictly 0.
	d.opts.Host = localapi.HostAndroid
	clear(d.same.peers)
	if got := d.sameNextTick(nil); got != 0 {
		t.Fatalf("Android standby: got %v, want 0", got)
	}
}
