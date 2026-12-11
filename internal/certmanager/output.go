package certmanager

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Default output file names and modes.
const (
	DefaultCertFile      = "cert.pem"
	DefaultFullchainFile = "fullchain.pem"
	DefaultKeyFile       = "key.pem"
	DefaultCertMode      = 0o644
	DefaultKeyMode       = 0o600
)

// WriteOutputs replaces a job's files with a new certificate.
// Inputs: f names the files (an empty Cert or Fullchain is skipped);
// certMode applies to the certificate files, keyMode to the key.
// Side effects: creates missing parent directories (0755, so a web server
// can reach the files); every file is first written and synced as a
// temporary file inside an os.Root handle on the target directory, and only
// when all of them are complete are they renamed over the targets, key last.
// A failure before the renames leaves the old files untouched.
// Notes: using os.Root pins the directory handle against symlink/junction
// swaps after directory open, and refuses existing symlinks at target names.
func WriteOutputs(f Files, leaf *Leaf, ca *CA, certMode, keyMode os.FileMode) error {
	return WriteOutputsVerified(f, leaf, ca, certMode, keyMode, "")
}

// WriteOutputsVerified is WriteOutputs with an optional expectedResolvedDir
// check: when expectedResolvedDir is non-empty (privileged helper custom OutDir),
// the target directory is opened via os.OpenRoot and verified to resolve to
// expectedResolvedDir before any temporary file is created or renamed.
func WriteOutputsVerified(f Files, leaf *Leaf, ca *CA, certMode, keyMode os.FileMode, expectedResolvedDir string) error {
	type item struct {
		name string
		data []byte
		mode os.FileMode
	}
	if f.Key == "" {
		return errors.New("no key file configured")
	}
	dir := filepath.Dir(f.Key)
	var items []item
	add := func(path string, data []byte, mode os.FileMode) error {
		if path == "" {
			return nil
		}
		if filepath.Dir(path) != dir {
			return fmt.Errorf("output file %s is outside %s", path, dir)
		}
		name := filepath.Base(path)
		if !fsutil.SafePathComponent(name) {
			return fmt.Errorf("invalid output file name %q", name)
		}
		items = append(items, item{name: name, data: data, mode: mode})
		return nil
	}
	if err := add(f.Cert, leaf.CertPEM, certMode); err != nil {
		return err
	}
	if err := add(f.Fullchain, leaf.FullchainPEM(ca), certMode); err != nil {
		return err
	}
	if err := add(f.Key, leaf.KeyPEM, keyMode); err != nil {
		return err
	}

	if expectedResolvedDir != "" {
		resolved, err := resolveDir(dir)
		if err != nil || resolved != expectedResolvedDir {
			return fmt.Errorf("%w: the folder %s no longer leads where it did when it was approved", ErrNeedsApproval, dir)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if expectedResolvedDir != "" {
		resolved, err := fsutil.ResolveRealPath(dir)
		if err != nil || resolved != expectedResolvedDir {
			return fmt.Errorf("%w: the folder %s no longer leads where it did when it was approved", ErrNeedsApproval, dir)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if expectedResolvedDir != "" {
		// Re-check identity of the opened directory handle against the approved path.
		fiRoot, err1 := root.Stat(".")
		fiExp, err2 := os.Lstat(expectedResolvedDir)
		if err1 != nil || err2 != nil || !os.SameFile(fiRoot, fiExp) {
			return fmt.Errorf("%w: the folder %s changed during open", ErrNeedsApproval, dir)
		}
	}

	var temps []string
	cleanup := func() {
		for _, t := range temps {
			if t != "" {
				_ = root.Remove(t)
			}
		}
	}
	for _, it := range items {
		if fi, err := root.Lstat(it.name); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
				cleanup()
				return fmt.Errorf("%w: %s", fsutil.ErrSymlink, it.name)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			cleanup()
			return err
		}
		tmp, err := writeTempInRoot(root, it.name, it.data, it.mode)
		if err != nil {
			cleanup()
			return err
		}
		temps = append(temps, tmp)
	}
	for i, it := range items {
		if fi, err := root.Lstat(it.name); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
				cleanup()
				return fmt.Errorf("%w: %s", fsutil.ErrSymlink, it.name)
			}
		}
		if err := root.Rename(temps[i], it.name); err != nil {
			cleanup()
			return fmt.Errorf("replace %s: %w", filepath.Join(dir, it.name), err)
		}
		temps[i] = ""
	}
	return nil
}

// writeTempInRoot writes data to a synced temporary file inside root, with
// mode set on the open descriptor before any byte is written.
func writeTempInRoot(root *os.Root, base string, data []byte, mode os.FileMode) (string, error) {
	var tmp *os.File
	var name string
	var err error
	for range 16 {
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		name = "." + base + ".tmp-" + hex.EncodeToString(rnd[:])
		tmp, err = root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = root.Remove(name)
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(mode); err != nil {
			return fail(err)
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = root.Remove(name)
		return "", err
	}
	return name, nil
}
