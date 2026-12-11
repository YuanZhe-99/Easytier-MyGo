package fsutil

import (
	"errors"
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
	got, err := ReadRegularFileLimited(f, 1024)
	if err != nil || string(got) != "hello world" {
		t.Fatalf("read regular: %q %v", got, err)
	}
	if _, err := ReadRegularFileLimited(f, 5); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized: err = %v, want ErrTooLarge", err)
	}
	if _, err := ReadRegularFileLimited(dir, 1024); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("directory: err = %v, want ErrNotRegular", err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(f, link); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadRegularFileLimited(link, 1024); !errors.Is(err, ErrSymlink) {
			t.Fatalf("symlink: err = %v, want ErrSymlink", err)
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

	if err := WriteFileAtomicInRoot(root, "cert.pem", []byte("v1"), 0o644); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	if err := WriteFileAtomicInRoot(root, "cert.pem", []byte("v2"), 0o600); err != nil {
		t.Fatalf("overwrite v2: %v", err)
	}
	got, err := ReadRegularFileInRoot(root, "cert.pem", 1024)
	if err != nil || string(got) != "v2" {
		t.Fatalf("read v2: %q %v", got, err)
	}
	for _, bad := range []string{"", ".", "..", "../escape", "sub/file", `sub\file`, "C:drive"} {
		if err := WriteFileAtomicInRoot(root, bad, []byte("x"), 0o600); err == nil {
			t.Errorf("WriteFileAtomicInRoot(%q) succeeded, want error", bad)
		}
		if _, err := ReadRegularFileInRoot(root, bad, 1024); err == nil {
			t.Errorf("ReadRegularFileInRoot(%q) succeeded, want error", bad)
		}
	}
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		_ = os.WriteFile(outside, []byte("secret"), 0o600)
		if err := os.Symlink(outside, filepath.Join(dir, "evil.pem")); err != nil {
			t.Fatal(err)
		}
		if err := WriteFileAtomicInRoot(root, "evil.pem", []byte("overwrite"), 0o600); !errors.Is(err, ErrSymlink) {
			t.Fatalf("write over symlink: err = %v, want ErrSymlink", err)
		}
		if _, err := ReadRegularFileInRoot(root, "evil.pem", 1024); !errors.Is(err, ErrSymlink) {
			t.Fatalf("read symlink: err = %v, want ErrSymlink", err)
		}
	}
}

func TestSystemBinAndTrustedPATH(t *testing.T) {
	if TrustedPATH() == "" {
		t.Fatal("TrustedPATH is empty")
	}
	for _, bad := range []string{"", ".", "..", "../sh", `/bin/sh`, `cmd\evil`} {
		if _, err := SystemBin(bad); err == nil {
			t.Errorf("SystemBin(%q) succeeded, want error", bad)
		}
	}
	if runtime.GOOS != "windows" {
		p, err := SystemBin("sh")
		if err != nil {
			t.Fatalf("SystemBin(sh): %v", err)
		}
		if !filepath.IsAbs(p) {
			t.Fatalf("SystemBin(sh) = %q, not absolute", p)
		}
	}
}

func TestVerifyAdminOnlyPath(t *testing.T) {
	// A user-owned temp directory must ALWAYS fail VerifyAdminOnlyPath.
	userDir := t.TempDir()
	userFile := filepath.Join(userDir, "script.sh")
	if err := os.WriteFile(userFile, []byte("echo hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := VerifyAdminOnlyPath(userFile, false); err == nil && os.Geteuid() != 0 {
		t.Fatal("user-owned file passed VerifyAdminOnlyPath")
	}
	if err := VerifyAdminOnlyPath(userDir, true); err == nil && os.Geteuid() != 0 {
		t.Fatal("user-owned dir passed VerifyAdminOnlyPath")
	}
	if runtime.GOOS != "windows" {
		sh, err := SystemBin("sh")
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyAdminOnlyPath(sh, false); err != nil {
			t.Fatalf("SystemBin(sh) %q failed VerifyAdminOnlyPath: %v", sh, err)
		}
	}
}
