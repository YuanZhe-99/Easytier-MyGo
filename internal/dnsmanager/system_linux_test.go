//go:build linux

package dnsmanager

import (
	"context"
	"testing"
)

// TestLinuxResolvedRejectsInvalidZones verifies Route refuses malformed zone
// names before passing them to resolvectl.
func TestLinuxResolvedRejectsInvalidZones(t *testing.T) {
	called := false
	r := &resolved{
		run: func(_ context.Context, _ string, _ ...string) (string, error) {
			called = true
			return "", nil
		},
	}
	for _, bad := range []string{"--evil", "../etc", "a/b", "bad space"} {
		if err := r.Route("169.254.53.53:53", []string{bad}, false); err == nil {
			t.Errorf("Route accepted invalid zone %q", bad)
		}
	}
	if called {
		t.Fatal("resolvectl was invoked for invalid zone names")
	}
}
