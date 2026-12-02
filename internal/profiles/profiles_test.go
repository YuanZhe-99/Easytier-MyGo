package profiles

import (
	"os"
	"path/filepath"
	"testing"
)

// Entries written before engines existed must keep running EasyTier.
func TestEngineOfOlderEntriesIsEasyTier(t *testing.T) {
	dir := t.TempDir()
	old := `{"profiles":[{"id":"a1","name":"Home","run":true,"created":"2026-11-01T00:00:00Z"},` +
		`{"id":"b2","name":"Lab","engine":"tailscale","created":"2026-11-02T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		want Engine
	}{{"a1", EngineEasyTier}, {"b2", EngineTailscale}} {
		p, err := s.Get(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.EngineKind(); got != tc.want {
			t.Errorf("%s: engine %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestExitAutoRouteDefaultsOnAndToggles(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Create("Home", "instance_name = \"h\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.ExitAutoRouteOff {
		t.Fatal("expected ExitAutoRouteOff = false by default")
	}
	if p, err = s.SetExitAutoRoute(p.ID, false); err != nil {
		t.Fatal(err)
	}
	if !p.ExitAutoRouteOff {
		t.Fatal("expected ExitAutoRouteOff = true after disabling")
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s2.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !p2.ExitAutoRouteOff {
		t.Fatal("expected persisted ExitAutoRouteOff = true")
	}
	if p, err = s2.SetExitAutoRoute(p.ID, true); err != nil {
		t.Fatal(err)
	}
	if p.ExitAutoRouteOff {
		t.Fatal("expected ExitAutoRouteOff = false after re-enabling")
	}
}
