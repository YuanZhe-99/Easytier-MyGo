package gui

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// navLayout is the window's navigation (doc/en-us/gui.md, "Top tabs"):
// navTop for the bar of top tabs, else navSidebar.
// Notes: reads sig.prefs; call inside a reactive binding.
func (a *App) navLayout() string {
	if a.sig.prefs.Get().NavLayout == navTop {
		return navTop
	}
	return navSidebar
}

// setNavLayout switches the window between the sidebar and the top tabs
// and keeps the choice in gui.json.
// Side effects: saves the preferences; the window rebuilds its shell.
func (a *App) setNavLayout(layout string) {
	if layout != navTop {
		layout = navSidebar
	}
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	if p.NavLayout == layout {
		return
	}
	p.NavLayout = layout
	a.setPrefs(p)
}

// paneIsTitleBar reports whether the pane's header is the window's title
// bar, in the traffic lights' row: on the first run and beside the sidebar,
// not under the top tab bar.
// Notes: call inside a reactive binding.
func (a *App) paneIsTitleBar() bool {
	return a.sig.page.Get() == pageWelcome || a.navLayout() != navTop
}

// orderNetworks puts nets in the user's order: those order names first, as
// it lists them, then the others in the order the daemon gives them (the
// order they were added). IDs of networks that are gone are skipped.
// Returns: a new slice; nets is not changed.
func orderNetworks(nets []localapi.NetworkStatus, order []string) []localapi.NetworkStatus {
	if len(order) == 0 || len(nets) < 2 {
		return nets
	}
	rank := make(map[string]int, len(order))
	for i, id := range order {
		if _, dup := rank[id]; !dup {
			rank[id] = i
		}
	}
	out := slices.Clone(nets)
	slices.SortStableFunc(out, func(x, y localapi.NetworkStatus) int {
		rx, okx := rank[x.ID]
		ry, oky := rank[y.ID]
		switch {
		case okx && oky:
			return rx - ry
		case okx:
			return -1
		case oky:
			return 1
		}
		return 0
	})
	return out
}

// moveID moves id before or after target in ids, or to the end when
// target is "" or not in ids.
// Returns: the new order, and whether it differs from ids; ids is not
// changed. Moving an id onto itself, or one ids lacks, changes nothing.
func moveID(ids []string, id, target string, after bool) ([]string, bool) {
	from := slices.Index(ids, id)
	if from < 0 || id == target {
		return ids, false
	}
	out := slices.Delete(slices.Clone(ids), from, from+1)
	at := slices.Index(out, target)
	switch {
	case at < 0:
		at = len(out)
	case after:
		at++
	}
	out = slices.Insert(out, at, id)
	return out, !slices.Equal(out, ids)
}

// navNetworks are the networks as the sidebar, the rail and the top tabs
// show them: in the user's order (orderNetworks).
// Notes: reads sig.networks and sig.prefs; call inside a reactive binding.
func (a *App) navNetworks() []localapi.NetworkStatus {
	return orderNetworks(a.sig.networks.Get(), a.sig.prefs.Get().NetworkOrder)
}

// navItem is what a network's sidebar row, rail tile or top tab is made of:
// its identity, name and engine, which change rarely. Its state is read
// live (navStatus), so that a new frame of rates leaves the row standing.
// Regression: the rows were keyed by the whole status, made anew several
// times a second, and their tooltips blinked.
type navItem struct {
	ID, Name, Engine string
}

// navItems are navNetworks as navItem, in the same order.
// Notes: reads sig.networks and sig.prefs; call inside a reactive binding.
func (a *App) navItems() []navItem {
	nets := a.navNetworks()
	out := make([]navItem, len(nets))
	for i, n := range nets {
		out[i] = navItem{ID: n.ID, Name: n.Name, Engine: n.Engine}
	}
	return out
}

// base is the status the item was made from, without any state: enough for
// networkIcon.
func (it navItem) base() localapi.NetworkStatus {
	return localapi.NetworkStatus{ID: it.ID, Name: it.Name, Engine: it.Engine}
}

// navStatus is network it's status as the navigation shows it now
// (shownStatus: Unknown without current data).
// Notes: reads sig.networks and sig.conn; call inside a reactive binding.
func (a *App) navStatus(it navItem) localapi.NetworkStatus {
	n, ok := a.netStatusSig(it.ID)
	if !ok {
		n = it.base()
	}
	return shownStatus(n, a.sig.conn.Get().stale)
}

// navDot is the color of the state's dot on a network's tile or tab: grey
// while the state is unknown (no state, not a warning).
// Notes: call inside a reactive binding.
func (a *App) navDot(it navItem) s.Color {
	ns := a.navStatus(it)
	if ns.State == localapi.StateUnknown {
		return s.Palette.TextMuted
	}
	return stateDot(ns.State)
}

// navTip is a network's name and its state in words, the tooltip of its
// rail tile and its top tab.
// Notes: call inside a reactive binding.
func (a *App) navTip(it navItem) string {
	return it.Name + " — " + stateLabel(a.navStatus(it))
}

// moveNetwork puts the network id before or after target in the
// navigation's order, or last when target is "", and keeps the order in
// gui.json (Prefs.NetworkOrder) for the sidebar, the rail and the top tabs
// alike.
// Side effects: saves the preferences when the order changed.
func (a *App) moveNetwork(id, target string, after bool) {
	a.mu.Lock()
	p := a.prefs
	nets := a.networks
	a.mu.Unlock()
	ids := make([]string, 0, len(nets))
	for _, n := range orderNetworks(nets, p.NetworkOrder) {
		ids = append(ids, n.ID)
	}
	next, changed := moveID(ids, id, target, after)
	if !changed {
		return
	}
	p.NetworkOrder = next
	a.setPrefs(p)
}

// netDrag is what a dragged pill, sidebar row or rail tile carries: its
// network's ID. It is dragged within the window only (Element.Drag, not
// DragData): let go outside it, nothing happens.
type netDrag struct{ id string }

// wireNetDrop makes el, the pill, row or tile of the network id, drag its
// network and take other networks dropped on it: side follows which half
// of el the pointer is over (-1 the left or top, +1 the right or bottom, 0
// none, as over el's own network), for the insertion bar (insertBars), and
// a drop puts the dragged network on that side (moveNetwork).
// Inputs: horizontal, whether el's halves are left and right (a pill)
// rather than top and bottom (a row, a tile).
// Notes: a press that drags is no click, so a drag never selects.
func (a *App) wireNetDrop(el ui.Element, side *ui.Signal[int], id string, horizontal bool) {
	half := func(at ui.Point) int {
		b := el.Bounds()
		if horizontal {
			if b.W > 0 && at.X > b.X+b.W/2 {
				return 1
			}
			return -1
		}
		if b.H > 0 && at.Y > b.Y+b.H/2 {
			return 1
		}
		return -1
	}
	el.Drag(netDrag{id: id})
	el.OnDragOver(func(_ netDrag, over bool) {
		if !over {
			side.Set(0)
		}
	})
	el.OnDragMove(func(d netDrag, at ui.Point) {
		if d.id == id {
			side.Set(0)
			return
		}
		side.Set(half(at))
	})
	el.OnDrop(func(d netDrag, at ui.Point) {
		got := side.Peek()
		side.Set(0)
		if d.id == id {
			return
		}
		if got == 0 {
			got = half(at)
		}
		a.moveNetwork(d.id, id, got > 0)
	})
}

// insertBars are the accent bars showing on which side of a pill, row or
// tile a dragged network would go (wireNetDrop's side): 2 points thick, at
// its left or right end (horizontal) or its top or bottom.
func insertBars(key string, side *ui.Signal[int], horizontal bool) {
	bar := func(k string, edge s.Attr) {
		st := []s.Attr{s.Position(s.Absolute), s.Radius(insertBarW / 2), s.Background(s.Palette.Accent), edge}
		if horizontal {
			st = append(st, s.Width(insertBarW), s.Top(insertBarPad), s.Bottom(insertBarPad))
		} else {
			st = append(st, s.Height(insertBarW), s.Left(insertBarPad), s.Right(insertBarPad))
		}
		ui.Box().Key(k).Style(st...)
	}
	before, after := s.Left(0), s.Right(0)
	if !horizontal {
		before, after = s.Top(0), s.Bottom(0)
	}
	ui.Show(func() bool { return side.Get() < 0 }, func() { bar(key+"-ins-before", before) })
	ui.Show(func() bool { return side.Get() > 0 }, func() { bar(key+"-ins-after", after) })
}

// isShown reports whether the network id is the one the pane shows.
// Notes: call inside a reactive binding.
func (a *App) isShown(id string) bool {
	pg := a.sig.page.Get()
	return (pg == pageNetwork || pg == pageEdit) && a.sig.selected.Get() == id
}

// topTabsView is the bar of top tabs (doc/en-us/gui.md, "Top tabs"), the
// window's title bar in that layout: after the traffic lights on macOS, +
// (Add network), a pill per network in a strip that scrolls sideways, an
// empty stretch, then Activity, the appearance, Settings, the run mode and
// on Windows and Linux the window's buttons. The bar, the room around the
// traffic lights and the empty stretch move the window; a network dropped
// on the bar goes last.
// Notes: the strip only shrinks (Shrink(1), MinWidth(0)) and the empty
// stretch outside it grows: a strip that grew would take the empty room, so
// that it no longer moved the window and a drag on a pill scrolled it.
func (a *App) topTabsView() {
	sig := a.sig
	bar := ui.Row().Key("top-tabs").Style(
		s.Height(func() float32 {
			h, _, _ := titleBarMetrics(a.titleRoom(), topBarH, paneButton)
			return h
		}),
		s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Gap(4),
		s.Padding(func() s.Edges {
			tb := a.titleRoom()
			_, top, bottom := titleBarMetrics(tb, topBarH, paneButton)
			left := topBarPadX
			if tb.Left > 0 {
				left = tb.Left + 8
			}
			return s.Edges{Top: top, Right: topBarEnd, Bottom: bottom, Left: left}
		}),
	).DragWindow()
	bar.OnDrop(func(d netDrag, _ ui.Point) { a.moveNetwork(d.id, "", true) })
	bar.Children(func() {
		iconButton("top-add", iconPlus, L.ActionAddNetwork(), nil, a.openCreate)
		ui.ScrollView().Key("top-tabs-scroll").Label(L.SidebarNetworks()).Style(
			s.Overflow(s.ScrollX), s.Shrink(1), s.MinWidth(0), s.Height(s.Fill),
		).Children(func() {
			ui.Row().Key("top-tabs-list").Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.For(a.navItems, func(it navItem) string { return it.ID }, a.topTabPill)
			})
		})
		ui.Box().Key("top-drag").Style(s.Grow(1), s.MinWidth(tabDragMinW), s.Height(s.Fill)).DragWindow()
		iconButton("top-activity", iconActivity, L.PageLogs(), func() bool { return sig.page.Get() == pageLogs }, func() {
			a.update(func() { a.page = pageLogs })
		})
		a.themeButton("top-theme")
		iconButton("top-settings", iconSettings, L.PageSettings(), sig.settingsOpen.Get, func() {
			a.openSettings(setGeneral)
		})
		a.topAssistantButton("top-assistant", false)
		a.runChip("top-run", false)
		a.windowButtons("top-win", false)
	})
}

// topTabPill is one network's tab: its icon with the state's dot on the
// corner and its name, its state in the tooltip; the network shown on the
// pane's background with a border and its name in bold. A click shows the
// network; a drag moves it along the bar (wireNetDrop), an insertion bar
// marking where it would go.
func (a *App) topTabPill(n navItem) {
	selected := func() bool { return a.isShown(n.ID) }
	tip := func() string { return a.navTip(n) }
	side := ui.NewSignal(0)
	key := "tab-" + n.ID
	pill := ui.ButtonBase().Key(key).Style(
		s.Height(paneButton), s.NoShrink(true), s.Radius(8), s.Padding(0, tabPillPadX),
		s.Align(s.Center), s.Justify(s.Center),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.When(selected, s.Background(s.Palette.Background), s.BorderColor(s.Palette.Border)),
	).Label(n.Name).Tooltip(tip).OnClick(func() {
		a.selectNetwork(n.ID)
	})
	a.wireNetDrop(pill, side, n.ID, true)
	pill.Children(func() {
		insertBars(key, side, true)
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			a.tabIcon(n, selected)
			ui.Text(n.Name).Style(
				s.FontSize(tabTextSize), s.SingleLine(true), s.MaxWidth(tabPillMaxW), s.Ellipsis("…"),
				s.TextColor(s.Palette.TextMuted),
				s.When(selected, s.TextColor(s.Palette.Text), s.FontWeight(s.Bold)),
			)
		})
	})
}

// tabIcon is a pill's network icon (networkIcon) with the state's dot on
// its corner, ringed in what the pill shows on (grey while the state is
// unknown, as in the sidebar).
func (a *App) tabIcon(n navItem, selected func() bool) {
	dot := func() s.Color { return a.navDot(n) }
	ring := func() s.Color {
		if selected() {
			return s.Palette.Background
		}
		return windowBase()
	}
	ui.Box().Style(s.Width(tabIconSize+2), s.Height(tabIconSize+2), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(networkIcon(n.base())).Style(
			s.Width(tabIconSize), s.Height(tabIconSize), s.TextColor(s.Palette.TextMuted),
			s.When(selected, s.TextColor(s.Palette.Accent)),
		)
		ui.Box().Style(
			s.Width(tabDot), s.Height(tabDot), s.Position(s.Absolute), s.Right(-2), s.Bottom(-2),
			s.Radius(tabDot/2), s.Background(dot), s.BorderWidth(1.5), s.BorderColor(ring),
		)
	})
}
