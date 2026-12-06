package balancer

import "net/netip"

// system is what differs per operating system: the adapter's setup and
// its host routes.
type system interface {
	// cleanup removes what an earlier run left behind.
	cleanup()
	// up configures the adapter named name.
	up(name string) error
	// route adds or removes a host route to dst on the adapter.
	route(add bool, name string, dst netip.Addr) error
	// scoped adds or removes an interface-scoped host route to dst on
	// ifName (macOS; no-op elsewhere).
	scoped(add bool, dst netip.Addr, ifName string) error
}

// adapterAddr is the adapter's own address where it needs one
// (link-local, so it never collides with a network's range).
const adapterAddr = "169.254.83.1"
