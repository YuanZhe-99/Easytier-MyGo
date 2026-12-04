package balancer

import "golang.org/x/sys/unix"

// adapterName is unused: macOS routes a reply by its destination only, so
// routing a computer's addresses into an adapter would also take the
// replies to connections that came in from it. Until that is solved (and
// tried on a Mac), macOS finds computers and shows their paths but does
// not balance.
const adapterName = ""

func newSystem() system { return nil }

// bindInterface keeps a connection on one interface (IP_BOUND_IF).
func bindInterface(fd uintptr, ifIndex int, _ string) error {
	if ifIndex == 0 {
		return nil
	}
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, ifIndex)
}
