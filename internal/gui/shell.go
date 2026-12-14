package gui

import (
	"runtime"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// view is the whole window (doc/en-us/gui.md, "Window"): the navigation on
// the window's material — the sidebar beside one pane, whose header is the
// window's title bar, or the top tabs over it — and on the first run the
// welcome pane alone. The create-network dialog goes over everything.
func (a *App) view() {
	c := ui.Current()
	sig := a.initSignals()
	c.Root().Style(s.Background(func() s.Color {
		if c.Vibrancy().Get() {
			return s.Transparent
		}
		return windowBase()
	}))
	if a.phoneLayout() {
		a.phoneView()
		return
	}
	ui.Show(func() bool { return sig.page.Get() == pageWelcome },
		a.welcomeShell,
		func() {
			ui.DynamicOn(a.navLayout, func(layout string) {
				if layout == navTop {
					ui.Column().Key("shell-top").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
						a.topTabsView()
						ui.Column().Key("main").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(0, paneMargin, paneMargin, paneMargin)).Children(a.pageView)
					})
					return
				}
				ui.Row().Key("shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
					a.sidebar()
					ui.Column().Key("main").Style(
						s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(paneMargin, paneMargin, paneMargin, 0),
						s.PaddingTop(func() float32 { return paneTop(a.titleRoom()) }),
					).Children(a.pageView)
				})
			})
			a.settingsSheet()
			a.tourSheet()
			a.createDialogView()
			a.certJobDialogView()
			a.caDialogView()
			a.dnsDialogView()
			a.signInView()
		},
	)
	a.toastView()
}

// pageView is the page the pane shows: the network, Activity or the
// configuration's editor.
func (a *App) pageView() {
	ui.DynamicOn(a.sig.page.Get, func(pg page) {
		switch pg {
		case pageLogs:
			a.logsView()
		case pageEdit:
			a.editView()
		default:
			a.networkView()
		}
	})
}

// welcomeShell is the first run: one pane, no sidebar. On macOS a strip
// of the window's material as wide as the rail keeps the traffic lights off
// the pane, whose header shares their row (paneTop).
func (a *App) welcomeShell() {
	ui.Row().Key("welcome-shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.Show(func() bool { return a.titleRoom().Left > 0 }, func() {
			ui.Box().Key("welcome-lights").Style(
				s.Width(func() float32 { return railMacWidth(a.titleRoom()) }), s.NoShrink(true), s.Height(s.Fill),
			).DragWindow()
		})
		ui.Column().Key("welcome-main").Style(
			s.Grow(1), s.MinWidth(0),
			s.Padding(paneMargin, paneMargin, paneMargin, paneMargin),
			s.PaddingTop(func() float32 { return paneTop(a.titleRoom()) }),
			s.PaddingLeft(func() float32 {
				if a.titleRoom().Left > 0 {
					return 0
				}
				return paneMargin
			}),
		).Children(func() {
			a.pane(paneHead{}, func() { a.tourView() })
		})
	})
}

// paneHead is what the pane's header shows: the page's icon, its title and
// one line beside it, then what follows them (a status pill, a choice),
// and the page's actions at the end, before the window buttons.
type paneHead struct {
	icon       *ui.SVG
	title, sub string
	badge      func()
	actions    func()
}

// pane is the floating rounded box beside the sidebar: its header (the
// window's title bar), the notices that need the user and the page's
// body. The toast belongs to the window (toastView), not to the pane.
// Notes: its corners meet the window's and follow paneCorner.
func (a *App) pane(h paneHead, body func()) {
	ui.Column().Key("pane").Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Radius(paneCorner(runtime.GOOS)), s.Overflow(s.Clip),
		s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: paneShadow}),
	).Children(func() {
		a.paneHeader(h)
		a.noticesView()
		ui.Column().Key("pane-body").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(body)
	})
}

// paneHeader is the pane's header, 44 points: its icon, title and line
// drag the window, as does the empty room around them (a double click
// maximizes it); then the actions and, while the header is the window's
// title bar on Windows and Linux, the window buttons.
// Notes: beside the sidebar and on the first run its controls share the
// macOS traffic lights' centre line (paneHeadMetrics); under the top tabs
// they are centred in it.
func (a *App) paneHeader(h paneHead) {
	room := func() ui.TitleBar {
		if !a.paneIsTitleBar() {
			return ui.TitleBar{}
		}
		return a.titleRoom()
	}
	ui.Row().Key("pane-head").Style(
		s.Height(func() float32 { hh, _, _ := paneHeadMetrics(room()); return hh }),
		s.NoShrink(true), s.Width(s.Fill),
		s.Padding(func() s.Edges {
			_, top, bottom := paneHeadMetrics(room())
			return s.Edges{Top: top, Right: 8, Bottom: bottom, Left: 14}
		}),
		s.Gap(8), s.Align(s.Center),
	).DragWindow().Children(func() {
		ui.Row().Key("pane-title").Style(s.Gap(8), s.MinWidth(0), s.Align(s.Center)).DragWindow().Children(func() {
			if h.icon != nil {
				ui.Icon(h.icon).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(s.Palette.TextMuted))
			}
			if h.title != "" {
				ui.Text(h.title).Style(s.FontWeight(s.Bold), s.SingleLine(true), s.MaxWidth(paneTitleMax), s.NoShrink(true), s.Ellipsis("…"))
			}
			if h.sub != "" {
				ui.Text(h.sub).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1), s.Ellipsis("…"))
			}
		})
		if h.badge != nil {
			h.badge()
		}
		ui.Box().Key("pane-drag").Style(s.Grow(1), s.Height(s.Fill)).DragWindow()
		if h.actions != nil {
			ui.Row().Key("pane-actions").Style(s.Gap(6), s.Align(s.Center)).Children(h.actions)
		}
		ui.Show(a.paneIsTitleBar, func() { a.windowButtons("win", false) })
	})
}

// iconButton is a borderless icon button of the pane's header or the
// sidebar, named for assistive technology by its tooltip; active marks the
// page it leads to while that page shows.
func iconButton(key string, icon *ui.SVG, label string, active func() bool, onClick func()) {
	b := ui.ButtonBase().Key(key).Group().
		Style(s.Width(paneButton), s.Height(paneButton), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label(label).Tooltip(label).OnClick(onClick)
	if active != nil {
		b.Style(s.When(active, s.Background(s.Palette.SurfaceHover)))
	}
	b.Children(func() {
		ic := ui.Icon(icon).Style(
			s.Width(navIconSize), s.Height(navIconSize),
			s.TextColor(s.Palette.TextMuted),
			s.GroupHover(s.TextColor(s.Palette.Text)),
		)
		if active != nil {
			ic.Style(s.When(active, s.TextColor(s.Palette.Text)))
		}
	})
}

// sidebar switches between the full sidebar and the compact icon rail.
func (a *App) sidebar() {
	ui.Show(func() bool { return a.sig.prefs.Get().SidebarRail }, a.railView, a.sidebarFull)
}

// sidebarFull lists the networks (doc/en-us/gui.md, "Sidebar"): hide the
// sidebar and + at the top, after the traffic lights on macOS and on their
// centre line (titleBarMetrics); Networks and how many; a row per network,
// in the user's order; and at the foot Activity, the appearance, Settings
// and the run mode. A network dropped on the list's empty room goes last.
func (a *App) sidebarFull() {
	sig := a.sig
	ui.Column().Key("sidebar").Style(
		s.Width(sidebarW), s.NoShrink(true), s.Height(s.Fill), s.Padding(10, 10, 10, 12),
		s.PaddingTop(func() float32 {
			if a.titleRoom().Bottom > 0 {
				return 0
			}
			return 10
		}),
		s.Gap(2),
	).Children(func() {
		ui.Row().Key("sb-top").Style(
			s.Height(func() float32 { h, _, _ := titleBarMetrics(a.titleRoom(), sbTopH, paneButton); return h }),
			s.NoShrink(true), s.Gap(2), s.Align(s.Center),
			s.Padding(func() s.Edges {
				tb := a.titleRoom()
				_, top, bottom := titleBarMetrics(tb, sbTopH, paneButton)
				left := float32(0)
				if tb.Left > 0 {
					left = max(tb.Left+8-12, 0)
				}
				return s.Edges{Top: top, Bottom: bottom, Left: left}
			}),
		).DragWindow().Children(func() {
			iconButton("sb-hide", iconSidebar, L.SidebarHide(), nil, func() { a.setRail(true) })
			iconButton("sb-add", iconPlus, L.ActionAddNetwork(), nil, a.openCreate)
			ui.Box().Key("sb-drag").Style(s.Grow(1), s.Height(s.Fill)).DragWindow()
		})
		ui.Row().Key("sb-head").Style(s.Padding(14, 10, 6, 10)).Children(func() {
			ui.Text(L.SidebarNetworks()).Style(s.FontSize(sizeSmall), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted), s.Grow(1))
			ui.Text(func() string { return strconv.Itoa(len(sig.networks.Get())) }).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted))
		})
		list := ui.ScrollView().Key("sb-list").Style(s.Grow(1), s.Width(s.Fill), s.Gap(2))
		list.OnDrop(func(d netDrag, _ ui.Point) { a.moveNetwork(d.id, "", true) })
		list.Children(func() {
			ui.Show(func() bool { return len(sig.networks.Get()) == 0 }, func() {
				ui.Text(L.SidebarEmpty()).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.Padding(2, 10))
			})
			ui.For(a.navItems, func(it navItem) string { return it.ID }, a.sidebarNetwork)
		})
		ui.Row().Key("sb-foot").Style(s.NoShrink(true), s.Gap(2), s.Align(s.Center), s.Padding(8, 0, 0, 0)).Children(func() {
			iconButton("sb-activity", iconActivity, L.PageLogs(), func() bool { return sig.page.Get() == pageLogs }, func() {
				a.update(func() { a.page = pageLogs })
			})
			a.themeButton("sb-theme")
			iconButton("sb-settings", iconSettings, L.PageSettings(), sig.settingsOpen.Get, func() {
				a.openSettings(setGeneral)
			})
			ui.Box().Style(s.Grow(1))
			a.runChip("sb-run", true)
		})
	})
}

// sidebarNetwork is one network's row: its tile with the state's dot on
// the corner, its name, and its virtual address while connected, else its
// state in words. The network shown stands out. A drag moves the row up or
// down the list (wireNetDrop), an insertion bar marking where it would go.
func (a *App) sidebarNetwork(n navItem) {
	isSelected := func() bool { return a.isShown(n.ID) }
	sub := func() string {
		ns := a.navStatus(n)
		text := stateLabel(ns)
		if ns.State == localapi.StateConnected && ns.VirtualIPv4 != "" {
			text = shortIP(ns.VirtualIPv4)
		}
		if ns.ExitNode != nil && ns.ExitNode.State == localapi.ExitNodeActive {
			text += " · " + L.SidebarExitTag()
		}
		return text
	}
	row := ui.ButtonBase().Key("net-"+n.ID).Style(
		s.Height(sbRowH), s.Width(s.Fill), s.Radius(9), s.Padding(0, 10),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.When(isSelected, s.Background(s.Palette.Background), s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: paneShadow})),
	).Label(n.Name).OnClick(func() {
		a.selectNetwork(n.ID)
	})
	side := ui.NewSignal(0)
	a.wireNetDrop(row, side, n.ID, false)
	row.Children(func() {
		insertBars("net-"+n.ID, side, false)
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			a.networkTile(n, isSelected)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(n.Name).Style(
					s.SingleLine(true), s.Ellipsis("…"),
					s.FontWeight(func() s.Weight {
						if isSelected() {
							return s.Bold
						}
						return s.Regular
					}),
				)
				ui.Text(sub).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	})
}

// networkTile is a network's tile in the sidebar or the rail: the network
// icon on a rounded face, in the accent's tint while it shows, and the
// state's dot on its corner, ringed in what the tile sits on.
func (a *App) networkTile(n navItem, isSelected func() bool) {
	face := func() s.Color {
		if isSelected() {
			return s.Palette.Accent.Alpha(0.14)
		}
		return tileBackground()
	}
	fg := func() s.Color {
		if isSelected() {
			return s.Palette.Accent
		}
		return s.Palette.TextMuted
	}
	ring := func() s.Color {
		if isSelected() {
			return s.Palette.Background
		}
		return windowBase()
	}
	// An unknown state is no state: its dot is grey, not a warning.
	badge := func() s.Color { return a.navDot(n) }
	ui.Box().Style(
		s.Width(netTileSize), s.Height(netTileSize), s.NoShrink(true),
		s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.Background(face),
	).Children(func() {
		ui.Icon(networkIcon(n.base())).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(fg))
		ui.Box().Style(
			s.Width(netBadgeSize), s.Height(netBadgeSize),
			s.Position(s.Absolute), s.Right(-2), s.Bottom(-2),
			s.Radius(netBadgeSize/2), s.Background(badge),
			s.BorderWidth(2), s.BorderColor(ring),
		)
	})
}

// railView is the sidebar folded to its icons: show the sidebar and +, a
// tile per network (its name and state in the tooltip) in the user's order,
// then Activity, the appearance, Settings and the run mode's dot. On macOS
// it is as wide as the traffic lights' room and 4 points more, and its first
// control starts just under them (railMacWidth, railTopSpacerH). Its empty
// room moves the window; a tile drags its network up or down.
func (a *App) railView() {
	sig := a.sig
	ui.Column().Key("rail").Style(
		s.Width(func() float32 { return railMacWidth(a.titleRoom()) }),
		s.NoShrink(true), s.Height(s.Fill), s.Padding(10, 0),
		s.PaddingTop(func() float32 {
			if a.titleRoom().Bottom > 0 {
				return 0
			}
			return 10
		}),
		s.Gap(4), s.Align(s.Center),
	).DragWindow().Children(func() {
		ui.Show(func() bool { return a.titleRoom().Bottom > 0 }, func() {
			ui.Box().Key("rail-lights").Style(
				s.Height(func() float32 { return railTopSpacerH(a.titleRoom()) }),
				s.NoShrink(true), s.Width(s.Fill),
			).DragWindow()
		})
		iconButton("rail-show", iconSidebar, L.SidebarShow(), nil, func() { a.setRail(false) })
		iconButton("rail-add", iconPlus, L.ActionAddNetwork(), nil, a.openCreate)
		ui.Box().Style(s.Width(24), s.Height(1), s.NoShrink(true), s.Margin(6, 0), s.Background(s.Palette.Border))
		list := ui.ScrollView().Key("rail-list").Style(s.Grow(1), s.Gap(4), s.Align(s.Center))
		list.OnDrop(func(d netDrag, _ ui.Point) { a.moveNetwork(d.id, "", true) })
		list.Children(func() {
			ui.For(a.navItems, func(it navItem) string { return it.ID }, func(n navItem) {
				isSelected := func() bool { return a.isShown(n.ID) }
				label := func() string { return a.navTip(n) }
				b := ui.ButtonBase().Key("rail-net-"+n.ID).Style(
					s.Width(railButton), s.Height(railButton), s.Radius(9),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					s.When(isSelected, s.Background(s.Palette.Background), s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: paneShadow})),
				).Label(label).Tooltip(label).OnClick(func() {
					a.selectNetwork(n.ID)
				})
				side := ui.NewSignal(0)
				a.wireNetDrop(b, side, n.ID, false)
				b.Children(func() {
					insertBars("rail-net-"+n.ID, side, false)
					a.networkTile(n, isSelected)
				})
			})
		})
		iconButton("rail-activity", iconActivity, L.PageLogs(), func() bool { return sig.page.Get() == pageLogs }, func() {
			a.update(func() { a.page = pageLogs })
		})
		a.themeButton("rail-theme")
		iconButton("rail-settings", iconSettings, L.PageSettings(), sig.settingsOpen.Get, func() {
			a.openSettings(setGeneral)
		})
		word, col := a.runState()
		ui.ButtonBase().Key("rail-run").Style(
			s.Width(railButton), s.Height(railButton), s.Radius(9),
			s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).Label(word).Tooltip(word).OnClick(func() {
			a.openSettings(setRunMode)
		}).Children(func() {
			ui.Box().Style(s.Width(runDot+1), s.Height(runDot+1), s.Radius((runDot+1)/2), s.Background(col))
		})
	})
}

// setRail folds the sidebar to its icons, or unfolds it, and keeps the
// choice.
func (a *App) setRail(on bool) {
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	p.SidebarRail = on
	a.setPrefs(p)
}

// themeButton is the sidebar's appearance: follow the system, light and
// dark in turn, its icon saying which is chosen.
func (a *App) themeButton(key string) {
	sig := a.sig
	ui.DynamicOn(func() string { return sig.prefs.Get().Theme }, func(theme string) {
		icon, label, next := iconSunMoon, L.AppearanceSystem(), "light"
		switch theme {
		case "light":
			icon, label, next = iconSun, L.AppearanceLight(), "dark"
		case "dark":
			icon, label, next = iconMoon, L.AppearanceDark(), "system"
		}
		iconButton(key, icon, label, nil, func() { a.setTheme(next) })
	})
}

// runState derives reactive getters for the sidebar foot's run-mode label and
// status color without blocking on App.mu.
func (a *App) runState() (word func() string, col func() s.Color) {
	return runStateOf(a.sig.conn, a.sig.prefs, a.sig.settings)
}

// runStateOf derives reactive getters for the run-mode label and status color
// from the given connection, preferences, and daemon settings signals.
func runStateOf(conn *ui.Signal[connSnap], prefs *ui.Signal[Prefs], settings *ui.Signal[localapi.Settings]) (word func() string, col func() s.Color) {
	eval := func() (string, s.Color) {
		cn := conn.Get()
		p := prefs.Get()
		st := settings.Get()
		switch {
		case !cn.connected && p.Mode == ModeHelper && cn.connErr == errHelperMissing.Error():
			return L.RunHelperMissing(), s.Palette.Warning
		case !cn.connected && p.Mode == ModeHelper && cn.helperSt.Installed && !cn.helperSt.Active:
			return L.RunHelperStopped(), s.Palette.Warning
		case !cn.connected && cn.connErr != "":
			return L.RunServiceDown(), s.Palette.Danger
		case !cn.connected:
			return L.RunConnecting(), s.Palette.Warning
		}
		switch {
		case p.Mode != ModeHelper:
			return L.ModeUserTitle(), s.Palette.Success
		case st.Background:
			return L.ModeBackgroundTitle(), s.Palette.Success
		}
		return L.ModeFollowTitle(), s.Palette.Success
	}
	return func() string { w, _ := eval(); return w }, func() s.Color { _, c := eval(); return c }
}

// runChip is the run mode at the sidebar's foot or the top tab bar's end: a
// dot and a word, which open Settings at the run mode.
// The word sits in a slot as wide as the longest it may say (runWords), so
// that the dot and what is beside the chip stay put as the background
// service comes and goes.
// Inputs: shrink lets the chip narrow to an ellipsis, as at the sidebar's
// foot; in the top bar the tabs' strip narrows instead and the word stays
// whole.
func (a *App) runChip(key string, shrink bool) {
	word, col := a.runState()
	factor := float32(0)
	if shrink {
		factor = 1
	}
	ui.ButtonBase().Key(key).Style(
		s.Height(paneButton), s.Padding(0, 10), s.Radius(7), s.Shrink(factor), s.MinWidth(0),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(word).Tooltip(L.ActionOpenRunMode()).OnClick(func() {
		a.openSettings(setRunMode)
	}).Children(func() {
		ui.Row().Style(s.Gap(7), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.Width(runDot), s.Height(runDot), s.Radius(runDot/2), s.Background(col))
			textSlot(runWords(), word, slot{shrink: shrink}, s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted))
		})
	})
}

// runWords are every word runState may say, the room of the run chip's
// slot.
func runWords() []string {
	return []string{
		L.RunHelperMissing(), L.RunHelperStopped(), L.RunServiceDown(), L.RunConnecting(),
		L.ModeUserTitle(), L.ModeBackgroundTitle(), L.ModeFollowTitle(),
	}
}

// selectNetwork shows a network's page.
func (a *App) selectNetwork(id string) {
	a.update(func() {
		a.selected, a.page, a.chartSel = id, pageNetwork, -1
	})
	a.syncWatch()
	select {
	case a.detailWake <- struct{}{}:
	default:
	}
}

// noticesView is what needs the user whatever page shows, under the
// pane's header: the helper older than the app, the helper missing or
// stopped, the daemon not attached, and data that stopped arriving — each
// a card in the warning color with its action.
func (a *App) noticesView() {
	sig := a.sig
	ui.Dynamic(func() {
		pg := sig.page.Get()
		if pg == pageWelcome {
			return
		}
		cn := sig.conn.Get()
		p := sig.prefs.Get()
		busy := sig.busy.Get()["mode"]
		// An installed helper that launchd does not run (a failed reload)
		// needs an administrator to start it again.
		unloaded := !cn.connected && p.Mode == ModeHelper && cn.helperSt.Installed && !cn.helperSt.Active
		if cn.helperOutdated && cn.connected {
			noticeCard("notice-outdated", L.BannerHelperOutdated(), func() {
				ui.Button(L.ActionUpdateHelper()).Disabled(busy).OnClick(func() {
					a.reinstallHelper()
				})
			})
		}
		var msg string
		switch {
		case !cn.connected && p.Mode == ModeHelper && cn.connErr == errHelperMissing.Error():
			msg = L.BannerHelperMissing()
		case unloaded:
			msg = L.BannerHelperStopped()
		case !cn.connected && cn.connErr != "":
			msg = L.BannerDisconnected(cn.connErr)
		case !cn.connected:
			msg = L.BannerConnecting()
		case cn.stale:
			msg = L.BannerStale()
		default:
			return
		}
		noticeCard("notice-conn", msg, func() {
			switch {
			case unloaded:
				ui.PrimaryButton(L.ActionStartHelper()).Disabled(busy).OnClick(func() {
					a.reinstallHelper()
				})
			case !cn.connected && p.Mode == ModeHelper:
				ui.Button(L.ActionOpenRunMode()).OnClick(func() {
					a.openSettings(setRunMode)
				})
			}
		})
	})
}

// noticeCard is a card under the pane's header in the warning color: its
// round icon, the message, and its actions on the right.
func noticeCard(key, msg string, actions func()) {
	k := tok()
	ui.Column().Key(key).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 12, 8, 12)).Children(func() {
		ui.Row().Key(key+"-card").Style(
			s.Width(s.Fill),
			s.Padding(noticePadY-4, noticePadX-4, noticePadY-4, noticePadX-4),
			s.Radius(cardRadius), s.BorderWidth(1), s.BorderColor(k.warn), s.Background(k.warn.Alpha(0.12)),
			s.Gap(12), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(
				s.Width(noticeIconSz), s.Height(noticeIconSz), s.NoShrink(true),
				s.Radius(noticeIconSz/2), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Palette.Background),
			).Children(func() {
				ui.Icon(iconAlert).Style(s.Width(navIconSize+2), s.Height(navIconSize+2), s.TextColor(k.warn))
			})
			ui.Text(msg).Style(s.Grow(1), s.MinWidth(0))
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(actions)
		})
	})
}

// toastView shows the latest message for a few seconds: a card centred at
// the window's foot, at most toastMaxW wide, in the danger color for an
// error, over any sheet or dialog open when it came.
// Side effects: clears the message once its time is up.
func (a *App) toastView() {
	c := ui.Current()
	sig := a.sig
	var cancelTimer func()
	cancel := func() {
		if cancelTimer != nil {
			cancelTimer()
			cancelTimer = nil
		}
	}
	ui.OnCleanup(cancel)
	ui.Watch(sig.toast.Get, func(t, _ toastSnap) {
		cancel()
		if t.text == "" {
			return
		}
		rem := 5*time.Second - time.Since(t.at)
		if rem <= 0 {
			c.Post(func() { a.update(func() { a.toast = "" }) })
			return
		}
		cancelTimer = c.After(rem, func() {
			a.update(func() {
				if a.toastAt.Equal(t.at) && a.toast == t.text {
					a.toast = ""
				}
			})
		})
	})

	// Each message gets an overlay of its own, made as it comes, so that it
	// shows above the Settings sheet or a dialog open then (regression: it
	// sat at the pane's foot, dimmed and covered by the sheet that had asked
	// for it). The row across the window lets clicks through around the card.
	ui.DynamicOn(sig.toast.Get, func(t toastSnap) {
		if t.text == "" || time.Since(t.at) > 5*time.Second {
			return
		}
		k := tok()
		col, text := s.Palette.Inverse, s.Palette.InverseText
		if t.err {
			col, text = k.bad, k.onBad
		}
		ui.Overlay(func() {
			ui.Row().Key("toast").Style(
				s.Position(s.Absolute), s.Left(toastInset), s.Right(toastInset), s.Bottom(toastInset), s.Justify(s.Center),
			).PassThrough(true).Children(func() {
				ui.Row().Key("toast-card").Style(
					s.MaxWidth(toastMaxW), s.MinWidth(0), s.Padding(10, 14), s.Radius(toastRadius), s.Gap(8), s.Align(s.Center),
					s.Background(col), s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: toastShadow}),
				).Children(func() {
					ui.Text(t.text).Style(s.TextColor(text), s.FontSize(sizeSmall), s.Grow(1), s.MinWidth(0))
					ui.Button(L.ActionDismiss()).OnClick(func() {
						a.update(func() { a.toast = "" })
					})
				})
			})
		})
	})
}
