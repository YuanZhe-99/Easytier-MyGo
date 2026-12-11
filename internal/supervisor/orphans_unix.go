//go:build !windows

package supervisor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// CleanupOrphans stops any easytier-core or tailscaled child processes left
// behind by an earlier crashed daemon for stateDir.
//
// Inputs: stateDir is the daemon's state directory (locked by the caller, or
// being uninstalled); logf receives non-secret diagnostics.
// Side effects: sends SIGTERM (then SIGKILL after a grace period) to verified
// orphaned core process groups and removes stale core.pid files.
// Notes: on macOS there is no Pdeathsig, so an ungraceful helper exit leaves
// child cores running under PID 1 holding ports and tailscaled.sock. Both
// <stateDir>/run/*/core.pid and live argv matching stateDir are checked;
// unrelated or system Tailscale processes are never touched.
func CleanupOrphans(stateDir string, logf func(string, ...any)) {
	if stateDir == "" {
		return
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	cleanState := filepath.Clean(stateDir)
	runDir := filepath.Join(cleanState, "run")
	selfPID, ppid := os.Getpid(), os.Getppid()

	type target struct {
		pid     int
		pidPath string
	}
	targets := map[int]target{}

	// 1. Check recorded <stateDir>/run/*/core.pid files.
	if entries, err := os.ReadDir(runDir); err == nil {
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
			if err != nil || rec.PID <= 1 || rec.PID == selfPID || rec.PID == ppid {
				_ = os.Remove(pidPath)
				continue
			}
			args, alive := unixProcessArgs(rec.PID)
			if !alive || !matchesPIDRecord(args, rec.Bin, cleanState) {
				_ = os.Remove(pidPath)
				continue
			}
			targets[rec.PID] = target{pid: rec.PID, pidPath: pidPath}
		}
	}

	// 2. Also scan live processes whose command line references stateDir,
	// catching legacy orphans left by a crash before core.pid existed or after
	// a --purge removed stateDir.
	for pid, args := range scanUnixProcesses() {
		if pid <= 1 || pid == selfPID || pid == ppid {
			continue
		}
		if _, seen := targets[pid]; seen {
			continue
		}
		if isOrphanCoreForState(args, cleanState) {
			targets[pid] = target{pid: pid}
		}
	}

	if len(targets) == 0 {
		return
	}
	for _, t := range targets {
		logf("stopping orphaned core process %d", t.pid)
		terminateGroup(t.pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		anyAlive := false
		for _, t := range targets {
			if unixProcessAlive(t.pid) {
				anyAlive = true
				break
			}
		}
		if !anyAlive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, t := range targets {
		if unixProcessAlive(t.pid) {
			logf("killing unresponsive orphaned core process %d", t.pid)
			killGroup(t.pid)
		}
	}
	killDeadline := time.Now().Add(time.Second)
	for time.Now().Before(killDeadline) {
		anyAlive := false
		for _, t := range targets {
			if unixProcessAlive(t.pid) {
				anyAlive = true
				break
			}
		}
		if !anyAlive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, t := range targets {
		if t.pidPath != "" {
			clearPIDFile(t.pidPath, t.pid)
		}
	}
}

func unixProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func unixProcessArgs(pid int) (string, bool) {
	if !unixProcessAlive(pid) {
		return "", false
	}
	psBin, err := fsutil.SystemBin("ps")
	if err != nil {
		return "", false
	}
	out, err := exec.Command(psBin, "-o", "uid=,args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", false
	}
	uid, args, ok := parseUIDArgs(string(out))
	if !ok || uid != os.Geteuid() {
		return "", false
	}
	return args, true
}

func scanUnixProcesses() map[int]string {
	psBin, err := fsutil.SystemBin("ps")
	if err != nil {
		return nil
	}
	out, err := exec.Command(psBin, "-ax", "-o", "pid=,uid=,args=").Output()
	if err != nil {
		return nil
	}
	return parseUnixPSForUID(string(out), os.Geteuid())
}

// parseUIDArgs parses `ps -o uid=,args=` output into uid and args.
func parseUIDArgs(line string) (int, string, bool) {
	line = strings.TrimSpace(line)
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(line) {
		return 0, "", false
	}
	uid, err := strconv.Atoi(line[:i])
	if err != nil {
		return 0, "", false
	}
	args := strings.TrimSpace(line[i:])
	if args == "" {
		return 0, "", false
	}
	return uid, args, true
}

// parseUnixPSForUID parses `ps -ax -o pid=,uid=,args=` output and returns only
// processes running with effective UID wantUID so a root helper never kills
// an unrelated non-root user's process.
func parseUnixPSForUID(output string, wantUID int) map[int]string {
	res := map[int]string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := 0
		for i < len(line) && line[i] >= '0' && line[i] <= '9' {
			i++
		}
		if i == 0 || i >= len(line) {
			continue
		}
		pid, err := strconv.Atoi(line[:i])
		if err != nil || pid <= 1 {
			continue
		}
		uid, args, ok := parseUIDArgs(line[i:])
		if !ok || uid != wantUID {
			continue
		}
		res[pid] = args
	}
	return res
}

// matchesPIDRecord reports whether a live process's command line still matches
// a recorded core.pid entry (preventing recycled-PID false kills).
func matchesPIDRecord(args, bin, stateDir string) bool {
	if args == "" {
		return false
	}
	if bin != "" {
		if strings.HasPrefix(args, bin+" ") || args == bin {
			return true
		}
		base := filepath.Base(bin)
		if base != "" && (strings.HasPrefix(args, base+" ") || strings.Contains(args, "/"+base+" ")) {
			if stateDir == "" || strings.Contains(args, stateDir+string(filepath.Separator)) {
				return true
			}
		}
	}
	return isOrphanCoreForState(args, stateDir)
}

// isOrphanCoreForState reports whether args is an easytier-core or tailscaled
// process whose arguments point inside stateDir (never matching system
// Tailscale, easytier-mygo-svc itself, or unrelated processes).
func isOrphanCoreForState(args, stateDir string) bool {
	if args == "" || stateDir == "" {
		return false
	}
	prefix := filepath.Clean(stateDir) + string(filepath.Separator)
	if !strings.Contains(args, prefix) {
		return false
	}
	return hasManagedCoreBinary(args)
}

// hasManagedCoreBinary reports whether args launches easytier-core or
// tailscaled (handling macOS paths containing spaces such as
// "/Library/Application Support/EasyTier MyGo/...").
func hasManagedCoreBinary(args string) bool {
	for _, name := range []string{"easytier-core", "tailscaled"} {
		if args == name || strings.HasPrefix(args, name+" ") {
			return true
		}
		// Match "<path>/<name> <args>" before any flag token so a flag value
		// mentioning the name in another binary (e.g. easytier-mygo-svc) does
		// not match.
		needle := "/" + name + " "
		if idx := strings.Index(args, needle); idx >= 0 {
			before := args[:idx]
			if !strings.Contains(before, " -") {
				return true
			}
		}
	}
	return false
}
