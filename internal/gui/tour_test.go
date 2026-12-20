package gui

import "testing"

// TestTourReplayChangesNothing: the tour shown again from Settings starts
// at the run mode in use and, closed, goes back to Settings › Run mode
// with the run mode unchanged, whatever was looked at.
func TestTourReplayChangesNothing(t *testing.T) {
	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setRunMode
	a.openTour()
	if a.settingsOpen || a.tour == nil || !a.tour.replay || a.tour.mode != choiceFollow {
		t.Fatalf("open: settings %v, tour %+v", a.settingsOpen, a.tour)
	}
	a.tour.mode, a.tour.step = choiceBackground, tourReady
	a.closeTour()
	if a.tour != nil || !a.settingsOpen || a.settingsAt != setRunMode {
		t.Fatalf("closed: settings %v at %v, tour %+v", a.settingsOpen, a.settingsAt, a.tour)
	}
	if a.prefs.Mode != ModeHelper || a.currentChoice() != choiceFollow {
		t.Errorf("closing changed the run mode: %v / %v", a.prefs.Mode, a.currentChoice())
	}
}
