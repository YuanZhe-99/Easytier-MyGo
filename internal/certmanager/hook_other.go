//go:build !unix && !windows

package certmanager

import (
	"os"
	"os/exec"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// restrictedHookPlatformEnv builds the sanitized OS environment for hooks
// running under the privileged helper on other platforms.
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

// setProcessGroup keeps exec's default: a timeout kills the hook's
// process, and WaitDelay stops waiting for children holding its output.
func setProcessGroup(cmd *exec.Cmd) {}

// setNoWindow: console windows exist only on Windows.
func setNoWindow(*exec.Cmd) {}

// rawCmdLine: only cmd.exe needs its command line untouched.
func rawCmdLine(*exec.Cmd, string) {}
