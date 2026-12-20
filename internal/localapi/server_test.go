package localapi

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAndroidLifecycleTimeout allows worker reconciliation the same budget as a manual connect.
func TestAndroidLifecycleTimeout(t *testing.T) {
	c := NewClient("")
	for _, typ := range []RequestType{RequestVPNAccess, RequestRestore, RequestConnect} {
		if got := c.timeoutFor(Request{Type: typ}); got != c.LongTimeout {
			t.Errorf("%s timeout %s, want %s before caller limit", typ, got, c.LongTimeout)
		}
	}
	if c.timeoutFor(Request{Type: RequestNetworks}) != c.Timeout {
		t.Error("read request got long timeout")
	}
}

// TestListenSocketPathLength guards the readable error for socket paths
// over the kernel's sun_path limit (bind fails with EINVAL on macOS).
func TestListenSocketPathLength(t *testing.T) {
	dir := t.TempDir()
	long := filepath.Join(dir, strings.Repeat("d", maxSocketPath), "ctl.sock")
	if _, err := Listen(long); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("Listen(%d-byte path) = %v, want a path-length error", len(long), err)
	}
}
