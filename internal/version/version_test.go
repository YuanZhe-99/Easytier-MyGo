package version

import (
	"encoding/json"
	"os"
	"testing"
)

// TestManifestMatches keeps mygo.json, which `mygo build` reads, in step
// with the version compiled into the binaries.
func TestManifestMatches(t *testing.T) {
	data, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != Version {
		t.Fatalf("mygo.json version %q, internal/version %q", m.Version, Version)
	}
}

func TestOlder(t *testing.T) {
	if !Older("0.1.0", "0.1.1") || Older("0.2.0", "0.1.9") || Older("0.1.0", "0.1.0") || !Older("v0.9.0", "0.10.0") {
		t.Fatal("version ordering")
	}
	// Pre-release must be strictly older than final release of the same number.
	if !Older("0.6.4-rc.1", "0.6.4") || Older("0.6.4", "0.6.4-rc.1") {
		t.Fatal("pre-release downgrade detection failed")
	}
	// Malformed versions fail closed in Valid, Older, and Newer.
	for _, bad := range []string{"", "version", "not-a-ver", "0.6.4-", "1"} {
		if Valid(bad) {
			t.Errorf("Valid(%q) = true, want false", bad)
		}
		if !Older(bad, "0.6.3") {
			t.Errorf("Older(%q, 0.6.3) = false, want true (fail closed)", bad)
		}
		if Newer(bad, "0.0.0") {
			t.Errorf("Newer(%q, 0.0.0) = true, want false", bad)
		}
	}
	if !Newer("0.6.4", "0.6.3") || !Newer("0.6.4", "0.6.4-rc.1") || Newer("0.6.3", "0.6.3") || Newer("0.6.2", "0.6.3") {
		t.Fatal("Newer version ordering failed")
	}
}
