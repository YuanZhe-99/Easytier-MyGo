//go:build darwin

package dnsmanager

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// BindDirectDial returns a DialFunc that binds outbound IPv4/IPv6 sockets to
// physIfIndex via IP_BOUND_IF / IPV6_BOUND_IF so direct DNS queries bypass
// active utun split-default exit routes without modifying OS route tables.
func BindDirectDial(physIfIndex int, _ string) DialFunc {
	if physIfIndex <= 0 {
		d := &net.Dialer{Timeout: 3 * time.Second}
		return d.DialContext
	}
	d := &net.Dialer{
		Timeout: 3 * time.Second,
		Control: func(network, _ string, c syscall.RawConn) error {
			var setErr error
			err := c.Control(func(fd uintptr) {
				switch network {
				case "udp4", "tcp4":
					setErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, physIfIndex)
				case "udp6", "tcp6":
					setErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, physIfIndex)
				}
			})
			if err != nil {
				return err
			}
			return setErr
		},
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if isLinkLocalAddrDarwin(addr) {
			plain := &net.Dialer{Timeout: 3 * time.Second}
			return plain.DialContext(ctx, network, addr)
		}
		return d.DialContext(ctx, specificNetworkDarwin(network, addr), addr)
	}
}

func isLinkLocalAddrDarwin(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.Zone() != ""
}

func specificNetworkDarwin(network, addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return network
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return network
	}
	is4 := ip.Unmap().Is4()
	switch network {
	case "udp":
		if is4 {
			return "udp4"
		}
		return "udp6"
	case "tcp":
		if is4 {
			return "tcp4"
		}
		return "tcp6"
	}
	return network
}
