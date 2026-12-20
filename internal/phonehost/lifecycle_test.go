package phonehost

import (
	"slices"
	"testing"
)

// TestHandshakeEmptyVPN protects a cold-start handshake and unreadable daemon state.
func TestHandshakeEmptyVPN(t *testing.T) {
	if stopEmptyVPN(false, true, true) {
		t.Error("handshake stopped the service")
	}
	if stopEmptyVPN(false, false, false) {
		t.Error("missing profile snapshot treated as manual stop")
	}
	if !stopEmptyVPN(false, true, false) || stopEmptyVPN(true, true, false) {
		t.Error("wrong disconnect policy")
	}
}

// TestRevocationAndUserStop checks the two intents across restarts and consent changes.
func TestRevocationAndUserStop(t *testing.T) {
	for _, why := range []string{"revoke", "stop"} {
		p := Policy{Paused: []string{"b"}, Slept: []string{"a"}}
		p.rememberStop(why, []string{"a"})
		for _, src := range []string{"tile", "boot", "package-replaced", "always-on", "system", "consent"} {
			if ids := p.resumeAfter(src, false); len(ids) > 0 {
				t.Errorf("%s after %s bypassed consent: %v", src, why, ids)
			}
			var want []string
			if src == "tile" || why == "revoke" {
				want = []string{"a", "b"}
			}
			if ids := p.resumeAfter(src, true); !slices.Equal(ids, want) {
				t.Errorf("%s after %s got %v want %v", src, why, ids, want)
			}
		}
	}
}
