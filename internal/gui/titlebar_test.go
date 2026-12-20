package gui

import (
	"fmt"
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

// onLights fails t unless r is centred on the traffic lights' centre line
// and clear of them on the left.
func onLights(t *testing.T, what string, r ui.Rect) {
	t.Helper()
	if mid := r.Y + r.H/2; mid < macLights-1.5 || mid > macLights+1.5 {
		t.Errorf("%s: centre %v, want the lights' centre line %v (%+v)", what, mid, macLights, r)
	}
}

// TestMacOSTrafficLightAlignment: the window lets AppKit place the traffic
// lights (TitleBarHiddenInset, no position of its own), and every control
// in their row — the top tab bar, the sidebar's top row, the pane's header
// beside it — sits on their centre line, clear of them, without the empty
// room the 67-point Height would leave; the rail starts just under the
// lights and is no wider than their room; in full screen nothing is kept
// for them.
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

	t.Run("sidebar", func(t *testing.T) {
		a := demoApp(t)
		tt := macTester(t, a)
		hide := find(t, tt, L.SidebarHide())
		onLights(t, "Hide sidebar", hide)
		if hide.X < macTitleBar.Left+6 {
			t.Errorf("Hide sidebar at %+v under the traffic lights", hide)
		}
		onLights(t, "the pane's Disconnect", find(t, tt, L.ActionDisconnect()))
		assertCleanUI(t, tt)
	})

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
