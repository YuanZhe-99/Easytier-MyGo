package dnsmanager

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestParseUpstreamAndValidation(t *testing.T) {
	good := []struct {
		raw   string
		proto UpstreamProto
		port  uint16
		boot  bool
	}{
		{"1.1.1.1", ProtoUDP, 53, false},
		{"8.8.8.8:5353", ProtoUDP, 5353, false},
		{"[2606:4700:4700::1111]:53", ProtoUDP, 53, false},
		{"udp://1.1.1.1:53", ProtoUDP, 53, false},
		{"tcp://8.8.8.8", ProtoTCP, 53, false},
		{"tls://1.1.1.1", ProtoDoT, 853, false},
		{"tls://dns.google:853", ProtoDoT, 853, true},
		{"tls://dns.alidns.com", ProtoDoT, 853, true},
		{"https://1.1.1.1/dns-query", ProtoDoH, 443, false},
		{"https://dns.google/dns-query", ProtoDoH, 443, true},
		{"https://dns.alidns.com:8443/dns-query", ProtoDoH, 8443, true},
		{"127.0.0.1:5353", ProtoUDP, 5353, false}, // local non-53 forwarder allowed
	}
	for _, tc := range good {
		p, err := ParseUpstream(tc.raw)
		if err != nil {
			t.Errorf("ParseUpstream(%q): unexpected error: %v", tc.raw, err)
			continue
		}
		if p.Proto != tc.proto || p.Port != tc.port || p.NeedsBootstrap() != tc.boot {
			t.Errorf("ParseUpstream(%q) = %+v, want proto=%s port=%d boot=%v", tc.raw, p, tc.proto, tc.port, tc.boot)
		}
	}

	bad := []string{
		"",
		"dns.google",
		"http://1.1.1.1/dns-query",
		"quic://dns.adguard-dns.com",
		"127.0.0.1",
		"127.0.0.1:53",
		"127.0.0.153:53",
		"169.254.53.53:53",
		"100.100.100.100",
		"100.100.100.101",
		"0.0.0.0",
		"tcp://dns.google",
		"tls://dns.google/path",
		"https://user:pass@dns.google/dns-query",
	}
	for _, raw := range bad {
		if p, err := ParseUpstream(raw); err == nil {
			t.Errorf("ParseUpstream(%q) accepted as %+v, want error", raw, p)
		}
	}

	// ValidateUpstreamList rejects duplicate system entries and invalid bootstrap usage.
	if err := ValidateUpstreamList([]UpstreamEntry{{Kind: UpstreamSystem}, {Kind: UpstreamSystem}}); err == nil {
		t.Error("duplicate system entries accepted")
	}
	if err := ValidateUpstreamList([]UpstreamEntry{{Kind: UpstreamCustom, Address: "1.1.1.1", Bootstrap: "8.8.8.8"}}); err == nil {
		t.Error("bootstrap on plain IP accepted")
	}
	if err := ValidateUpstreamList([]UpstreamEntry{{Kind: UpstreamCustom, Address: "https://dns.google/dns-query", Bootstrap: "8.8.8.8"}}); err != nil {
		t.Errorf("valid DoH with bootstrap rejected: %v", err)
	}
}

func TestEffectiveUpstreamsDefaultAndLegacyMigration(t *testing.T) {
	// Default: single dynamic system entry.
	def := EffectiveUpstreams(Settings{})
	if len(def) != 1 || def[0].Kind != UpstreamSystem {
		t.Fatalf("default EffectiveUpstreams = %+v, want [system]", def)
	}
	// Legacy Settings.Upstreams migrates to direct custom entries.
	leg := EffectiveUpstreams(Settings{Upstreams: []string{"1.1.1.1", "8.8.8.8"}})
	if len(leg) != 2 || leg[0].Kind != UpstreamCustom || leg[0].Address != "1.1.1.1" || leg[0].Route != RouteDirect {
		t.Fatalf("legacy EffectiveUpstreams = %+v", leg)
	}
}

func TestSelectWindowsUpstreams(t *testing.T) {
	ap := func(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }
	adapters := []winAdapterInfo{
		// Virtual proxy TUN listed FIRST by Windows with low metric (issue #6: songbird_tun).
		{Name: "songbird_tun", Desc: "Wintun Userspace Tunnel", IfType: winIfTypePropVirtual, HasDefaultGW: true, Metric: 5, Servers: []netip.AddrPort{ap("198.18.0.2:53")}},
		// Our own Fusion TUN adapter.
		{Name: "EasyTier MyGo", Desc: "Wintun", IfType: winIfTypePropVirtual, HasDefaultGW: false, Metric: 10, Servers: []netip.AddrPort{ap("100.100.100.53:53")}},
		// WSL virtual switch.
		{Name: "vEthernet (WSL)", Desc: "Hyper-V Virtual Ethernet Adapter", IfType: 6, HasDefaultGW: false, Metric: 15, Servers: []netip.AddrPort{ap("172.24.0.1:53")}},
		// Real Ethernet (lower metric than Wi-Fi).
		{Name: "Ethernet", Desc: "Intel Ethernet", IfType: 6, HasDefaultGW: true, Metric: 25, Servers: []netip.AddrPort{ap("192.168.1.1:53")}},
		// Real Wi-Fi (higher metric).
		{Name: "Wi-Fi", Desc: "Qualcomm Wi-Fi 7", IfType: 71, HasDefaultGW: true, Metric: 45, Servers: []netip.AddrPort{ap("192.168.1.2:53"), ap("192.168.1.1:53")}},
	}
	got := selectWindowsUpstreams(adapters)
	want := []netip.AddrPort{ap("192.168.1.1:53"), ap("192.168.1.2:53")}
	if !slices.Equal(got, want) {
		t.Fatalf("selectWindowsUpstreams = %v, want %v", got, want)
	}

	// Only virtual adapters available: still excludes EasyTier MyGo's own TUN, falls back to third-party.
	onlyVirt := []winAdapterInfo{
		{Name: "EasyTier MyGo", IfType: winIfTypePropVirtual, Servers: []netip.AddrPort{ap("100.100.100.53:53")}},
		{Name: "VMware Adapter", IfType: winIfTypePropVirtual, Metric: 20, Servers: []netip.AddrPort{ap("10.0.0.2:53")}},
	}
	got = selectWindowsUpstreams(onlyVirt)
	if !slices.Equal(got, []netip.AddrPort{ap("10.0.0.2:53")}) {
		t.Fatalf("virtual fallback = %v, want [10.0.0.2:53]", got)
	}
}

// startFixedUpstream runs a local UDP+TCP DNS server answering with ip after delay.
func startFixedUpstream(t *testing.T, ip [4]byte, delay time.Duration, rcode dnsmessage.RCode, hits *atomic.Int32) netip.AddrPort {
	t.Helper()
	srv := &Server{Resolve: func(_ context.Context, q dnsmessage.Message) Result {
		if hits != nil {
			hits.Add(1)
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		m := reply(q, rcode)
		if rcode == dnsmessage.RCodeSuccess {
			m.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30},
				Body:   &dnsmessage.AResource{A: ip},
			}}
		}
		return Result{Msg: m}
	}}
	addr, err := srv.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return netip.MustParseAddrPort(addr)
}

func TestStrategiesFallbackStrictParallelFastest(t *testing.T) {
	// 1) Fallback fails over past SERVFAIL on #1 to #2.
	s1 := startFixedUpstream(t, [4]byte{198, 51, 100, 1}, 0, dnsmessage.RCodeServerFailure, nil)
	s2 := startFixedUpstream(t, [4]byte{198, 51, 100, 2}, 0, dnsmessage.RCodeSuccess, nil)
	fwd := &Forwarder{Timeout: time.Second}
	groups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: s1.String(), Route: RouteDirect},
		{Kind: UpstreamCustom, Address: s2.String(), Route: RouteDirect},
	}, nil)
	res, err := fwd.ExchangeGroups(context.Background(), groups, StrategyFallback, query("fb.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.2"}) {
		t.Fatalf("fallback past SERVFAIL: res=%+v err=%v", res, err)
	}

	// 2) Strict waits for #1 even when #1 takes > stagger (300 ms) without querying #2.
	var hits1, hits2 atomic.Int32
	slowOK := startFixedUpstream(t, [4]byte{198, 51, 100, 10}, 420*time.Millisecond, dnsmessage.RCodeSuccess, &hits1)
	fastBackup := startFixedUpstream(t, [4]byte{198, 51, 100, 20}, 0, dnsmessage.RCodeSuccess, &hits2)
	strictGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: slowOK.String(), Route: RouteDirect},
		{Kind: UpstreamCustom, Address: fastBackup.String(), Route: RouteDirect},
	}, nil)
	res, err = fwd.ExchangeGroups(context.Background(), strictGroups, StrategyStrict, query("strict.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.10"}) {
		t.Fatalf("strict: res=%+v err=%v", res, err)
	}
	if hits2.Load() != 0 {
		t.Fatalf("strict queried backup server %d times while primary was still within timeout", hits2.Load())
	}

	// 3) Parallel races both at t=0 and returns the faster answer immediately.
	var pHits1, pHits2 atomic.Int32
	slowP := startFixedUpstream(t, [4]byte{198, 51, 100, 31}, 500*time.Millisecond, dnsmessage.RCodeSuccess, &pHits1)
	fastP := startFixedUpstream(t, [4]byte{198, 51, 100, 32}, 5*time.Millisecond, dnsmessage.RCodeSuccess, &pHits2)
	parGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: slowP.String(), Route: RouteDirect},
		{Kind: UpstreamCustom, Address: fastP.String(), Route: RouteDirect},
	}, nil)
	t0 := time.Now()
	res, err = fwd.ExchangeGroups(context.Background(), parGroups, StrategyParallel, query("par.example", dnsmessage.TypeA))
	elapsed := time.Since(t0)
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.32"}) {
		t.Fatalf("parallel: res=%+v err=%v", res, err)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("parallel took %v, expected immediate fast reply", elapsed)
	}

	// 4) Fastest measures both untried servers and then converges on the faster one.
	var fSlowHits, fFastHits atomic.Int32
	fSlow := startFixedUpstream(t, [4]byte{198, 51, 100, 41}, 120*time.Millisecond, dnsmessage.RCodeSuccess, &fSlowHits)
	fFast := startFixedUpstream(t, [4]byte{198, 51, 100, 42}, 5*time.Millisecond, dnsmessage.RCodeSuccess, &fFastHits)
	fastGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: fSlow.String(), Route: RouteDirect},
		{Kind: UpstreamCustom, Address: fFast.String(), Route: RouteDirect},
	}, nil)
	fwdFast := &Forwarder{Timeout: time.Second}
	// First two distinct names sample both untried servers.
	_, _ = fwdFast.ExchangeGroups(context.Background(), fastGroups, StrategyFastest, query("f1.example", dnsmessage.TypeA))
	_, _ = fwdFast.ExchangeGroups(context.Background(), fastGroups, StrategyFastest, query("f2.example", dnsmessage.TypeA))
	// Subsequent names should pick the faster server (#2) first.
	res, err = fwdFast.ExchangeGroups(context.Background(), fastGroups, StrategyFastest, query("f3.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.42"}) {
		t.Fatalf("fastest did not prefer lower-RTT server: res=%+v err=%v", res, err)
	}
}

func TestDynamicSystemPlaceholderFollowsNetworkSwitch(t *testing.T) {
	netA := startFixedUpstream(t, [4]byte{203, 0, 113, 1}, 0, dnsmessage.RCodeSuccess, nil)
	netB := startFixedUpstream(t, [4]byte{203, 0, 113, 2}, 0, dnsmessage.RCodeSuccess, nil)
	custom := startFixedUpstream(t, [4]byte{203, 0, 113, 9}, 0, dnsmessage.RCodeSuccess, nil)

	sys := &fakeSystem{upstream: netA}
	m := New(Options{Dir: t.TempDir(), System: sys})
	// Default has System first, Custom second.
	if err := m.SetSettings(Settings{
		UpstreamList: []UpstreamEntry{
			{Kind: UpstreamSystem},
			{Kind: UpstreamCustom, Address: custom.String(), Route: RouteDirect},
		},
	}); err != nil {
		t.Fatal(err)
	}

	q, err := m.Query(context.Background(), "switch.example", "A")
	if err != nil || !slices.Equal(q.Answers, []string{"203.0.113.1"}) {
		t.Fatalf("before network switch: %+v err=%v", q, err)
	}

	// Simulate switching Wi-Fi: system adapter DNS changes from netA to netB.
	sys.setUpstream(netB)
	q, err = m.Query(context.Background(), "switch.example", "A")
	if err != nil || !slices.Equal(q.Answers, []string{"203.0.113.2"}) {
		t.Fatalf("after network switch: %+v err=%v (expected dynamic system DNS to follow netB)", q, err)
	}

	// Reorder custom ahead of system.
	if err := m.SetSettings(Settings{
		UpstreamList: []UpstreamEntry{
			{Kind: UpstreamCustom, Address: custom.String(), Route: RouteDirect},
			{Kind: UpstreamSystem},
		},
	}); err != nil {
		t.Fatal(err)
	}
	q, err = m.Query(context.Background(), "switch.example", "A")
	if err != nil || !slices.Equal(q.Answers, []string{"203.0.113.9"}) {
		t.Fatalf("after reordering custom first: %+v err=%v", q, err)
	}
}

func makeSelfSignedTLS(t *testing.T, dnsNames []string, ips []net.IP) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-dns"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     dnsNames,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return cert, pool
}

func TestSecureDNSDoTAndDoHWithLoopFreeBootstrap(t *testing.T) {
	var dotHits, dohHits atomic.Int32
	cert, pool := makeSelfSignedTLS(t, []string{"dns.test.example"}, []net.IP{net.ParseIP("127.0.0.1")})

	// 1) Local DoT (RFC 7858) server.
	dotLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dotLn.Close() })
	go func() {
		for {
			c, err := dotLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var lenBuf [2]byte
				if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
					return
				}
				pkt := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
				if _, err := io.ReadFull(conn, pkt); err != nil {
					return
				}
				var q dnsmessage.Message
				if err := q.Unpack(pkt); err != nil {
					return
				}
				dotHits.Add(1)
				m := reply(q, dnsmessage.RCodeSuccess)
				m.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte{198, 51, 100, 77}},
				}}
				out, _ := m.Pack()
				frame := make([]byte, 2+len(out))
				binary.BigEndian.PutUint16(frame, uint16(len(out)))
				copy(frame[2:], out)
				_, _ = conn.Write(frame)
			}(c)
		}
	}()
	dotPort := dotLn.Addr().(*net.TCPAddr).Port

	// 2) Local DoH (RFC 8484) server.
	dohSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dohHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		var q dnsmessage.Message
		if err := q.Unpack(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
			Body:   &dnsmessage.AResource{A: [4]byte{198, 51, 100, 88}},
		}}
		out, _ := m.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(out)
	}))
	dohSrv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	dohSrv.StartTLS()
	t.Cleanup(dohSrv.Close)
	dohPort := dohSrv.Listener.Addr().(*net.TCPAddr).Port

	// 3) Bootstrap server answering "dns.test.example" -> 127.0.0.1 (never touching OS DNS).
	bootSrv := startFixedUpstream(t, [4]byte{127, 0, 0, 1}, 0, dnsmessage.RCodeSuccess, nil)

	fwd := &Forwarder{
		Timeout:            2 * time.Second,
		TLSConfig:          &tls.Config{RootCAs: pool},
		BootstrapUpstreams: func() []netip.AddrPort { return []netip.AddrPort{bootSrv} },
	}

	// Hostname DoT resolved via automatic direct bootstrap (no OS DNS!).
	dotGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "tls://dns.test.example:" + itoa(dotPort), Route: RouteDirect},
	}, nil)
	res, err := fwd.ExchangeGroups(context.Background(), dotGroups, StrategyFallback, query("dot.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.77"}) {
		t.Fatalf("DoT with auto bootstrap: res=%+v err=%v", res, err)
	}

	// Hostname DoH resolved via explicit manual Bootstrap IP (bypassing even system DNS!).
	fwd.BootstrapUpstreams = nil
	dohGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "https://dns.test.example:" + itoa(dohPort) + "/dns-query", Bootstrap: "127.0.0.1", Route: RouteDirect},
	}, nil)
	res, err = fwd.ExchangeGroups(context.Background(), dohGroups, StrategyFallback, query("doh.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.88"}) {
		t.Fatalf("DoH with explicit bootstrap: res=%+v err=%v", res, err)
	}
	for _, groups := range [][]ResolvedGroup{dotGroups, dohGroups} {
		r := Resolver{Table: NewRegistry("", nil).Table, Exchange: fwd, UpstreamGroups: func() []ResolvedGroup { return groups }}
		for _, name := range []string{"printer.local", "2.0.64.100.in-addr.arpa", "d.f.ip6.arpa"} {
			r.Resolve(t.Context(), query(name, dnsmessage.TypeA))
		}
	}
	if dotHits.Load() != 1 || dohHits.Load() != 1 || fwd.Metrics().UpstreamRequests != 3 {
		t.Fatal(dotHits.Load(), dohHits.Load(), fwd.Metrics())
	}
}

type fakeExitDialer struct {
	mu          sync.Mutex
	tcpOnly     bool
	unavailable bool
	exitTarget  netip.AddrPort
	globalNet   string
	globalNode  string
	calls       []string
}

func (f *fakeExitDialer) ActiveGlobalExit() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.globalNet, f.globalNode
}

func (f *fakeExitDialer) DialExit(ctx context.Context, networkID, exitNode, proto, addr string) (net.Conn, string, error) {
	f.mu.Lock()
	tcpOnly, unavail, target := f.tcpOnly, f.unavailable, f.exitTarget
	if networkID == "" {
		networkID, exitNode = f.globalNet, f.globalNode
	}
	f.calls = append(f.calls, proto+":"+networkID+":"+exitNode+"->"+addr)
	f.mu.Unlock()
	if unavail || networkID == "" {
		return nil, "", ErrExitUnavailable
	}
	if tcpOnly && proto == "udp" {
		return nil, networkID, ErrExitTCPOnly
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, proto, target.String())
	return c, networkID, err
}

func TestExitRouteTCPUpgradeAndDirectFallback(t *testing.T) {
	exitSrv := startFixedUpstream(t, [4]byte{198, 51, 100, 50}, 0, dnsmessage.RCodeSuccess, nil)
	directSrv := startFixedUpstream(t, [4]byte{198, 51, 100, 60}, 0, dnsmessage.RCodeSuccess, nil)

	ex := &fakeExitDialer{tcpOnly: true, exitTarget: exitSrv}
	directCalled := atomic.Int32{}
	fwd := &Forwarder{
		Timeout: time.Second,
		DirectDial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			directCalled.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, directSrv.String())
		},
		ExitDial: ex,
	}

	groups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "1.1.1.1:53", Route: RouteExit, ExitNetwork: "net-exit", ExitNode: "10.126.126.5"},
	}, nil)

	// 1) Exit available (EasyTier TCP-only): upgrades UDP -> TCP via exit, zero direct dials!
	private := Resolver{Table: NewRegistry("", nil).Table, Exchange: fwd, UpstreamGroups: func() []ResolvedGroup { return groups }}
	for _, name := range []string{"printer.local", "3.2.64.100.in-addr.arpa"} {
		private.Resolve(t.Context(), query(name, dnsmessage.TypePTR))
	}
	if fwd.Metrics().UpstreamRequests != 0 || len(ex.calls) != 0 {
		t.Fatal("unexpected exit traffic")
	}
	res, err := fwd.ExchangeGroups(context.Background(), groups, StrategyFallback, query("via-exit.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.50"}) || res.Network != "net-exit" || res.DirectFallback {
		t.Fatalf("via exit TCP upgrade: res=%+v err=%v", res, err)
	}
	if directCalled.Load() != 0 {
		t.Fatalf("direct dial called %d times while exit was healthy", directCalled.Load())
	}

	// 2) Exit unavailable: automatically falls back to direct and sets DirectFallback=true!
	ex.mu.Lock()
	ex.unavailable = true
	ex.mu.Unlock()
	res, err = fwd.ExchangeGroups(context.Background(), groups, StrategyFallback, query("fallback.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.60"}) || !res.DirectFallback || res.Network != "" {
		t.Fatalf("exit unavailable direct fallback: res=%+v err=%v", res, err)
	}
	if directCalled.Load() == 0 {
		t.Fatal("expected direct dial fallback when exit was unavailable")
	}

	// 3) Custom direct entry bypasses Tailscale global t.exitDNS!
	var reg = NewRegistry("", nil)
	reg.Set(Source{
		Network: "ts1", Title: "Tailnet", Label: "ts",
		Tailnet: &Tailnet{ExitDNS: []string{"http://100.64.0.2:41000/dns-query"}},
	})
	directGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "223.5.5.5:53", Route: RouteDirect},
	}, nil)
	r := &Resolver{
		Table:              reg.Table,
		UpstreamGroups:     func() []ResolvedGroup { return directGroups },
		HasCustomUpstreams: true,
		Exchange:           fwd,
	}
	ans := r.Resolve(context.Background(), query("direct-bypass-exit.example", dnsmessage.TypeA))
	if ans.Rule != RuleUpstream || !slices.Equal(addrsOf(ans.Msg), []string{"198.51.100.60"}) {
		t.Fatalf("custom direct entry was hijacked by global exitDNS: %+v", ans)
	}
}

func TestDoHPooledExitPreservesNetworkAndIsolatesGlobalSwitch(t *testing.T) {
	cert, pool := makeSelfSignedTLS(t, []string{"dns.test.example"}, []net.IP{net.ParseIP("127.0.0.1")})
	dohSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var q dnsmessage.Message
		if err := q.Unpack(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
			Body:   &dnsmessage.AResource{A: [4]byte{198, 51, 100, 99}},
		}}
		out, _ := m.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(out)
	}))
	dohSrv.EnableHTTP2 = true
	dohSrv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	dohSrv.StartTLS()
	t.Cleanup(dohSrv.Close)
	dohAddr := netip.MustParseAddrPort(dohSrv.Listener.Addr().String())

	ex := &fakeExitDialer{exitTarget: dohAddr, globalNet: "net-a", globalNode: "node-a"}
	fwd := &Forwarder{
		Timeout:   2 * time.Second,
		TLSConfig: &tls.Config{RootCAs: pool},
		ExitDial:  ex,
	}

	// 1) Explicit exit: two uncached queries reuse one HTTP/2 connection and
	//    BOTH must preserve res.Network == "net-explicit".
	explicit := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "https://dns.test.example:" + itoa(int(dohAddr.Port())) + "/dns-query", Route: RouteExit, ExitNetwork: "net-explicit", ExitNode: "node-1"},
	}, nil)
	r1, err := fwd.ExchangeGroups(context.Background(), explicit, StrategyFallback, query("pool1.example", dnsmessage.TypeA))
	if err != nil || r1.Network != "net-explicit" || r1.DirectFallback {
		t.Fatalf("first DoH exit query: res=%+v err=%v", r1, err)
	}
	r2, err := fwd.ExchangeGroups(context.Background(), explicit, StrategyFallback, query("pool2.example", dnsmessage.TypeA))
	if err != nil || r2.Network != "net-explicit" || r2.DirectFallback {
		t.Fatalf("second pooled DoH exit query lost network attribution: res=%+v err=%v", r2, err)
	}
	ex.mu.Lock()
	explicitDials := len(ex.calls)
	ex.mu.Unlock()
	if explicitDials != 1 {
		t.Fatalf("expected HTTP/2 pool reuse (1 dial), got %d dials", explicitDials)
	}

	// 2) Follow-global exit: switching ActiveGlobalExit from net-a to net-b
	//    must isolate the HTTP/2 pool and dial net-b rather than reusing net-a.
	globalGroups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: "https://dns.test.example:" + itoa(int(dohAddr.Port())) + "/dns-query", Route: RouteExit},
	}, nil)
	g1, err := fwd.ExchangeGroups(context.Background(), globalGroups, StrategyFallback, query("glob1.example", dnsmessage.TypeA))
	if err != nil || g1.Network != "net-a" || g1.DirectFallback {
		t.Fatalf("global exit net-a: res=%+v err=%v", g1, err)
	}
	ex.mu.Lock()
	ex.globalNet, ex.globalNode = "net-b", "node-b"
	ex.mu.Unlock()
	g2, err := fwd.ExchangeGroups(context.Background(), globalGroups, StrategyFallback, query("glob2.example", dnsmessage.TypeA))
	if err != nil || g2.Network != "net-b" || g2.DirectFallback {
		t.Fatalf("global exit switched to net-b, got res=%+v err=%v", g2, err)
	}
	if again, err := fwd.ExchangeGroups(t.Context(), globalGroups, StrategyFallback, query("glob1.example", dnsmessage.TypeA)); err != nil || again.Network != "net-b" {
		t.Fatal("old global exit response reused", err)
	}
}

func TestFastestPenalizesDeadPrimaryAfterStaggerLoss(t *testing.T) {
	// Start a UDP blackhole that accepts packets and never answers (simulating
	// an unreachable primary like 192.0.2.1), plus a fast responding server.
	blackholeConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blackholeConn.Close() })
	var blackholeHits atomic.Int32
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, _, err := blackholeConn.ReadFrom(buf); err != nil {
				return
			}
			blackholeHits.Add(1)
		}
	}()
	deadAddr := blackholeConn.LocalAddr().String()
	fastSrv := startFixedUpstream(t, [4]byte{198, 51, 100, 44}, 0, dnsmessage.RCodeSuccess, nil)

	fwd := &Forwarder{Timeout: 2 * time.Second}
	groups := buildResolvedGroups([]UpstreamEntry{
		{Kind: UpstreamCustom, Address: deadAddr, Route: RouteDirect},
		{Kind: UpstreamCustom, Address: fastSrv.String(), Route: RouteDirect},
	}, nil)

	// Query 1 pays the ~300 ms stagger penalty once and learns deadAddr lost.
	res, err := fwd.ExchangeGroups(context.Background(), groups, StrategyFastest, query("fast-dead-1.example", dnsmessage.TypeA))
	if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.44"}) {
		t.Fatalf("query 1: res=%+v err=%v", res, err)
	}
	hitsAfterFirst := blackholeHits.Load()

	// Subsequent queries must go straight to fastSrv without hitting deadAddr
	// or burning another 300 ms stagger window.
	for i := 2; i <= 4; i++ {
		t0 := time.Now()
		res, err = fwd.ExchangeGroups(context.Background(), groups, StrategyFastest, query("fast-dead-"+itoa(i)+".example", dnsmessage.TypeA))
		took := time.Since(t0)
		if err != nil || !slices.Equal(addrsOf(res.Msg), []string{"198.51.100.44"}) {
			t.Fatalf("query %d: res=%+v err=%v", i, res, err)
		}
		if took >= 200*time.Millisecond {
			t.Fatalf("query %d took %v (expected <200ms after dead primary was penalized)", i, took)
		}
	}
	if blackholeHits.Load() != hitsAfterFirst {
		t.Fatalf("dead primary was queried again (%d -> %d hits) despite losing stagger race", hitsAfterFirst, blackholeHits.Load())
	}
}

func TestBootstrapRacesPastSlowPrimary(t *testing.T) {
	// Blackhole primary bootstrap server + healthy secondary bootstrap server.
	blackholeConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blackholeConn.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, _, err := blackholeConn.ReadFrom(buf); err != nil {
				return
			}
		}
	}()
	deadBoot := netip.MustParseAddrPort(blackholeConn.LocalAddr().String())
	goodBoot := startFixedUpstream(t, [4]byte{127, 0, 0, 1}, 0, dnsmessage.RCodeSuccess, nil)

	fwd := &Forwarder{
		Timeout:            2 * time.Second,
		BootstrapUpstreams: func() []netip.AddrPort { return []netip.AddrPort{deadBoot, goodBoot} },
	}
	t0 := time.Now()
	ip, err := fwd.resolveBootstrapIP(context.Background(), "dns.test.example", "direct", netip.Addr{}, nil)
	took := time.Since(t0)
	if err != nil || ip != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("resolveBootstrapIP failed: ip=%v err=%v", ip, err)
	}
	if took >= 1500*time.Millisecond {
		t.Fatalf("resolveBootstrapIP took %v (expected ~300ms stagger failover past dead primary)", took)
	}
}

func itoa(n int) string {
	return errors.New("").Error() + string(fmtInt(n))
}

func fmtInt(n int) []byte {
	if n == 0 {
		return []byte("0")
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return buf[i:]
}
