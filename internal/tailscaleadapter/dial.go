package tailscaleadapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
)

// errPipesLater reports a Windows named pipe, which this client reaches
// only once the Windows instance support lands (PLAN.md M2.4).
var errPipesLater = errors.New("named-pipe sockets are not supported yet")

// dialSocket connects to a tailscaled socket.
// Returns: an error wrapping fs.ErrNotExist when the socket file is
// missing (tailscaled not running), so it classifies as ErrUnavailable.
func dialSocket(ctx context.Context, path string) (net.Conn, error) {
	if path == "" {
		return nil, errors.New("no tailscaled socket configured")
	}
	if strings.HasPrefix(path, `\\.\pipe\`) {
		return nil, errPipesLater
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("tailscaled socket: %w", fs.ErrNotExist)
		}
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", path)
}
