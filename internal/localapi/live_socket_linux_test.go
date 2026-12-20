package localapi

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestSocketProbeDeniedDoesNotStealListener preserves a live socket on an inconclusive probe.
func TestSocketProbeDeniedDoesNotStealListener(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires an ordinary user")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "live.sock")
	first, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	other, err := Listen(path)
	if err == nil {
		defer other.Close()
		t.Error("replaced live listener after permission error")
	}
	if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
		t.Error("live socket lost")
	}
}
