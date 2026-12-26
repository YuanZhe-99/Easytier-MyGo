package dnsmanager

import (
	"context"
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

var sharedRange = netip.MustParsePrefix("100.64.0.0/10")

// localReverseZones expands non-octet IPv4 ranges exactly. Both ULA halves
// are protected, extending RFC 6303's locally assigned fd00::/8.
var localReverseZones = func() map[string]bool {
	zones := map[string]bool{}
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16", "127.0.0.0/8", "0.0.0.0/8"} {
		for _, z := range ReverseZones(netip.MustParsePrefix(cidr)) {
			zones[z] = true
		}
	}
	for _, prefix := range []string{"c.f", "d.f", "8.e.f", "9.e.f", "a.e.f", "b.e.f"} {
		zones[prefix+".ip6.arpa"] = true
	}
	for _, first := range []string{"0.", "1."} {
		zones[first+strings.Repeat("0.", 31)+"ip6.arpa"] = true
	}
	return zones
}()

// BlocksFallback reports names that require local policy before any upstream dispatch.
func BlocksFallback(raw string) bool {
	name := Canonical(raw)
	return InZone(name, Zone) || protectedZone(name) != ""
}

// protectedZone finds the closest local-use boundary, including zone apex queries.
func protectedZone(name string) string {
	if InZone(name, "local") {
		return "local"
	}
	if isReverseZone(name) {
		for name != "" {
			if localReverseZones[name] {
				return name
			}
			_, name, _ = strings.Cut(name, ".")
		}
	}
	return ""
}

// privatePartition accepts only explicit subdomains of local or a reverse
// partition contained in a protected range. Broad arpa routes never qualify.
func privatePartition(s string) bool {
	z := protectedZone(s)
	if z == "" || s == "local" || !ValidZone(s) {
		return false
	}
	if z == "local" {
		return true
	}
	labels, _, _ := strings.Cut(s, ".arpa")
	parts := strings.Split(labels, ".")
	v6 := parts[len(parts)-1] == "ip6"
	if (v6 && len(parts) > 33) || (!v6 && len(parts) > 5) {
		return false
	}
	for _, part := range parts[:len(parts)-1] {
		if v6 {
			if len(part) != 1 || !strings.Contains("0123456789abcdef", part) {
				return false
			}
		} else if _, err := netip.ParseAddr("0.0.0." + part); err != nil {
			return false
		}
	}
	return true
}

// resolveProtected preserves exact records and explicit delegations. Residual
// multicast names get a non-authoritative refusal without negative caching.
func (r *Resolver) resolveProtected(ctx context.Context, q dnsmessage.Message, t *Table, name, z string) Result {
	if a, ok := t.lookup(name); ok && a.tailnet {
		return r.local(q, t, name, name, RuleTailnet)
	}
	if t.private[name] {
		return r.local(q, t, name, z, RuleLegacy)
	}
	if legacy := t.LegacyZoneOf(name); legacy != "" {
		if _, ok := t.lookup(name); ok {
			return r.local(q, t, name, legacy, RuleLegacy)
		}
	}
	if rule, ok := r.ruleFor(name); ok && privatePartition(rule.Suffix) {
		return r.forward(ctx, q, t, rule.Suffix, RuleForward, parseServers(rule.Servers), false)
	}
	if rt, ok := t.tsRouteFor(name); ok && privatePartition(rt.Suffix) {
		if len(rt.Servers) == 0 {
			return r.local(q, t, name, rt.Suffix, RuleTailnet)
		}
		return r.forwardTailnet(ctx, q, t, rt, false)
	}
	if z == "local" {
		return Result{Rule: RulePrivate, Suffix: z, Msg: reply(q, dnsmessage.RCodeRefused)}
	}
	return r.reverse(q, t, name, z)
}
