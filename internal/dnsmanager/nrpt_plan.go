package dnsmanager

import "strings"

// Windows NRPT rules live under DnsPolicyConfig subkeys named by GUID.
// Windows loads those subkeys in lexicographical order and discards an entire
// rule when any of its namespaces duplicates one already loaded from an
// earlier key. We therefore:
//   - use a leading-zero GUID prefix so our rules sort ahead of random GUIDs
//     (such as stale EasyTier MagicDNS rules for .et.net), without modifying
//     rules we did not write;
//   - put every non-reverse zone (mygo.internal, legacy zones, forwarding
//     suffixes) and the catch-all "." in its own rule so a collision on one
//     zone can never drop another;
//   - keep reverse zones (.in-addr.arpa, .ip6.arpa) in separate chunks of at
//     most nrptMax names.
const (
	// nrptPrefix starts every rule key this app writes.
	nrptPrefix = "{00000000-5b7f-4e2a-9c1d-e7a5"
	// nrptLegacyPrefix is the prefix used through v0.3.6; kept for cleanup.
	nrptLegacyPrefix = "{6d3c8e1a-5b7f-4e2a-9c1d-e7a5"
	nrptMax          = 50
)

// isOwnedNRPTKey reports whether id is a DnsPolicyConfig subkey written by
// this app (either the current or legacy prefix).
func isOwnedNRPTKey(id string) bool {
	l := strings.ToLower(id)
	return strings.HasPrefix(l, nrptPrefix) || strings.HasPrefix(l, nrptLegacyPrefix)
}

// isReverseZone reports whether z is a reverse DNS zone (in-addr.arpa or
// ip6.arpa).
func isReverseZone(z string) bool {
	l := strings.ToLower(z)
	return l == "in-addr.arpa" || strings.HasSuffix(l, ".in-addr.arpa") ||
		l == "ip6.arpa" || strings.HasSuffix(l, ".ip6.arpa")
}

// nrptRuleSets groups zones into Windows NRPT rule name lists.
// Inputs: zones without leading dots, and whether all DNS queries are routed.
// Returns: one slice of NRPT Name entries (with leading dots) per registry key.
// Notes: each forward zone and the catch-all "." get their own rule so a
// namespace collision with another program's NRPT rule cannot drop unrelated
// zones such as .mygo.internal; reverse zones are chunked separately.
func nrptRuleSets(zones []string, all bool) [][]string {
	var rules [][]string
	var rev []string
	for _, z := range zones {
		if z == "" {
			continue
		}
		if isReverseZone(z) {
			rev = append(rev, "."+z)
		} else {
			rules = append(rules, []string{"." + z})
		}
	}
	if all {
		rules = append(rules, []string{"."})
	}
	for len(rev) > 0 {
		n := min(nrptMax, len(rev))
		rules = append(rules, rev[:n])
		rev = rev[n:]
	}
	return rules
}
