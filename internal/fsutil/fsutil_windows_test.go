//go:build windows

package fsutil_test

import (
	"errors"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsSystemPathsAndJunctions(t *testing.T) {
	cmdExe, err := fsutil.SystemBin("cmd")
	if err != nil {
		t.Fatalf("fsutil.SystemBin(cmd): %v", err)
	}
	if !strings.EqualFold(filepath.Dir(cmdExe), fsutil.SystemDir()) {
		t.Fatalf("fsutil.SystemBin(cmd) = %q, not in %q", cmdExe, fsutil.SystemDir())
	}
	ps, err := fsutil.SystemBin("powershell")
	if err != nil {
		t.Fatalf("fsutil.SystemBin(powershell): %v", err)
	}
	if !strings.HasPrefix(strings.ToLower(ps), strings.ToLower(fsutil.SystemDir())) {
		t.Fatalf("fsutil.SystemBin(powershell) = %q, not under %q", ps, fsutil.SystemDir())
	}
	if err := fsutil.VerifyAdminOnlyPath(cmdExe, false); err != nil {
		t.Fatalf("System32 cmd.exe failed fsutil.VerifyAdminOnlyPath: %v", err)
	}
	if pf := fsutil.ProgramFilesDir(); pf != "" {
		if err := fsutil.VerifyAdminOnlyPath(pf, true); err != nil {
			t.Fatalf("ProgramFiles %q failed fsutil.VerifyAdminOnlyPath: %v", pf, err)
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
	rp, err := fsutil.IsReparseOrSymlink(junc)
	if err != nil || !rp {
		t.Fatalf("fsutil.IsReparseOrSymlink(junction) = (%v, %v), want (true, nil)", rp, err)
	}
	resolved, err := fsutil.ResolveRealPath(junc)
	if err != nil {
		t.Fatalf("fsutil.ResolveRealPath(junction): %v", err)
	}
	resolvedTarget, err := fsutil.ResolveRealPath(target)
	if err != nil {
		t.Fatalf("fsutil.ResolveRealPath(target): %v", err)
	}
	if !strings.EqualFold(resolved, resolvedTarget) {
		t.Fatalf("fsutil.ResolveRealPath(junction) = %q, want %q", resolved, resolvedTarget)
	}
	if err := fsutil.VerifyAdminOnlyPath(junc, true); !errors.Is(err, fsutil.ErrSymlink) {
		t.Fatalf("fsutil.VerifyAdminOnlyPath(junction) = %v, want fsutil.ErrSymlink", err)
	}
	inside := filepath.Join(target, "inner.txt")
	_ = os.WriteFile(inside, []byte("x"), 0o600)
	if err := fsutil.VerifyAdminOnlyPath(filepath.Join(junc, "inner.txt"), false); !errors.Is(err, fsutil.ErrSymlink) {
		t.Fatalf("fsutil.VerifyAdminOnlyPath(junction/inner.txt) = %v, want fsutil.ErrSymlink", err)
	}
	fsutil.HardenDLLSearchOrder()
}
