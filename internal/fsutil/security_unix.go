//go:build unix

package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// openRegularNoFollow opens path without following a final symlink and
// without blocking on FIFOs, then verifies the opened descriptor is a regular file.
func openRegularNoFollow(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: %s", ErrSymlink, path)
		}
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
	}
	return f, nil
}

// ResolveRealPath resolves all symbolic links along path (Unix).
func ResolveRealPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

// IsReparseOrSymlink reports whether path itself is a symbolic link.
func IsReparseOrSymlink(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// trustedSystemDirs are the fixed OS binary directories searched by SystemBin
// so privileged code never depends on an inherited PATH.
var trustedSystemDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// SystemBin resolves a system command name strictly inside trusted OS
// directories, refusing relative paths, PATH lookups, and user-writable files.
// Inputs: name is a bare command name such as "systemctl", "ip", or "codesign".
// Returns: the absolute path of the executable.
func SystemBin(name string) (string, error) {
	if !SafePathComponent(name) {
		return "", fmt.Errorf("invalid system binary name %q", name)
	}
	for _, dir := range trustedSystemDirs {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		if fi.Mode().Perm()&0o022 != 0 {
			continue
		}
		return p, nil
	}
	return "", fmt.Errorf("system binary %q not found in trusted directories", name)
}

// TrustedPATH returns a fixed system PATH containing only standard
// administrator-owned OS directories.
func TrustedPATH() string {
	return "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
}

// HardenDLLSearchOrder is a no-op on Unix (DLL search order is Windows-only).
func HardenDLLSearchOrder() {}

// VerifyAdminOnlyPath checks that path (and every directory leading to it)
// is owned by root (UID 0) and is not writable by group or others (mode & 0022 == 0).
// Any symlink traversed along path must itself reside inside a root-owned,
// non-group/world-writable directory (permitting OS symlinks such as /etc -> private/etc
// on macOS and /bin -> usr/bin on Linux while rejecting user-controlled symlinks).
// Inputs: path must be absolute; isDir selects directory vs regular file check.
// Returns: nil only when the path and its entire ancestor chain are root-controlled.
func VerifyAdminOnlyPath(path string, isDir bool) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path %q must be absolute", path)
	}
	clean := filepath.Clean(path)
	if err := verifyRawSymlinkParents(clean); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return err
	}
	if err := verifyAdminChain(resolved, isDir); err != nil {
		return err
	}
	return nil
}

// verifyRawSymlinkParents checks that every existing symlink component along
// rawPath lives in a root-owned non-group/world-writable parent directory.
func verifyRawSymlinkParents(clean string) error {
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	cur := "/"
	for _, part := range parts {
		if part == "" {
			continue
		}
		next := filepath.Join(cur, part)
		fi, err := os.Lstat(next)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			// The symlink itself can only be retargeted by someone who can
			// write to its parent directory (cur).
			if err := verifyAdminChain(cur, true); err != nil {
				return fmt.Errorf("symlink %s has unsafe parent: %w", next, err)
			}
			// Follow through EvalSymlinks for the remaining walk in VerifyAdminOnlyPath.
			return nil
		}
		cur = next
	}
	return nil
}

// verifyAdminChain checks every path component from "/" down to resolved.
func verifyAdminChain(resolved string, finalIsDir bool) error {
	clean := filepath.Clean(resolved)
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	cur := "/"
	if err := checkRootOwnedMode(cur, true); err != nil {
		return err
	}
	for i, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		wantDir := i < len(parts)-1 || finalIsDir
		if err := checkRootOwnedMode(cur, wantDir); err != nil {
			return err
		}
	}
	return nil
}

func checkRootOwnedMode(p string, wantDir bool) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlink, p)
	}
	if wantDir && !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", p)
	}
	if !wantDir && !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrNotRegular, p)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read ownership of %s", p)
	}
	if st.Uid != 0 {
		return fmt.Errorf("%s is owned by uid %d, not root", p, st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s has unsafe permissions %04o (writable by non-root)", p, fi.Mode().Perm())
	}
	return nil
}

// VerifyNonWorldOrGroupWritable checks that path (without requiring root UID,
// for unprivileged tests and defense-in-depth checks) is not group- or world-writable.
func VerifyNonWorldOrGroupWritable(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlink, path)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s has unsafe permissions %04o (group/world writable)", path, fi.Mode().Perm())
	}
	return nil
}
