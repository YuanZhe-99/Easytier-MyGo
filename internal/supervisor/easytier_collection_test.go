package supervisor

import (
	"net/netip"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestEasyTierCollectionHealth checks which failures can count toward recovery.
func TestEasyTierCollectionHealth(t *testing.T) {
	e := newEasyTier(Config{})
	node := &coreadapter.NodeInfo{IPv4Addr: "192.0.2.2/24"}
	for _, starting := range []bool{false, true} {
		timeout := &coreadapter.CommandError{Kind: coreadapter.ErrTimeout}
		r := e.observation(nil, nil, timeout, nil, starting, true)
		if r.Core.Level != health.LevelFailed || r.Core.Cause != health.CauseUnresponsive {
			t.Fatal("node timeout lost its attribution")
		}
		missing := &coreadapter.CommandError{Kind: coreadapter.ErrNoInstances}
		r = e.observation(node, nil, nil, missing, starting, true)
		if r.Answered || r.Counted || starting && r.Core.Cause != health.CauseAwaiting || !starting && r.Core.Cause != health.CauseLocalFault {
			t.Fatal("missing instance did not follow startup policy")
		}
		for _, perr := range []error{timeout, &coreadapter.CommandError{Kind: coreadapter.ErrParse}, nil} {
			r = e.observation(node, nil, nil, perr, starting, true)
			if !r.Answered || r.Counted || r.Core.Cause != health.CauseCollector || r.Instance.Cause != health.CauseCollector ||
				stateOf(true, health.State{}, r.Core, r.Instance) != localapi.StateUnknown {
				t.Fatal("partial observation must remain unknown without recovery")
			}
		}
	}
	r := e.observation(node, []coreadapter.PeerRoutePair{}, nil, nil, false, true)
	if !r.Counted || r.Core.Level != health.LevelHealthy || r.Instance.Reason != "no-peers" {
		t.Fatal("successful empty observation lost")
	}
}

// TestEasyTierPartialExit keeps managed routes until fresh evidence or process shutdown.
func TestEasyTierPartialExit(t *testing.T) {
	now := time.Unix(1, 0)
	b := &stubBackend{tunIP: netip.MustParseAddr("192.0.2.2"), tunIdx: 2, tunName: "test",
		routes: []exitroute.OSRoute{{Prefix: netip.PrefixFrom(netip.IPv4Unspecified(), 0), Gateway: netip.MustParseAddr("198.51.100.1"), IfIndex: 1}}}
	e := newEasyTier(Config{Privileged: true, ExitAutoRoute: true, ExitBackend: b, Now: func() time.Time { return now }})
	node := &coreadapter.NodeInfo{PeerID: 1, IPv4Addr: netip.PrefixFrom(b.tunIP, 24).String()}
	exit := &coreadapter.IPCIDR{Address: coreadapter.IPAddr{Addr: 192<<24 | 2<<8 | 1}, NetworkLength: 24}
	e.applied.ExitNodes = []string{exit.IPv4().String()}
	pairs := []coreadapter.PeerRoutePair{{Route: coreadapter.PeerRoute{PeerID: 2, IPv4Addr: exit}}}
	r := e.observation(node, pairs, nil, nil, false, false)
	e.Finish(&r, true, true)
	if r.Counted || r.Facts.Exit == nil || !r.Facts.Exit.SystemRouted || len(b.routes) != 3 {
		t.Fatal("complete idle round failed to install exit")
	}
	for range 2 {
		now = now.Add(time.Hour)
		r = e.observation(node, pairs, nil, &coreadapter.CommandError{Kind: coreadapter.ErrTimeout}, false, true)
		e.Finish(&r, true, true)
		if r.Facts.Exit != nil || len(b.routes) != 3 || r.Facts.VirtualIPv4 != node.IPv4Addr || len(r.Detail.Peers) != 1 || r.Counted {
			t.Fatal("partial observation changed routes or published unconfirmed peers")
		}
	}
	r = e.observation(node, []coreadapter.PeerRoutePair{}, nil, nil, false, false)
	e.Finish(&r, true, true)
	if r.Facts.Exit == nil || r.Facts.Exit.State != localapi.ExitNodePeerOffline || len(b.routes) != 3 {
		t.Fatal("first confirmed offline round must begin the grace period")
	}
	for _, alive := range []bool{true, false} {
		e.SetExitAutoRoute(true)
		r = e.observation(node, pairs, nil, nil, false, true)
		e.Finish(&r, true, true)
		if len(b.routes) != 3 || r.Instance.Level != health.LevelHealthy {
			t.Fatal("fresh peer sample did not restore the online verdict")
		}
		if alive {
			e.SetExitAutoRoute(false)
		}
		r = e.observation(node, nil, nil, &coreadapter.CommandError{Kind: coreadapter.ErrParse}, false, true)
		e.Finish(&r, true, alive)
		if len(b.routes) != 1 {
			t.Fatal("disabled routing or dead process retained exit routes")
		}
	}
}

// TestEasyTierDisplayMean keeps the shared RPC and CLI display average over open connections.
func TestEasyTierDisplayMean(t *testing.T) {
	peer := coreadapter.PeerConnInfo{Conns: []coreadapter.PeerConn{
		{Stats: coreadapter.ConnStats{LatencyUS: 1000}, LossRate: 0.25},
		{Stats: coreadapter.ConnStats{LatencyUS: 5000}, LossRate: 0.5},
		{Stats: coreadapter.ConnStats{LatencyUS: 9000}, LossRate: 1, IsClosed: true},
	}}
	pairs := []coreadapter.PeerRoutePair{{Route: coreadapter.PeerRoute{PeerID: 2}, Peer: peer}}
	d := detailOf(&coreadapter.NodeInfo{PeerID: 1}, pairs, "")
	if len(d.Peers) != 2 || d.Peers[1].LatencyMS != 3 || d.Peers[1].LossRate != 0.375 {
		t.Fatal("unexpected open-connection mean")
	}
}
