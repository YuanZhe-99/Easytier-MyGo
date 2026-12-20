package helper

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// fileExists reports whether p exists.
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// chownRoot is replaceable by unprivileged transaction tests.
var chownRoot = func(path string) error { return os.Chown(path, 0, 0) }

// prepareBinary applies root ownership before the transaction commits on Unix.
func prepareBinary(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return chownRoot(path)
}

// requiredBundleFiles returns the required OS-native executables for this host.
func requiredBundleFiles() []string {
	out := make([]string, len(Binaries))
	for i, name := range Binaries {
		out[i] = exeName(name)
	}
	return out
}

// installBundle installs only captured bytes and rolls back all replacements on failure.
func installBundle(dir string, b bundlesig.Bundle) error {
	s := manager.Spec
	s.BinDir = dir
	return s.Replace(b, prepareBinary)
}

// exeName adds .exe on Windows.
func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// removeWithParent deletes dir and everything below it, then its parent
// when that is left empty.
//
// Inputs: dir, a directory that may be absent.
// Side effects: removes files; the parent stays when anything else is in it.
// Notes: refuses to follow a reparse point/symlink at dir itself; a missing
// dir or parent is not an error, so a repeated uninstall succeeds.
func removeWithParent(dir string) error {
	if rp, err := fsutil.IsReparseOrSymlink(dir); err != nil {
		return err
	} else if rp {
		// Remove only the link/junction itself, never traversing into its target.
		if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else if err := os.RemoveAll(dir); err != nil {
		return err
	}
	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || len(entries) > 0 {
		return err
	}
	if err := os.Remove(parent); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
