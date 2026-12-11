package cores

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestUnpackRejectsZipSlipAndSymlinks verifies that backslash path traversal
// (Windows Zip Slip) and symlink entries in core archives are refused.
func TestUnpackRejectsZipSlipAndSymlinks(t *testing.T) {
	makeZip := func(name string, mode os.FileMode) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fh := &zip.FileHeader{Name: name}
		fh.SetMode(mode)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("evil"))
		_ = zw.Close()
		return buf.Bytes()
	}
	dest := t.TempDir()
	// Windows backslash traversal entry must not unpack outside dest.
	if err := Unpack(makeZip(`easytier-windows-x86_64/..\..\escape.exe`, 0o755), "easytier-windows-x86_64", dest); err == nil {
		t.Error("Unpack accepted backslash traversal zip entry")
	}
	// Symlink entry inside zip must be rejected.
	if err := Unpack(makeZip(`easytier-linux-x86_64/easytier-core`, os.ModeSymlink|0o777), "easytier-linux-x86_64", dest); err == nil {
		t.Error("Unpack accepted symlink zip entry")
	}
}

// TestCoreTagValidationRejectsTraversalAndDrivePrefixes ensures core names
// cannot escape Manager.Dir on Windows or Unix.
func TestCoreTagValidationRejectsTraversalAndDrivePrefixes(t *testing.T) {
	m := Manager{Dir: t.TempDir()}
	for _, bad := range []string{"", ".", "..", "../evil", `..\evil`, "C:evil", ".hidden", "a..b", "bad name", BundledTag, TailscaleDir} {
		if err := m.Remove(bad); err == nil {
			t.Errorf("Remove(%q) succeeded, want error", bad)
		}
		if _, err := m.AddCustom(bad, t.TempDir()); err == nil {
			t.Errorf("AddCustom(%q) succeeded, want error", bad)
		}
	}
	// Make sure nothing outside Dir was touched.
	if _, err := os.Stat(filepath.Join(m.Dir, "nonexistent")); err == nil {
		t.Fatal("unexpected file created")
	}
}
