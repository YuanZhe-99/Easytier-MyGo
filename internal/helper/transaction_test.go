package helper

import (
	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"os"
	"path/filepath"
	"testing"
)

// TestBundleInstallRollback keeps a later invalid destination from replacing the first binary.
func TestBundleInstallRollback(t *testing.T) {
	dir := t.TempDir()
	first, second := "easytier-cli", "easytier-core"
	if err := os.WriteFile(filepath.Join(dir, first), []byte("original"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, second), 0700); err != nil {
		t.Fatal(err)
	}
	old := chownRoot
	chownRoot = func(string) error { return nil }
	defer func() { chownRoot = old }()
	b := bundlesig.Bundle{Data: map[string][]byte{first: []byte("replacement"), second: []byte("new")}}
	if err := installBundle(dir, b); err == nil {
		t.Error("overwrote directory during binary update")
	}
	if data, err := os.ReadFile(filepath.Join(dir, first)); err != nil || string(data) != "original" {
		t.Errorf("first binary left replaced: %q %v", data, err)
	}
	if st, err := os.Stat(filepath.Join(dir, second)); err != nil || !st.IsDir() {
		t.Errorf("directory moved: %v", err)
	}
}
