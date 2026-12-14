//go:build windows

package certmanager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// restrictedHookPlatformEnv builds the fixed OS environment for hooks running
// under the privileged helper on Windows. System paths come from Win32 known
// folders and GetSystemDirectory rather than caller-supplied variables so
// native tools and Windows PowerShell run without writing literal
// "%SystemDrive%" directories or searching user-writable module folders.
func restrictedHookPlatformEnv(safeDir string) []string {
	sysDir := fsutil.SystemDir()
	sysRoot := filepath.Dir(sysDir)
	psModules := filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "Modules")
	pf := fsutil.ProgramFilesDir()
	if pf != "" {
		// List ProgramFiles\WindowsPowerShell\Modules AFTER System32's built-in
		// modules: otherwise Windows PowerShell 5.1 automatically prepends it
		// ahead of System32, forcing first-cmdlet discovery to scan third-party
		// SDK modules before finding built-in cmdlets (taking >30 s cold).
		psModules += ";" + filepath.Join(pf, "WindowsPowerShell", "Modules")
	}
	env := []string{
		"PATH=" + fsutil.TrustedPATH(),
		"SystemRoot=" + sysRoot,
		"WINDIR=" + sysRoot,
		"COMSPEC=" + filepath.Join(sysDir, "cmd.exe"),
		"PATHEXT=.COM;.EXE;.BAT;.CMD",
		"PSModulePath=" + psModules,
	}
	if drv := filepath.VolumeName(sysRoot); drv != "" {
		env = append(env, "SystemDrive="+drv)
	}
	if pd := fsutil.ProgramDataDir(); pd != "" {
		env = append(env, "ProgramData="+pd, "ALLUSERSPROFILE="+pd)
	}
	if pf != "" {
		env = append(env, "ProgramFiles="+pf)
	}
	if safeDir != "" {
		env = append(env, "TEMP="+safeDir, "TMP="+safeDir)
	}
	// Preserve the host's PowerShell module analysis cache path when set (or
	// the service account's LOCALAPPDATA cache) so Windows PowerShell does not
	// spend >30 s re-indexing pre-installed system modules on every hook run.
	if cache := os.Getenv("PSModuleAnalysisCachePath"); cache != "" && filepath.IsAbs(cache) && fsutil.VerifyNonWorldOrGroupWritable(cache) == nil {
		env = append(env, "PSModuleAnalysisCachePath="+cache, "PSDisableModuleAnalysisCacheCleanup=1")
	} else if local := os.Getenv("LOCALAPPDATA"); local != "" && filepath.IsAbs(local) && fsutil.VerifyNonWorldOrGroupWritable(local) == nil {
		env = append(env, "LOCALAPPDATA="+local)
	}
	return env
}

// setProcessGroup makes a timeout end the hook's whole process tree
// (`cmd /C` starts the real program as a child), falling back to killing
// the process itself.
func setProcessGroup(cmd *exec.Cmd) {
	setNoWindow(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		tkBin, err := fsutil.SystemBin("taskkill")
		if err != nil {
			return cmd.Process.Kill()
		}
		kill := exec.Command(tkBin, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		setNoWindow(kill)
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}

// setNoWindow keeps a console program from opening a window when the
// daemon (which has no console) starts it.
func setNoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// rawCmdLine hands cmd.exe the line as typed: cmd does not follow the
// quoting rules exec uses for other programs, so "echo x > "a b"" would
// arrive mangled.
func rawCmdLine(cmd *exec.Cmd, line string) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	prog := "cmd"
	if cmd.Path != "" {
		prog = `"` + cmd.Path + `"`
	}
	cmd.SysProcAttr.CmdLine = prog + ` /S /C "` + line + `"`
}
