package gui

import (
	"image/color"
	"slices"
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// TestNavLayoutSwitch: the window shows the sidebar by default and the top
// tabs once Settings › General › Navigation says so, at once and kept in
// gui.json; the network shown stays shown, and switching back brings the
// sidebar again.
func TestNavLayoutSwitch(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	tt := ui.NewTester(a.view, 1280, 800)
	tt.Frame()
	if a.navLayoutPref() != navSidebar {
		t.Fatalf("default layout %q, want the sidebar", a.prefs.NavLayout)
	}
	find(t, tt, L.SidebarHide())
	if r := find(t, tt, L.PageSettings()); r.Y < 400 {
		t.Fatalf("Settings at %+v, want the sidebar's foot", r)
	}

	// Settings › General › Navigation › Top tabs.
	a.openSettings(setGeneral)
	tt.Frame()
	if err := tt.Click(L.NavTopTabs()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := loadPrefs().NavLayout; got != navTop {
		t.Fatalf("gui.json keeps %q, want %q", got, navTop)
	}
	a.update(func() { a.settingsOpen = false })
	tt.Frame()
	if _, ok := tt.Find(L.SidebarHide()); ok {
		t.Fatal("the sidebar still shows with top tabs")
	}
	if r := find(t, tt, L.PageSettings()); r.Y > topBarH {
		t.Fatalf("Settings at %+v, want the top tab bar", r)
	}
	if a.selected != "n1" || a.page != pageNetwork {
		t.Fatalf("switching lost the network shown (%q, page %v)", a.selected, a.page)
	}
	find(t, tt, L.ActionDisconnect())

	a.setNavLayout(navSidebar)
	tt.Frame()
	find(t, tt, L.SidebarHide())
	assertCleanUI(t, tt)
}

// navLayoutPref is the saved layout as navLayout reads it, outside a view.
func (a *App) navLayoutPref() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prefs.NavLayout == navTop {
		return navTop
	}
	return navSidebar
}

// TestNetworkOrder: the navigation shows the networks in the order the
// user dragged them into, the others after them as the daemon lists them;
// a move goes before or after its target, or last.
func TestNetworkOrder(t *testing.T) {
	nets := func(ids ...string) []localapi.NetworkStatus {
		out := make([]localapi.NetworkStatus, len(ids))
		for i, id := range ids {
			out[i] = localapi.NetworkStatus{ID: id}
		}
		return out
	}
	ids := func(ns []localapi.NetworkStatus) []string {
		var out []string
		for _, n := range ns {
			out = append(out, n.ID)
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		nets  []string
		order []string
		want  []string
	}{
		{"no order", []string{"a", "b", "c"}, nil, []string{"a", "b", "c"}},
		{"ordered", []string{"a", "b", "c"}, []string{"c", "a", "b"}, []string{"c", "a", "b"}},
		{"new networks last", []string{"a", "b", "c", "d"}, []string{"c", "a"}, []string{"c", "a", "b", "d"}},
		{"gone networks skipped", []string{"a", "b"}, []string{"x", "b", "a"}, []string{"b", "a"}},
		{"repeated ID", []string{"a", "b"}, []string{"b", "a", "b"}, []string{"b", "a"}},
	} {
		if got := ids(orderNetworks(nets(tc.nets...), tc.order)); !slices.Equal(got, tc.want) {
			t.Errorf("orderNetworks %s: %v, want %v", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name       string
		id, target string
		after      bool
		want       []string
		changed    bool
	}{
		{"before", "c", "a", false, []string{"c", "a", "b"}, true},
		{"after", "a", "c", true, []string{"b", "c", "a"}, true},
		{"after the next", "a", "b", true, []string{"b", "a", "c"}, true},
		{"before the next", "a", "b", false, []string{"a", "b", "c"}, false},
		{"last", "a", "", true, []string{"b", "c", "a"}, true},
		{"onto itself", "b", "b", true, []string{"a", "b", "c"}, false},
		{"unknown", "x", "a", false, []string{"a", "b", "c"}, false},
	} {
		got, changed := moveID([]string{"a", "b", "c"}, tc.id, tc.target, tc.after)
		if !slices.Equal(got, tc.want) || changed != tc.changed {
			t.Errorf("moveID %s: %v %v, want %v %v", tc.name, got, changed, tc.want, tc.changed)
		}
	}
}

// reorderApp is demoApp with a third network, Studio, showing Home.
func reorderApp(t *testing.T) *App {
	a := demoApp(t)
	a.networks = append(a.networks, localapi.NetworkStatus{ID: "n3", Name: "Studio", State: localapi.StateStopped})
	return a
}

// shownOrder is the order of the networks as names shows them, by where
// their element is: along x (pills) or y (rows, tiles).
func shownOrder(t *testing.T, tt *ui.Tester, horizontal bool, names map[string]string) []string {
	t.Helper()
	type at struct {
		id  string
		pos float32
	}
	var got []at
	for id, name := range names {
		r := find(t, tt, name)
		pos := r.Y
		if horizontal {
			pos = r.X
		}
		got = append(got, at{id, pos})
	}
	slices.SortFunc(got, func(x, y at) int {
		switch {
		case x.pos < y.pos:
			return -1
		case x.pos > y.pos:
			return 1
		}
		return 0
	})
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g.id
	}
	return out
}

// pt is the point at fraction fx, fy of r.
func pt(r ui.Rect, fx, fy float32) ui.Point { return ui.Point{X: r.X + fx*r.W, Y: r.Y + fy*r.H} }

// TestTopTabsDragReorder: dragging a tab onto the left or right half of
// another puts it before or after it, onto the bar's empty room last, onto
// itself or out of the window nowhere; the order is saved in gui.json and
// the sidebar's rows and the rail's tiles show it and move the same way. A
// drag never clicks: the network shown stays shown.
func TestTopTabsDragReorder(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := reorderApp(t)
	a.prefs.NavLayout = navTop
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tabs := map[string]string{"n1": "Home", "n2": "Office lab", "n3": "Studio"}
	check := func(step string, horizontal bool, names map[string]string, want ...string) {
		t.Helper()
		tt.Frame()
		if got := shownOrder(t, tt, horizontal, names); !slices.Equal(got, want) {
			t.Fatalf("%s: shown %v, want %v", step, got, want)
		}
		if got := loadPrefs().NetworkOrder; len(got) > 0 && !slices.Equal(got, want) {
			t.Fatalf("%s: gui.json keeps %v, want %v", step, got, want)
		}
		if a.selected != "n1" {
			t.Fatalf("%s: a drag showed %q", step, a.selected)
		}
	}
	check("at first", true, tabs, "n1", "n2", "n3")

	tt.Drag(find(t, tt, "Studio").Center(), pt(find(t, tt, "Home"), 0.25, 0.5))
	check("Studio onto Home's left half", true, tabs, "n3", "n1", "n2")

	tt.Drag(find(t, tt, "Studio").Center(), pt(find(t, tt, "Office lab"), 0.75, 0.5))
	check("Studio onto Office lab's right half", true, tabs, "n1", "n2", "n3")

	tt.Drag(find(t, tt, "Home").Center(), ui.Point{X: 700, Y: topBarH / 2})
	check("Home onto the bar's empty room", true, tabs, "n2", "n3", "n1")

	tt.Drag(find(t, tt, "Office lab").Center(), pt(find(t, tt, "Office lab"), 0.9, 0.5))
	check("Office lab onto itself", true, tabs, "n2", "n3", "n1")

	tt.Drag(find(t, tt, "Office lab").Center(), ui.Point{X: 600, Y: 900})
	check("Office lab out of the window", true, tabs, "n2", "n3", "n1")

	// The sidebar shows the same order and moves its rows up and down.
	a.setNavLayout(navSidebar)
	tt.Frame()
	check("the sidebar", false, tabs, "n2", "n3", "n1")
	tt.Drag(find(t, tt, "Home").Center(), pt(find(t, tt, "Office lab"), 0.5, 0.25))
	check("Home onto Office lab's top half", false, tabs, "n1", "n2", "n3")
	tt.Drag(find(t, tt, "Home").Center(), pt(find(t, tt, "Studio"), 0.5, 0.75))
	check("Home onto Studio's bottom half", false, tabs, "n2", "n3", "n1")

	// So does the rail.
	a.setRail(true)
	tt.Frame()
	rail := map[string]string{}
	a.mu.Lock()
	for _, n := range a.networks {
		rail[n.ID] = n.Name + " — " + stateLabel(shownStatus(n, false))
	}
	a.mu.Unlock()
	check("the rail", false, rail, "n2", "n3", "n1")
	tt.Drag(find(t, tt, rail["n1"]).Center(), pt(find(t, tt, rail["n2"]), 0.5, 0.25))
	check("Home's tile onto Office lab's", false, rail, "n1", "n2", "n3")

	a.setRail(false)
	a.setNavLayout(navTop)
	tt.Frame()
	check("the tabs again", true, tabs, "n1", "n2", "n3")
	assertCleanUI(t, tt)
}

// TestTopTabsInsertionBar: while a tab is dragged over another, an accent
// bar shows at the end of that tab on the side the dragged one would go,
// and goes once the pointer leaves it.
func TestTopTabsInsertionBar(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := reorderApp(t)
	a.prefs.NavLayout = navTop
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	at := func(p ui.Point) color.RGBA { return tt.Image().RGBAAt(int(p.X), int(p.Y)) }
	far := func(x, y color.RGBA) bool {
		d := func(u, v uint8) int { return max(int(u)-int(v), int(v)-int(u)) }
		return d(x.R, y.R)+d(x.G, y.G)+d(x.B, y.B) > 60
	}
	target := find(t, tt, "Office lab")
	left := ui.Point{X: target.X + 2, Y: target.Y + target.H/2}
	right := ui.Point{X: target.X + target.W - 2, Y: target.Y + target.H/2}
	plainL, plainR := at(left), at(right)
	tt.MoveTo(target.Center())
	hoverL, hoverR := at(left), at(right)
	empty := ui.Point{X: 700, Y: topBarH / 2}

	// Studio pressed at its left end: its copy follows the pointer on its
	// right, leaving the target's left end in view.
	src := find(t, tt, "Studio")
	tt.PressButton(pt(src, 0.05, 0.5), 0, 1)
	tt.MoveTo(pt(target, 0.3, 0.5))
	tt.MoveTo(pt(target, 0.25, 0.5))
	if got := at(left); !far(got, plainL) || !far(got, hoverL) {
		t.Errorf("over the left half: no bar at the tab's left end (%v; plain %v, hovered %v)", got, plainL, hoverL)
	}
	tt.MoveTo(empty)
	if got := at(left); far(got, plainL) {
		t.Errorf("left the tab: its left end still shows %v, want %v", got, plainL)
	}
	tt.ReleaseButton(empty, 0)

	// Home pressed at its right end: its copy is on the pointer's left.
	src = find(t, tt, "Home")
	tt.PressButton(pt(src, 0.95, 0.5), 0, 1)
	target = find(t, tt, "Office lab")
	right = ui.Point{X: target.X + target.W - 2, Y: target.Y + target.H/2}
	tt.MoveTo(pt(target, 0.7, 0.5))
	tt.MoveTo(pt(target, 0.75, 0.5))
	if got := at(right); !far(got, plainR) || !far(got, hoverR) {
		t.Errorf("over the right half: no bar at the tab's right end (%v; plain %v, hovered %v)", got, plainR, hoverR)
	}
	tt.MoveTo(empty)
	if got := at(right); far(got, plainR) {
		t.Errorf("left the tab: its right end still shows %v, want %v", got, plainR)
	}
	tt.ReleaseButton(empty, 0)
	assertCleanUI(t, tt)
}
