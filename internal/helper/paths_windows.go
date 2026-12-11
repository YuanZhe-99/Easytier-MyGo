package helper

import (
	"path/filepath"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// BinDir holds the helper's copies of the bundle's executables, resolved via
// Win32 FOLDERID_ProgramFiles (never os.Getenv).
var BinDir = filepath.Join(fsutil.ProgramFilesDir(), "EasyTier MyGo", "helper")

// StateDir is the helper's state (networks, events, settings, cores), resolved
// via Win32 FOLDERID_ProgramData (never os.Getenv).
var StateDir = filepath.Join(fsutil.ProgramDataDir(), "EasyTier MyGo", "state")
