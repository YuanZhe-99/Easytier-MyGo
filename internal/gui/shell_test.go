package gui

import (
	"image/color"
	"runtime"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestPaneCorner: Windows and Linux round the pane less than macOS, and
// still round it, so that a corner meeting the window's stays inside it.
func TestPaneCorner(t *testing.T) {
	for _, tc := range []struct {
		goos string
		want float32
	}{
		{"windows", 4},
		{"linux", 4},
		{"darwin", 14},
	} {
		if got := paneCorner(tc.goos); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.goos, got, tc.want)
		}
	}
	if paneTightRadius >= paneRadius || paneTightRadius <= 0 {
		t.Errorf("a tight corner (%v) is not rounder than none and less than a pane's (%v)", paneTightRadius, paneRadius)
	}
}

// TestPaneMeetsCorners renders the main window — sidebar, rail, top tabs —
// and the first run's tour: the pane's corner at the window's corner is
// rounded as paneCorner says. On Windows and Linux its face reaches 3
// points into the corner; on macOS the window's material shows there.
func TestPaneMeetsCorners(t *testing.T) {
	const w, h = 1100, 720
	for _, tc := range []struct {
		name   string
		setup  func(a *App)
		bottom bool // the bottom-right corner, under the top tab bar
	}{
		{"sidebar", func(a *App) {}, false},
		{"rail", func(a *App) { a.prefs.SidebarRail = true }, false},
		{"top tabs", func(a *App) { a.prefs.NavLayout = navTop }, true},
		{"first run", func(a *App) { a.page, a.prefs.Mode = pageWelcome, ModeUnset }, false},
	} {
		a := demoApp(t)
		tc.setup(a)
		tt := ui.NewTester(a.view, w, h)
		tt.Frame()
		x, y := w-int(paneMargin)-3, int(paneMargin)+3
		if tc.bottom {
			y = h - int(paneMargin) - 3
		}
		got := tt.Image().RGBAAt(x, y)
		face := nearColor(got, ui.LightTheme().Background)
		if want := paneCorner(runtime.GOOS) < paneRadius; face != want {
			t.Errorf("%s: at the window's corner %v, the pane's face shows %v, want %v", tc.name, got, face, want)
		}
	}
}

// nearColor reports whether a pixel is within a few levels of c.
func nearColor(p color.RGBA, c style.Color) bool {
	d := func(u, v uint8) bool { return max(int(u)-int(v), int(v)-int(u)) < 6 }
	return d(p.R, c.R) && d(p.G, c.G) && d(p.B, c.B)
}
