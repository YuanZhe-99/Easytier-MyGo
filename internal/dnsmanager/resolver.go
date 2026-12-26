package dnsmanager

import (
	"context"
	"errors"
	"net/netip"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// TTL is the lifetime of MyGo's own answers: short, so a node that leaves
// or changes its address is followed within seconds.
const TTL = 10

// negativeTTL is the SOA minimum of MyGo's zones (how long "no such name"
// may be cached).
const negativeTTL = 5

// Rule names what answered a query (diagnostics).
type Rule string

const (
	RuleNetwork  Rule = "network"  // a MyGo name of a running network
	RuleLegacy   Rule = "legacy"   // a <host>.<zone> name of EasyTier's MagicDNS
	RuleReverse  Rule = "reverse"  // an address of a running network
	RulePrivate  Rule = "private"  // a name of ours with no current answer
	RuleAlias    Rule = "alias"    // an alias of the user's (Result.Suffix: its target)
	RuleForward  Rule = "forward"  // a forwarding rule's servers
	RuleTailnet  Rule = "tailnet"  // a tailnet's own name (MagicDNS, extra record)
	RuleSplit    Rule = "split"    // a tailnet's split DNS (or its global servers)
	RuleExit     Rule = "exit"     // the exit node's DNS proxy
	RuleUpstream Rule = "upstream" // this computer's DNS servers
	RuleRefused  Rule = "refused"  // a malformed query or another class
)

// ForwardRule sends names under Suffix to Servers.
type ForwardRule struct {
	Suffix  string   `json:"suffix"`
	Servers []string `json:"servers"`
}

// Exchanger forwards one query to servers.
type Exchanger interface {
	Exchange(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error)
}

// Resolver answers queries from a table, forwarding the rest.
type Resolver struct {
	// Table returns the current names.
	Table func() *Table
	// Rules are the forwarding rules, longest suffix first.
	Rules []ForwardRule
	// Aliases map canonical names under mygo.internal to their targets.
	Aliases map[string]string
	// Upstreams returns plain DNS servers when UpstreamGroups is nil (tests).
	Upstreams func() []netip.AddrPort
	// UpstreamGroups returns the ordered upstream groups (dynamic system DNS
	// and custom UDP/TCP/DoT/DoH servers with direct/exit routes).
	UpstreamGroups func() []ResolvedGroup
	// UpstreamStrategy chooses how UpstreamGroups are queried.
	UpstreamStrategy UpstreamStrategy
	// HasCustomUpstreams reports whether the user configured custom servers
	// (when true, explicit per-entry routes take precedence over Tailscale's
	// automatic global exit DNS proxy).
	HasCustomUpstreams bool
	// SkipUpstream causes external names not owned by any local, legacy,
	// forwarding, or tailnet rule to return RuleUpstream/SERVFAIL without
	// querying upstream servers (used by ResolveHost when Handle all DNS is off).
	SkipUpstream bool
	Exchange     Exchanger
	// Instance is a Tailscale network's own resolver (its tailscaled's
	// dns-query), for tailnets in userspace mode (nil: none).
	Instance func(network string) Exchanger
	// TailnetUpstream is the Tailscale network whose global servers answer
	// all other names ("": this computer's servers).
	TailnetUpstream string
}

// DoHExchanger forwards one query over DNS-over-HTTPS.
type DoHExchanger interface {
	ExchangeDoH(ctx context.Context, urls []string, q dnsmessage.Message) (dnsmessage.Message, string, error)
}

// Result is one answered query, with what answered it.
type Result struct {
	Msg            dnsmessage.Message
	Rule           Rule
	Suffix         string // the forwarding rule or the zone
	Upstream       string // the server that answered a forwarded query
	Network        string // the network a local or exit-routed answer came from
	DirectFallback bool   // true when an exit-routed upstream fell back to direct
}

var errNoUpstream = errors.New("no DNS server to forward to")

// Resolve answers one query.
// Notes: names in the MyGo zone and the running networks' reverse zones are
// answered here only and never forwarded; a legacy-zone name is answered
// when a running network publishes it, kept private when it is bound to a
// network that does not answer now, and forwarded otherwise; forwarding
// rules take their suffixes within local-use boundaries. Forwarded
// answers that point a public name into a running network's addresses are
// dropped (DNS rebinding).
func (r *Resolver) Resolve(ctx context.Context, q dnsmessage.Message) Result {
	if len(q.Questions) != 1 || q.Header.Response || q.Header.OpCode != 0 {
		return Result{Msg: reply(q, dnsmessage.RCodeFormatError), Rule: RuleRefused}
	}
	qu := q.Questions[0]
	name := Canonical(qu.Name.String())
	t := r.Table()
	if qu.Class != dnsmessage.ClassINET && qu.Class != dnsmessage.ClassANY {
		return Result{Msg: reply(q, dnsmessage.RCodeRefused), Rule: RuleRefused}
	}
	if InZone(name, Zone) {
		if _, own := t.lookup(name); !own {
			if target, ok := r.Aliases[name]; ok {
				return r.alias(q, t, target)
			}
		}
		return r.local(q, t, name, Zone, RuleNetwork)
	}
	if z := t.ReverseZoneOf(name); z != "" {
		return r.reverse(q, t, name, z)
	}
	if ad, ok := ptrAddr(name); ok && t.ptr[ad] != "" {
		return r.reverse(q, t, name, name)
	}
	if z := protectedZone(name); z != "" {
		return r.resolveProtected(ctx, q, t, name, z)
	}
	if rule, ok := r.ruleFor(name); ok {
		return r.forward(ctx, q, t, rule.Suffix, RuleForward, parseServers(rule.Servers), false)
	}
	// A tailnet's own names, then its suffixes: its MagicDNS zone answers
	// from its names, split DNS goes to its servers.
	if rt, ok := t.tsRouteFor(name); ok {
		if a, found := t.lookup(name); (found && a.tailnet) || len(rt.Servers) == 0 {
			return r.local(q, t, name, rt.Suffix, RuleTailnet)
		}
		return r.forwardTailnet(ctx, q, t, rt, false)
	}
	if a, ok := t.lookup(name); ok && a.tailnet {
		return r.local(q, t, name, name, RuleTailnet) // an extra record outside the tailnet's zones
	}
	if z := t.LegacyZoneOf(name); z != "" {
		if _, ok := t.lookup(name); ok || t.private[name] {
			return r.local(q, t, name, z, RuleLegacy)
		}
		return r.upstream(ctx, q, t, z)
	}
	// Any other name reached us through "handle all DNS" (or while the
	// routing changes): answer it as this computer's servers would.
	return r.upstream(ctx, q, t, ".")
}

// upstream forwards a name that is not ours: through the tailnet the user
// picked for all other names while it runs, else through the DNS proxy of
// the tailnet exit node carrying this computer's traffic (unless the user
// configured explicit custom upstreams with their own direct/exit routes),
// else through UpstreamGroups (or plain Upstreams); answers pointing into a
// running network are dropped.
func (r *Resolver) upstream(ctx context.Context, q dnsmessage.Message, t *Table, zone string) Result {
	ctx = context.WithValue(ctx, viewKey{}, resolutionView{rule: RuleUpstream, suffix: zone, policy: t.policy})
	if r.SkipUpstream {
		return Result{Msg: reply(q, dnsmessage.RCodeServerFailure), Rule: RuleUpstream, Suffix: zone}
	}
	if g, ok := t.tsGlobal[r.TailnetUpstream]; ok && r.TailnetUpstream != "" {
		g.Suffix = zone
		return r.forwardTailnet(ctx, q, t, g, true)
	}
	if len(t.exitDNS) > 0 && !r.HasCustomUpstreams {
		ctx = context.WithValue(ctx, viewKey{}, resolutionView{rule: RuleExit, network: t.exitNet, suffix: zone, policy: t.policy})
		if t.exitVia && r.Instance != nil {
			res := Result{Rule: RuleExit, Suffix: zone, Network: t.exitNet, Upstream: "tailscaled"}
			ex := r.Instance(t.exitNet)
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			m, _, err := ex.Exchange(ctx, nil, q)
			if err != nil {
				res.Msg, res.Upstream = reply(q, dnsmessage.RCodeServerFailure), err.Error()
				return res
			}
			res.Msg = finish(m, q, t, true)
			return res
		}
		if doh, ok := r.Exchange.(DoHExchanger); ok {
			res := Result{Rule: RuleExit, Suffix: zone, Network: t.exitNet}
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			m, from, err := doh.ExchangeDoH(ctx, t.exitDNS, q)
			if err != nil {
				res.Msg, res.Upstream = reply(q, dnsmessage.RCodeServerFailure), err.Error()
				return res
			}
			res.Upstream, res.Msg = from, finish(m, q, t, true)
			return res
		}
	}
	if r.UpstreamGroups != nil {
		if gx, ok := r.Exchange.(GroupExchanger); ok {
			return r.forwardGroups(ctx, q, t, zone, gx, r.UpstreamGroups())
		}
	}
	return r.forward(ctx, q, t, zone, RuleUpstream, r.upstreams(), true)
}

// forwardGroups forwards a query across resolved upstream groups using
// r.UpstreamStrategy, applying DNS rebinding protection.
func (r *Resolver) forwardGroups(ctx context.Context, q dnsmessage.Message, t *Table, suffix string, gx GroupExchanger, groups []ResolvedGroup) Result {
	res := Result{Rule: RuleUpstream, Suffix: suffix}
	if len(groups) == 0 {
		res.Msg = reply(q, dnsmessage.RCodeServerFailure)
		res.Upstream = errNoUpstream.Error()
		return res
	}
	// Strict sequential order across multiple servers may need more than 4 s
	// when the first server times out before falling over to the next.
	limit := 5 * time.Second
	if EffectiveStrategy(r.UpstreamStrategy) == StrategyStrict && len(groups) > 1 {
		limit = min(time.Duration(len(groups))*3*time.Second, 10*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	er, err := gx.ExchangeGroups(ctx, groups, r.UpstreamStrategy, q)
	if err != nil {
		res.Msg = reply(q, dnsmessage.RCodeServerFailure)
		res.Upstream = err.Error()
		return res
	}
	res.Upstream = er.Upstream
	res.Network = er.Network
	res.DirectFallback = er.DirectFallback
	res.Msg = finish(er.Msg, q, t, true)
	return res
}

// forwardTailnet forwards to a tailnet: through its own tailscaled
// (userspace), else to its servers, plain DNS first, then DNS-over-HTTPS.
// Tailscale's 100.100.100.100 and exit-node proxies (http://) are never
// used: this computer never depends on them.
func (r *Resolver) forwardTailnet(ctx context.Context, q dnsmessage.Message, t *Table, rt tsRoute, filter bool) Result {
	ctx = context.WithValue(ctx, viewKey{}, resolutionView{rule: RuleSplit, network: rt.network, suffix: rt.Suffix, policy: t.policy})
	if rt.via {
		res := Result{Rule: RuleSplit, Suffix: rt.Suffix, Network: rt.network, Upstream: "tailscaled"}
		if r.Instance == nil {
			res.Msg = reply(q, dnsmessage.RCodeServerFailure)
			return res
		}
		ex := r.Instance(rt.network)
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		m, _, err := ex.Exchange(ctx, nil, q)
		if err != nil {
			res.Msg, res.Upstream = reply(q, dnsmessage.RCodeServerFailure), err.Error()
			return res
		}
		res.Msg = finish(m, q, t, filter)
		return res
	}
	addrs, urls := splitServers(rt.Servers)
	if len(addrs) > 0 {
		res := r.forward(ctx, q, t, rt.Suffix, RuleSplit, addrs, filter)
		res.Network = rt.network
		if res.Msg.Header.RCode != dnsmessage.RCodeServerFailure || len(urls) == 0 {
			return res
		}
	}
	res := Result{Rule: RuleSplit, Suffix: rt.Suffix, Network: rt.network}
	doh, ok := r.Exchange.(DoHExchanger)
	if len(urls) == 0 || !ok {
		res.Msg, res.Upstream = reply(q, dnsmessage.RCodeServerFailure), errNoUpstream.Error()
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	m, from, err := doh.ExchangeDoH(ctx, urls, q)
	if err != nil {
		res.Msg, res.Upstream = reply(q, dnsmessage.RCodeServerFailure), err.Error()
		return res
	}
	res.Upstream, res.Msg = from, finish(m, q, t, filter)
	return res
}

// finish sets the query's ID and, with filter, drops answers pointing into
// a running network (rebinding).
func finish(m, q dnsmessage.Message, t *Table, filter bool) dnsmessage.Message {
	if filter {
		kept := m.Answers[:0]
		for _, a := range m.Answers {
			if ad, ok := addrOf(a); ok && t.InPrefixes(ad) {
				continue
			}
			kept = append(kept, a)
		}
		m.Answers = kept
	}
	m.Header.ID = q.Header.ID
	return m
}

// quad100 is Tailscale's in-process resolver; the system never depends on
// it (PLAN.md Phase 2).
var quad100 = netip.MustParseAddr("100.100.100.100")

// splitServers separates plain DNS servers from DNS-over-HTTPS URLs,
// leaving out 100.100.100.100, loopback and exit-node proxies (http://).
func splitServers(list []string) (addrs []netip.AddrPort, urls []string) {
	for _, s := range list {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "https://") {
			urls = append(urls, s)
			continue
		}
		if ap, ok := ParseServer(s); ok && ap.Addr() != quad100 && !ap.Addr().IsLoopback() {
			addrs = append(addrs, ap)
		}
	}
	return addrs, urls
}

func (r *Resolver) upstreams() []netip.AddrPort {
	if r.Upstreams == nil {
		return nil
	}
	return r.Upstreams()
}

// ruleFor finds the longest forwarding rule covering name.
func (r *Resolver) ruleFor(name string) (ForwardRule, bool) {
	best, ok := ForwardRule{}, false
	for _, f := range r.Rules {
		s := Canonical(f.Suffix)
		if InZone(name, s) && (!ok || len(s) > len(best.Suffix)) {
			best, ok = ForwardRule{Suffix: s, Servers: f.Servers}, true
		}
	}
	return best, ok
}

// local answers a name of ours: its addresses, "no data" for another
// type, or "no such name".
func (r *Resolver) local(q dnsmessage.Message, t *Table, name, zone string, rule Rule) Result {
	qu := q.Questions[0]
	a, ok := t.lookup(name)
	res := Result{Rule: rule, Suffix: zone, Network: a.network}
	if !ok {
		res.Rule = RulePrivate
		if rule == RuleNetwork && zoneNode(t, name) {
			// An existing node of the tree (mygo.internal, a network's
			// zone): no data rather than no such name.
			res.Msg = authReply(q, dnsmessage.RCodeSuccess, zone)
			return res
		}
		res.Msg = authReply(q, dnsmessage.RCodeNameError, zone)
		return res
	}
	m := authReply(q, dnsmessage.RCodeSuccess, zone)
	m.Authorities = nil
	hdr := dnsmessage.ResourceHeader{Name: qu.Name, Class: dnsmessage.ClassINET, TTL: TTL}
	if qu.Type == dnsmessage.TypeA || qu.Type == dnsmessage.TypeALL {
		for _, ad := range a.v4 {
			h := hdr
			h.Type = dnsmessage.TypeA
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: ad.As4()}})
		}
	}
	if qu.Type == dnsmessage.TypeAAAA || qu.Type == dnsmessage.TypeALL {
		for _, ad := range a.v6 {
			h := hdr
			h.Type = dnsmessage.TypeAAAA
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: ad.As16()}})
		}
	}
	if len(m.Answers) == 0 {
		m.Authorities = soa(zone)
	}
	res.Msg = m
	return res
}

// alias answers an alias: a CNAME to its target, followed by the
// target's addresses when the target is one of the running networks'
// names (a client resolves any other target itself).
func (r *Resolver) alias(q dnsmessage.Message, t *Table, target string) Result {
	qu := q.Questions[0]
	tn, err := dnsmessage.NewName(target + ".")
	if err != nil {
		return Result{Msg: reply(q, dnsmessage.RCodeServerFailure), Rule: RuleAlias}
	}
	m := authReply(q, dnsmessage.RCodeSuccess, Zone)
	m.Authorities = nil
	m.Answers = append(m.Answers, dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: qu.Name, Type: dnsmessage.TypeCNAME, Class: dnsmessage.ClassINET, TTL: TTL},
		Body:   &dnsmessage.CNAMEResource{CNAME: tn},
	})
	res := Result{Rule: RuleAlias, Suffix: target}
	if qu.Type != dnsmessage.TypeCNAME {
		tq := q
		tq.Questions = []dnsmessage.Question{{Name: tn, Type: qu.Type, Class: qu.Class}}
		if a, ok := t.lookup(target); ok {
			res.Network = a.network
			sub := r.local(tq, t, target, Zone, RuleNetwork)
			m.Answers = append(m.Answers, sub.Msg.Answers...)
		}
	}
	res.Msg = m
	return res
}

// zoneNode reports whether name is mygo.internal or a running network's
// zone (names that exist without addresses of their own).
func zoneNode(t *Table, name string) bool {
	if name == Zone {
		return true
	}
	for n := range t.names {
		if strings.HasSuffix(n, "."+name) {
			return true
		}
	}
	return false
}

// reverse answers a PTR query in a running network's reverse zone.
func (r *Resolver) reverse(q dnsmessage.Message, t *Table, name, zone string) Result {
	qu := q.Questions[0]
	res := Result{Rule: RuleReverse, Suffix: zone}
	ad, ok := ptrAddr(name)
	target, found := "", false
	if ok {
		target, found = t.ptr[ad]
	}
	if !found {
		res.Rule = RulePrivate
		res.Msg = authReply(q, dnsmessage.RCodeNameError, zone)
		return res
	}
	res.Network = t.names[target].network
	m := authReply(q, dnsmessage.RCodeSuccess, zone)
	m.Authorities = nil
	if qu.Type == dnsmessage.TypePTR || qu.Type == dnsmessage.TypeALL {
		tn, err := dnsmessage.NewName(target + ".")
		if err == nil {
			m.Answers = append(m.Answers, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{Name: qu.Name, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, TTL: TTL},
				Body:   &dnsmessage.PTRResource{PTR: tn},
			})
		}
	}
	if len(m.Answers) == 0 {
		m.Authorities = soa(zone)
	}
	res.Msg = m
	return res
}

// ptrAddr decodes a full IPv4 octet or IPv6 nibble reverse name.
func ptrAddr(name string) (netip.Addr, bool) {
	if rest, ok := strings.CutSuffix(name, ".ip6.arpa"); ok {
		if len(rest) != 63 {
			return netip.Addr{}, false
		}
		var b [16]byte
		for i := range 32 {
			n := strings.IndexByte("0123456789abcdef", rest[2*i])
			if n < 0 || (i > 0 && rest[2*i-1] != '.') {
				return netip.Addr{}, false
			}
			b[15-i/2] |= byte(n) << (4 * (i % 2))
		}
		return netip.AddrFrom16(b), true
	}
	rest, ok := strings.CutSuffix(name, ".in-addr.arpa")
	if !ok {
		return netip.Addr{}, false
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(parts[3] + "." + parts[2] + "." + parts[1] + "." + parts[0])
	return a, err == nil && a.Is4()
}

// forward sends a query to servers; filter drops answers that point into
// a running network (rebinding).
func (r *Resolver) forward(ctx context.Context, q dnsmessage.Message, t *Table, suffix string, rule Rule, servers []netip.AddrPort, filter bool) Result {
	if rule == RuleForward {
		ctx = context.WithValue(ctx, viewKey{}, resolutionView{rule: rule, suffix: suffix, policy: t.policy})
	}
	res := Result{Rule: rule, Suffix: suffix}
	if len(servers) == 0 || r.Exchange == nil {
		res.Msg = reply(q, dnsmessage.RCodeServerFailure)
		res.Upstream = errNoUpstream.Error()
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	m, from, err := r.Exchange.Exchange(ctx, servers, q)
	if err != nil {
		res.Msg = reply(q, dnsmessage.RCodeServerFailure)
		res.Upstream = err.Error()
		return res
	}
	res.Upstream = from.String()
	if filter {
		kept := m.Answers[:0]
		for _, a := range m.Answers {
			if ad, ok := addrOf(a); ok && t.InPrefixes(ad) {
				continue
			}
			kept = append(kept, a)
		}
		m.Answers = kept
	}
	m.Header.ID = q.Header.ID
	res.Msg = m
	return res
}

func addrOf(r dnsmessage.Resource) (netip.Addr, bool) {
	switch b := r.Body.(type) {
	case *dnsmessage.AResource:
		return netip.AddrFrom4(b.A), true
	case *dnsmessage.AAAAResource:
		return netip.AddrFrom16(b.AAAA), true
	}
	return netip.Addr{}, false
}

// parseServers reads "ip" or "ip:port" entries (port 53 by default).
func parseServers(list []string) []netip.AddrPort {
	var out []netip.AddrPort
	for _, s := range list {
		if ap, ok := ParseServer(s); ok {
			out = append(out, ap)
		}
	}
	return out
}

// ParseServer reads one DNS server: an IP address, or an address with a
// port ("1.1.1.1:53", "[2606:4700::1111]:53").
func ParseServer(s string) (netip.AddrPort, bool) {
	s = strings.TrimSpace(s)
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap, true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.AddrPortFrom(a.Unmap(), 53), true
	}
	return netip.AddrPort{}, false
}

// SortRules orders rules longest suffix first, canonical.
func SortRules(rules []ForwardRule) []ForwardRule {
	out := make([]ForwardRule, 0, len(rules))
	for _, r := range rules {
		r.Suffix = Canonical(r.Suffix)
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Suffix) > len(out[j].Suffix) })
	return out
}

// reply is a response with only the question and a code.
func reply(q dnsmessage.Message, code dnsmessage.RCode) dnsmessage.Message {
	return dnsmessage.Message{
		Header:    dnsmessage.Header{ID: q.Header.ID, Response: true, RecursionDesired: q.Header.RecursionDesired, RecursionAvailable: true, RCode: code},
		Questions: q.Questions,
	}
}

// authReply is an authoritative response carrying the zone's SOA.
func authReply(q dnsmessage.Message, code dnsmessage.RCode, zone string) dnsmessage.Message {
	m := reply(q, code)
	m.Header.Authoritative = true
	m.Authorities = soa(zone)
	return m
}

func soa(zone string) []dnsmessage.Resource {
	zn, err := dnsmessage.NewName(zone + ".")
	if err != nil {
		return nil
	}
	ns, _ := dnsmessage.NewName("ns." + Zone + ".")
	mbox, _ := dnsmessage.NewName("hostmaster." + Zone + ".")
	return []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: zn, Type: dnsmessage.TypeSOA, Class: dnsmessage.ClassINET, TTL: negativeTTL},
		Body: &dnsmessage.SOAResource{NS: ns, MBox: mbox, Serial: uint32(timeNow().Unix()), Refresh: 3600, Retry: 600,
			Expire: 86400, MinTTL: negativeTTL},
	}}
}
