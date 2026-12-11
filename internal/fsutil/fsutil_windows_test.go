//go:build windows

package fsutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsSystemPathsAndJunctions(t *testing.T) {
	cmdExe, err := SystemBin("cmd")
	if err != nil {
		t.Fatalf("SystemBin(cmd): %v", err)
	}
	if !strings.EqualFold(filepath.Dir(cmdExe), SystemDir()) {
		t.Fatalf("SystemBin(cmd) = %q, not in %q", cmdExe, SystemDir())
	}
	ps, err := SystemBin("powershell")
	if err != nil {
		t.Fatalf("SystemBin(powershell): %v", err)
	}
	if !strings.HasPrefix(strings.ToLower(ps), strings.ToLower(SystemDir())) {
		t.Fatalf("SystemBin(powershell) = %q, not under %q", ps, SystemDir())
	}
	if err := VerifyAdminOnlyPath(cmdExe, false); err != nil {
		t.Fatalf("System32 cmd.exe failed VerifyAdminOnlyPath: %v", err)
	}
	if pf := ProgramFilesDir(); pf != "" {
		if err := VerifyAdminOnlyPath(pf, true); err != nil {
			t.Fatalf("ProgramFiles %q failed VerifyAdminOnlyPath: %v", pf, err)
		}
	}
	// Real Windows NTFS directory junction detection & resolution (unprivileged).
	userDir := t.TempDir()
	target := filepath.Join(userDir, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(userDir, "junction")
	if out, err := exec.Command(cmdExe, "/C", "mklink", "/J", junc, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
	rp, err := IsReparseOrSymlink(junc)
	if err != nil || !rp {
		t.Fatalf("IsReparseOrSymlink(junction) = (%v, %v), want (true, nil)", rp, err)
	}
	resolved, err := ResolveRealPath(junc)
	if err != nil {
		t.Fatalf("ResolveRealPath(junction): %v", err)
	}
	resolvedTarget, err := ResolveRealPath(target)
	if err != nil {
		t.Fatalf("ResolveRealPath(target): %v", err)
	}
	if !strings.EqualFold(resolved, resolvedTarget) {
		t.Fatalf("ResolveRealPath(junction) = %q, want %q", resolved, resolvedTarget)
	}
	if err := VerifyAdminOnlyPath(junc, true); !errors.Is(err, ErrSymlink) {
		t.Fatalf("VerifyAdminOnlyPath(junction) = %v, want ErrSymlink", err)
	}
	inside := filepath.Join(target, "inner.txt")
	_ = os.WriteFile(inside, []byte("x"), 0o600)
	if err := VerifyAdminOnlyPath(filepath.Join(junc, "inner.txt"), false); !errors.Is(err, ErrSymlink) {
		t.Fatalf("VerifyAdminOnlyPath(junction/inner.txt) = %v, want ErrSymlink", err)
	}
	HardenDLLSearchOrder()
}
