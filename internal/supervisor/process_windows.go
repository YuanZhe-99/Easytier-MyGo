package supervisor

import (
	"os"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNewProcessGroup = 0x00000200 // CREATE_NEW_PROCESS_GROUP
	createNoWindow        = 0x08000000 // CREATE_NO_WINDOW
)

var (
	modKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole         = modKernel32.NewProc("AttachConsole")
	procFreeConsole           = modKernel32.NewProc("FreeConsole")
	procGetConsoleProcessList = modKernel32.NewProc("GetConsoleProcessList")
	procSetConsoleCtrlHandler = modKernel32.NewProc("SetConsoleCtrlHandler")

	consoleCtrlMu   sync.Mutex
	ignoreCtrlBreak = syscall.NewCallback(func(ctrlType uint32) uintptr {
		if ctrlType == windows.CTRL_BREAK_EVENT || ctrlType == windows.CTRL_C_EVENT {
			return 1 // handled
		}
		return 0
	})
)

// job holds every core this daemon starts; closing it (the daemon exits,
// even by a crash) kills them, as Pdeathsig does on Linux.
var job = sync.OnceValue(func() windows.Handle {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(h)
		return 0
	}
	return h
})

// consoleProcessList returns the PIDs attached to this process's current
// console, or nil when this process has no console (e.g. a Windows Service in
// Session 0 or a GUI executable).
func consoleProcessList() []uint32 {
	buf := make([]uint32, 64)
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return nil
	}
	if int(n) > len(buf) {
		buf = make([]uint32, n)
		n, _, _ = procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			return nil
		}
	}
	return buf[:min(int(n), len(buf))]
}

// managedProcessAttrs configures a Windows child core process so it never
// shows a console window AND can receive graceful CTRL_BREAK_EVENT signals:
//   - Always sets HideWindow=true and CREATE_NEW_PROCESS_GROUP so
//     CTRL_BREAK_EVENT targets only that child's process group.
//   - When this process has no console (such as EasyTierMyGoHelper running as
//     a Windows Service in Session 0), adds CREATE_NO_WINDOW so the child gets
//     its own invisible console (reachable via AttachConsole during shutdown).
//   - When this process already owns a console (such as the hidden
//     CREATE_NO_WINDOW user daemon or a test runner), omits CREATE_NO_WINDOW so
//     the child inherits the existing console directly and
//     GenerateConsoleCtrlEvent delivers CTRL_BREAK_EVENT without creating a
//     separate unreachable conhost session.
func managedProcessAttrs() *syscall.SysProcAttr {
	flags := uint32(createNewProcessGroup)
	if len(consoleProcessList()) == 0 {
		flags |= createNoWindow
	}
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: flags,
	}
}

// adoptProcess puts a started core into the job.
func adoptProcess(p *os.Process) {
	j := job()
	if j == 0 {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.AssignProcessToJobObject(j, h)
}

// terminateGroup asks a Windows child core (easytier-core / tailscaled) to
// shut down gracefully via CTRL_BREAK_EVENT so it closes and removes its
// Wintun adapter cleanly before exiting. Falls back to killGroup only when
// the control event cannot be delivered at all; otherwise coreProcess.Stop
// waits its grace timeout before escalating to killGroup.
func terminateGroup(pid int) {
	if !sendCtrlBreak(pid) {
		killGroup(pid)
	}
}

// sendCtrlBreak delivers CTRL_BREAK_EVENT to process group pid.
// Returns: true only when pid actually shares our console (or we attached to
// pid's headless console from a console-less Windows Service) and
// GenerateConsoleCtrlEvent succeeded.
func sendCtrlBreak(pid int) bool {
	if pid <= 0 {
		return false
	}
	target := uint32(pid)
	if procs := consoleProcessList(); len(procs) > 0 {
		shared := false
		for _, p := range procs {
			if p == target {
				shared = true
				break
			}
		}
		if !shared {
			return false
		}
		return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, target) == nil
	}
	consoleCtrlMu.Lock()
	defer consoleCtrlMu.Unlock()
	// Calling process has no console (e.g. EasyTierMyGoHelper Windows Service
	// in Session 0): briefly attach to the child's CREATE_NO_WINDOW console,
	// send CTRL_BREAK_EVENT to its process group, and detach cleanly.
	r, _, _ := procAttachConsole.Call(uintptr(target))
	if r == 0 {
		return false
	}
	_, _, _ = procSetConsoleCtrlHandler.Call(ignoreCtrlBreak, 1)
	err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, target)
	_, _, _ = procFreeConsole.Call()
	_, _, _ = procSetConsoleCtrlHandler.Call(ignoreCtrlBreak, 0)
	return err == nil
}

// killGroup force-stops the core process and releases its Win32 process handle.
func killGroup(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}
