package dnsmanager

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// recorder is an Exchanger that answers every query with one address and
// records who was asked.
type recorder struct {
	name  string
	asked *[]string
	addr  netip.Addr
}

func (r recorder) Exchange(_ context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	who := r.name
	if len(servers) > 0 {
		who = servers[0].String()
	}
	*r.asked = append(*r.asked, who+" "+q.Questions[0].Name.String())
	m := reply(q, dnsmessage.RCodeSuccess)
	m.Answers = append(m.Answers, dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
		Body:   &dnsmessage.AResource{A: r.addr.As4()},
	})
	return m, servers0(servers), nil
}

func servers0(s []netip.AddrPort) netip.AddrPort {
	if len(s) > 0 {
		return s[0]
	}
	return netip.AddrPort{}
}

// tailnetSource is a signed-in tailnet as the daemon feeds it.
func tailnetSource(id, suffix string, via bool, extra ...SplitRoute) Source {
	return Source{Network: id, Title: id, Label: id, Hosts: []Host{{Name: "nas", IPv4: a("100.64.0.2")}},
		Tailnet: &Tailnet{
			Names: map[string][]netip.Addr{
				"nas." + suffix:       {a("100.64.0.2"), a("fd7a:115c:a1e0::2")},
				"printer.office.corp": {a("10.9.0.5")},
			},
			Routes:      append([]SplitRoute{{Suffix: suffix}, {Suffix: "corp.example", Servers: []string{"10.1.0.53"}}}, extra...),
			Resolvers:   []string{"10.1.0.1"},
			ViaInstance: via,
		}}
}

// A tailnet's own names are answered here; its MagicDNS zone answers "no
// such name" for the rest; split DNS goes to its servers (TUN) or through
// its own tailscaled (userspace); user rules win; nothing under
// mygo.internal can be taken.
func TestTailnetResolve(t *testing.T) {
	var asked []string
	reg := NewRegistry("", nil)
	reg.Set(tailnetSource("tun", "tail1.ts.net", false, SplitRoute{Suffix: "mygo.internal", Servers: []string{"10.1.0.53"}}))
	reg.Set(tailnetSource("us", "tail2.ts.net", true))
	r := &Resolver{Table: reg.Table, Exchange: recorder{name: "net", asked: &asked, addr: a("10.1.2.3")},
		Instance: func(id string) Exchanger {
			return recorder{name: "tailscaled-" + id, asked: &asked, addr: a("10.7.7.7")}
		},
		Rules:     []ForwardRule{{Suffix: "user.corp.example", Servers: []string{"192.0.2.53"}}},
		Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:53")} }}
	ctx := context.Background()
	cases := []struct {
		name  string
		typ   dnsmessage.Type
		rule  Rule
		want  []string
		rcode dnsmessage.RCode
		asked string
	}{
		{"nas.tail1.ts.net", dnsmessage.TypeA, RuleTailnet, []string{"100.64.0.2"}, dnsmessage.RCodeSuccess, ""},
		{"nas.tail2.ts.net", dnsmessage.TypeAAAA, RuleTailnet, []string{"fd7a:115c:a1e0::2"}, dnsmessage.RCodeSuccess, ""},
		{"gone.tail1.ts.net", dnsmessage.TypeA, RulePrivate, nil, dnsmessage.RCodeNameError, ""},
		{"db.corp.example", dnsmessage.TypeA, "", nil, 0, ""}, // two tailnets claim corp.example: a conflict, upstream
		{"x.user.corp.example", dnsmessage.TypeA, RuleForward, []string{"10.1.2.3"}, dnsmessage.RCodeSuccess, "192.0.2.53:53"},
		{"nas.us.mygo.internal", dnsmessage.TypeA, RuleNetwork, []string{"100.64.0.2"}, dnsmessage.RCodeSuccess, ""},
		{"example.com", dnsmessage.TypeA, RuleUpstream, []string{"10.1.2.3"}, dnsmessage.RCodeSuccess, "192.0.2.1:53"},
	}
	for _, tc := range cases {
		asked = nil
		res := r.Resolve(ctx, query(tc.name, tc.typ))
		if tc.rule == "" {
			if res.Rule != RuleUpstream {
				t.Errorf("%s: a suffix two tailnets claim must not be routed, got %s", tc.name, res.Rule)
			}
			continue
		}
		if res.Rule != tc.rule || res.Msg.Header.RCode != tc.rcode || !slices.Equal(addrs(res.Msg), tc.want) {
			t.Errorf("%s: %s %v %v", tc.name, res.Rule, res.Msg.Header.RCode, addrs(res.Msg))
		}
		if tc.asked != "" && (len(asked) != 1 || asked[0][:len(tc.asked)] != tc.asked) {
			t.Errorf("%s: asked %v", tc.name, asked)
		}
	}
	// The conflict and the refused mygo.internal route are visible; the
	// routed zones carry each tailnet's own suffix.
	tab := reg.Table()
	if !slices.ContainsFunc(tab.Conflicts, func(c Conflict) bool { return c.Suffix && c.Name == "corp.example" }) {
		t.Fatalf("conflicts: %+v", tab.Conflicts)
	}
	if !slices.Contains(tab.Zones, "tail1.ts.net") || !slices.Contains(tab.Zones, "tail2.ts.net") || slices.Contains(tab.Zones, "corp.example") {
		t.Fatalf("zones: %v", tab.Zones)
	}
	// "printer.office.corp" is claimed by both tailnets too: not answered.
	if res := r.Resolve(ctx, query("printer.office.corp", dnsmessage.TypeA)); res.Rule == RuleTailnet {
		t.Fatalf("a name two tailnets claim was answered")
	}
}

// One tailnet alone: its split DNS goes to its servers or through its
// tailscaled, and the user may pick it for all other names.
func TestTailnetSplitAndUpstream(t *testing.T) {
	var asked []string
	for _, via := range []bool{false, true} {
		reg := NewRegistry("", nil)
		reg.Set(tailnetSource("n1", "tail1.ts.net", via))
		r := &Resolver{Table: reg.Table, Exchange: recorder{name: "net", asked: &asked, addr: a("10.1.2.3")},
			Instance: func(id string) Exchanger {
				return recorder{name: "tailscaled-" + id, asked: &asked, addr: a("10.7.7.7")}
			},
			Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:53")} }}
		asked = nil
		res := r.Resolve(context.Background(), query("db.corp.example", dnsmessage.TypeA))
		want := "10.1.0.53:53 "
		if via {
			want = "tailscaled-n1 "
		}
		if res.Rule != RuleSplit || len(asked) != 1 || asked[0][:len(want)] != want || res.Network != "n1" {
			t.Fatalf("via=%v split: %s %v", via, res.Rule, asked)
		}
		if res := r.Resolve(context.Background(), query("printer.office.corp", dnsmessage.TypeA)); res.Rule != RuleTailnet ||
			!slices.Equal(addrs(res.Msg), []string{"10.9.0.5"}) {
			t.Fatalf("extra record: %s %v", res.Rule, addrs(res.Msg))
		}
		asked = nil
		r.TailnetUpstream = "n1"
		res = r.Resolve(context.Background(), query("example.com", dnsmessage.TypeA))
		want = "10.1.0.1:53 "
		if via {
			want = "tailscaled-n1 "
		}
		if res.Rule != RuleSplit || len(asked) != 1 || asked[0][:len(want)] != want {
			t.Fatalf("via=%v tailnet upstream: %s %v", via, res.Rule, asked)
		}
		// The picked tailnet stops: back to this computer's servers.
		reg.Remove("n1")
		asked = nil
		if res := r.Resolve(context.Background(), query("example.com", dnsmessage.TypeA)); res.Rule != RuleUpstream {
			t.Fatalf("after the tailnet stopped: %s", res.Rule)
		}
	}
}

// Tailscale's 100.100.100.100 and exit-node proxies are never used; DoH
// servers are asked over HTTPS.
func TestTailnetServers(t *testing.T) {
	plain, urls := splitServers([]string{"100.100.100.100", "127.0.0.1", "http://100.64.0.9:8080/dns-query", "10.0.0.53", "https://dns.example/dns-query"})
	if len(plain) != 1 || plain[0].String() != "10.0.0.53:53" || !slices.Equal(urls, []string{"https://dns.example/dns-query"}) {
		t.Fatalf("%v %v", plain, urls)
	}
	srv := httptest.NewTLSServer(dohHandler())
	defer srv.Close()
	f := &Forwarder{HTTP: srv.Client()}
	reg := NewRegistry("", nil)
	reg.Set(Source{Network: "n", Label: "n", Tailnet: &Tailnet{Routes: []SplitRoute{{Suffix: "corp.example", Servers: []string{srv.URL + "/dns-query"}}}}})
	r := &Resolver{Table: reg.Table, Exchange: f}
	res := r.Resolve(context.Background(), query("db.corp.example", dnsmessage.TypeA))
	if res.Rule != RuleSplit || !slices.Equal(addrs(res.Msg), []string{"10.5.5.5"}) || res.Msg.Header.ID != 7 {
		t.Fatalf("DoH: %s %v %+v (%s)", res.Rule, addrs(res.Msg), res.Msg.Header, res.Upstream)
	}
}

// While a tailnet exit node carries this computer's traffic, other names
// go to its DNS proxy; a tailnet the user picked for all names still wins.
func TestExitNodeDNS(t *testing.T) {
	srv := httptest.NewServer(dohHandler()) // the proxy speaks plain HTTP inside the tailnet
	defer srv.Close()
	var asked []string
	f := &Forwarder{HTTP: srv.Client()}
	reg := NewRegistry("", nil)
	reg.Set(Source{Network: "ts", Label: "ts", Tailnet: &Tailnet{ExitDNS: []string{srv.URL + "/dns-query"}}})
	reg.Set(tailnetSource("other", "tail9.ts.net", false))
	r := &Resolver{Table: reg.Table, Exchange: f,
		Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:53")} }}
	res := r.Resolve(context.Background(), query("example.com", dnsmessage.TypeA))
	if res.Rule != RuleExit || res.Network != "ts" || !slices.Equal(addrs(res.Msg), []string{"10.5.5.5"}) {
		t.Fatalf("exit DNS: %s %s %v (%s)", res.Rule, res.Network, addrs(res.Msg), res.Upstream)
	}
	r.Exchange = struct {
		Exchanger
		DoHExchanger
	}{recorder{name: "net", asked: &asked, addr: a("10.1.2.3")}, f}
	r.TailnetUpstream = "other"
	if res := r.Resolve(context.Background(), query("example.com", dnsmessage.TypeA)); res.Rule != RuleSplit || res.Network != "other" {
		t.Fatalf("picked tailnet: %s %s", res.Rule, res.Network)
	}

	// Userspace / Fusion Mode tailnet (ViaInstance=true) must route exit DNS
	// through tailscaled's LocalAPI dns-query rather than dialing PeerAPI over
	// plain OS TCP (which fails in No-Privileges Proxy mode and can loop in TUN).
	var askedVia []string
	regVia := NewRegistry("", nil)
	regVia.Set(Source{Network: "ts-fusion", Label: "ts", Tailnet: &Tailnet{
		ViaInstance: true,
		ExitDNS:     []string{"http://100.64.0.9:56789/dns-query"},
	}})
	rVia := &Resolver{
		Table: regVia.Table,
		Instance: func(id string) Exchanger {
			return recorder{name: "tailscaled-" + id, asked: &askedVia, addr: a("203.0.113.42")}
		},
	}
	resVia := rVia.Resolve(context.Background(), query("example.org", dnsmessage.TypeA))
	if resVia.Rule != RuleExit || resVia.Network != "ts-fusion" || resVia.Upstream != "tailscaled" || !slices.Equal(addrs(resVia.Msg), []string{"203.0.113.42"}) {
		t.Fatalf("via-instance exit DNS: %+v addrs=%v", resVia, addrs(resVia.Msg))
	}
	if len(askedVia) != 1 || askedVia[0] != "tailscaled-ts-fusion example.org." {
		t.Fatalf("via-instance asked = %v", askedVia)
	}
}

// TestManagerNamesExcludesTailnetAndLegacy ensures Manager.Names returns only
// MyGo DNS (<host>.<label>.mygo.internal) records and never overwrites them
// with Tailscale MagicDNS (*.ts.net) or EasyTier legacy (*.et.net) records.
func TestManagerNamesExcludesTailnetAndLegacy(t *testing.T) {
	m := New(Options{})
	// Choose label "home" so "nas.tail12345.ts.net" sorts alphabetically after
	// "nas.home.mygo.internal" in Table.Records.
	m.Registry().Set(Source{
		Network: "ts-1",
		Title:   "Home",
		Label:   "home",
		Hosts: []Host{
			{Name: "nas", IPv4: a("100.64.0.2"), Self: true},
			{Name: "laptop", IPv4: a("100.64.0.3")},
		},
		Tailnet: &Tailnet{
			Names: map[string][]netip.Addr{
				"nas.tail12345.ts.net":    {a("100.64.0.2")},
				"laptop.tail12345.ts.net": {a("100.64.0.3")},
			},
			Routes: []SplitRoute{{Suffix: "tail12345.ts.net"}},
		},
	})
	m.Registry().Set(Source{
		Network:    "et-1",
		Title:      "Lab",
		Label:      "lab",
		LegacyZone: "et.net",
		Hosts:      []Host{{Name: "box", IPv4: a("10.126.126.1"), Self: true}},
	})
	tsNames := m.Names("ts-1")
	if tsNames["nas"] != "nas.home.mygo.internal" || tsNames["laptop"] != "laptop.home.mygo.internal" {
		t.Fatalf("Tailscale Manager.Names = %v, want *.home.mygo.internal only", tsNames)
	}
	etNames := m.Names("et-1")
	if etNames["box"] != "box.lab.mygo.internal" {
		t.Fatalf("EasyTier Manager.Names = %v, want box.lab.mygo.internal", etNames)
	}
}

// dohHandler answers every DNS-over-HTTPS query with 10.5.5.5.
func dohHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
			http.Error(w, "bad", 400)
			return
		}
		var q dnsmessage.Message
		body := make([]byte, 512)
		n, _ := r.Body.Read(body)
		if err := q.Unpack(body[:n]); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		m := reply(q, dnsmessage.RCodeSuccess)
		m.Answers = append(m.Answers, dnsmessage.Resource{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30},
			Body:   &dnsmessage.AResource{A: [4]byte{10, 5, 5, 5}},
		})
		b, _ := m.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(b)
	})
}
