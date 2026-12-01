package dnsmanager

import (
	"context"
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
	upstream netip.AddrPort
	failWith error
}

func (f *fakeSystem) Name() string             { return "fake" }
func (f *fakeSystem) Supported() error         { return nil }
func (f *fakeSystem) Prepare() (string, error) { return "127.0.0.1:0", nil }
func (f *fakeSystem) Route(addr string, zones []string, all bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.zones, f.all = slices.Clone(zones), all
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
func (f *fakeSystem) Upstreams() []netip.AddrPort { return []netip.AddrPort{f.upstream} }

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
