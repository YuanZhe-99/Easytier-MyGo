package dnsmanager

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// fakeSystem records routing; Upstreams is a real server of the test.
type fakeSystem struct {
	mu       sync.Mutex
	zones    []string
	all      bool
	routed   int
	cleared  int
	checks   int
	upstream netip.AddrPort
	failWith error
	addr     string // where Route last pointed
}

// transientSystem holds a routing change until the simulated system accepts cleanup.
type transientSystem struct {
	fakeSystem
	dirty, refuse, partial bool
}

// Prepare creates a resource before a possible bind failure.
func (s *transientSystem) Prepare() (string, error) {
	s.dirty = true
	if s.partial {
		return "", errors.New("bind failed")
	}
	return s.fakeSystem.Prepare()
}

// Clear leaves the resource behind on a failed platform call.
func (s *transientSystem) Clear() error {
	if s.refuse {
		return errors.New("system busy")
	}
	s.dirty = false
	return s.fakeSystem.Clear()
}

// TestDNSCleanupRecovery exercises a partial prepare and an unsuccessful final rule removal.
func TestDNSCleanupRecovery(t *testing.T) {
	for _, mode := range []string{"off", "idle", "prepare"} {
		t.Run(mode, func(t *testing.T) {
			s := &transientSystem{partial: mode == "prepare"}
			m := New(Options{System: s})
			defer m.stop()
			m.Registry().Set(Source{Network: "n1", Label: "home", LegacyZone: "et.net"})
			m.sync()
			if s.partial {
				if s.dirty || m.Status().State != StateFailed {
					t.Fatal("left a partial DNS interface", s.dirty, m.Status().State)
				}
				s.partial = false
				m.sync()
			}
			if m.Status().State != StateActive || !s.dirty {
				t.Fatal("initial route failed", m.Status().State)
			}
			s.refuse = true
			if mode == "off" {
				if e := m.SetSettings(Settings{Off: true}); e != nil {
					t.Fatal(e)
				}
			} else {
				m.Registry().Remove("n1")
				m.sync()
			}
			if !m.needsRetry() || m.Status().State != StateFailed {
				t.Fatal("reported clean while system rules remain", m.Status().State)
			}
			s.refuse = false
			m.sync()
			if s.dirty || m.needsRetry() {
				t.Fatal("cleanup never retried")
			}
			if e := m.SetSettings(Settings{}); e != nil {
				t.Fatal(e)
			}
			m.Registry().Set(Source{Network: "n1", Label: "home", LegacyZone: "et.net"})
			m.sync()
			if m.Status().State != StateActive {
				t.Fatal("normal DNS did not resume")
			}
		})
	}
}

func (f *fakeSystem) Name() string { return "fake" }
func (f *fakeSystem) Supported() error {
	f.mu.Lock()
	f.checks++
	f.mu.Unlock()
	return nil
}
func (f *fakeSystem) Prepare() (string, error) { return "127.0.0.1:0", nil }
func (f *fakeSystem) Route(addr string, zones []string, all bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.zones, f.all, f.addr = slices.Clone(zones), all, addr
	f.routed++
	return nil
}
func (f *fakeSystem) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zones = nil
	f.cleared++
	return nil
}
func (f *fakeSystem) Upstreams() []netip.AddrPort {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []netip.AddrPort{f.upstream}
}

// setUpstream replaces this computer's server.
func (f *fakeSystem) setUpstream(ap netip.AddrPort) {
	f.mu.Lock()
	f.upstream = ap
	f.mu.Unlock()
}

// routedAll reports whether every name is routed, and where.
func (f *fakeSystem) routedAll() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.all && f.zones != nil, f.addr
}

func (f *fakeSystem) state() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.zones), f.routed
}

// startUpstream serves www.et.net → 203.0.113.9 on loopback.
func startUpstream(t *testing.T) netip.AddrPort {
	t.Helper()
	up := &Server{Resolve: func(_ context.Context, q dnsmessage.Message) Result {
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30},
			Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}},
		}}
		return Result{Msg: m}
	}}
	addr, err := up.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(up.Close)
	return netip.MustParseAddrPort(addr)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestManagerLifecycle: nothing is routed until a network runs; the
// resolver then answers over UDP and TCP and forwards over the network;
// stopping the last network or turning DNS off clears the routing.
func TestManagerLifecycle(t *testing.T) {
	sys := &fakeSystem{upstream: startUpstream(t)}
	m := New(Options{Dir: t.TempDir(), System: sys})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()

	waitFor(t, "idle", func() bool { return m.Status().State == StateIdle })
	if z, _ := sys.state(); z != nil {
		t.Fatalf("routed %v with no network", z)
	}
	m.Registry().Set(Source{Network: "n1", Label: "home", LegacyZone: "et.net",
		Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})
	waitFor(t, "active", func() bool { return m.Status().State == StateActive })
	if z, _ := sys.state(); !slices.Equal(z, []string{Zone, "et.net"}) {
		t.Fatalf("routed %v", z)
	}
	listen := m.Status().Listen
	fwd := &Forwarder{}
	for _, tc := range []struct{ name, want string }{{"nas.home.mygo.internal", "10.126.126.2"}, {"www.et.net", "203.0.113.9"}} {
		got, _, err := fwd.Exchange(context.Background(), []netip.AddrPort{netip.MustParseAddrPort(listen)}, query(tc.name, dnsmessage.TypeA))
		if err != nil || !slices.Equal(addrs(got), []string{tc.want}) {
			t.Errorf("%s over the server: %v %v", tc.name, addrs(got), err)
		}
	}
	// TCP: the forwarder retries over TCP when a UDP answer is truncated;
	// ask over TCP directly.
	m2, err := fwd.roundTrip(context.Background(), "tcp", netip.MustParseAddrPort(listen), mustPack(t, query("nas.home.mygo.internal", dnsmessage.TypeA)), query("nas.home.mygo.internal", dnsmessage.TypeA))
	if err != nil || len(m2.Answers) != 1 {
		t.Errorf("tcp: %v %v", addrs(m2), err)
	}
	if st := m.Status(); len(st.Recent) < 2 || st.Recent[1].Rule != RuleUpstream {
		t.Errorf("query log %+v", st.Recent)
	}

	// Same zones after a record change: no new routing.
	_, before := sys.state()
	m.Registry().Set(Source{Network: "n1", Label: "home", LegacyZone: "et.net",
		Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.3")}}})
	time.Sleep(50 * time.Millisecond)
	if _, after := sys.state(); after != before {
		t.Errorf("rerouted on a record change (%d → %d)", before, after)
	}

	m.Registry().Remove("n1")
	waitFor(t, "idle again", func() bool { return m.Status().State == StateIdle })
	if z, _ := sys.state(); z != nil {
		t.Errorf("still routed %v after the last network stopped", z)
	}

	m.Registry().Set(Source{Network: "n1", Label: "home", Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})
	waitFor(t, "active", func() bool { return m.Status().State == StateActive })
	if err := m.SetSettings(Settings{Off: true}); err != nil {
		t.Fatal(err)
	}
	// Applied before SetSettings returns (the CLI printed the old state
	// on a real run otherwise).
	if st := m.Status().State; st != StateOff {
		t.Fatalf("state right after turning DNS off: %s", st)
	}
	if z, _ := sys.state(); z != nil {
		t.Errorf("still routed %v after turning DNS off", z)
	}
	cancel()
	<-done
}

// TestManagerRouteFailure: a routing failure is reported and leaves nothing
// routed or served.
func TestManagerRouteFailure(t *testing.T) {
	sys := &fakeSystem{failWith: context.DeadlineExceeded}
	m := New(Options{System: sys})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	m.Registry().Set(Source{Network: "n1", Label: "home", Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.1.1.2")}}})
	waitFor(t, "failed", func() bool { return m.Status().State == StateFailed })
	if st := m.Status(); st.Listen != "" || st.Error == "" {
		t.Errorf("status after failure: %+v", st)
	}
}

// TestForwarderSilentFirstServer: a first server that never answers
// (verified on Windows: an adapter's DNS server that timed out made every
// forwarded name fail) costs a fraction of a second, not the query.
func TestForwarderSilentFirstServer(t *testing.T) {
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	good := startUpstream(t)
	f := &Forwarder{}
	start := time.Now()
	m, from, err := f.Exchange(context.Background(), []netip.AddrPort{netip.MustParseAddrPort(silent.LocalAddr().String()), good}, query("www.et.net", dnsmessage.TypeA))
	if err != nil || from != good || len(m.Answers) != 1 {
		t.Fatalf("answer %v from %v: %v", addrs(m), from, err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
}

func TestSettingsValidate(t *testing.T) {
	bad := []Settings{
		{Upstreams: []string{"dns.google"}},
		{Rules: []ForwardRule{{Suffix: "corp", Servers: nil}}},
		{Rules: []ForwardRule{{Suffix: "x.mygo.internal", Servers: []string{"10.0.0.1"}}}},
		{Rules: []ForwardRule{{Suffix: "bad domain", Servers: []string{"10.0.0.1"}}}},
	}
	for _, s := range bad {
		if s.Validate() == nil {
			t.Errorf("%+v accepted", s)
		}
	}
	good := Settings{Upstreams: []string{"1.1.1.1", "[2606:4700::1111]:53"}, Rules: []ForwardRule{{Suffix: "corp.example.", Servers: []string{"10.0.0.1:5353"}}}}
	if err := good.Validate(); err != nil {
		t.Error(err)
	}
}

func mustPack(t *testing.T, m dnsmessage.Message) []byte {
	t.Helper()
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestManagerRetryTimerDisarmedWhenHealthy verifies that Manager.Run disarms
// its retry timer in StateIdle and StateActive, arms it in StateFailed to
// recover automatically, and disarms it again once recovery succeeds.
func TestManagerRetryTimerDisarmedWhenHealthy(t *testing.T) {
	sys := &fakeSystem{upstream: startUpstream(t)}
	m := New(Options{Dir: t.TempDir(), System: sys, RetryEvery: 15 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	waitFor(t, "initial idle sync", func() bool { return m.syncCount.Load() >= 1 && m.Status().State == StateIdle })
	idleSyncs := m.syncCount.Load()
	time.Sleep(60 * time.Millisecond)
	if after := m.syncCount.Load(); after != idleSyncs {
		t.Fatalf("idle retry timer woke sync: %d -> %d", idleSyncs, after)
	}

	// Simulate routing failure: manager enters StateFailed and retries.
	sys.mu.Lock()
	sys.failWith = errors.New("temporary route error")
	sys.mu.Unlock()
	m.Registry().Set(Source{Network: "n1", Label: "home",
		Hosts: []Host{{Name: "nas", IPv4: netip.MustParseAddr("10.126.126.2")}}})
	waitFor(t, "failed", func() bool { return m.Status().State == StateFailed })
	failedSyncs := m.syncCount.Load()
	waitFor(t, "retry tick while failed", func() bool { return m.syncCount.Load() > failedSyncs })

	// Clear the error: retry timer recovers automatically to StateActive.
	sys.mu.Lock()
	sys.failWith = nil
	sys.mu.Unlock()
	waitFor(t, "recovered active", func() bool { return m.Status().State == StateActive })

	// Once active, retry timer must disarm (no further periodic syncs).
	activeSyncs := m.syncCount.Load()
	time.Sleep(60 * time.Millisecond)
	if after := m.syncCount.Load(); after != activeSyncs {
		t.Fatalf("active retry timer woke sync: %d -> %d", activeSyncs, after)
	}
}

// TestPriorityPTRAndResolveHost verifies that SetPriority breaks reverse PTR
// ties for colliding IPs across networks and ResolveHost returns owning network
// hints while keeping unknown private names from leaking upstream.
func TestPriorityPTRAndResolveHost(t *testing.T) {
	m := New(Options{})
	ip := netip.MustParseAddr("10.126.126.5")
	m.Registry().Set(Source{
		Network: "net-a", Label: "alpha",
		Prefixes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		Hosts:    []Host{{Name: "nas", IPv4: ip}},
	})
	m.Registry().Set(Source{
		Network: "net-b", Label: "beta",
		Prefixes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		Hosts:    []Host{{Name: "nas", IPv4: ip}},
	})
	// Default alphabetical: nas.alpha.mygo.internal wins PTR.
	if got := m.Registry().Table().ptr[ip]; got != "nas.alpha.mygo.internal" {
		t.Fatalf("default PTR = %q, want nas.alpha.mygo.internal", got)
	}
	// Put net-b ahead of net-a: nas.beta.mygo.internal now wins PTR.
	m.SetPriority([]string{"net-b", "net-a"})
	if got := m.Registry().Table().ptr[ip]; got != "nas.beta.mygo.internal" {
		t.Fatalf("prioritized PTR = %q, want nas.beta.mygo.internal", got)
	}
	// ResolveHost returns the exact owning network hint for disambiguating colliding IPs.
	addrs, netID, handled := m.ResolveHost(context.Background(), "nas.beta.mygo.internal")
	if !handled || netID != "net-b" || !slices.Equal(addrs, []netip.Addr{ip}) {
		t.Fatalf("ResolveHost(beta) = (%v, %q, %v), want ([%s], net-b, true)", addrs, netID, handled, ip)
	}
	// Unknown private mygo.internal name is handled (NXDOMAIN) and never leaked.
	addrs, netID, handled = m.ResolveHost(context.Background(), "missing.beta.mygo.internal")
	if !handled || len(addrs) != 0 {
		t.Fatalf("ResolveHost(missing private) = (%v, %q, %v), want ([], _, true)", addrs, netID, handled)
	}
	// Unrelated public name with no system upstreams returns handled=false.
	addrs, _, handled = m.ResolveHost(context.Background(), "example.com")
	if handled || len(addrs) != 0 {
		t.Fatalf("ResolveHost(public without upstreams) = (%v, %v), want ([], false)", addrs, handled)
	}
}
