package helper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"github.com/YuanZhe-99/MyGo-Helper/service"
)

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
	return manager.Install(o.From, o.AllowUnsigned, func(dir string, b bundlesig.Bundle) error {
		o.From = dir
		return installVerified(o, b)
	})
}

// installVerified prepares protected destinations and registers the validated service.
func installVerified(o InstallOptions, bundle bundlesig.Bundle) error {
	if err := ensureRootDir(BinDir, 0o755); err != nil {
		return err
	}
	if err := installBundle(BinDir, bundle); err != nil {
		return fmt.Errorf("install helper files: %w", err)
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
	appDir := o.From
	// The temporary SquashFS mount of a Linux AppImage changes after each launch.
	if strings.HasPrefix(appDir, "/tmp/.mount_") {
		appDir = ""
	}
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator": o.Operator, "app_dir": appDir}); err != nil {
		return err
	}
	if err := manager.Spec.InstallUnits(); err != nil {
		return err
	}
	// A reinstall replaces a running helper with the new binary.
	_ = systemctl("try-restart", Unit+".service")
	return systemctl("enable", "--now", Unit+".socket")
}

// Uninstall stops and removes the helper; purge also deletes its state
// (networks, events) and the group.
func Uninstall(purge bool) error { return manager.Uninstall(purge, uninstall) }

// uninstall removes the registered service and purges state only on explicit request.
func uninstall(purge bool) error {
	if os.Geteuid() != 0 {
		return errors.New("removing the helper needs root")
	}
	if err := manager.Spec.RemoveUnits(); err != nil {
		return err
	}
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

// systemctl runs the trusted system manager tool.
func systemctl(args ...string) error { return service.System("systemctl", args...) }

// SetBackground enables or disables starting the helper at boot.
func SetBackground(on bool) error {
	if on {
		return systemctl("enable", Unit+".service")
	}
	return systemctl("disable", Unit+".service")
}

// Inspect reports the installed helper without privileges.
func Inspect() Status { return manager.Spec.Inspect() }

// SelfUpdate replaces the helper's binaries with a signed bundle from an
// app directory (no administrator prompt): the bundle's manifest must
// verify against the embedded release key, every file must match it, the
// architecture must match, and the version must be strictly newer than the
// running one. The helper restarts afterwards; running networks reconnect.
// Notes: installs the bytes that were verified, read once from the
// user-writable app directory (installBundle).
func SelfUpdate(from, running string, _ func() error) error {
	if err := manager.SelfUpdate(from, running, true, nil, prepareBinary); err != nil {
		return err
	}
	go func() {
		time.Sleep(time.Second)
		if err := systemctl("--no-block", "restart", Unit+".service"); err != nil {
			manager.RestartFailed()
		}
	}()
	return nil
}
