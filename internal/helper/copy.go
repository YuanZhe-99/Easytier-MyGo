package helper

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
)

const maxHelperBinarySize = 256 << 20

// updateMu serializes SelfUpdate so concurrent IPC requests cannot race on
// staged/renamed binaries in BinDir.
var updateMu sync.Mutex

// verifyExecPlatform checks that an executable's ELF/PE/Mach-O header matches
// the host OS/architecture; tests may swap it when using synthetic stubs.
var verifyExecPlatform = bundlesig.VerifyExecutablePlatform

// fileExists reports whether p exists.
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// copyRootOwned copies a regular file once via ReadRegularFileLimited (refusing
// symlinks, junctions, FIFOs, and oversized files) to dst atomically, owned by
// root (Unix) so only an administrator can replace it.
func copyRootOwned(src, dst string) error {
	data, err := fsutil.ReadRegularFileLimited(src, maxHelperBinarySize)
	if err != nil {
		return err
	}
	return writeRootOwned(dst, data)
}

// chownRoot gives p to root; tests replace it to run unprivileged.
var chownRoot = func(p string) error { return os.Chown(p, 0, 0) }

// writeRootOwned writes data to dst atomically as an executable, owned by
// root (Unix) so only an administrator can replace it.
func writeRootOwned(dst string, data []byte) error {
	if rp, err := fsutil.IsReparseOrSymlink(dst); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("%w: %s", fsutil.ErrSymlink, dst)
	}
	if err := fsutil.WriteFileAtomic(dst, data, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	return chownRoot(dst)
}

// requiredBundleFiles returns the required OS-native executables for this host.
func requiredBundleFiles() []string {
	out := make([]string, len(Binaries))
	for i, name := range Binaries {
		out[i] = exeName(name)
	}
	return out
}

// validateBundleForHost verifies that b contains all required binaries for
// this platform and that the daemon executable matches runtime.GOOS/GOARCH.
func validateBundleForHost(b bundlesig.Bundle) error {
	for _, req := range requiredBundleFiles() {
		if len(b.Data[req]) == 0 {
			return fmt.Errorf("bundle is missing required binary %s for %s/%s", req, runtime.GOOS, runtime.GOARCH)
		}
	}
	svc := exeName("easytier-mygo-svc")
	if err := verifyExecPlatform(b.Data[svc], runtime.GOOS, runtime.GOARCH); err != nil {
		return fmt.Errorf("%s platform check: %w", svc, err)
	}
	return nil
}

// verifiedBundle reads the signed bundle in from, checks its signature,
// verifies its version is strictly newer than running (preventing both
// downgrades and same-version replay restarts), and verifies platform/arch.
//
// Inputs: from, the user-writable app directory; running, this helper's
// version.
// Returns: the verified bundle, whose Data is what SelfUpdate installs.
func verifiedBundle(from, running string) (bundlesig.Bundle, error) {
	key, err := bundlesig.PublicKey()
	if err != nil {
		return bundlesig.Bundle{}, err
	}
	return verifiedBundleWithKey(from, running, key)
}

func verifiedBundleWithKey(from, running string, key ed25519.PublicKey) (bundlesig.Bundle, error) {
	b, err := bundlesig.Read(from, key)
	if err != nil {
		return b, err
	}
	if !version.Valid(b.Version) {
		return b, fmt.Errorf("bundle version %q is invalid", b.Version)
	}
	if !version.Newer(b.Version, running) {
		if version.Older(b.Version, running) {
			return b, fmt.Errorf("bundle %s is older than the helper %s", b.Version, running)
		}
		return b, fmt.Errorf("bundle %s is not newer than the running helper %s", b.Version, running)
	}
	if err := validateBundleForHost(b); err != nil {
		return b, err
	}
	return b, nil
}

// readInstallBundle enforces bundle signature verification during initial
// `helper install` on Linux and Windows:
//   - If bundle.json or bundle.sig is present in from, OR if this build was
//     linked with bundlesig.RequireSigned(), signature verification is
//     mandatory (any tampering, stripped signature, or wrong arch fails).
//   - Otherwise (development build without manifest), unsigned install is
//     permitted only when allowUnsigned is true.
//
// Returns: (bundle, true, nil) when a signed bundle was verified (caller must
// install ONLY bundle.Data, never re-reading from); (_, false, nil) when
// allowUnsigned explicitly permitted an unsigned dev install.
func readInstallBundle(from string, allowUnsigned bool) (bundlesig.Bundle, bool, error) {
	key, keyErr := bundlesig.PublicKey()
	return readInstallBundleWithKey(from, allowUnsigned, bundlesig.RequireSigned(), key, keyErr)
}

func readInstallBundleWithKey(from string, allowUnsigned, requireSigned bool, key ed25519.PublicKey, keyErr error) (bundlesig.Bundle, bool, error) {
	_, jsonErr := os.Lstat(filepath.Join(from, "bundle.json"))
	_, sigErr := os.Lstat(filepath.Join(from, "bundle.sig"))
	hasManifest := jsonErr == nil || sigErr == nil

	if hasManifest || requireSigned {
		if keyErr != nil {
			return bundlesig.Bundle{}, false, keyErr
		}
		b, err := bundlesig.Read(from, key)
		if err != nil {
			return bundlesig.Bundle{}, false, fmt.Errorf("verify install bundle: %w", err)
		}
		if err := validateBundleForHost(b); err != nil {
			return bundlesig.Bundle{}, false, fmt.Errorf("verify install bundle: %w", err)
		}
		return b, true, nil
	}
	if !allowUnsigned {
		return bundlesig.Bundle{}, false, fmt.Errorf("install bundle in %s is unsigned; release builds require bundle.json and bundle.sig (pass --allow-unsigned only for development builds)", from)
	}
	return bundlesig.Bundle{}, false, nil
}

// installBundle writes a verified bundle's files into binDir.
//
// Inputs: b, from bundlesig.Read; binDir, the root-owned helper directory.
// Side effects: replaces files in binDir. On Windows a running executable
// cannot be overwritten, so each old file is renamed aside to <name>.old
// first; if any subsequent write fails, every earlier file is rolled back
// from its .old backup so partial updates never leave mismatched binaries.
// Notes: writes exactly b.Data, never re-reading the app directory, so a
// file swapped there after verification is not installed.
func installBundle(binDir string, b bundlesig.Bundle) error {
	if rp, err := fsutil.IsReparseOrSymlink(binDir); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("%w: %s", fsutil.ErrSymlink, binDir)
	}
	type backup struct {
		dst    string
		old    string
		hadOld bool
	}
	var replaced []backup
	rollback := func() {
		for i := len(replaced) - 1; i >= 0; i-- {
			bk := replaced[i]
			_ = os.Remove(bk.dst)
			if bk.hadOld {
				_ = os.Rename(bk.old, bk.dst)
			}
		}
	}
	for _, name := range b.Names() {
		if !fsutil.SafePathComponent(name) || !bundlesig.AllowedFile(name) {
			rollback()
			return fmt.Errorf("disallowed bundle file %q", name)
		}
		dst := filepath.Join(binDir, name)
		if runtime.GOOS != "windows" {
			if err := writeRootOwned(dst, b.Data[name]); err != nil {
				return err
			}
			continue
		}
		old := dst + ".old"
		_ = os.Remove(old)
		hadOld := false
		if _, err := os.Lstat(dst); err == nil {
			if err := os.Rename(dst, old); err != nil {
				rollback()
				return fmt.Errorf("stage %s: %w", name, err)
			}
			hadOld = true
		}
		if err := writeRootOwned(dst, b.Data[name]); err != nil {
			if hadOld {
				_ = os.Rename(old, dst)
			}
			rollback()
			return err
		}
		replaced = append(replaced, backup{dst: dst, old: old, hadOld: hadOld})
	}
	return nil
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
