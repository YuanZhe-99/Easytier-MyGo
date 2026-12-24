//go:build !android

package netmux

import "net/netip"

// darwinRouteArgs formats /sbin/route arguments for installing or deleting a
// macOS utun interface route. Single-IP prefixes (/32 and /128) use -host
// rather than -net to match macOS BSD route(8) semantics.
// Inputs: op is "add" or "delete"; name is the utun interface name; pfx is the
// target IPv4 or IPv6 prefix.
// Returns: the argument slice passed to /sbin/route.
func darwinRouteArgs(op, name string, pfx netip.Prefix) []string {
	pfx = pfx.Masked()
	fam := "-inet"
	if pfx.Addr().Is6() {
		fam = "-inet6"
	}
	if pfx.IsSingleIP() {
		return []string{"-n", op, fam, "-host", pfx.Addr().String(), "-interface", name}
	}
	return []string{"-n", op, fam, "-net", pfx.String(), "-interface", name}
}
