//go:build !windows

package localapi

import (
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"os"
)

// secureSocket applies the configured Unix group and socket mode.
func secureSocket(path string, mode os.FileMode, group int, _ Authorizer) error {
	return localipc.SecureSocket(path, mode, group)
}
