//go:build windows

package dnsmanager

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Windows socket options binding an outbound socket to a specific interface
// index so direct DNS queries bypass split-default / TUN exit routes without
// modifying the OS routing table.
const (
	winIPUnicastIf   = 31 // IP_UNICAST_IF (network byte order)
	winIPv6UnicastIf = 31 // IPV6_UNICAST_IF (host byte order)
)

// BindDirectDial returns a DialFunc that binds outbound IPv4/IPv6 sockets to
// physIfIndex so direct DNS queries leave through the physical interface even
// while a global exit node routes 0.0.0.0/1 + 128.0.0.0/1 into a TUN device.
// Inputs: physIfIndex is the physical default-route interface index (<= 0 falls
// back to a normal net.Dialer).
func BindDirectDial(physIfIndex int, _ string) DialFunc {
	if physIfIndex <= 0 {
		d := &net.Dialer{Timeout: 3 * time.Second}
		return d.DialContext
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(physIfIndex))
	beIdx := int(binary.LittleEndian.Uint32(b[:]))
	d := &net.Dialer{
		Timeout: 3 * time.Second,
		Control: func(network, _ string, c syscall.RawConn) error {
			var setErr error
			err := c.Control(func(fd uintptr) {
				switch network {
				case "udp4", "tcp4":
					setErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, winIPUnicastIf, beIdx)
				case "udp6", "tcp6":
					setErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, winIPv6UnicastIf, physIfIndex)
				}
			})
			if err != nil {
				return err
			}
			return setErr
		},
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if isLinkLocalAddr(addr) {
			plain := &net.Dialer{Timeout: 3 * time.Second}
			return plain.DialContext(ctx, network, addr)
		}
		return d.DialContext(ctx, specificNetwork(network, addr), addr)
	}
}

func isLinkLocalAddr(addr string) bool {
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

func specificNetwork(network, addr string) string {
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
