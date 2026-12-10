package dnsmanager

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// probingSystem is a fakeSystem whose programs' lookups reach the resolver
// only while reach is set, as the DNS Client's do through NRPT.
type probingSystem struct {
	*fakeSystem
	pmu   sync.Mutex
	reach bool
}

func (p *probingSystem) setReach(on bool) {
	p.pmu.Lock()
	p.reach = on
	p.pmu.Unlock()
}

// Probe sends name to where the zones are routed, or drops it (another
// VPN or a firewall holding DNS).
func (p *probingSystem) Probe(ctx context.Context, name string) {
	p.pmu.Lock()
	reach := p.reach
	p.pmu.Unlock()
	_, addr := p.routedAll()
	if !reach || addr == "" {
		return
	}
	f := &Forwarder{}
	_, _, _ = f.race(ctx, []netip.AddrPort{netip.MustParseAddrPort(addr)}, query(strings.TrimSuffix(name, "."), dnsmessage.TypeA))
}

// refusedUpstream is a loopback port nothing listens on: a query there
// fails at once.
func refusedUpstream(t *testing.T) netip.AddrPort {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := netip.MustParseAddrPort(c.LocalAddr().String())
	c.Close()
	return ap
}

// servfailUpstream answers every name with a server failure.
func servfailUpstream(t *testing.T) netip.AddrPort {
	t.Helper()
	up := &Server{Resolve: func(_ context.Context, q dnsmessage.Message) Result {
		return Result{Msg: reply(q, dnsmessage.RCodeServerFailure)}
	}}
	addr, err := up.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(up.Close)
	return netip.MustParseAddrPort(addr)
}

// runCatchAll starts a manager with "handle all DNS" on and one running
// network, and waits until it is active.
func runCatchAll(t *testing.T, sys System) *Manager {
	t.Helper()
	m := New(Options{Dir: t.TempDir(), System: sys, RetryEvery: 20 * time.Millisecond})
	if err := m.SetSettings(Settings{All: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	m.Registry().Set(Source{Network: "n1", Label: "home",
		Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})
	waitFor(t, "active", func() bool { return m.Status().State == StateActive })
	return m
}

// TestCatchAllWaitsForAnswers (issue #6): with "handle all DNS" on and no
// server answering other names, only MyGo's own zones are routed — the
// computer keeps its DNS — and the status says why; once the servers
// answer, every name is routed at the next retry.
func TestCatchAllWaitsForAnswers(t *testing.T) {
	sys := &fakeSystem{upstream: refusedUpstream(t)}
	m := runCatchAll(t, sys)
	waitFor(t, "paused", func() bool { return m.Status().AllPaused == PauseNoAnswer })
	if all, _ := sys.routedAll(); all {
		t.Fatal("every name routed to a resolver whose servers do not answer")
	}
	if z, _ := sys.state(); !slices.Contains(z, Zone) {
		t.Fatalf("MyGo's zone not routed while paused: %v", z)
	}

	sys.setUpstream(startUpstream(t))
	waitFor(t, "every name routed", func() bool { all, _ := sys.routedAll(); return all })
	if p := m.Status().AllPaused; p != PauseNone {
		t.Fatalf("still paused (%s) with every name routed", p)
	}
}

// TestCatchAllPausesWhenForwardingFails (issue #6): forwarded names that
// keep failing check the catch-all again and take it away, instead of
// failing every name of the computer until someone notices.
func TestCatchAllPausesWhenForwardingFails(t *testing.T) {
	gap := recheckGap
	recheckGap = 0
	t.Cleanup(func() { recheckGap = gap })

	sys := &fakeSystem{upstream: startUpstream(t)}
	m := runCatchAll(t, sys)
	waitFor(t, "every name routed", func() bool { all, _ := sys.routedAll(); return all })

	sys.setUpstream(servfailUpstream(t))
	_, listen := sys.routedAll()
	f := &Forwarder{}
	for i := range failStreakMax {
		name := "www" + string(rune('a'+i)) + ".example.com"
		got, _, err := f.race(context.Background(), []netip.AddrPort{netip.MustParseAddrPort(listen)}, query(name, dnsmessage.TypeA))
		if err != nil || got.Header.RCode != dnsmessage.RCodeServerFailure {
			t.Fatalf("%s: %v %v, want a server failure", name, got.Header.RCode, err)
		}
	}
	waitFor(t, "paused", func() bool { all, _ := sys.routedAll(); return !all && m.Status().AllPaused == PauseNoAnswer })
}

// TestCatchAllNeedsTheSystemPath (issue #6): when this computer's lookups do
// not reach the resolver (another VPN or a firewall holding DNS), every
// other name stays with the computer's servers; the check's own names never
// show in the query log.
func TestCatchAllNeedsTheSystemPath(t *testing.T) {
	sys := &probingSystem{fakeSystem: &fakeSystem{upstream: startUpstream(t)}}
	m := runCatchAll(t, sys)
	waitFor(t, "paused", func() bool { return m.Status().AllPaused == PauseUnreachable })
	if all, _ := sys.routedAll(); all {
		t.Fatal("every name routed though lookups do not reach the resolver")
	}

	sys.setReach(true)
	waitFor(t, "every name routed", func() bool { all, _ := sys.routedAll(); return all })
	for _, q := range m.Status().Recent {
		if strings.HasPrefix(q.Name, "_probe-") {
			t.Errorf("the check's name %s is in the query log", q.Name)
		}
	}
}

// TestCatchAllOff: with "handle all DNS" off nothing is checked or paused.
func TestCatchAllOff(t *testing.T) {
	sys := &fakeSystem{upstream: refusedUpstream(t)}
	m := New(Options{Dir: t.TempDir(), System: sys})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	m.Registry().Set(Source{Network: "n1", Label: "home", Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})
	waitFor(t, "active", func() bool { return m.Status().State == StateActive })
	if p := m.Status().AllPaused; p != PauseNone {
		t.Fatalf("paused (%s) with handle all DNS off", p)
	}
	if all, _ := sys.routedAll(); all {
		t.Fatal("every name routed with handle all DNS off")
	}
}

// TestCatchAllDetectsLoopAndDoesNotFlap (issue #6): an upstream (such as
// another TUN proxy forwarding through OS DNS) that loops queries back into
// MyGo's resolver once "." is routed is caught immediately by the post-route
// nonce check, withdraws "." with PauseLoop, does not pollute Recent, does
// not flap on retries while system DNS is unchanged, and recovers once system
// DNS switches to a non-looping server.
func TestCatchAllDetectsLoopAndDoesNotFlap(t *testing.T) {
	sys := &fakeSystem{}
	// A fake looping upstream: when "." is NOT routed it answers normally
	// (simulating songbird_tun working before "." is installed); once "." IS
	// routed it forwards queries back into MyGo's own listener!
	loopUp := &Server{Resolve: func(ctx context.Context, q dnsmessage.Message) Result {
		if all, listen := sys.routedAll(); all && listen != "" {
			f := &Forwarder{Timeout: 500 * time.Millisecond}
			m, err := f.ask(ctx, netip.MustParseAddrPort(listen), q)
			if err != nil {
				return Result{Msg: reply(q, dnsmessage.RCodeServerFailure)}
			}
			return Result{Msg: m}
		}
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30},
			Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}},
		}}
		return Result{Msg: m}
	}}
	loopAddr, err := loopUp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(loopUp.Close)
	sys.setUpstream(netip.MustParseAddrPort(loopAddr))

	m := runCatchAll(t, sys)
	waitFor(t, "paused loop", func() bool { return m.Status().AllPaused == PauseLoop })
	if all, _ := sys.routedAll(); all {
		t.Fatal("catch-all stayed routed despite forwarding loop")
	}
	for _, q := range m.Status().Recent {
		if strings.HasPrefix(q.Name, "_loop-") {
			t.Errorf("loop probe %s leaked into query log", q.Name)
		}
	}

	// Verify retries do NOT flap while system upstreams remain unchanged.
	_, routedBefore := sys.state()
	time.Sleep(100 * time.Millisecond) // multiple 20 ms retry ticks
	_, routedAfter := sys.state()
	if routedAfter != routedBefore {
		t.Fatalf("catch-all flapped on retries during PauseLoop: routed count went %d -> %d", routedBefore, routedAfter)
	}

	// Switching system DNS to a clean server recovers automatically.
	sys.setUpstream(startUpstream(t))
	waitFor(t, "recovered after network switch", func() bool {
		all, _ := sys.routedAll()
		return all && m.Status().AllPaused == PauseNone
	})
}

// TestResolveHostNoPrivFusionAllSwitch verifies that in No privileges mode
// (System == nil) with read-only SystemUpstreams, ResolveHost skips public
// names when All is off (preserving zero-leak exit resolution in Fusion
// proxy) and resolves them using configured custom upstreams when All is on.
func TestResolveHostNoPrivFusionAllSwitch(t *testing.T) {
	up := startUpstream(t)
	m := New(Options{
		Dir:             t.TempDir(),
		System:          nil, // No privileges mode
		SystemUpstreams: func() []netip.AddrPort { return []netip.AddrPort{up} },
	})
	m.Registry().Set(Source{Network: "n1", Label: "home",
		Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})

	// SystemUpstreams is populated even in No privileges mode.
	if st := m.Status(); len(st.SystemUpstreams) != 1 || st.SystemUpstreams[0] != up.String() {
		t.Fatalf("SystemUpstreams in No privileges mode = %v, want [%s]", st.SystemUpstreams, up)
	}
	// All == false: public names stay unhandled (so Fusion proxy forwards raw domains to any exit).
	if addrs, _, handled := m.ResolveHost(context.Background(), "www.example.com"); handled || len(addrs) != 0 {
		t.Fatalf("ResolveHost(public, All=false) = (%v, %v), want ([], false)", addrs, handled)
	}
	// All == true: public names resolve through MyGo DNS's upstreams.
	if err := m.SetSettings(Settings{All: true}); err != nil {
		t.Fatal(err)
	}
	addrs, netID, handled := m.ResolveHost(context.Background(), "www.example.com")
	if !handled || netID != "" || len(addrs) == 0 || addrs[0].String() != "203.0.113.9" {
		t.Fatalf("ResolveHost(public, All=true) = (%v, %q, %v), want ([203.0.113.9], \"\", true)", addrs, netID, handled)
	}
}
