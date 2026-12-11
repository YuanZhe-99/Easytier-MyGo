package profiles

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOpenRejectsTraversalProfileID ensures a tampered profiles.json carrying
// a path-traversal network ID cannot direct Delete/RemoveAll outside StateDir.
func TestOpenRejectsTraversalProfileID(t *testing.T) {
	dir := t.TempDir()
	bad := `{"profiles":[{"id":"../../etc","name":"evil"}]}`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("Open accepted profile with traversal ID")
	}
}
