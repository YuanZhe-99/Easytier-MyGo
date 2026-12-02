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

// PipePrefix starts every Windows named-pipe path.
const PipePrefix = `\\.\pipe\`

// dialSocket connects to a tailscaled socket: a Unix socket path, or on
// Windows a named pipe (dialPipe).
// Returns: an error wrapping fs.ErrNotExist when the socket or pipe is
// missing (tailscaled not running), so it classifies as ErrUnavailable.
func dialSocket(ctx context.Context, path string) (net.Conn, error) {
	if path == "" {
		return nil, errors.New("no tailscaled socket configured")
	}
	if strings.HasPrefix(path, PipePrefix) {
		return dialPipe(ctx, path)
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
