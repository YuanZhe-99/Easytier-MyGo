//go:build !windows

package tailscaleadapter

import (
	"context"
	"errors"
	"net"
)

// dialPipe: named pipes exist only on Windows.
func dialPipe(context.Context, string) (net.Conn, error) {
	return nil, errors.New("named pipes are a Windows feature")
}
