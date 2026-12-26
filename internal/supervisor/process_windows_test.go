//go:build windows

package supervisor

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestManagedProcessAttrsIncludesProcessGroup(t *testing.T) {
	attr := managedProcessAttrs()
	if !attr.HideWindow {
		t.Fatal("HideWindow = false, want true")
	}
	if attr.CreationFlags&createNewProcessGroup == 0 {
		t.Fatalf("CreationFlags = 0x%x, missing CREATE_NEW_PROCESS_GROUP (0x%x)", attr.CreationFlags, createNewProcessGroup)
	}
	if len(consoleProcessList()) == 0 && attr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("CreationFlags = 0x%x, expected CREATE_NO_WINDOW when console-less", attr.CreationFlags)
	}
	if sendCtrlBreak(0) || sendCtrlBreak(-1) {
		t.Fatal("sendCtrlBreak must reject non-positive PIDs")
	}
}

// TestHelperCtrlBreakChild is the subprocess entry point invoked by
// TestWindowsCoreProcessStopCompletesCleanly (and detached Session-0 simulation)
// to verify graceful CTRL_BREAK_EVENT delivery.
func TestHelperCtrlBreakChild(t *testing.T) {
	readyFile := os.Getenv("EASYTIER_MYGO_TEST_CTRL_BREAK_READY")
	if readyFile == "" {
		return
	}
	doneFile := os.Getenv("EASYTIER_MYGO_TEST_CTRL_BREAK_DONE")
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
	select {
	case <-ch:
		if doneFile != "" {
			_ = os.WriteFile(doneFile, []byte("graceful"), 0o600)
		}
		os.Exit(0)
	case <-time.After(15 * time.Second):
		os.Exit(2)
	}
}

// TestHelperDetachedSupervisor simulates EasyTierMyGoHelper running as a
// console-less Windows Service (DETACHED_PROCESS), spawning a child core with
// CREATE_NO_WINDOW|CREATE_NEW_PROCESS_GROUP and stopping it gracefully via
// AttachConsole + CTRL_BREAK_EVENT.
func TestHelperDetachedSupervisor(t *testing.T) {
	resultFile := os.Getenv("EASYTIER_MYGO_TEST_DETACHED_RESULT")
	if resultFile == "" {
		return
	}
	if len(consoleProcessList()) != 0 {
		_ = os.WriteFile(resultFile, []byte("had-console"), 0o600)
		os.Exit(1)
	}
	attr := managedProcessAttrs()
	if attr.CreationFlags != (createNoWindow | createNewProcessGroup) {
		_ = os.WriteFile(resultFile, []byte("wrong-flags"), 0o600)
		os.Exit(1)
	}
	exe, err := os.Executable()
	if err != nil {
		_ = os.WriteFile(resultFile, []byte("exe:"+err.Error()), 0o600)
		os.Exit(1)
	}
	dir := filepath.Dir(resultFile)
	readyFile := filepath.Join(dir, "grandchild-ready")
	doneFile := filepath.Join(dir, "grandchild-done")
	p := newCoreProcess(exe, filepath.Join(dir, "core.log"), nil)
	p.env = []string{
		"EASYTIER_MYGO_TEST_CTRL_BREAK_READY=" + readyFile,
		"EASYTIER_MYGO_TEST_CTRL_BREAK_DONE=" + doneFile,
	}
	if err := p.Start([]string{"-test.run=^TestHelperCtrlBreakChild$"}); err != nil {
		_ = os.WriteFile(resultFile, []byte("start:"+err.Error()), 0o600)
		os.Exit(1)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	start := time.Now()
	if err := p.Stop(5 * time.Second); err != nil {
		_ = os.WriteFile(resultFile, []byte("stop:"+err.Error()), 0o600)
		os.Exit(1)
	}
	if time.Since(start) > 4*time.Second {
		_ = os.WriteFile(resultFile, []byte("timeout"), 0o600)
		os.Exit(1)
	}
	data, err := os.ReadFile(doneFile)
	if err != nil || string(data) != "graceful" {
		_ = os.WriteFile(resultFile, []byte("not-graceful:"+string(data)), 0o600)
		os.Exit(1)
	}
	_ = os.WriteFile(resultFile, []byte("ok"), 0o600)
}

func TestWindowsCoreProcessStopCompletesCleanly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")
	doneFile := filepath.Join(dir, "done")
	p := newCoreProcess(exe, filepath.Join(dir, "core.log"), nil)
	p.env = []string{
		"EASYTIER_MYGO_TEST_CTRL_BREAK_READY=" + readyFile,
		"EASYTIER_MYGO_TEST_CTRL_BREAK_DONE=" + doneFile,
	}
	if err := p.Start([]string{"-test.run=^TestHelperCtrlBreakChild$"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		_ = p.Stop(time.Second)
		t.Fatalf("child did not reach ready state in time: %v", err)
	}
	start := time.Now()
	if err := p.Stop(5 * time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	elapsed := time.Since(start)
	data, doneErr := os.ReadFile(doneFile)
	t.Logf("shared-console Stop elapsed=%v graceful=%q (err=%v)", elapsed, string(data), doneErr)
	if elapsed > 4*time.Second {
		t.Fatalf("Stop took %v, expected prompt graceful exit (graceful=%q)", elapsed, string(data))
	}
	if string(data) != "graceful" {
		t.Fatalf("child did not run graceful CTRL_BREAK_EVENT handler (done=%q, err=%v)", string(data), doneErr)
	}
	if alive, _ := p.Alive(); alive {
		t.Fatal("process still alive after Stop")
	}

	// Also simulate a console-less Session 0 Windows Service (DETACHED_PROCESS = 0x8)
	// launching a CREATE_NO_WINDOW|CREATE_NEW_PROCESS_GROUP child and stopping it gracefully.
	detachedDir := t.TempDir()
	resultFile := filepath.Join(detachedDir, "result")
	cmd := exec.Command(exe, "-test.run=^TestHelperDetachedSupervisor$")
	cmd.Env = append(os.Environ(), "EASYTIER_MYGO_TEST_DETACHED_RESULT="+resultFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008} // DETACHED_PROCESS
	if err := cmd.Run(); err != nil {
		res, _ := os.ReadFile(resultFile)
		t.Fatalf("detached Session-0 graceful stop failed: %v (result=%q)", err, string(res))
	}
	res, err := os.ReadFile(resultFile)
	if err != nil || string(res) != "ok" {
		t.Fatalf("detached Session-0 result = %q (err=%v), want ok", string(res), err)
	}
}
