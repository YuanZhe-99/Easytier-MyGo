package fsutil_test

import (
	"errors"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadRegularFileLimited(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(f, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := fsutil.ReadRegularFileLimited(f, 1024)
	if err != nil || string(got) != "hello world" {
		t.Fatalf("read regular: %q %v", got, err)
	}
	if _, err := fsutil.ReadRegularFileLimited(f, 5); !errors.Is(err, fsutil.ErrTooLarge) {
		t.Fatalf("oversized: err = %v, want fsutil.ErrTooLarge", err)
	}
	if _, err := fsutil.ReadRegularFileLimited(dir, 1024); !errors.Is(err, fsutil.ErrNotRegular) {
		t.Fatalf("directory: err = %v, want fsutil.ErrNotRegular", err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(f, link); err != nil {
			t.Fatal(err)
		}
		if _, err := fsutil.ReadRegularFileLimited(link, 1024); !errors.Is(err, fsutil.ErrSymlink) {
			t.Fatalf("symlink: err = %v, want fsutil.ErrSymlink", err)
		}
	}
}

func TestWriteAndReadInRoot(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := fsutil.WriteFileAtomicInRoot(root, "cert.pem", []byte("v1"), 0o644); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	if err := fsutil.WriteFileAtomicInRoot(root, "cert.pem", []byte("v2"), 0o600); err != nil {
		t.Fatalf("overwrite v2: %v", err)
	}
	got, err := fsutil.ReadRegularFileInRoot(root, "cert.pem", 1024)
	if err != nil || string(got) != "v2" {
		t.Fatalf("read v2: %q %v", got, err)
	}
	for _, bad := range []string{"", ".", "..", "../escape", "sub/file", `sub\file`, "C:drive"} {
		if err := fsutil.WriteFileAtomicInRoot(root, bad, []byte("x"), 0o600); err == nil {
			t.Errorf("fsutil.WriteFileAtomicInRoot(%q) succeeded, want error", bad)
		}
		if _, err := fsutil.ReadRegularFileInRoot(root, bad, 1024); err == nil {
			t.Errorf("fsutil.ReadRegularFileInRoot(%q) succeeded, want error", bad)
		}
	}
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		_ = os.WriteFile(outside, []byte("secret"), 0o600)
		if err := os.Symlink(outside, filepath.Join(dir, "evil.pem")); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteFileAtomicInRoot(root, "evil.pem", []byte("overwrite"), 0o600); !errors.Is(err, fsutil.ErrSymlink) {
			t.Fatalf("write over symlink: err = %v, want fsutil.ErrSymlink", err)
		}
		if _, err := fsutil.ReadRegularFileInRoot(root, "evil.pem", 1024); !errors.Is(err, fsutil.ErrSymlink) {
			t.Fatalf("read symlink: err = %v, want fsutil.ErrSymlink", err)
		}
	}
}

func TestSystemBinAndTrustedPATH(t *testing.T) {
	if fsutil.TrustedPATH() == "" {
		t.Fatal("fsutil.TrustedPATH is empty")
	}
	for _, bad := range []string{"", ".", "..", "../sh", `/bin/sh`, `cmd\evil`} {
		if _, err := fsutil.SystemBin(bad); err == nil {
			t.Errorf("fsutil.SystemBin(%q) succeeded, want error", bad)
		}
	}
	if runtime.GOOS != "windows" {
		p, err := fsutil.SystemBin("sh")
		if err != nil {
			t.Fatalf("fsutil.SystemBin(sh): %v", err)
		}
		if !filepath.IsAbs(p) {
			t.Fatalf("fsutil.SystemBin(sh) = %q, not absolute", p)
		}
	}
}

func TestVerifyAdminOnlyPath(t *testing.T) {
	// A user-owned temp directory must ALWAYS fail fsutil.VerifyAdminOnlyPath.
	userDir := t.TempDir()
	userFile := filepath.Join(userDir, "script.sh")
	if err := os.WriteFile(userFile, []byte("echo hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.VerifyAdminOnlyPath(userFile, false); err == nil && os.Geteuid() != 0 {
		t.Fatal("user-owned file passed fsutil.VerifyAdminOnlyPath")
	}
	if err := fsutil.VerifyAdminOnlyPath(userDir, true); err == nil && os.Geteuid() != 0 {
		t.Fatal("user-owned dir passed fsutil.VerifyAdminOnlyPath")
	}
	if runtime.GOOS != "windows" {
		sh, err := fsutil.SystemBin("sh")
		if err != nil {
			t.Fatal(err)
		}
		if err := fsutil.VerifyAdminOnlyPath(sh, false); err != nil {
			t.Fatalf("fsutil.SystemBin(sh) %q failed fsutil.VerifyAdminOnlyPath: %v", sh, err)
		}
	}
}
