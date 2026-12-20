package dnsmanager

import (
	"golang.org/x/sys/windows/registry"
	"testing"
)

// TestNRPTReadFailure distinguishes an absent policy tree from a failure to inspect it.
func TestNRPTReadFailure(t *testing.T) {
	n := &nrpt{root: registry.Key(0)}
	if err := n.Supported(); err == nil {
		t.Error("unreadable group policy accepted")
	}
	if err := n.deleteRules(func(string) bool { return false }); err == nil {
		t.Error("unreadable local policy reported clean")
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software`, registry.READ)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	n.root = k
	if err := n.Supported(); err != nil {
		t.Error(err)
	}
	if err := n.deleteRules(func(string) bool { return false }); err != nil {
		t.Error(err)
	}
}
