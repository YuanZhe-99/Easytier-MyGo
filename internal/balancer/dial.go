package balancer

import (
	"net"
	"net/netip"
	"syscall"
)

// BoundDialer opens connections from src over one interface only, so they
// never come back into the balancer's adapter.
// Inputs: network is "tcp" or "udp"; ifIndex and ifName name the
// interface holding src.
func BoundDialer(network string, src netip.Addr, ifIndex int, ifName string) *net.Dialer {
	d := &net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = bindInterface(fd, ifIndex, ifName) }); err != nil {
			return err
		}
		return serr
	}}
	if src.IsValid() {
		if network == "udp" {
			d.LocalAddr = &net.UDPAddr{IP: src.AsSlice()}
		} else {
			d.LocalAddr = &net.TCPAddr{IP: src.AsSlice()}
		}
	}
	return d
}

// FindInterface is the interface holding addr.
// Returns: its index and name, ok false when no interface has it.
func FindInterface(addr netip.Addr) (int, string, bool) {
	ifs, err := net.Interfaces()
	if err != nil {
		return 0, "", false
	}
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == addr.Unmap() {
				return ifc.Index, ifc.Name, true
			}
		}
	}
	return 0, "", false
}
