package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
)

// ServiceName is the Windows service of the helper.
const ServiceName = "EasyTierMyGoHelper"

// Elevated reports whether this process has administrator rights (an
// elevated token; the service runs as SYSTEM).
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// Install verifies the bundle (requiring a valid signature when bundle.json /
// bundle.sig exist or on release builds), copies the binaries, takes ownership
// and locks down BinDir and StateDir natively via Win32 SetNamedSecurityInfo
// (refusing NTFS junctions/symlinks and never invoking icacls), records the
// operator and registers an automatically started service.
func Install(o InstallOptions) error {
	if !Elevated() {
		return errors.New("installing the helper needs administrator rights")
	}
	if o.OperatorSID != "" {
		if _, err := windows.StringToSid(o.OperatorSID); err != nil {
			return fmt.Errorf("invalid operator SID %q: %w", o.OperatorSID, err)
		}
	}
	return manager.Install(o.From, o.AllowUnsigned, func(dir string, b bundlesig.Bundle) error {
		o.From = dir
		return installVerified(o, b)
	})
}

// installVerified prepares protected destinations and registers the validated service.
func installVerified(o InstallOptions, bundle bundlesig.Bundle) error {
	// Refuse NTFS junctions or symlinks on any target directory BEFORE touching them.
	root := filepath.Dir(StateDir)
	for _, d := range []string{filepath.Dir(BinDir), BinDir, root, StateDir} {
		if rp, err := fsutil.IsReparseOrSymlink(d); err != nil {
			return err
		} else if rp {
			return fmt.Errorf("refusing to install into reparse point %s: %w", d, fsutil.ErrSymlink)
		}
	}
	if err := manager.Spec.StopWindows(false); err != nil {
		return err
	}
	if err := os.MkdirAll(BinDir, 0o755); err != nil {
		return err
	}
	if err := fsutil.LockDownAdminDir(filepath.Dir(BinDir), []string{"S-1-5-32-545"}, true, false); err != nil {
		return fmt.Errorf("lock down %s: %w", filepath.Dir(BinDir), err)
	}
	if err := fsutil.LockDownAdminDir(BinDir, []string{"S-1-5-32-545"}, true, true); err != nil {
		return fmt.Errorf("lock down %s: %w", BinDir, err)
	}
	if bundle.Version == "" {
		bundle.Version = version.Version
	}
	if err := installBundle(BinDir, bundle); err != nil {
		return fmt.Errorf("install helper files: %w", err)
	}
	// Re-apply BinDir lockdown recursively so every installed file is owned by
	// Administrators/SYSTEM with Protected DACL.
	if err := fsutil.LockDownAdminDir(BinDir, []string{"S-1-5-32-545"}, true, true); err != nil {
		return fmt.Errorf("lock down %s: %w", BinDir, err)
	}
	if err := os.MkdirAll(StateDir, 0o700); err != nil {
		return err
	}
	// Take ownership and set Protected DACL on %ProgramData%\EasyTier MyGo
	// (non-inheriting RX for the operator so they can traverse to ctl.sock,
	// never broad BUILTIN\Users when OperatorSID is known) and recursively lock
	// down %ProgramData%\EasyTier MyGo\state to SYSTEM + Administrators ONLY
	// so a pre-created attacker folder can never retain Owner/WRITE_DAC.
	var rootExtra []string
	if o.OperatorSID != "" {
		rootExtra = []string{o.OperatorSID}
	} else {
		rootExtra = []string{"S-1-5-32-545"}
	}
	if err := fsutil.LockDownAdminDir(root, rootExtra, false, false); err != nil {
		return fmt.Errorf("lock down %s: %w", root, err)
	}
	if err := fsutil.LockDownAdminDir(StateDir, nil, false, true); err != nil {
		return fmt.Errorf("lock down %s: %w", StateDir, err)
	}
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator_sid": o.OperatorSID, "app_dir": o.From}); err != nil {
		return err
	}
	return manager.Spec.RegisterWindows(waitHelperReady)
}

// waitHelperReady waits until the helper service accepts localapi requests,
// or fails early if the service stops after starting.
func waitHelperReady(s *mgr.Service, limit time.Duration) error {
	c := localapi.NewClient(localapi.SystemSocketPath)
	c.Timeout = 2 * time.Second
	start := time.Now()
	deadline := start.Add(limit)
	sawActive := false
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := c.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if st, qErr := s.Query(); qErr == nil {
			if st.State == svc.Running || st.State == svc.StartPending {
				sawActive = true
			} else if st.State == svc.Stopped && (sawActive || time.Since(start) > 3*time.Second) {
				return errors.New("helper service stopped after starting")
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("helper service did not answer: %w", lastErr)
	}
	return errors.New("helper service did not answer")
}

// Uninstall stops and deletes the service and its files, its Windows
// Firewall rule, and the `EasyTier MyGo` folders above them once they are
// empty.
func Uninstall(purge bool) error { return manager.Uninstall(purge, uninstall) }

// uninstall removes the registered service and purges state only on explicit request.
func uninstall(purge bool) error {
	if !Elevated() {
		return errors.New("removing the helper needs administrator rights")
	}
	if err := manager.Spec.StopWindows(true); err != nil {
		return err
	}
	_ = samehost.RemoveInbound()
	if err := removeWithParent(BinDir); err != nil {
		return err
	}
	if purge {
		return removeWithParent(StateDir)
	}
	return nil
}

// SetBackground needs nothing from the service manager: the helper always
// runs and the daemon's setting decides.
func SetBackground(bool) error { return nil }

// Inspect reports the installed helper. It asks only for query rights, so
// it works for a user without administrator rights (the GUI).
func Inspect() Status { return manager.Spec.Inspect() }

// SelfUpdate replaces the binaries from a signed bundle. A running
// executable cannot be overwritten on Windows, so the old one is renamed
// aside first; the helper then exits and the service manager restarts it.
// Notes: installs the bytes that were verified, read once from the
// user-writable app directory (installBundle).
// Inputs: drain stops supervised processes once the signed bundle passes validation.
func SelfUpdate(from, running string, drain func() error) error {
	stop := sync.OnceValue(drain)
	prepare := func(path string) error {
		if err := prepareBinary(path); err != nil {
			return err
		}
		return stop()
	}
	if err := manager.SelfUpdate(from, running, true, nil, prepare); err != nil {
		return err
	}
	go func() {
		time.Sleep(2 * time.Second)
		os.Exit(3) // recovery action: restart with the new executable
	}()
	return nil
}
