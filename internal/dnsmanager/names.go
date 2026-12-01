// Package dnsmanager is EasyTier MyGo's own DNS: one registry of names for
// every running network, a resolver that answers them, a forwarder for the
// rest, and the adapters that route the computer's DNS queries for those
// names to it.
//
// The daemon feeds the registry from each running network's peers
// (Registry.Set); the resolver answers <host>.<network>.mygo.internal for
// every network and, for networks whose document turned EasyTier's MagicDNS
// on, the legacy <host>.<zone> names record by record, forwarding any other
// name in that zone upstream. Names of networks that are not running are
// never answered from old data.
package dnsmanager

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// Zone is the private zone MyGo names live under (".internal" is reserved
// for private use by ICANN).
const Zone = "mygo.internal"

// Label turns a hostname or a network's name into one DNS label for the
// MyGo zone: lower case, every run of characters other than letters and
// digits becomes "-", and a name in another script is encoded with IDNA.
// Returns: "" when nothing usable is left or the label would be longer
// than 63 bytes.
func Label(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	out := b.String()
	if out == "" {
		return ""
	}
	if !isASCII(out) {
		a, err := idna.Lookup.ToASCII(out)
		if err != nil {
			return ""
		}
		out = a
	}
	if len(out) > 63 || !validLabel(out) {
		return ""
	}
	return out
}

// LegacyLabel is a hostname as EasyTier's own MagicDNS publishes it: the
// hostname as it is, lower case, only when it is a single DNS label.
// Returns: "" when EasyTier would not publish it as one label.
func LegacyLabel(host string) string {
	host = strings.ToLower(host)
	if host == "" || len(host) > 63 || host[0] == '-' || host[len(host)-1] == '-' {
		return ""
	}
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return ""
		}
	}
	return host
}

// NetworkZone is the zone of one network's names: <label>.mygo.internal.
func NetworkZone(label string) string { return label + "." + Zone }

// Canonical lower-cases a name and drops its trailing dot.
func Canonical(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

// InZone reports whether name is zone or below it (both canonical).
func InZone(name, zone string) bool {
	return name == zone || strings.HasSuffix(name, "."+zone)
}

// ValidZone reports whether s is a usable suffix for a forwarding rule or
// a legacy zone: one or more labels, each a valid LDH label.
func ValidZone(s string) bool {
	s = Canonical(s)
	if s == "" || len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if !validLabel(strings.ReplaceAll(l, "_", "a")) {
			return false
		}
	}
	return true
}

func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
