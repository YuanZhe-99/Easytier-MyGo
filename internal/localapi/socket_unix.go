//go:build !windows

package localapi

import (
	"fmt"
	"os"
)

// secureSocket verifies path is a real Unix socket (not a symlink) and sets
// its group and mode.
func secureSocket(path string, mode os.FileMode, group int, _ Authorizer) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat socket: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Type() != os.ModeSocket {
		return fmt.Errorf("socket path %s is not a socket", path)
	}
	if group != 0 {
		if err := os.Chown(path, -1, group); err != nil {
			return fmt.Errorf("chown socket: %w", err)
		}
	}
	return os.Chmod(path, mode)
}
