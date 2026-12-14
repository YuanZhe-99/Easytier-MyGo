package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	seeMaskFlagNoUI       = 0x00000400
)

// shellExecuteInfo mirrors Win32 SHELLEXECUTEINFOW for ShellExecuteExW.
type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.HWND
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hMonitor     windows.Handle
	hProcess     windows.Handle
}

// runPrivilegedCmd launches `svc helper <args>` elevated via Win32
// ShellExecuteExW ("runas") and waits for the helper process to finish.
// Inputs: ctx bounds waiting; hwnd is the GUI window handle so the UAC
// prompt opens in the foreground over it (0 when headless/tests); svc is
// the path to easytier-mygo-svc.exe; args follow "helper"; withErrPipe
// enables a single-use Windows named pipe so non-zero exits return the
// helper's real error text instead of a bare exit code.
// Returns: nil on exit code 0, L.ErrorAuthCancelled() when UAC is refused,
// ctx.Err() on timeout/cancellation, or the launch/exit error.
// Notes: avoids PowerShell Start-Process, whose hidden process left UAC
// prompts behind the window and returned exit code 0 on Start-Process
// failure.
func runPrivilegedCmd(ctx context.Context, hwnd uintptr, svc string, args []string, withErrPipe bool) error {
	line := make([]string, 0, len(args)+3)
	var errPipe *winErrPipe
	if withErrPipe {
		if p, err := newWinErrPipe(); err == nil {
			errPipe = p
			line = append(line, "-err-pipe", p.id)
		}
	}
	defer func() {
		if errPipe != nil {
			errPipe.finish()
		}
	}()
	line = append(line, "helper")
	for _, a := range args {
		line = append(line, windowsArg(a))
	}
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(svc)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(strings.Join(line, " "))
	if err != nil {
		return err
	}

	type launchResult struct {
		proc windows.Handle
		err  error
	}
	launched := make(chan launchResult, 1)
	go func() {
		// ShellExecuteExW requires STA COM on an OS-locked thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		coErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
		if coErr == nil || errors.Is(coErr, windows.Errno(windows.S_FALSE)) {
			defer windows.CoUninitialize()
		}
		sei := shellExecuteInfo{
			cbSize:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
			fMask:        seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
			hwnd:         windows.HWND(hwnd),
			lpVerb:       verbPtr,
			lpFile:       filePtr,
			lpParameters: paramsPtr,
			nShow:        windows.SW_HIDE,
		}
		r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
		if r == 0 {
			launched <- launchResult{err: callErr}
			return
		}
		launched <- launchResult{proc: sei.hProcess}
	}()

	var proc windows.Handle
	select {
	case <-ctx.Done():
		// If ShellExecuteExW finishes later, release its handle.
		go func() {
			if res := <-launched; res.proc != 0 {
				_ = windows.CloseHandle(res.proc)
			}
		}()
		return ctx.Err()
	case res := <-launched:
		if res.err != nil {
			if errors.Is(res.err, windows.ERROR_CANCELLED) {
				return errors.New(L.ErrorAuthCancelled())
			}
			return res.err
		}
		proc = res.proc
	}
	if proc == 0 {
		return errors.New("elevated helper did not return a process handle")
	}
	defer windows.CloseHandle(proc)

	if err := waitWindowsProcess(ctx, proc); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(proc, &code); err != nil {
		return err
	}
	if code != 0 {
		if errPipe != nil {
			if msg := errPipe.finish(); msg != "" {
				return errors.New(msg)
			}
		}
		return fmt.Errorf("privileged helper exited with status %d", code)
	}
	return nil
}

const winErrPipePrefix = `\\.\pipe\easytier-mygo-err-`

// winErrPipe receives a single short error message from an elevated Windows
// helper invocation (ShellExecuteExW cannot inherit stderr pipes).
type winErrPipe struct {
	id   string
	name string
	done chan string
}

func newWinErrPipe() (*winErrPipe, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(raw[:])
	name := winErrPipePrefix + id
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateNamedPipe(
		p,
		windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT,
		1,
		4096,
		4096,
		0,
		nil,
	)
	if err != nil {
		return nil, err
	}
	ep := &winErrPipe{id: id, name: name, done: make(chan string, 1)}
	go func() {
		defer windows.CloseHandle(h)
		if err := windows.ConnectNamedPipe(h, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			ep.done <- ""
			return
		}
		var out strings.Builder
		buf := make([]byte, 2048)
		for out.Len() < 2048 {
			var n uint32
			err := windows.ReadFile(h, buf[:2048-out.Len()], &n, nil)
			if n > 0 {
				out.Write(buf[:n])
			}
			if err != nil || n == 0 {
				break
			}
		}
		ep.done <- strings.TrimSpace(out.String())
	}()
	return ep, nil
}

// finish unblocks ConnectNamedPipe if the helper exited without writing and
// returns whatever message was received.
func (p *winErrPipe) finish() string {
	if p == nil || p.done == nil {
		return ""
	}
	select {
	case msg := <-p.done:
		p.done = nil
		return msg
	default:
	}
	if ptr, err := windows.UTF16PtrFromString(p.name); err == nil {
		if h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0); err == nil {
			_ = windows.CloseHandle(h)
		}
	}
	msg := <-p.done
	p.done = nil
	return msg
}

// waitWindowsProcess blocks until proc exits or ctx ends.
func waitWindowsProcess(ctx context.Context, proc windows.Handle) error {
	cancelEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(cancelEv)
	stop := context.AfterFunc(ctx, func() { _ = windows.SetEvent(cancelEv) })
	defer stop()

	ev, err := windows.WaitForMultipleObjects([]windows.Handle{proc, cancelEv}, false, windows.INFINITE)
	if err != nil {
		return err
	}
	if ev == windows.WAIT_OBJECT_0 {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("waiting for privileged helper failed (event %d)", ev)
}
