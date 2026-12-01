package dnsmanager

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestLabel(t *testing.T) {
	cases := map[string]string{
		"NAS":            "nas",
		"My PC":          "my-pc",
		"Mac-mini_2024":  "mac-mini-2024",
		"  --x--  ":      "x",
		"host.with.dots": "host-with-dots",
		"我的电脑":           "xn--wnuz93by2az6x",
		"":               "",
		"---":            "",
	}
	for in, want := range cases {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q, want %q", in, got, want)
		}
	}
	if got := LegacyLabel("My PC"); got != "" {
		t.Errorf("LegacyLabel(My PC) = %q, want empty (EasyTier publishes no single label)", got)
	}
	if got := LegacyLabel("NAS_1"); got != "nas_1" {
		t.Errorf("LegacyLabel(NAS_1) = %q", got)
	}
}

func TestReverseZones(t *testing.T) {
	cases := []struct {
		pfx  string
		want []string
	}{
		{"10.126.126.0/24", []string{"126.126.10.in-addr.arpa"}},
		{"10.126.0.0/16", []string{"126.10.in-addr.arpa"}},
		{"10.126.126.7/23", []string{"126.126.10.in-addr.arpa", "127.126.10.in-addr.arpa"}},
		{"10.0.0.0/7", nil},
		{"fd00::/64", nil},
	}
	for _, tc := range cases {
		if got := ReverseZones(netip.MustParsePrefix(tc.pfx)); !slices.Equal(got, tc.want) {
			t.Errorf("ReverseZones(%s) = %v, want %v", tc.pfx, got, tc.want)
		}
	}
}

func a(s string) netip.Addr { return netip.MustParseAddr(s) }

// home and lab both have a "nas"; lab has two nodes called "pc".
func twoNetworks(t *testing.T, path string) *Registry {
	t.Helper()
	r := NewRegistry(path, nil)
	r.Set(Source{Network: "id-home", Label: "home", LegacyZone: "et.net",
		Prefixes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
		Hosts: []Host{{Name: "laptop", IPv4: a("10.126.126.1"), Self: true},
			{Name: "NAS", IPv4: a("10.126.126.2"), IPv6: a("fd00::2")}}})
	r.Set(Source{Network: "id-lab", Label: "lab",
		Prefixes: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/24")},
		Hosts: []Host{{Name: "nas", IPv4: a("10.20.0.2")},
			{Name: "pc", IPv4: a("10.20.0.3")}, {Name: "PC", IPv4: a("10.20.0.4")}}})
	return r
}

type fakeUpstream struct {
	asked []string
	addr  netip.Addr
}

func (f *fakeUpstream) Exchange(_ context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	f.asked = append(f.asked, q.Questions[0].Name.String())
	m := reply(q, dnsmessage.RCodeSuccess)
	if f.addr.IsValid() {
		m.Answers = append(m.Answers, dnsmessage.Resource{
			Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
			Body:   &dnsmessage.AResource{A: f.addr.As4()},
		})
	}
	return m, servers[0], nil
}

func query(name string, typ dnsmessage.Type) dnsmessage.Message {
	n := dnsmessage.MustNewName(name + ".")
	return dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: typ, Class: dnsmessage.ClassINET}}}
}

func addrs(m dnsmessage.Message) []string {
	var out []string
	for _, r := range m.Answers {
		if ad, ok := addrOf(r); ok {
			out = append(out, ad.String())
		}
		if p, ok := r.Body.(*dnsmessage.PTRResource); ok {
			out = append(out, p.PTR.String())
		}
	}
	return out
}

// TestResolve: names of two networks resolve without mixing; duplicates are
// not answered; MyGo names are never forwarded; only unknown legacy-zone
// names go upstream.
func TestResolve(t *testing.T) {
	reg := twoNetworks(t, "")
	up := &fakeUpstream{addr: a("203.0.113.9")}
	r := &Resolver{Table: reg.Table, Exchange: up,
		Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.53:53")} }}
	cases := []struct {
		name  string
		typ   dnsmessage.Type
		rcode dnsmessage.RCode
		want  []string
		rule  Rule
	}{
		{"nas.home.mygo.internal", dnsmessage.TypeA, dnsmessage.RCodeSuccess, []string{"10.126.126.2"}, RuleNetwork},
		{"NAS.lab.mygo.internal", dnsmessage.TypeA, dnsmessage.RCodeSuccess, []string{"10.20.0.2"}, RuleNetwork},
		{"nas.home.mygo.internal", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, []string{"fd00::2"}, RuleNetwork},
		{"laptop.home.mygo.internal", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, nil, RuleNetwork},
		{"pc.lab.mygo.internal", dnsmessage.TypeA, dnsmessage.RCodeNameError, nil, RulePrivate},
		{"ghost.home.mygo.internal", dnsmessage.TypeA, dnsmessage.RCodeNameError, nil, RulePrivate},
		{"home.mygo.internal", dnsmessage.TypeA, dnsmessage.RCodeSuccess, nil, RulePrivate},
		{"nas.et.net", dnsmessage.TypeA, dnsmessage.RCodeSuccess, []string{"10.126.126.2"}, RuleLegacy},
		{"www.et.net", dnsmessage.TypeA, dnsmessage.RCodeSuccess, []string{"203.0.113.9"}, RuleUpstream},
		{"2.126.126.10.in-addr.arpa", dnsmessage.TypePTR, dnsmessage.RCodeSuccess, []string{"nas.home.mygo.internal."}, RuleReverse},
		{"99.126.126.10.in-addr.arpa", dnsmessage.TypePTR, dnsmessage.RCodeNameError, nil, RulePrivate},
		// Another name reached the resolver (handle all DNS, or while the
		// routing changes): answered as the computer's servers answer it.
		{"example.com", dnsmessage.TypeA, dnsmessage.RCodeSuccess, []string{"203.0.113.9"}, RuleUpstream},
	}
	for _, tc := range cases {
		res := r.Resolve(context.Background(), query(tc.name, tc.typ))
		if res.Msg.Header.RCode != tc.rcode || !slices.Equal(addrs(res.Msg), tc.want) || res.Rule != tc.rule {
			t.Errorf("%s %v: rcode %v answers %v rule %s; want %v %v %s",
				tc.name, tc.typ, res.Msg.Header.RCode, addrs(res.Msg), res.Rule, tc.rcode, tc.want, tc.rule)
		}
	}
	if !slices.Equal(up.asked, []string{"www.et.net.", "example.com."}) {
		t.Errorf("forwarded %v, want only www.et.net and example.com", up.asked)
	}
	tab := reg.Table()
	if len(tab.Conflicts) != 1 || tab.Conflicts[0].Name != "pc.lab.mygo.internal" {
		t.Errorf("conflicts %+v, want pc.lab.mygo.internal", tab.Conflicts)
	}
	if want := []string{Zone, "et.net", "0.20.10.in-addr.arpa", "126.126.10.in-addr.arpa"}; !slices.Equal(tab.Zones, want) {
		t.Errorf("zones %v, want %v", tab.Zones, want)
	}
}

// TestAlias: an alias answers a CNAME and its target's addresses; a
// network's own name is never shadowed by an alias.
func TestAlias(t *testing.T) {
	reg := twoNetworks(t, "")
	r := &Resolver{Table: reg.Table, Aliases: map[string]string{
		"files.mygo.internal":   "nas.home.mygo.internal",
		"nas.lab.mygo.internal": "nas.home.mygo.internal",
		"ghost.mygo.internal":   "missing.home.mygo.internal",
	}}
	res := r.Resolve(context.Background(), query("files.mygo.internal", dnsmessage.TypeA))
	if res.Rule != RuleAlias || len(res.Msg.Answers) != 2 || res.Msg.Answers[0].Header.Type != dnsmessage.TypeCNAME ||
		!slices.Equal(addrs(res.Msg), []string{"10.126.126.2"}) {
		t.Errorf("alias: rule %s answers %+v", res.Rule, res.Msg.Answers)
	}
	res = r.Resolve(context.Background(), query("nas.lab.mygo.internal", dnsmessage.TypeA))
	if res.Rule != RuleNetwork || !slices.Equal(addrs(res.Msg), []string{"10.20.0.2"}) {
		t.Errorf("an alias shadowed a network's name: %s %v", res.Rule, addrs(res.Msg))
	}
	res = r.Resolve(context.Background(), query("ghost.mygo.internal", dnsmessage.TypeA))
	if res.Rule != RuleAlias || len(res.Msg.Answers) != 1 {
		t.Errorf("alias to a missing name: %+v", res.Msg.Answers)
	}
	for _, s := range []Settings{
		{Aliases: map[string]string{"nas.example.com": "nas.home.mygo.internal"}},
		{Aliases: map[string]string{"mygo.internal": "nas.home.mygo.internal"}},
		{Aliases: map[string]string{"a.mygo.internal": "a.mygo.internal"}},
	} {
		if s.Validate() == nil {
			t.Errorf("%v accepted", s.Aliases)
		}
	}
}

// TestSameNodeTwice: a node listed twice with the same address (seen for
// this computer's own node right after a real 2.7.1 core started) is one
// name, not a conflict.
func TestSameNodeTwice(t *testing.T) {
	r := NewRegistry("", nil)
	r.Set(Source{Network: "n", Label: "home", Hosts: []Host{
		{Name: "Intel-NUC8i5BEH", IPv4: a("10.0.0.9"), Self: true}, {Name: "Intel-NUC8i5BEH", IPv4: a("10.0.0.9")}}})
	tab := r.Table()
	if len(tab.Conflicts) != 0 || len(tab.Records) != 1 {
		t.Fatalf("records %+v conflicts %+v", tab.Records, tab.Conflicts)
	}
}

// TestRulesAndRebinding: rules win by longest suffix and keep private
// answers; answers from this computer's servers that point a public name
// into a network are dropped.
func TestRulesAndRebinding(t *testing.T) {
	reg := twoNetworks(t, "")
	up := &fakeUpstream{addr: a("10.126.126.2")} // a public name pointing into "home"
	r := &Resolver{Table: reg.Table, Exchange: up,
		Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.53:53")} },
		Rules:     SortRules([]ForwardRule{{Suffix: "corp.example", Servers: []string{"10.9.9.9"}}, {Suffix: "a.corp.example", Servers: []string{"10.9.9.10:5353"}}})}
	res := r.Resolve(context.Background(), query("evil.example", dnsmessage.TypeA))
	if res.Rule != RuleUpstream || len(res.Msg.Answers) != 0 {
		t.Errorf("rebinding answer kept: rule %s answers %v", res.Rule, addrs(res.Msg))
	}
	res = r.Resolve(context.Background(), query("x.a.corp.example", dnsmessage.TypeA))
	if res.Rule != RuleForward || res.Suffix != "a.corp.example" || res.Upstream != "10.9.9.10:5353" {
		t.Errorf("rule %s suffix %s upstream %s", res.Rule, res.Suffix, res.Upstream)
	}
	if len(res.Msg.Answers) != 1 {
		t.Errorf("a forwarding rule's private answer was dropped")
	}
}

// TestLegacyBinding: a legacy name stays with the network it was first
// bound to; while that network is stopped it is answered "no such name"
// and never forwarded, even when another network claims it.
func TestLegacyBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.json")
	reg := twoNetworks(t, path)
	reg.Remove("id-home")
	reg = NewRegistry(path, nil) // the binding survives a restart
	reg.Set(Source{Network: "id-other", Label: "other", LegacyZone: "et.net",
		Hosts: []Host{{Name: "nas", IPv4: a("10.30.0.2")}}})
	up := &fakeUpstream{addr: a("203.0.113.9")}
	r := &Resolver{Table: reg.Table, Exchange: up,
		Upstreams: func() []netip.AddrPort { return []netip.AddrPort{netip.MustParseAddrPort("192.0.2.53:53")} }}
	res := r.Resolve(context.Background(), query("nas.et.net", dnsmessage.TypeA))
	if res.Msg.Header.RCode != dnsmessage.RCodeNameError || len(up.asked) != 0 {
		t.Fatalf("bound name: rcode %v, forwarded %v", res.Msg.Header.RCode, up.asked)
	}
	if err := reg.Bind("nas.et.net", "id-other"); err != nil {
		t.Fatal(err)
	}
	res = r.Resolve(context.Background(), query("nas.et.net", dnsmessage.TypeA))
	if got := addrs(res.Msg); !slices.Equal(got, []string{"10.30.0.2"}) {
		t.Errorf("after binding: %v", got)
	}
	reg.Forget("id-other")
	if _, ok := reg.Table().private["nas.et.net"]; ok {
		t.Errorf("a deleted network's binding stayed")
	}
}
