//go:build darwin

package dnsmanager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDarwinNetworkChange repairs missing files and store entries independently.
func TestDarwinNetworkChange(t *testing.T) {
	store := "No such key"
	writes := 0
	r := &resolverFiles{dir: t.TempDir(), runStdin: func(_ context.Context, script, _ string, _ ...string) (string, error) {
		if strings.HasPrefix(script, "show ") {
			return store, nil
		}
		writes++
		store = "<dictionary> {\n SearchOrder : 100000\n ServerAddresses : <array> {\n 0 : " + macAddr + "\n }\n SupplementalMatchDomains : <array> {\n 0 : \n }\n}"
		return "", nil
	}}
	m := New(Options{System: r})
	zone := "zone.example"
	file := filepath.Join(r.dir, zone)
	route := func() os.FileInfo {
		if err := m.route(macAddr+":53", []string{zone}, true); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	first := route()
	m.NotifyNetworkChange()
	if !os.SameFile(first, route()) || writes != 1 {
		t.Fatal("unchanged state rewritten")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	m.NotifyNetworkChange()
	restored := route()
	if writes != 1 {
		t.Fatal("file repair rewrote store")
	}
	store = "No such key"
	m.NotifyNetworkChange()
	if !os.SameFile(restored, route()) || writes != 2 {
		t.Fatal("store repair failed")
	}
	store = strings.Replace(store, "100000", "1", 1)
	m.NotifyNetworkChange()
	if !os.SameFile(restored, route()) || writes != 3 {
		t.Fatal("changed store ignored")
	}
	m.NotifyNetworkChange()
	if !os.SameFile(restored, route()) || writes != 3 {
		t.Fatal("repeated store repair")
	}
}

// TestDarwinUnchangedRoute checks file identity and dynamic store writes.
func TestDarwinUnchangedRoute(t *testing.T) {
	calls := 0
	m := &resolverFiles{dir: t.TempDir(), runStdin: func(context.Context, string, string, ...string) (string, error) { calls++; return "", nil }}
	var old os.FileInfo
	for range 2 {
		if err := m.Route("127.0.0.1:53", []string{"corp.example"}, true); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(m.dir, "corp.example"))
		if err != nil {
			t.Fatal(err)
		}
		if old != nil && !os.SameFile(old, info) {
			t.Fatal("unchanged file replaced")
		}
		old = info
	}
	for range 2 {
		if err := m.Clear(); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

// TestDarwinResolverOwnership protects existing files and rejects ambiguous cleanup results.
func TestDarwinResolverOwnership(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "home.example")
	if err := os.WriteFile(file, []byte("nameserver 192.0.2.53\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := &resolverFiles{dir: base, runStdin: func(context.Context, string, string, ...string) (string, error) { return "", nil }}
	if err := m.Route("127.0.0.1:53", []string{"home.example"}, false); err == nil {
		t.Error("replaced existing resolver")
	}
	if err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "nameserver 192.0.2.53\n" {
		t.Errorf("unrelated resolver changed %v", err)
	}
	if err := os.WriteFile(file, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	m.dir = file
	if err := m.Clear(); err == nil {
		t.Error("invalid resolver directory reported clean")
	}
	m.dir = filepath.Join(base, "missing")
	if err := m.Clear(); err != nil {
		t.Error(err)
	}
	m.dir = filepath.Join(t.TempDir(), "resolver")
	if err := os.Symlink(base, m.dir); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(base, "test.example")
	if err := os.WriteFile(owned, []byte(resolverHeader), 0644); err != nil {
		t.Fatal(err)
	}
	if err := m.Clear(); err == nil {
		t.Error("followed a replaced resolver directory")
	}
	if _, err := os.Stat(owned); err != nil {
		t.Errorf("deleted outside resolver directory: %v", err)
	}
}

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
