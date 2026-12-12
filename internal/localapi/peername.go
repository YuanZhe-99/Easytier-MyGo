package localapi

import "strings"

// TailnetName returns the name a Tailscale node goes by: the machine name
// set in the tailnet's admin console when someone renamed it there, else
// the computer's own hostname (which the interface writes for people).
// Inputs: host is the node's OS hostname, dnsName its MagicDNS name
// ("nas.tail1234.ts.net", a trailing dot allowed).
// Notes: Tailscale derives an automatic machine name from the hostname
// (lower case, separators as "-", a "-N" suffix when the name is taken);
// a first MagicDNS label that is not such a name was chosen by hand.
func TailnetName(host, dnsName string) string {
	label, _, _ := strings.Cut(strings.TrimSuffix(dnsName, "."), ".")
	if label == "" || host == "" {
		if host == "" {
			return label
		}
		return host
	}
	if auto := alnumLower(firstLabel(host)); auto != "" {
		if alnumLower(label) == auto {
			return host
		}
		if i := strings.LastIndexByte(label, '-'); i > 0 && allDigits(label[i+1:]) && alnumLower(label[:i]) == auto {
			return host // the automatic name with Tailscale's "-N" suffix
		}
	}
	return label
}

// Name is the name a peer goes by in the interface: for a Tailscale node
// the machine name chosen in the admin console (TailnetName), otherwise
// its hostname.
func (p PeerInfo) Name() string {
	if p.NodeName == "" {
		return p.Hostname
	}
	return TailnetName(p.Hostname, p.NodeName)
}

// firstLabel is a hostname without its domain ("Johns-MacBook.local" →
// "Johns-MacBook").
func firstLabel(host string) string {
	h, _, _ := strings.Cut(host, ".")
	return h
}

// alnumLower keeps only ASCII letters and digits, in lower case, so that
// "John's iPhone" and "johns-iphone" compare equal.
func alnumLower(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// allDigits reports a non-empty run of ASCII digits.
func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
