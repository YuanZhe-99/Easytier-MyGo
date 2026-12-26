package dnsmanager

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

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
	if len(l) != 38 || l[37] != '}' || !(strings.HasPrefix(l, nrptPrefix) || strings.HasPrefix(l, nrptLegacyPrefix)) {
		return false
	}
	for _, c := range l[len(nrptPrefix):37] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// nrptRule describes all values managed in a single owned key. Missing
// values are tracked so interrupted writes can be repaired or rolled back.
type nrptRule struct {
	Names                        []string
	Server, Restriction, Comment string
	Version, Options             uint64
	Missing                      []string
}

// nrptNames canonicalizes namespace order while preserving the root rule.
func nrptNames(names []string) []string {
	out := slices.Clone(names)
	for i, s := range out {
		if s != "." {
			out[i] = Canonical(s)
		}
	}
	slices.Sort(out)
	return out
}

// nrptPolicy remembers a failed policy reload even when rollback restored
// every registry value. Route and Clear share this state on the manager loop.
type nrptPolicy struct{ reloadPending bool }

// applyRules retries an unconfirmed reload even if no registry delta remains.
func (p *nrptPolicy) applyRules(current map[string]nrptRule, server string, zones []string, all bool, write func(string, *nrptRule) error, refresh func() error) error {
	reload := func() error {
		err := refresh()
		p.reloadPending = err != nil
		return err
	}
	if err := reconcileNRPT(current, server, zones, all, write, reload); err != nil {
		return err
	}
	if p.reloadPending {
		return reload()
	}
	return nil
}

// reconcileNRPT retains keys with matching namespaces even if another zone
// sorts before them. Writes precede removals. A failed operation can have
// written some values, so include that operation in the rollback too.
func reconcileNRPT(current map[string]nrptRule, server string, zones []string, all bool, write func(string, *nrptRule) error, refresh func() error) error {
	owned := map[string]bool{}
	for id := range current {
		if isOwnedNRPTKey(id) {
			owned[id] = true
		}
	}
	ids := sortedKeys(owned)
	byName := map[string]string{}
	for _, id := range ids {
		if strings.HasPrefix(strings.ToLower(id), nrptPrefix) {
			byName[strings.Join(nrptNames(current[id].Names), "\x00")] = id
		}
	}
	type change struct {
		id   string
		rule *nrptRule
	}
	var pending []change
	next := 0
	for _, names := range nrptRuleSets(normalizedZones(zones), all) {
		id := byName[strings.Join(names, "\x00")]
		if id == "" {
			for {
				id = fmt.Sprintf("%s%08x}", nrptPrefix, next)
				next++
				if _, used := current[id]; !used {
					break
				}
			}
		}
		delete(owned, id)
		rule := &nrptRule{Names: names, Server: server, Version: 2, Options: 8, Comment: "EasyTier MyGo"}
		old := current[id]
		if old.Server == server && old.Version == rule.Version && old.Options == rule.Options && old.Restriction == "" && old.Comment == rule.Comment && len(old.Missing) == 0 && slices.Equal(nrptNames(old.Names), names) {
			continue
		}
		pending = append(pending, change{id, rule})
	}
	for _, id := range ids {
		if owned[id] {
			pending = append(pending, change{id, nil})
		}
	}
	if len(pending) == 0 {
		return nil
	}
	rollback := func(applied []change) error {
		var cause error
		for i := len(applied) - 1; i >= 0; i-- {
			id := applied[i].id
			var prev *nrptRule
			if old, ok := current[id]; ok {
				prev = &old
			}
			cause = errors.Join(cause, write(id, prev))
		}
		return cause
	}
	for i, c := range pending {
		if err := write(c.id, c.rule); err != nil {
			return errors.Join(err, rollback(pending[:i+1]))
		}
	}
	if err := refresh(); err != nil {
		// A failed reload may already have exposed the new rules. Never
		// deliberately load a partial rollback. A later pass re-reads it.
		if undo := rollback(pending); undo != nil {
			return errors.Join(err, undo)
		}
		return errors.Join(err, refresh())
	}
	return nil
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
