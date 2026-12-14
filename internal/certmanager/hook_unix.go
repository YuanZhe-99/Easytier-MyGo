//go:build unix

package certmanager

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// restrictedHookPlatformEnv builds the sanitized OS environment for hooks
// running under the privileged helper on Unix.
func restrictedHookPlatformEnv(safeDir string) []string {
	env := []string{"PATH=" + fsutil.TrustedPATH()}
	if safeDir != "" {
		env = append(env, "TMPDIR="+safeDir)
	}
	for _, k := range []string{"LANG", "LC_ALL", "TZ"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// setProcessGroup starts the hook in its own process group and makes a
// timeout kill the whole group, so `sh -c "a; b"` leaves nothing behind.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// setNoWindow: console windows exist only on Windows.
func setNoWindow(*exec.Cmd) {}

// rawCmdLine: only cmd.exe needs its command line untouched.
func rawCmdLine(*exec.Cmd, string) {}
