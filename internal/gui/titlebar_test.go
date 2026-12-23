package gui

import (
	"fmt"
	"math"
	"runtime"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// macTitleBar is the title bar macOS 26 and 27 report for a hidden-inset
// window: Height includes the toolbar's safe area under the 14-point
// traffic lights, whose bottom edge is at 33 (centre line 26).
var macTitleBar = ui.TitleBar{Height: 67, Left: 80, Bottom: 33}

// macLights is the lights' centre line in macTitleBar.
const macLights = 33 - 7

// withOwnButtons can hide the app controls to model an inset. A zero inset
// on macOS still leaves caption buttons to AppKit, including in full screen.
func withOwnButtons(t *testing.T, own bool) {
	t.Helper()
	prev := ownWindowButtons
	ownWindowButtons = own && prev
	t.Cleanup(func() { ownWindowButtons = prev })
}

// macTester renders a's window at 1200 × 760 under macTitleBar.
func macTester(t *testing.T, a *App) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.SetTitleBar(macTitleBar)
	tt.Frame()
	tt.Frame()
	return tt
}

// find fails t when label is not shown.
func find(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q not shown", label)
	}
	return r
}

// onLights fails t unless r is centred on the given traffic lights' centre line.
func onLightsAt(t *testing.T, what string, r ui.Rect, centerY float32) {
	t.Helper()
	if mid := r.Y + r.H/2; mid < centerY-1.5 || mid > centerY+1.5 {
		t.Errorf("%s: centre %v, want the lights' centre line %v (%+v)", what, mid, centerY, r)
	}
}

// onLights fails t unless r is centred on macTitleBar's traffic lights' centre line.
func onLights(t *testing.T, what string, r ui.Rect) {
	t.Helper()
	onLightsAt(t, what, r, macLights)
}

// assertSymmetricPaneMargins verifies that the floating content pane keeps
// symmetric paneMargin outer gaps on its top, bottom, and right edges.
func assertSymmetricPaneMargins(t *testing.T, tt *ui.Tester, sampleX int) {
	t.Helper()
	img := tt.Image()
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	sampleY := h / 2
	wantInset := int(paneMargin) + 1 // paneMargin outer gap + 1 pt pane border
	topFillColor := img.RGBAAt(sampleX, wantInset+6)
	botFillColor := img.RGBAAt(sampleX, h-1-wantInset-6)
	rightFillColor := img.RGBAAt(w-1-wantInset-6, sampleY)

	topFill, bottomFill, rightFill := -1, -1, -1
	for y := 0; y < 40; y++ {
		if img.RGBAAt(sampleX, y) == topFillColor {
			topFill = y
			break
		}
	}
	for y := 0; y < 40; y++ {
		if img.RGBAAt(sampleX, h-1-y) == botFillColor {
			bottomFill = y
			break
		}
	}
	for x := 0; x < 40; x++ {
		if img.RGBAAt(w-1-x, sampleY) == rightFillColor {
			rightFill = x
			break
		}
	}
	if topFill != wantInset || bottomFill != wantInset || rightFill != wantInset {
		t.Errorf("floating pane inset asymmetric: top=%d bottom=%d right=%d, want %d on all three edges",
			topFill, bottomFill, rightFill, wantInset)
	}
}

// TestMacOSTrafficLightAlignment: the window lets AppKit place the traffic
// lights (TitleBarHiddenInset, no position of its own); navigation controls
// in their row — the top tab bar and the sidebar's top row — sit on their
// centre line, clear of them, without the empty room the 67-point Height
// would leave; the floating content pane keeps symmetric paneMargin top,
// bottom, and right gaps with pane-head centred inside paneHeaderH; the rail
// starts just under the lights and is no wider than their room; in full
// screen nothing is kept for them.
func TestMacOSTrafficLightAlignment(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	o := TitleBarOptions(mygo.WindowOptions{Title: "EasyTier MyGo"})
	if o.TitleBarStyle != mygo.TitleBarHiddenInset {
		t.Errorf("TitleBarStyle = %q, want %q", o.TitleBarStyle, mygo.TitleBarHiddenInset)
	}
	if o.TrafficLightPosition != nil || o.TitleBarHeight != 0 {
		t.Errorf("TrafficLightPosition %+v, TitleBarHeight %d: AppKit and MyGo place the controls", o.TrafficLightPosition, o.TitleBarHeight)
	}
	if o.HideWindowButtons != ownWindowButtons {
		t.Errorf("HideWindowButtons = %v, want %v", o.HideWindowButtons, ownWindowButtons)
	}
	withOwnButtons(t, false)

	t.Run("top tabs", func(t *testing.T) {
		a := demoApp(t)
		a.prefs.NavLayout = navTop
		tt := macTester(t, a)
		add := find(t, tt, L.ActionAddNetwork())
		onLights(t, "+", add)
		if add.X < macTitleBar.Left+6 {
			t.Errorf("+ at %+v under the traffic lights (Left %v)", add, macTitleBar.Left)
		}
		tab := find(t, tt, "Office lab")
		onLights(t, "a tab", tab)
		if tab.Y+tab.H > 46 {
			t.Errorf("a tab ends at %v: the bar keeps empty room above it", tab.Y+tab.H)
		}
		settings := find(t, tt, L.PageSettings())
		onLights(t, "Settings", settings)
		// The pane's header is under the bar, not in the lights' row.
		if d := find(t, tt, L.ActionDisconnect()); d.Y < tab.Y+tab.H {
			t.Errorf("the pane's Disconnect %+v overlaps the bar", d)
		}
		assertCleanUI(t, tt)
	})

	macBars := []struct {
		name string
		tb   ui.TitleBar
	}{
		{"macOS-26-27", macTitleBar},
		{"macOS-15", ui.TitleBar{Height: 38, Left: 70, Bottom: 26}},
	}
	for _, tc := range macBars {
		t.Run("sidebar/"+tc.name, func(t *testing.T) {
			a := demoApp(t)
			tt := ui.NewTester(a.view, 1200, 760)
			tt.SetTitleBar(tc.tb)
			tt.Frame()
			tt.Frame()
			hide := find(t, tt, L.SidebarHide())
			onLightsAt(t, "Hide sidebar", hide, tc.tb.Bottom-7)
			if hide.X < tc.tb.Left+6 {
				t.Errorf("Hide sidebar at %+v under the traffic lights", hide)
			}
			assertSymmetricPaneMargins(t, tt, int(sidebarW)+32)
			disc := find(t, tt, L.ActionDisconnect())
			wantCenter := paneMargin + 1 + paneHeaderH/2
			if cy := disc.Y + disc.H/2; math.Abs(float64(cy-wantCenter)) > 1.5 {
				t.Errorf("pane Disconnect centerY=%.1f, want %.1f (%+v)", cy, wantCenter, disc)
			}
			assertCleanUI(t, tt)
		})

		t.Run("welcome/"+tc.name, func(t *testing.T) {
			a := demoApp(t)
			a.page, a.prefs.Mode = pageWelcome, ModeUnset
			tt := ui.NewTester(a.view, 1200, 760)
			tt.SetTitleBar(tc.tb)
			tt.Frame()
			tt.Frame()
			assertSymmetricPaneMargins(t, tt, int(railMacWidth(tc.tb))+32)
			assertCleanUI(t, tt)
		})
	}

	t.Run("rail", func(t *testing.T) {
		a := demoApp(t)
		a.prefs.SidebarRail = true
		tt := macTester(t, a)
		show := find(t, tt, L.SidebarShow())
		if show.Y < macTitleBar.Bottom || show.Y > 46 {
			t.Errorf("Show sidebar at %+v: want just under the lights (%v), not under the 67-point Height", show, macTitleBar.Bottom)
		}
		if show.X+show.W > macTitleBar.Left+4 {
			t.Errorf("Show sidebar ends at %v: the rail is wider than the lights' room and 4", show.X+show.W)
		}
		assertSymmetricPaneMargins(t, tt, int(railMacWidth(macTitleBar))+32)
		assertCleanUI(t, tt)
	})

	t.Run("full screen", func(t *testing.T) {
		a := demoApp(t)
		a.fullScreen = true
		tt := macTester(t, a)
		if hide := find(t, tt, L.SidebarHide()); hide.X > 40 || hide.Y > 20 {
			t.Errorf("full screen: Hide sidebar at %+v keeps the traffic lights' room", hide)
		}
	})
}

// TestScrimWindowButtonsMatchHeader verifies that on Windows and Linux the
// scrim caption buttons rendered over Settings align with the header/top-bar
// caption buttons underneath.
func TestScrimWindowButtonsMatchHeader(t *testing.T) {
	if !ownWindowButtons {
		t.Skip("platform uses native window caption controls")
	}
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	for _, layout := range []string{navSidebar, navTop} {
		t.Run(layout, func(t *testing.T) {
			a := demoApp(t)
			a.prefs.NavLayout = layout
			tt := ui.NewTester(a.view, 1200, 760)
			tt.Frame()
			tt.Frame()
			base := find(t, tt, L.WindowClose())
			a.openSettings(setGeneral)
			tt.Frame()
			tt.Frame()
			var closes []ui.Rect
			for _, n := range tt.AccessAll() {
				if n.Name == L.WindowClose() && math.Abs(float64(n.Bounds.W-base.W)) < 0.5 && math.Abs(float64(n.Bounds.H-base.H)) < 0.5 {
					closes = append(closes, n.Bounds)
				}
			}
			if len(closes) != 1 {
				t.Fatalf("caption Close buttons with Settings open = %d, want 1 (%+v)", len(closes), closes)
			}
			if r := closes[0]; math.Abs(float64(r.X-base.X)) > 0.5 || math.Abs(float64(r.Y-base.Y)) > 0.5 {
				t.Errorf("scrim Close button at %+v, want %+v", r, base)
			}
			assertCleanUI(t, tt)
		})
	}
}

// TestTopTabsBarWindowDragRegions: every part of the top tab bar that is
// no control — the empty room after the tabs, the room around the traffic
// lights — moves the window, and a double click there maximizes it, on
// Windows and Linux and on macOS; a click on a tab shows its network and
// never moves the window; the window's buttons are the bar's alone.
func TestTopTabsBarWindowDragRegions(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	for _, tc := range []struct {
		name string
		mac  bool
		midY float32
	}{
		{"no-inset", false, topBarH / 2},
		{"macos", true, macLights},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwnButtons(t, !tc.mac)
			a := demoApp(t)
			a.prefs.NavLayout = navTop
			tt := ui.NewTester(a.view, 1200, 760)
			if tc.mac {
				tt.SetTitleBar(macTitleBar)
			}
			tt.Frame()
			tt.Frame()

			// The tabs' strip is only as wide as its tabs: grown, it would
			// take the empty room, which then no longer moved the window
			// (Kyokai v1.0.2).
			strip, last := find(t, tt, L.SidebarNetworks()), find(t, tt, "Office lab")
			if end := strip.X + strip.W; end > last.X+last.W+1 {
				t.Fatalf("the tabs' strip ends at %v, past its last tab (%v)", end, last.X+last.W)
			}
			empty := ui.Point{X: 700, Y: tc.midY}
			if empty.X <= strip.X+strip.W {
				t.Fatalf("the test's empty point %v is in the tabs' strip %+v", empty, strip)
			}
			if !tt.DragRegionAt(empty) {
				t.Fatalf("the empty room after the tabs %v does not move the window", empty)
			}
			if tc.mac && !tt.DragRegionAt(ui.Point{X: 40, Y: tc.midY}) {
				t.Fatal("the room around the traffic lights does not move the window")
			}
			tt.ClickAt(empty)
			if tt.WindowDrags() != 1 {
				t.Fatalf("WindowDrags = %d after a press on the empty room, want 1", tt.WindowDrags())
			}
			tt.ClickCount(empty, 2)
			if tt.TitleBarDoubleClicks() != 1 {
				t.Fatalf("TitleBarDoubleClicks = %d after a double click on the empty room, want 1", tt.TitleBarDoubleClicks())
			}

			drags := tt.WindowDrags()
			tab := find(t, tt, "Office lab")
			if tt.DragRegionAt(tab.Center()) {
				t.Fatal("a tab moves the window")
			}
			tt.ClickAt(tab.Center())
			if tt.WindowDrags() != drags {
				t.Fatalf("a click on a tab moved the window (WindowDrags %d)", tt.WindowDrags())
			}
			if a.selected != "n2" {
				t.Fatalf("a click on Office lab's tab shows %q, want n2", a.selected)
			}
			add := find(t, tt, L.ActionAddNetwork())
			if tt.DragRegionAt(add.Center()) {
				t.Fatal("+ moves the window")
			}
			want := 0
			if !tc.mac && (runtime.GOOS == "windows" || runtime.GOOS == "linux") {
				want = 1
			}
			if countText(tt, L.WindowClose()) != want {
				t.Fatalf("%d Close buttons, want %d (the bar's only)", countText(tt, L.WindowClose()), want)
			}
			assertCleanUI(t, tt)
		})
	}
}

// TestTopTabsBarOverflow: with more tabs than fit, the tabs' strip narrows
// and scrolls; the controls at the bar's end keep their width (the run
// mode's word was cut to an ellipsis) and the room that moves the window
// stays.
func TestTopTabsBarOverflow(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	withOwnButtons(t, true)

	chip := func(extra int) (run, strip, activity ui.Rect, tt *ui.Tester) {
		a := demoApp(t)
		a.prefs.NavLayout = navTop
		for i := range extra {
			a.networks = append(a.networks, localapi.NetworkStatus{
				ID: fmt.Sprint("x", i), Name: fmt.Sprint("Lab network ", i+1), State: localapi.StateStopped,
			})
		}
		tt = ui.NewTester(a.view, 1100, 720)
		tt.Frame()
		tt.Frame()
		return find(t, tt, L.ModeFollowTitle()), find(t, tt, L.SidebarNetworks()), find(t, tt, L.PageLogs()), tt
	}
	few, _, _, _ := chip(0)
	many, strip, activity, tt := chip(12)
	if many.W < few.W-0.5 {
		t.Fatalf("the run mode is %v wide beside many tabs, %v beside two", many.W, few.W)
	}
	if room := activity.X - (strip.X + strip.W); room < tabDragMinW-0.5 {
		t.Fatalf("%v between the tabs' strip and Activity, want at least %v", room, tabDragMinW)
	}
	if !tt.DragRegionAt(ui.Point{X: strip.X + strip.W + tabDragMinW/2, Y: topBarH / 2}) {
		t.Fatal("the room after the tabs' strip does not move the window")
	}
	assertCleanUI(t, tt)
}
