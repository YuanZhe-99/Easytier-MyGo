//go:build linux && !android

package dnsmanager

import (
	"context"
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// BindDirectDial returns a DialFunc that binds outbound sockets to physIfName
// via SO_BINDTODEVICE (requires CAP_NET_RAW, held by the privileged helper) so
// direct DNS queries bypass active TUN/exit default routes.
func BindDirectDial(_ int, physIfName string) DialFunc {
	if physIfName == "" {
		d := &net.Dialer{Timeout: 3 * time.Second}
		return d.DialContext
	}
	d := &net.Dialer{
		Timeout: 3 * time.Second,
		Control: func(_, _ string, c syscall.RawConn) error {
			var setErr error
			err := c.Control(func(fd uintptr) {
				setErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, physIfName)
			})
			if err != nil {
				return err
			}
			return setErr
		},
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}
}
