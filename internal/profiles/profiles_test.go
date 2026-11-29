package profiles

import "testing"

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
