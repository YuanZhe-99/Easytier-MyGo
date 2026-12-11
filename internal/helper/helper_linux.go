package helper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

const unitDir = "/etc/systemd/system"

func socketUnitPath() string  { return filepath.Join(unitDir, Unit+".socket") }
func serviceUnitPath() string { return filepath.Join(unitDir, Unit+".service") }

// ensureRootDir verifies dir is not a symlink, creates it if absent, and
// enforces root:root ownership and mode so pre-created attacker directories
// cannot retain weak permissions or ownership.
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

// Install copies the binaries (verifying the signed bundle when present or
// required), creates the group, records the operator, writes the units and
// enables the on-demand socket.
// Side effects: root-only changes to /usr/local/libexec, /var/lib,
// /etc/systemd/system and /etc/group.
func Install(o InstallOptions) error {
	if os.Geteuid() != 0 {
		return errors.New("installing the helper needs root")
	}
	bundle, signed, err := readInstallBundle(o.From, o.AllowUnsigned)
	if err != nil {
		return err
	}
	if err := ensureRootDir(BinDir, 0o755); err != nil {
		return err
	}
	if signed {
		if err := installBundle(BinDir, bundle); err != nil {
			return fmt.Errorf("install verified bundle: %w", err)
		}
	} else {
		for _, name := range Binaries {
			src := filepath.Join(o.From, name)
			data, err := fsutil.ReadRegularFileLimited(src, maxHelperBinarySize)
			if err != nil {
				return fmt.Errorf("install %s: %w", name, err)
			}
			if name == "easytier-mygo-svc" {
				if err := verifyExecPlatform(data, runtime.GOOS, runtime.GOARCH); err != nil {
					return fmt.Errorf("install %s: %w", name, err)
				}
			}
			if err := writeRootOwned(filepath.Join(BinDir, name), data); err != nil {
				return fmt.Errorf("install %s: %w", name, err)
			}
		}
		for _, name := range Optional {
			if src := filepath.Join(o.From, name); fileExists(src) {
				if err := copyRootOwned(src, filepath.Join(BinDir, name)); err != nil {
					return fmt.Errorf("install %s: %w", name, err)
				}
			}
		}
	}
	if _, err := user.LookupGroup(Group); err != nil {
		groupadd, err := fsutil.SystemBin("groupadd")
		if err != nil {
			return err
		}
		if out, err := exec.Command(groupadd, "--system", Group).CombinedOutput(); err != nil {
			return fmt.Errorf("groupadd: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if err := ensureRootDir(StateDir, 0o700); err != nil {
		return err
	}
	op := o.Operator
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator": op}); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(socketUnitPath(), []byte(SocketUnit()), 0o644); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(serviceUnitPath(), []byte(ServiceUnit()), 0o644); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	// A reinstall replaces a running helper with the new binary.
	_ = systemctl("try-restart", Unit+".service")
	return systemctl("enable", "--now", Unit+".socket")
}

// Uninstall stops and removes the helper; purge also deletes its state
// (networks, events) and the group.
func Uninstall(purge bool) error {
	if os.Geteuid() != 0 {
		return errors.New("removing the helper needs root")
	}
	_ = systemctl("disable", "--now", Unit+".service", Unit+".socket")
	for _, p := range []string{serviceUnitPath(), socketUnitPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_ = systemctl("daemon-reload")
	// The socket's directory under /run stays behind once systemd closed
	// the socket; remove it only when it is empty.
	_ = os.Remove(filepath.Dir(localapi.SystemSocketPath))
	if err := os.RemoveAll(BinDir); err != nil {
		return err
	}
	if purge {
		if err := os.RemoveAll(StateDir); err != nil {
			return err
		}
		if _, err := user.LookupGroup(Group); err == nil {
			if groupdel, err := fsutil.SystemBin("groupdel"); err == nil {
				_ = exec.Command(groupdel, Group).Run()
			}
		}
	}
	return nil
}

// SetBackground enables or disables starting the helper at boot.
func SetBackground(on bool) error {
	if on {
		return systemctl("enable", Unit+".service")
	}
	return systemctl("disable", Unit+".service")
}

// Inspect reports the installed helper without privileges.
func Inspect() Status {
	var s Status
	if _, err := os.Stat(socketUnitPath()); err != nil {
		return s
	}
	s.Installed = true
	if sc, err := fsutil.SystemBin("systemctl"); err == nil {
		s.Active = exec.Command(sc, "is-active", "--quiet", Unit+".socket").Run() == nil
		s.Background = exec.Command(sc, "is-enabled", "--quiet", Unit+".service").Run() == nil
	}
	if out, err := exec.Command(svcPath(), "version").Output(); err == nil {
		s.Version = strings.TrimSpace(string(out))
	}
	return s
}

func systemctl(args ...string) error {
	sc, err := fsutil.SystemBin("systemctl")
	if err != nil {
		return err
	}
	out, err := exec.Command(sc, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SelfUpdate replaces the helper's binaries with a signed bundle from an
// app directory (no administrator prompt): the bundle's manifest must
// verify against the embedded release key, every file must match it, the
// architecture must match, and the version must be strictly newer than the
// running one. The helper restarts afterwards; running networks reconnect.
// Notes: installs the bytes that were verified, read once from the
// user-writable app directory (installBundle).
func SelfUpdate(from, running string) error {
	if !updateMu.TryLock() {
		return errors.New("a helper update is already in progress")
	}
	defer updateMu.Unlock()
	if err := fsutil.VerifyAdminOnlyPath(BinDir, true); err != nil {
		return fmt.Errorf("helper binary directory is not safely restricted: %w", err)
	}
	b, err := verifiedBundle(from, running)
	if err != nil {
		return err
	}
	if err := installBundle(BinDir, b); err != nil {
		return err
	}
	sc, _ := fsutil.SystemBin("systemctl")
	go func() {
		time.Sleep(time.Second)
		if sc != "" {
			_ = exec.Command(sc, "--no-block", "restart", Unit+".service").Run()
		}
	}()
	return nil
}
