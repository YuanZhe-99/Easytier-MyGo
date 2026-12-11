//go:build windows

package certmanager

import (
	"os/exec"
	"strconv"
	"syscall"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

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
