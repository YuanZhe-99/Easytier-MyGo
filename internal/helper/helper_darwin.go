package helper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
)

// Label is the launchd job of the helper.
const Label = "com.yuanzhe.easytiermygo.helper"

func plistPath() string { return "/Library/LaunchDaemons/" + Label + ".plist" }

// plist is the LaunchDaemon. The helper always runs (launchd socket
// activation needs a C API); Follow GUI is enforced by the daemon, which
// runs networks only while a GUI session is attached unless background
// mode is on.
func plist() string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string><string>run</string><string>--host</string><string>helper</string>
	</array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>SoftResourceLimits</key>
	<dict>
		<key>NumberOfFiles</key><integer>10240</integer>
	</dict>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, Label, svcPath(), filepath.Join(StateDir, "helper.log"))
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
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator": o.Operator}); err != nil {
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
	csBin, csErr := fsutil.SystemBin("codesign")
	staged := map[string]string{}
	defer func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}()
	for _, name := range append(append([]string{}, Binaries...), Optional...) {
		src := filepath.Join(from, name)
		if !fileExists(src) {
			if contains(Binaries, name) {
				return fmt.Errorf("install %s: missing", name)
			}
			continue
		}
		data, err := fsutil.ReadRegularFileLimited(src, maxHelperBinarySize)
		if err != nil {
			return fmt.Errorf("install %s: %w", name, err)
		}
		if contains(Binaries, name) {
			if err := verifyExecPlatform(data, runtime.GOOS, runtime.GOARCH); err != nil {
				return fmt.Errorf("install %s: %w", name, err)
			}
		}
		dst := filepath.Join(binDir, name)
		tmp := dst + ".install"
		if err := writeRootOwned(tmp, data); err != nil {
			return fmt.Errorf("install %s: %w", name, err)
		}
		staged[name] = tmp
		if selfReq != "" && contains(Binaries, name) {
			if csErr != nil {
				return csErr
			}
			// Verify strict signature on the root-owned staged copy. Note
			// companion binaries (easytier-core, easytier-cli) carry their own
			// identifier under the same Team ID, so verify strict signature +
			// matching anchor/team requirement.
			req := selfReq
			if name != "easytier-mygo-svc" {
				if idx := strings.Index(selfReq, " and "); idx >= 0 {
					req = selfReq[idx+5:]
				}
			}
			if out, err := exec.Command(csBin, "--verify", "--strict", "-R="+req, tmp).CombinedOutput(); err != nil {
				return fmt.Errorf("install %s: code signature check failed: %s", name, strings.TrimSpace(string(out)))
			}
		}
	}
	for name, tmp := range staged {
		if err := os.Rename(tmp, filepath.Join(binDir, name)); err != nil {
			return err
		}
		delete(staged, name)
	}
	return nil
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
func Uninstall(purge bool) error {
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
func Inspect() Status {
	var s Status
	if !fileExists(plistPath()) {
		return s
	}
	s.Installed = true
	s.Active = loaded()
	if out, err := exec.Command(svcPath(), "version").Output(); err == nil {
		s.Version = strings.TrimSpace(string(out))
	}
	return s
}

// SelfUpdate replaces the binaries with the app's when each one's code
// signature satisfies the designated requirement of the installed copy (the
// same signing identity) and reports a strictly newer valid version, and restarts.
// Notes: a release build re-signs every executable inside the app, so the
// bundle manifest (internal/bundlesig) never matches on macOS; the code
// signature is checked instead. An ad hoc signed helper designates its own
// hash, so updating it needs the administrator prompt.
func SelfUpdate(from, running string) error {
	if !updateMu.TryLock() {
		return errors.New("a helper update is already in progress")
	}
	defer updateMu.Unlock()
	if err := fsutil.VerifyAdminOnlyPath(BinDir, true); err != nil {
		return fmt.Errorf("helper binary directory is not safely restricted: %w", err)
	}
	if err := replaceSigned(BinDir, from, running); err != nil {
		return err
	}
	lc, _ := fsutil.SystemBin("launchctl")
	go func() {
		time.Sleep(time.Second)
		if lc != "" {
			_ = exec.Command(lc, "kickstart", "-k", "system/"+Label).Run()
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
	csBin, err := fsutil.SystemBin("codesign")
	if err != nil {
		return err
	}
	staged := map[string]string{}
	defer func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}()
	for _, name := range Binaries {
		dst := filepath.Join(binDir, name)
		req, err := designatedRequirement(dst)
		if err != nil {
			return err
		}
		data, err := fsutil.ReadRegularFileLimited(filepath.Join(from, name), maxHelperBinarySize)
		if err != nil {
			return err
		}
		tmp := dst + ".new"
		if err := writeRootOwned(tmp, data); err != nil {
			return err
		}
		staged[name] = tmp
		if out, err := exec.Command(csBin, "--verify", "--strict", "-R="+req, tmp).CombinedOutput(); err != nil {
			return fmt.Errorf("%s is not signed like the helper: %s", name, strings.TrimSpace(string(out)))
		}
	}
	out, err := exec.Command(staged["easytier-mygo-svc"], "version").Output()
	v := strings.TrimSpace(string(out))
	if err != nil || !version.Valid(v) {
		return fmt.Errorf("read the new helper's version (%q): %v", v, err)
	}
	if !version.Newer(v, running) {
		if version.Older(v, running) {
			return fmt.Errorf("bundle %s is older than the helper %s", v, running)
		}
		return fmt.Errorf("bundle %s is not newer than the running helper %s", v, running)
	}
	for _, name := range Binaries {
		if err := os.Rename(staged[name], filepath.Join(binDir, name)); err != nil {
			return err
		}
		delete(staged, name)
	}
	return nil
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

func launchctl(args ...string) error {
	lc, err := fsutil.SystemBin("launchctl")
	if err != nil {
		return err
	}
	if out, err := exec.Command(lc, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
