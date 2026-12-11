//go:build darwin

package dnsmanager

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestDarwinResolverFilesRejectsTraversalAndSymlink verifies that malicious
// DNS zones and symlinks inside /etc/resolver cannot write files outside dir.
func TestDarwinResolverFilesRejectsTraversalAndSymlink(t *testing.T) {
	dir := t.TempDir()
	var scutilScripts []string
	rf := &resolverFiles{
		dir: dir,
		runStdin: func(_ context.Context, stdin, name string, _ ...string) (string, error) {
			if name != "/usr/sbin/scutil" {
				t.Errorf("unexpected scutil binary %q", name)
			}
			scutilScripts = append(scutilScripts, stdin)
			return "", nil
		},
	}
	// Traversal zone refused before writing.
	if err := rf.Route("127.0.0.1:53", []string{"../../tmp/pwned"}, false); err == nil {
		t.Fatal("Route accepted traversal zone")
	}
	// Symlink planted at target zone name refused.
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(victim, []byte("keep"), 0o600)
	_ = os.Symlink(victim, filepath.Join(dir, "et.net"))
	if err := rf.Route("127.0.0.1:53", []string{"et.net"}, false); err == nil {
		t.Fatal("Route overwrote symlink inside resolver dir")
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("victim overwritten through symlink: %q", got)
	}
	// Valid zone writes cleanly and invokes /usr/sbin/scutil directly via stdin.
	_ = os.Remove(filepath.Join(dir, "et.net"))
	if err := rf.Route("127.0.0.1:53", []string{"mygo.internal", "et.net"}, false); err != nil {
		t.Fatalf("valid Route: %v", err)
	}
	if len(scutilScripts) != 1 {
		t.Fatalf("expected 1 scutil stdin call, got %d", len(scutilScripts))
	}
}
