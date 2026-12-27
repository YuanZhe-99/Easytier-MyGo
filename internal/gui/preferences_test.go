package gui

import (
	"math"
	"testing"
	"time"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// TestPeerOverview checks the position of the first node and the live chart's disclosure.
func TestPeerOverview(t *testing.T) {
	a := demoApp(t)
	tt := ui.NewTester(a.view, 1100, 700)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	before := find(t, tt, L.TabPeers())
	if before.Y > 340 || tt.HasText(L.ChartWindow1m()) {
		t.Fatal("network details start below the summary", before)
	}
	if err := tt.Click(L.ShowTrafficChart()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(L.ChartWindow1m()) || !tt.HasText(L.ChartWindow15m()) || find(t, tt, L.TabPeers()).Y <= before.Y {
		t.Fatal("trend controls did not expand")
	}
	a.update(func() { a.lastPush = time.Now().Add(-time.Minute) })
	tt.Frame()
	if tt.HasText(L.ChartWindow1m()) || !tt.HasText(L.NoDataTitle()) {
		t.Fatal("stale measurements remained visible")
	}
	a.update(func() { a.lastPush = time.Now() })
	tt.Frame()
	if tt.HasText(L.NoDataTitle()) || !tt.HasText(L.TabPeers()) {
		t.Fatal("node list did not recover")
	}
}

// TestMobileStatusExpiry prevents an old network rate from appearing as a live rate.
func TestMobileStatusExpiry(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	a.phone.vpn.loaded = true
	tt := ui.NewTester(a.view, 412, 1050)
	defer tt.Close()
	tt.Frame()
	rate := formatRate(a.networks[0].RxRate)
	if !tt.HasText(rate) {
		t.Fatal("missing current rate")
	}
	a.update(func() { a.lastPush = time.Now().Add(-time.Minute) })
	tt.Frame()
	if tt.HasText(rate) || !tt.HasText(L.StateUnknown()) {
		t.Fatal("expired network data was retained")
	}
}

// TestPreferenceWindow checks top, side and folded captions as well as the modal drag region.
func TestPreferenceWindow(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	for _, layout := range []string{navTop, navSidebar, "rail"} {
		t.Run(layout, func(t *testing.T) {
			a := demoApp(t)
			a.prefs.NavLayout = navSidebar
			if layout == navTop {
				a.prefs.NavLayout = navTop
			}
			a.prefs.SidebarRail = layout == "rail"
			tt := ui.NewTester(a.view, 1200, 760)
			defer tt.Close()
			tt.Frame()
			tt.Frame()
			boxes := func() []ui.Rect {
				var rects []ui.Rect
				for _, n := range tt.AccessAll() {
					if n.Bounds.W == 40 && n.Bounds.H == 30 && n.Bounds.Y < 44 && n.Bounds.X > 980 {
						rects = append(rects, n.Bounds)
					}
				}
				return rects
			}
			before := boxes()
			a.openSettings(setGeneral)
			tt.Frame()
			tt.Frame()
			after := boxes()
			if ownWindowButtons {
				if len(before) != 3 || len(after) != 3 {
					t.Errorf("caption count %d -> %d", len(before), len(after))
				} else {
					for j, r := range before {
						if math.Abs(float64(r.X-after[j].X)) > .5 || math.Abs(float64(r.Y-after[j].Y)) > .5 {
							t.Errorf("button %d moved %+v -> %+v", j, r, after[j])
						}
					}
				}
			}
			tt.ClickAt(ui.Point{X: 20, Y: 320})
			tt.Frame()
			if !a.sig.settingsOpen.Peek() {
				t.Error("lost panel on outside press")
				a.openSettings(setGeneral)
				tt.Frame()
			}
			tt.Drag(ui.Point{X: 600, Y: 20}, ui.Point{X: 640, Y: 20})
			tt.Frame()
			if tt.WindowDrags() != 1 || !a.sig.settingsOpen.Peek() {
				t.Error("cannot move the window while editing")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if a.sig.settingsOpen.Peek() {
				t.Fatal("escape left modal open")
			}
			if ownWindowButtons {
				if rect, ok := tt.Find(L.WindowMaximize()); !ok || rect != tt.MaximizeButton() {
					t.Fatal("Escape did not restore the native maximize region")
				}
			}
			if _, ok := tt.Find(L.PageSettings()); !ok {
				t.Fatal("lost main window")
			}
		})
	}
}
