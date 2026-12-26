package dnsmanager

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// TestLegacyMulticastScope preserves configured hosts without routing the entire multicast namespace.
func TestLegacyMulticastScope(t *testing.T) {
	m := New(Options{})
	m.Registry().Set(Source{Network: "home", LegacyZone: "local", Hosts: []Host{{Name: "printer", IPv4: a("10.0.1.2")}}})
	zones := m.Registry().Table().Zones
	if slices.Contains(zones, "local") || !slices.Contains(zones, "printer.local") {
		t.Fatal(zones)
	}
	if ips, _, handled := m.ResolveHost(t.Context(), "PRINTER.local."); !handled || !slices.Equal(ips, []netip.Addr{a("10.0.1.2")}) {
		t.Fatal(ips, handled)
	}
	if ips, _, handled := m.ResolveHost(t.Context(), "other.LOCAL"); !handled || len(ips) != 0 || m.Metrics().UpstreamRequests != 0 {
		t.Fatal(ips, handled)
	}
}

// TestPrivateWirePolicy counts packets across both listener transports, including catch-all probes.
func TestPrivateWirePolicy(t *testing.T) {
	var hits atomic.Int32
	sys := &fakeSystem{upstream: startFixedUpstream(t, [4]byte{192, 0, 2, 1}, 0, dnsmessage.RCodeSuccess, &hits)}
	m := runCatchAll(t, sys)
	_, listen := sys.routedAll()
	ap := netip.MustParseAddrPort(listen)
	before := hits.Load()
	if before != 2 || m.Metrics().ProbeRequests != 2 || m.Metrics().UpstreamRequests != 0 {
		t.Fatalf("probe accounting %d %+v", before, m.Metrics())
	}
	f := new(Forwarder)
	for _, name := range []string{
		"Printer.LoCaL", "local", "1.0.0.10.in-addr.arpa", "1.2.16.172.in-addr.arpa", "1.2.31.172.in-addr.arpa",
		"1.2.168.192.in-addr.arpa", "1.2.254.169.in-addr.arpa", "1.0.0.127.in-addr.arpa",
		"1.2.64.100.in-addr.arpa", "1.2.127.100.in-addr.arpa", "1.2.73.100.IN-ADDR.ARPA",
		"d.f.ip6.arpa", "c.f.ip6.arpa", "8.e.f.ip6.arpa", "b.e.f.ip6.arpa", "1." + strings.Repeat("0.", 31) + "ip6.arpa",
	} {
		for _, typ := range []dnsmessage.Type{dnsmessage.TypePTR, dnsmessage.TypeA, dnsmessage.TypeAAAA} {
			q := query(name, typ)
			for _, tcp := range []bool{false, true} {
				var msg dnsmessage.Message
				var err error
				if tcp {
					msg, err = f.askTCPWith(t.Context(), f.directDialFn(), ap, q)
				} else {
					msg, err = f.ask(t.Context(), ap, q)
				}
				if err != nil {
					t.Fatal(err)
				}
				if InZone(Canonical(name), "local") && (msg.Header.RCode != dnsmessage.RCodeRefused || msg.Header.Authoritative || len(msg.Authorities) != 0) {
					t.Errorf("cached or forwarded multicast name %s", name)
				}
			}
		}
	}
	if ips, _, handled := m.ResolveHost(t.Context(), "printer.local."); !handled || len(ips) != 0 {
		t.Fatal("private name escaped internal lookup")
	}
	if hits.Load() != before || m.Metrics().UpstreamRequests != 0 {
		t.Fatal("local traffic reached upstream")
	}
	for _, n := range []string{"x.local.example", "1.2.63.100.in-addr.arpa", "1.2.128.100.in-addr.arpa", "1.2.32.172.in-addr.arpa"} {
		if _, err := m.Query(t.Context(), n, "PTR"); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != before+4 || m.Metrics().UpstreamRequests != 4 {
		t.Fatalf("public controls %d %+v", hits.Load(), m.Metrics())
	}
}

// TestPrivateDelegation distinguishes a named partition from broad forwarding and a default tailnet.
func TestPrivateDelegation(t *testing.T) {
	reg := twoNetworks(t, "")
	servers := []string{"10.1.0.53"}
	reg.Set(Source{Network: "corp", Tailnet: &Tailnet{
		Names:     map[string][]netip.Addr{"peer.example": {a("100.70.0.2")}},
		Routes:    []SplitRoute{{Suffix: "7.70.100.in-addr.arpa", Servers: servers}, {Suffix: "arpa", Servers: servers}},
		Resolvers: servers, ExitDNS: []string{"https://example.invalid"},
	}})
	up := new(fakeUpstream)
	r := Resolver{Table: reg.Table, Exchange: up, TailnetUpstream: "corp", Rules: []ForwardRule{{"arpa", servers}, {"local", servers}, {"corp.local", servers}, {"7.168.192.in-addr.arpa", servers}}}
	for _, tc := range []struct {
		name string
		rule Rule
	}{
		{"x.local", RulePrivate}, {"x.corp.local", RuleForward},
		{"1.7.168.192.in-addr.arpa", RuleForward}, {"2.7.70.100.in-addr.arpa", RuleSplit},
		{"2.0.70.100.in-addr.arpa", RuleReverse}, {"3.0.70.100.in-addr.arpa", RulePrivate},
		{"2." + strings.Repeat("0.", 29) + "D.F.IP6.ARPA", RuleReverse},
		{"3." + strings.Repeat("0.", 29) + "D.F.IP6.ARPA", RulePrivate},
	} {
		res := r.Resolve(t.Context(), query(tc.name, dnsmessage.TypePTR))
		if res.Rule != tc.rule {
			t.Errorf("%s got %s", tc.name, res.Rule)
		}
		if tc.rule == RuleReverse {
			q := query(tc.name, dnsmessage.TypeA)
			m := r.Resolve(t.Context(), q).Msg
			if m.Header.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 || len(m.Authorities) != 1 {
				t.Error("missing NODATA", tc.name)
			}
		}
	}
	if len(up.asked) != 3 {
		t.Fatal(up.asked)
	}
}

// TestDelegatedWirePTR verifies private traffic reaches only the named
// partition's server, even with the default forwarding path enabled.
func TestDelegatedWirePTR(t *testing.T) {
	var ordinary, enterprise atomic.Int32
	defaults := startFixedUpstream(t, [4]byte{192, 0, 2, 1}, 0, dnsmessage.RCodeSuccess, &ordinary)
	const zone = "9.168.192.in-addr.arpa"
	srv := &Server{Resolve: func(_ context.Context, q dnsmessage.Message) Result {
		enterprise.Add(1)
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, TTL: 10}, Body: &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("router.corp.example.")}}}
		return Result{Msg: m}
	}}
	addr, err := srv.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	m := New(Options{SystemUpstreams: func() []netip.AddrPort { return []netip.AddrPort{defaults} }})
	if err := m.SetSettings(Settings{All: true, Rules: []ForwardRule{{Suffix: zone, Servers: []string{addr}}}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1." + zone, "1.9.168.192.IN-ADDR.ARPA."} {
		res, err := m.Query(t.Context(), name, "PTR")
		if err != nil || !slices.Equal(res.Answers, []string{"router.corp.example"}) {
			t.Fatal(err, res.Answers)
		}
	}
	missing := m.resolve(t.Context(), query("1.8.168.192.in-addr.arpa", dnsmessage.TypePTR)).Msg
	if missing.Header.RCode != dnsmessage.RCodeNameError || len(missing.Authorities) != 1 || missing.Authorities[0].Header.Name.String() != "168.192.in-addr.arpa." || missing.Authorities[0].Header.TTL > 5 {
		t.Fatal("wrong local negative")
	}
	if ordinary.Load() != 0 || enterprise.Load() != 1 || m.Metrics().CacheHits != 1 {
		t.Fatal(ordinary.Load(), enterprise.Load(), m.Metrics())
	}
}

// TestSharedWireQuery cancels the first caller after a second joins a cold request.
func TestSharedWireQuery(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	up := &Server{Resolve: func(ctx context.Context, q dnsmessage.Message) Result {
		hits.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return Result{Msg: reply(q, dnsmessage.RCodeNameError)}
	}}
	addr, err := up.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	servers := []netip.AddrPort{netip.MustParseAddrPort(addr)}
	f := new(Forwarder)
	ask := func(ctx context.Context, id uint16) error {
		q := query("cold.example", dnsmessage.TypeA)
		q.Header.ID = id
		m, _, err := f.Exchange(ctx, servers, q)
		if err == nil && (m.Header.ID != id || m.Header.RCode != dnsmessage.RCodeNameError) {
			return errors.New("wrong waiter response")
		}
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- ask(ctx, 1) }()
	waitFor(t, "first packet", func() bool { return hits.Load() == 1 })
	go func() { second <- ask(t.Context(), 2) }()
	waitFor(t, "second caller", func() bool { return f.Metrics().Coalesced == 1 })
	cancel()
	if !errors.Is(<-first, context.Canceled) {
		t.Fatal("lost caller cancellation")
	}
	close(release)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := ask(t.Context(), 3); err != nil || hits.Load() != 2 {
		t.Fatal("negative without SOA persisted", err, hits.Load())
	}
}

// TestCacheViews checks real upstream counts and transaction IDs across different query flags.
func TestCacheViews(t *testing.T) {
	var hits atomic.Int32
	ap := startFixedUpstream(t, [4]byte{192, 0, 2, 1}, 0, dnsmessage.RCodeSuccess, &hits)
	groups := buildResolvedGroups([]UpstreamEntry{{Kind: UpstreamSystem}}, []netip.AddrPort{ap})
	f := new(Forwarder)
	for i := range 10 {
		q := query("view.example", dnsmessage.TypeA)
		q.Header.ID = uint16(i)
		q.Header.CheckingDisabled = i >= 2
		if i >= 4 {
			q.Questions[0].Class = dnsmessage.ClassANY
		}
		if i >= 6 {
			var h dnsmessage.ResourceHeader
			if err := h.SetEDNS0(1232, dnsmessage.RCodeSuccess, i >= 8); err != nil {
				t.Fatal(err)
			}
			q.Additionals = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.OPTResource{}}}
		}
		res, err := f.ExchangeGroups(t.Context(), groups, StrategyStrict, q)
		if err != nil || res.Msg.Header.ID != uint16(i) {
			t.Fatal(i, err)
		}
		if len(res.Msg.Answers) != 1 || res.Msg.Answers[0].Header.TTL == 0 {
			t.Fatal("lost or aliased answer", i)
		}
		res.Msg.Answers[0].Header.TTL = 0
	}
	if hits.Load() != 5 || f.Metrics().CacheHits != 5 {
		t.Fatal(hits.Load(), f.Metrics())
	}
}

// TestPrivateInstanceRoutes exercises the manager's instance adapter for
// both global and exit DNS, with an explicit private split as a control.
func TestPrivateInstanceRoutes(t *testing.T) {
	for _, global := range []string{"", "corp"} {
		var calls []string
		m := New(Options{Instance: func(id string) Exchanger { return recorder{name: id, addr: a("192.0.2.1"), asked: &calls} }})
		if err := m.SetSettings(Settings{TailnetUpstream: global}); err != nil {
			t.Fatal(err)
		}
		src := tailnetSource("corp", "corp.example", true, SplitRoute{Suffix: "7.168.192.in-addr.arpa", Servers: []string{"10.1.0.53"}})
		src.Tailnet.ExitDNS = []string{"https://example.invalid"}
		m.Registry().Set(src)
		for _, name := range []string{"host.local", "3.2.168.192.in-addr.arpa", "c.f.ip6.arpa", "1.7.168.192.in-addr.arpa", "public.example"} {
			if _, err := m.Query(t.Context(), name, "PTR"); err != nil {
				t.Fatal(err)
			}
		}
		if len(calls) != 2 || m.Metrics().UpstreamRequests != 2 {
			t.Fatal(global, calls, m.Metrics())
		}
	}
}

// TestFlushDuringFlight keeps late completions out of the current cache.
func TestFlushDuringFlight(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	up := &Server{Resolve: func(ctx context.Context, q dnsmessage.Message) Result {
		n := hits.Add(1)
		if n == 1 {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30}, Body: &dnsmessage.AResource{A: [4]byte{192, 0, 2, byte(n)}}}}
		return Result{Msg: m}
	}}
	addr, err := up.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	f := new(Forwarder)
	ask := func() string {
		m, _, err := f.Exchange(t.Context(), []netip.AddrPort{netip.MustParseAddrPort(addr)}, query("generation.example", dnsmessage.TypeA))
		if err != nil {
			return err.Error()
		}
		return strings.Join(addrsOf(m), ",")
	}
	old := make(chan string, 1)
	go func() { old <- ask() }()
	waitFor(t, "old exchange", func() bool { return hits.Load() == 1 })
	f.Flush()
	fresh := ask()
	close(release)
	if previous := <-old; previous != "192.0.2.1" || fresh != "192.0.2.2" || ask() != fresh || hits.Load() != 2 {
		t.Fatal(previous, fresh, hits.Load())
	}
}

// stalledProbe simulates a native call outliving its context.
type stalledProbe struct {
	*fakeSystem
	release chan struct{}
	calls   atomic.Int32
	answer  func(string)
}

// Probe stays occupied until the simulated OS releases it.
func (p *stalledProbe) Probe(_ context.Context, name string) {
	if p.calls.Add(1) == 1 {
		<-p.release
	}
	p.answer(name)
}

// TestProbeSlot ensures retries cannot start a second blocked system call.
func TestProbeSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &stalledProbe{fakeSystem: new(fakeSystem), release: make(chan struct{})}
		m := New(Options{System: p, RetryEvery: time.Minute})
		p.answer = func(name string) {
			m.logQuery(dnsmessage.Question{Name: dnsmessage.MustNewName(name + ".")}, Result{}, 0)
		}
		first := m.probeSystem()
		time.Sleep(m.retryInterval() + time.Second)
		blocked := m.probeSystem()
		close(p.release)
		synctest.Wait()
		if first || blocked || p.calls.Load() != 1 || m.Metrics().SystemProbes != 1 {
			t.Fatal("probe overlap", p.calls.Load())
		}
		if !m.probeSystem() || !m.probeSystem() || p.calls.Load() != 2 {
			t.Fatal("probe did not recover or reuse success")
		}
		synctest.Wait()
		time.Sleep(m.retryInterval())
		if !m.probeSystem() || p.calls.Load() != 3 {
			t.Fatal("expired success reused")
		}
	})
}

// TestRouteIdentity checks zone normalization and listener migration at the adapter boundary.
func TestRouteIdentity(t *testing.T) {
	sys := new(fakeSystem)
	m := New(Options{System: sys})
	for i, addr := range []string{"127.0.0.1:53", "127.0.0.1:53", "127.0.0.2:53"} {
		zones := []string{"a.example", "b.example"}
		if i == 0 {
			zones = []string{"B.example.", "a.example", "a.example"}
		}
		if err := m.route(addr, zones, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, calls := sys.state(); calls != 2 {
		t.Fatal(calls)
	}
	if _, addr := sys.routedAll(); addr != "127.0.0.2:53" {
		t.Fatal(addr)
	}
}

// replacingSystem models adapters whose Route also removes obsolete rules.
type replacingSystem struct{ fakeSystem }

// reconcilesStartup lets the first route absorb crash recovery.
func (*replacingSystem) reconcilesStartup() {}

// TestStartupRoute avoids withdrawing and reinstalling a matching live policy.
func TestStartupRoute(t *testing.T) {
	sys := new(replacingSystem)
	m := New(Options{System: sys})
	m.Registry().Set(Source{Network: "home", Label: "home"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	waitFor(t, "startup reconciliation", func() bool { return m.State() == StateActive })
	cancel()
	<-done
	if sys.cleared != 1 || sys.routed != 1 {
		t.Fatal(sys.cleared, sys.routed)
	}
}
