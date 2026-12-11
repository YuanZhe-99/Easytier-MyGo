package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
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
	bundle, signed, err := readInstallBundle(o.From, o.AllowUnsigned)
	if err != nil {
		return err
	}
	// Refuse NTFS junctions or symlinks on any target directory BEFORE touching them.
	root := filepath.Dir(StateDir)
	for _, d := range []string{filepath.Dir(BinDir), BinDir, root, StateDir} {
		if rp, err := fsutil.IsReparseOrSymlink(d); err != nil {
			return err
		} else if rp {
			return fmt.Errorf("refusing to install into reparse point %s: %w", d, fsutil.ErrSymlink)
		}
	}
	stopService()
	if err := os.MkdirAll(BinDir, 0o755); err != nil {
		return err
	}
	if err := fsutil.LockDownAdminDir(filepath.Dir(BinDir), []string{"S-1-5-32-545"}, true, false); err != nil {
		return fmt.Errorf("lock down %s: %w", filepath.Dir(BinDir), err)
	}
	if err := fsutil.LockDownAdminDir(BinDir, []string{"S-1-5-32-545"}, true, true); err != nil {
		return fmt.Errorf("lock down %s: %w", BinDir, err)
	}
	if signed {
		if err := installBundle(BinDir, bundle); err != nil {
			return fmt.Errorf("install verified bundle: %w", err)
		}
	} else {
		for _, name := range append(append([]string{}, Binaries...), Optional...) {
			file := name
			if name != "upx-COPYING" {
				file = exeName(name)
			}
			src := filepath.Join(o.From, file)
			if !fileExists(src) {
				if contains(Binaries, name) {
					return fmt.Errorf("install %s: missing", file)
				}
				continue
			}
			data, err := fsutil.ReadRegularFileLimited(src, maxHelperBinarySize)
			if err != nil {
				return fmt.Errorf("install %s: %w", file, err)
			}
			if name == "easytier-mygo-svc" {
				if err := verifyExecPlatform(data, runtime.GOOS, runtime.GOARCH); err != nil {
					return fmt.Errorf("install %s: %w", file, err)
				}
			}
			if err := writeRootOwned(filepath.Join(BinDir, file), data); err != nil {
				return fmt.Errorf("install %s: %w", file, err)
			}
		}
		// Unsigned dev builds copy companion drivers once via ReadRegularFileLimited.
		for _, dll := range WindowsDrivers {
			if src := filepath.Join(o.From, dll); fileExists(src) {
				if err := copyRootOwned(src, filepath.Join(BinDir, dll)); err != nil {
					return err
				}
			}
		}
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
	if err := fsutil.WriteJSON(filepath.Join(StateDir, "helper.json"), map[string]any{"operator_sid": o.OperatorSID}); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		s, err = m.CreateService(ServiceName, svcPath(), mgr.Config{
			DisplayName: "EasyTier MyGo helper",
			Description: "Runs EasyTier networks for EasyTier MyGo.",
			StartType:   mgr.StartAutomatic,
		}, "run", "--host", "helper")
		if err != nil {
			return err
		}
	} else if cfg, cfgErr := s.Config(); cfgErr == nil {
		// Reinstalls restore an altered binary path or disabled start type.
		cfg.DisplayName = "EasyTier MyGo helper"
		cfg.Description = "Runs EasyTier networks for EasyTier MyGo."
		cfg.StartType = mgr.StartAutomatic
		cfg.BinaryPathName = syscall.EscapeArg(svcPath()) + " run --host helper"
		if err := s.UpdateConfig(cfg); err != nil {
			s.Close()
			return err
		}
	}
	defer s.Close()
	// Restart after a failure, and after a self-update (which exits).
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second}}, 60)
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return waitHelperReady(s, 15*time.Second)
}

// hideCmd keeps console windows from flashing when helper commands run.
func hideCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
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

// stopService stops the helper service if it runs and waits for it to stop.
func stopService() {
	m, err := mgr.Connect()
	if err != nil {
		return
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return
	}
	if st.State != svc.StopPending {
		if next, err := s.Control(svc.Stop); err == nil {
			st = next
		}
	}
	for i := 0; i < 50 && st.State != svc.Stopped; i++ {
		time.Sleep(200 * time.Millisecond)
		if next, err := s.Query(); err == nil {
			st = next
		}
	}
}

// Uninstall stops and deletes the service and its files, its Windows
// Firewall rule, and the `EasyTier MyGo` folders above them once they are
// empty.
func Uninstall(purge bool) error {
	if !Elevated() {
		return errors.New("removing the helper needs administrator rights")
	}
	stopService()
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(ServiceName); err == nil {
			_ = s.Delete()
			s.Close()
		}
		m.Disconnect()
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
func Inspect() Status {
	var st Status
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return st
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return st
	}
	defer windows.CloseServiceHandle(h)
	st.Installed = true
	var q windows.SERVICE_STATUS
	if windows.QueryServiceStatus(h, &q) == nil {
		st.Active = q.CurrentState == windows.SERVICE_RUNNING
	}
	vc := exec.Command(svcPath(), "version")
	hideCmd(vc)
	if out, err := vc.Output(); err == nil {
		st.Version = strings.TrimSpace(string(out))
	}
	return st
}

// SelfUpdate replaces the binaries from a signed bundle. A running
// executable cannot be overwritten on Windows, so the old one is renamed
// aside first; the helper then exits and the service manager restarts it.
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
	go func() {
		time.Sleep(2 * time.Second)
		os.Exit(3) // recovery action: restart with the new executable
	}()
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
