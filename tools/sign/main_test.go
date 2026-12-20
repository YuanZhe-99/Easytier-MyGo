package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestKeygenKeepsExistingKey protects an existing signing key from accidental replacement.
func TestKeygenKeepsExistingKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"keygen", "-out", p}); err == nil {
		t.Error("keygen accepted existing destination")
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "fixture" {
		t.Errorf("existing key lost: %v", err)
	}
}
