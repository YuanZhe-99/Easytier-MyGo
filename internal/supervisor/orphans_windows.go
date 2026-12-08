//go:build windows

package supervisor

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// CleanupOrphans stops any easytier-core or tailscaled child processes recorded
// in <stateDir>/run/*/core.pid that somehow outlived a previous daemon, and
// removes stale core.pid files.
// Notes: Windows Job Objects (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) already end
// child cores when the daemon exits, so this is defense-in-depth plus stale
// PID-file cleanup.
func CleanupOrphans(stateDir string, logf func(string, ...any)) {
	if stateDir == "" {
		return
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	runDir := filepath.Join(filepath.Clean(stateDir), "run")
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return
	}
	selfPID := os.Getpid()
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		pidPath := filepath.Join(runDir, de.Name(), corePIDFile)
		var rec pidRecord
		ok, err := fsutil.ReadJSON(pidPath, &rec)
		if !ok {
			continue
		}
		if err == nil && rec.PID > 0 && rec.PID != selfPID && rec.Bin != "" {
			if img, alive := windowsProcessImage(uint32(rec.PID)); alive &&
				strings.EqualFold(filepath.Clean(img), filepath.Clean(rec.Bin)) {
				logf("stopping orphaned core process %d", rec.PID)
				killGroup(rec.PID)
			}
		}
		_ = os.Remove(pidPath)
	}
}

func windowsProcessImage(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", false
	}
	return windows.UTF16ToString(buf[:n]), true
}
