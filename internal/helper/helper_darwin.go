package helper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"github.com/YuanZhe-99/MyGo-Helper/service"
	"runtime"
)

// Label is the launchd job of the helper.
const Label = "com.yuanzhe.easytiermygo.helper"

func plistPath() string { return "/Library/LaunchDaemons/" + Label + ".plist" }

// plist is the LaunchDaemon. The helper always runs (launchd socket
// activation needs a C API); Follow GUI is enforced by the daemon, which
// runs networks only while a GUI session is attached unless background
// mode is on.
func plist() string {
	return service.Plist(Label, []string{svcPath(), "run", "--host", "helper"}, `<key>SoftResourceLimits</key><dict><key>NumberOfFiles</key><integer>10240</integer></dict><key>StandardErrorPath</key><string>`+filepath.Join(StateDir, "helper.log")+`</string>`)
}

// ensureRootDir verifies dir is not a symlink, creates it if absent, and
// enforces root:wheel ownership and mode.
func ensureRootDir(dir string, mode os.FileMode) error {
	if rp, err := fsutil.IsReparseOrSymlink(dir); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("%w: %s", fsutil.ErrSymlink, dir)
	}
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if rp, err := fsutil.IsReparseOrSymlink(dir); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("%w: %s", fsutil.ErrSymlink, dir)
	}
	if err := os.Chown(dir, 0, 0); err != nil {
		return err
	}
	return os.Chmod(dir, mode)
}

// Install copies the binaries (verifying their macOS code signatures against
// the running signed helper's designated requirement when signed), locks down
// BinDir and StateDir, records the operator and loads the daemon.
func Install(o InstallOptions) error {
	if os.Geteuid() != 0 {
		return errors.New("installing the helper needs administrator rights")
	}
	dir, err := service.UpdateSource("", o.From)
	if err != nil {
		return err
	}
	o.From = dir
	if err := ensureRootDir(filepath.Dir(BinDir), 0o755); err != nil {
		return err
	}
	if err := ensureRootDir(BinDir, 0o755); err != nil {
		return err
	}
	if err := installDarwinBinaries(BinDir, o.From, o.AllowUnsigned); err != nil {
		return err
	}
	if err := ensureRootDir(StateDir, 0o700); err != nil {
		return err
	}
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator": o.Operator, "app_dir": o.From}); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(plistPath(), []byte(plist()), 0o644); err != nil {
		return err
	}
	return reload()
}

// installDarwinBinaries stages executables from the possibly user-writable
// app bundle into root-owned binDir before checking signatures and renaming
// into place, eliminating TOCTOU during initial install.
func installDarwinBinaries(binDir, from string, allowUnsigned bool) error {
	var selfReq string
	if self, err := os.Executable(); err == nil {
		if req, err := designatedRequirement(self); err == nil && !strings.Contains(req, "cdhash ") {
			// Real signing identity (e.g. Apple Development Team ID): require
			// every installed binary to verify strictly against the same team.
			selfReq = req
		}
	}
	if selfReq == "" && bundlesig.RequireSigned() {
		return errors.New("signed release build has no valid macOS code signature")
	}
	if selfReq == "" && !allowUnsigned {
		// Ad hoc or unsigned dev build: require explicit --allow-unsigned.
		return fmt.Errorf("install bundle in %s is not signed with a release code-signing identity (pass --allow-unsigned only for development builds)", from)
	}
	s := manager.Spec
	s.BinDir = binDir
	b, err := s.ReadFiles(from)
	if err != nil {
		return err
	}
	for _, name := range s.Required {
		if err := bundlesig.VerifyExecutablePlatform(b.Data[name], runtime.GOOS, runtime.GOARCH); err != nil {
			return err
		}
	}
	return s.Replace(b, func(path string) error {
		if err := prepareBinary(path); err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.Base(path), ".new")
		if selfReq == "" || name == "upx-COPYING" {
			return nil
		}
		req := selfReq
		if name != s.Executable {
			if _, team, ok := strings.Cut(req, " and "); ok {
				req = team
			}
		}
		return service.System("codesign", "--verify", "--strict", "-R="+req, path)
	})
}

// reload replaces the loaded daemon job with the one in plistPath.
// Notes: launchctl bootout returns before launchd has removed the job (the
// daemon first stops its networks), and a bootstrap until then fails with
// "Input/output error", leaving no helper running (regression: a reinstall
// from the update banner installed the files and then lost the job). So it
// waits for the old job to go and retries the bootstrap briefly.
func reload() error {
	_ = launchctl("bootout", "system/"+Label)
	for deadline := time.Now().Add(20 * time.Second); loaded() && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
	var err error
	for range 10 {
		if err = launchctl("bootstrap", "system", plistPath()); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

// loaded reports whether launchd has the daemon job.
func loaded() bool {
	lc, err := fsutil.SystemBin("launchctl")
	if err != nil {
		return false
	}
	return exec.Command(lc, "print", "system/"+Label).Run() == nil
}

// Uninstall unloads and removes the helper, its empty socket directory and
// the `EasyTier MyGo` folder above its files once that is empty.
func Uninstall(purge bool) error { return manager.Uninstall(purge, uninstall) }

// uninstall removes the registered service and purges state only on explicit request.
func uninstall(purge bool) error {
	if os.Geteuid() != 0 {
		return errors.New("removing the helper needs administrator rights")
	}
	_ = launchctl("bootout", "system/"+Label)
	if err := os.Remove(plistPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// The daemon removes its socket on exit; the directory stays behind.
	_ = os.Remove(filepath.Dir(localapi.SystemSocketPath))
	if err := removeWithParent(BinDir); err != nil {
		return err
	}
	if purge {
		return removeWithParent(StateDir)
	}
	return nil
}

// SetBackground needs nothing from launchd: the helper always runs and the
// daemon's setting decides whether networks run without a session.
func SetBackground(bool) error { return nil }

// Inspect reports the installed helper.
func Inspect() Status { return manager.Spec.Inspect() }

// SelfUpdate replaces the binaries with the app's when each one's code
// signature satisfies the designated requirement of the installed copy (the
// same signing identity) and reports a strictly newer valid version, and restarts.
// Notes: a release build re-signs every executable inside the app, so the
// bundle manifest (internal/bundlesig) never matches on macOS; the code
// signature is checked instead. An ad hoc signed helper designates its own
// hash, so updating it needs the administrator prompt.
func SelfUpdate(from, running string, _ func() error) error {
	if err := manager.SelfUpdate(from, running, true, func(dir, v string) error { return replaceSigned(BinDir, dir, v) }, prepareBinary); err != nil {
		return err
	}
	go func() {
		time.Sleep(time.Second)
		if err := launchctl("kickstart", "-k", "system/"+Label); err != nil {
			manager.RestartFailed()
		}
	}()
	return nil
}

// replaceSigned installs the app's copies of Binaries into binDir.
//
// Inputs: binDir, the root-owned helper directory; from, the user-writable
// app directory; running, the helper's version.
// Side effects: replaces the files in binDir, or leaves them untouched and
// removes its staged copies on any error.
// Notes: each file is read via ReadRegularFileLimited (refusing symlinks and
// FIFOs), written into root-owned binDir first, and verified there via
// /usr/bin/codesign before renaming into place. The staged daemon must report
// a valid version strictly newer than running.
func replaceSigned(binDir, from, running string) error {
	s := manager.Spec
	s.BinDir = binDir
	s.Optional = nil
	b, err := s.ReadFiles(from)
	if err != nil {
		return err
	}
	if err := s.Validate(b); err != nil {
		return err
	}
	return s.Replace(b, func(path string) error {
		if err := prepareBinary(path); err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.Base(path), ".new")
		req, err := designatedRequirement(filepath.Join(binDir, name))
		if err != nil {
			return err
		}
		if err := service.System("codesign", "--verify", "--strict", "-R="+req, path); err != nil {
			return err
		}
		if name != s.Executable {
			return nil
		}
		out, err := exec.Command(path, "version").Output()
		if err != nil {
			return err
		}
		return service.CheckVersion(strings.TrimSpace(string(out)), running, false, "", "")
	})
}

// designatedRequirement is the code requirement a file's signature
// designates (for a real identity: its identifier and certificate; ad hoc:
// its hash, which codesign prints as a comment).
func designatedRequirement(path string) (string, error) {
	csBin, err := fsutil.SystemBin("codesign")
	if err != nil {
		return "", err
	}
	out, err := exec.Command(csBin, "-d", "-r-", path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("codesign: %v: %s", err, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if r, ok := strings.CutPrefix(strings.TrimPrefix(line, "# "), "designated => "); ok && strings.TrimSpace(r) != "" {
			return r, nil
		}
	}
	return "", fmt.Errorf("%s designates no requirement", path)
}

// launchctl runs the trusted service manager tool.
func launchctl(args ...string) error { return service.System("launchctl", args...) }
