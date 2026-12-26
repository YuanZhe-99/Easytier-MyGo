package dnsmanager

import (
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// driftSystem distinguishes read-only checks from repairs of missing state.
type driftSystem struct {
	fakeSystem
	present       bool
	reads, writes int
	during        func()
}

// Route simulates a network event arriving during a platform read.
func (s *driftSystem) Route(string, []string, bool) error {
	s.reads++
	if !s.present {
		s.writes++
		s.present = true
	}
	if f := s.during; f != nil {
		s.during = nil
		f()
	}
	return nil
}

// TestNetworkChangeReconciliation checks coalescing and events during a repair.
func TestNetworkChangeReconciliation(t *testing.T) {
	s := new(driftSystem)
	m := New(Options{System: s})
	route := func() {
		if err := m.route("listener", []string{"zone.example"}, false); err != nil {
			t.Fatal(err)
		}
	}
	route()
	m.setState(StateActive, "")
	for range 3 {
		m.NotifyNetworkChange()
	}
	select {
	case <-m.wake:
	default:
		t.Fatal("no reconciliation scheduled")
	}
	route()
	route()
	if s.reads != 2 || s.writes != 1 {
		t.Fatal("unchanged routing rewritten or not inspected", s.reads, s.writes)
	}
	s.present = false
	s.during = m.NotifyNetworkChange
	m.NotifyNetworkChange()
	select {
	case <-m.wake:
	default:
		t.Fatal("no repair scheduled")
	}
	route()
	select {
	case <-m.wake:
	default:
		t.Fatal("lost concurrent change")
	}
	route()
	route()
	if s.reads != 4 || s.writes != 2 || !s.present {
		t.Fatal("missing repair or repeated writes", s.reads, s.writes)
	}
}

// TestManagerUpstreamGeneration checks stale scan rejection and demand-driven expiry.
func TestManagerUpstreamGeneration(t *testing.T) {
	var calls atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	m := New(Options{SystemUpstreams: func() []netip.AddrPort {
		n := calls.Add(1)
		if n == 1 {
			close(start)
			<-release
		}
		return []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("192.0.2.53"), uint16(n))}
	}})
	now := time.Now()
	m.discovery.now = func() time.Time { return now }
	results := make(chan uint16, 8)
	for range cap(results) {
		go func() { results <- m.systemUpstreams()[0].Port() }()
	}
	<-start
	changed := make(chan struct{})
	go func() { m.NotifyNetworkChange(); close(changed) }()
	select {
	case <-changed:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("link notification blocked on scan")
	}
	close(release)
	for range cap(results) {
		if got := <-results; got != 2 {
			t.Fatalf("unexpected generation %d", got)
		}
	}
	now = now.Add(5 * time.Second)
	if err := m.SetSettings(Settings{}); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		m.logQuery(dnsmessage.Question{}, Result{Rule: RuleUpstream, Msg: dnsmessage.Message{Header: dnsmessage.Header{RCode: dnsmessage.RCodeServerFailure}}}, 0)
		m.systemUpstreams()[0] = netip.AddrPort{}
	}
	if got := m.systemUpstreams()[0].Port(); got != 2 {
		t.Fatalf("traffic changed generation to %d", got)
	}
	now = now.Add(time.Minute)
	if got := m.systemUpstreams()[0].Port(); got != 3 {
		t.Fatalf("fallback scan generation %d", got)
	}
}

// TestResolutionGeneration covers policy, registry and link transitions without redundant invalidation.
func TestResolutionGeneration(t *testing.T) {
	m := New(Options{})
	last := m.ResolutionGeneration()
	check := func(change bool) {
		t.Helper()
		now := m.ResolutionGeneration()
		if (now != last) != change {
			t.Fatalf("generation %d -> %d", last, now)
		}
		last = now
	}
	m.NotifyNetworkChange()
	check(true)
	s := m.Settings()
	s.Off = !s.Off
	if err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	check(false)
	m.Registry().Set(Source{Network: "sample"})
	check(true)
	m.Registry().Set(Source{Network: "sample"})
	check(false)
	m.Registry().Remove("sample")
	check(true)
}

// TestManagerDiscoveryWithAdapter checks both cache layers across a host transition.
func TestManagerDiscoveryWithAdapter(t *testing.T) {
	sys := &countingAdapter{fakeSystem: &fakeSystem{}}
	m := New(Options{System: sys})
	for range 10 {
		m.Registry().Set(Source{Network: "first", Label: "one"})
		m.Registry().Set(Source{Network: "second", Tailnet: &Tailnet{}})
		m.Status()
	}
	if sys.scans != 1 {
		t.Fatalf("stable system scanned %d times", sys.scans)
	}
	m.NotifyNetworkChange()
	m.NotifyNetworkChange()
	m.Status()
	if sys.scans != 2 {
		t.Fatalf("expected one refresh, got %d total scans", sys.scans)
	}
}

// countingAdapter models a platform with an independently cached OS scan.
type countingAdapter struct {
	*fakeSystem
	cache cachedUpstreams
	scans int
}

// InvalidateUpstreams forces a new adapter scan on demand.
func (s *countingAdapter) InvalidateUpstreams() { s.cache.invalidate() }

// Upstreams counts scans including empty results.
func (s *countingAdapter) Upstreams() []netip.AddrPort {
	return s.cache.get(func() []netip.AddrPort { s.scans++; return nil })
}
