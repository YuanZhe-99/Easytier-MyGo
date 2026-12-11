package localapi

import (
	"os"
	"path/filepath"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// SystemSocketPath is the privileged helper's AF_UNIX socket, in a
// directory resolved via Win32 FOLDERID_ProgramData (never os.Getenv) so
// elevated callers cannot be redirected by environment variables.
var SystemSocketPath = filepath.Join(fsutil.ProgramDataDir(), "EasyTier MyGo", "ctl.sock")

func userRuntimeDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return base
	}
	return os.TempDir()
}
