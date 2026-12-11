// Package fsutil holds the small file helpers the daemon's stores share:
// atomic writes, JSON documents, bounded symlink-safe reads, trusted system
// executable resolution, and OS-level privilege boundary checks.
package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrSymlink reports a path that is (or traverses) a symbolic link or
// Windows reparse point where only a real file or directory is allowed.
var ErrSymlink = errors.New("symbolic link or reparse point is not allowed")

// ErrNotRegular reports a non-regular file (directory, FIFO, device, socket)
// where only a regular file is allowed.
var ErrNotRegular = errors.New("not a regular file")

// ErrTooLarge reports a file exceeding the caller's read bound.
var ErrTooLarge = errors.New("file exceeds maximum allowed size")

// WriteFileAtomic replaces path with data via a synced temporary file and a
// rename, so a crash never leaves a half-written file.
// Side effects: creates the parent directory (0700) when missing.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after the rename
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// WriteFileAtomicInRoot atomically replaces name inside root without allowing
// symlink, junction, or path-traversal escape outside root.
// Inputs: root is an open os.Root directory handle; name must be a plain file
// name (single path component); data is written with mode (fchmod before write).
// Returns: ErrSymlink if name already exists as a symlink/reparse point;
// error on invalid name or I/O failure.
// Side effects: writes a synced temporary file inside root and renames it over name.
func WriteFileAtomicInRoot(root *os.Root, name string, data []byte, mode os.FileMode) error {
	if !SafePathComponent(name) {
		return fmt.Errorf("invalid file name %q", name)
	}
	if fi, err := root.Lstat(name); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			return fmt.Errorf("%w: %s", ErrSymlink, name)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmpName, f, err := createTempInRoot(root, name, mode)
	if err != nil {
		return err
	}
	cleanup := func() { _ = root.Remove(tmpName) }
	if runtime.GOOS != "windows" {
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			cleanup()
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	// Re-check target right before rename so an existing symlink is refused.
	if fi, err := root.Lstat(name); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			cleanup()
			return fmt.Errorf("%w: %s", ErrSymlink, name)
		}
	}
	if err := root.Rename(tmpName, name); err != nil {
		cleanup()
		return err
	}
	return nil
}

// createTempInRoot creates an exclusively opened random temporary file in root.
func createTempInRoot(root *os.Root, base string, mode os.FileMode) (string, *os.File, error) {
	for range 16 {
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		tmpName := "." + base + ".tmp-" + hex.EncodeToString(rnd[:])
		f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err == nil {
			return tmpName, f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
	}
	return "", nil, errors.New("could not create temporary file")
}

// ReadRegularFileLimited reads path without following a final symlink or
// Windows reparse point, refusing non-regular files (directories, FIFOs,
// devices) and files larger than maxBytes.
// Inputs: path is the file path; maxBytes > 0 caps memory allocation.
// Returns: the file contents, or ErrSymlink / ErrNotRegular / ErrTooLarge.
func ReadRegularFileLimited(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("maxBytes must be positive")
	}
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readBoundedRegular(f, maxBytes)
}

// ReadRegularFileInRoot reads a plain file inside root without following
// symlinks, refusing non-regular files and files larger than maxBytes.
// Inputs: root is an open os.Root; name is a relative path inside root.
// Returns: the file contents, or ErrSymlink / ErrNotRegular / ErrTooLarge.
func ReadRegularFileInRoot(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("maxBytes must be positive")
	}
	if !SafePathComponent(name) {
		return nil, fmt.Errorf("invalid file name %q", name)
	}
	lfi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlink, name)
	}
	if !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !ffi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, name)
	}
	if !os.SameFile(lfi, ffi) {
		return nil, fmt.Errorf("%w: %s changed during open", ErrSymlink, name)
	}
	return readBoundedRegular(f, maxBytes)
}

func readBoundedRegular(f *os.File, maxBytes int64) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("%w (%d > %d)", ErrTooLarge, fi.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w (> %d)", ErrTooLarge, maxBytes)
	}
	return data, nil
}

// SafePathComponent reports whether name is a single safe file or directory
// name without path separators, traversal segments, drive specifiers, or NULs.
func SafePathComponent(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:`) || strings.ContainsRune(name, 0) {
		return false
	}
	return filepath.Base(name) == name
}

// WriteJSON stores v as indented JSON (mode 0600) atomically.
func WriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// ReadJSON loads path into v. A missing file leaves v untouched and
// reports ok=false without an error.
func ReadJSON(path string, v any) (ok bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(data, v)
}
