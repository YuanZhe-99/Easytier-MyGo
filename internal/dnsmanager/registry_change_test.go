package dnsmanager

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestRegistryShutdownRetry verifies recovery after a transient automatic binding failure.
func TestRegistryShutdownRetry(t *testing.T) {
	dir := t.TempDir()
	m := New(Options{Dir: dir})
	r := m.Registry()
	write := r.writeBindings
	r.writeBindings = func(string, map[string]string) error { return errors.New("write failed") }
	s := Source{Network: "first", LegacyZone: "example", Hosts: []Host{{Name: "node", IPv4: netip.MustParseAddr("192.0.2.1")}}}
	r.Set(s)
	r.writeBindings = write
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.Run(ctx)
	reopened := New(Options{Dir: dir}).Registry()
	s.Network = "second"
	reopened.Set(s)
	if len(reopened.Table().Records) != 0 {
		t.Fatal("shutdown lost the pending binding")
	}
}

// TestRegistryChangeFeedback checks that permutations and repeated removals stay silent.
func TestRegistryChangeFeedback(t *testing.T) {
	r := NewRegistry("", nil)
	changes := 0
	r.OnChange(func() { changes++ })
	s := Source{Network: "one", Label: "one", Hosts: []Host{
		{Name: "host", IPv4: netip.MustParseAddr("192.0.2.2")},
		{Name: "host", IPv4: netip.MustParseAddr("192.0.2.1")},
		{Name: "host", IPv4: netip.MustParseAddr("192.0.2.2"), Self: true},
	}, Tailnet: &Tailnet{Routes: []SplitRoute{{Suffix: "b.example"}, {Suffix: "a.example"}}, Resolvers: []string{"a", "b"}}}
	if !r.Set(s) {
		t.Fatal("first source ignored")
	}
	slices.Reverse(s.Hosts)
	slices.Reverse(s.Tailnet.Routes)
	if r.Set(s) || changes != 1 {
		t.Fatal("permutation rebuilt the table")
	}
	slices.Reverse(s.Tailnet.Resolvers)
	if !r.Set(s) {
		t.Fatal("resolver precedence change lost")
	}
	if !r.Remove(s.Network) || r.Remove(s.Network) || changes != 3 {
		t.Fatal("incorrect removal feedback")
	}
}

// TestRegistryBindingCommit checks reader progress, atomic reassignment and restart visibility.
func TestRegistryBindingCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.json")
	r := NewRegistry(path, nil)
	s := Source{Network: "first", LegacyZone: "example", Hosts: []Host{{Name: "node", IPv4: netip.MustParseAddr("192.0.2.1")}}}
	r.Set(s)
	s.Network = "second"
	r.Set(s)
	write := r.writeBindings
	writes := 0
	r.writeBindings = func(path string, bindings map[string]string) error {
		writes++
		read := make(chan struct{})
		go func() { r.Table(); r.Sources(); close(read) }()
		select {
		case <-read:
		case <-time.After(time.Second):
			return errors.New("registry readers blocked")
		}
		return write(path, bindings)
	}
	r.Forget("first")
	r.Forget("first")
	if err := r.Bind("node.example", "second"); err != nil {
		t.Fatal(err)
	}
	if writes != 1 {
		t.Fatalf("got %d writes for one reassignment", writes)
	}
	r.writeBindings = func(string, map[string]string) error { return errors.New("write failed") }
	if err := r.Bind("node.example", "first"); err == nil {
		t.Fatal("failed bind acknowledged")
	}
	if len(r.Table().Records) != 1 {
		t.Fatal("failed bind changed the live answer")
	}
	reopened := NewRegistry(path, nil)
	s.Network = "first"
	reopened.Set(s)
	if len(reopened.Table().Records) != 0 {
		t.Fatal("reopened with stale binding")
	}
}
