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

// view is the whole window (doc/en-us/gui.md, "Window"): the sidebar on
// the window's material and beside it one pane, whose header is the
// window's title bar; on the first run the welcome pane alone. The
// create-network dialog goes over everything.
func (a *App) view() {
	c := ui.Current()
	sig := a.initSignals(c)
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
			ui.Row().Key("shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				a.sidebar()
				ui.Column().Key("main").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(paneMargin, paneMargin, paneMargin, 0)).Children(func() {
					ui.DynamicOn(sig.page.Get, func(pg page) {
						switch pg {
						case pageLogs:
							a.logsView()
						case pageEdit:
							a.editView()
						default:
							a.networkView()
						}
					})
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
}

// welcomeShell is the first run: one pane, no sidebar. On macOS a strip
// of the window's material as wide as the rail keeps the traffic lights,
// which MyGo places only as the window opens, off the pane.
func (a *App) welcomeShell() {
	ui.Row().Key("welcome-shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.Show(func() bool { return a.titleRoom().Left > 0 }, func() {
			ui.Box().Key("welcome-lights").Style(s.Width(railWidth()), s.NoShrink(true), s.Height(s.Fill)).DragWindow()
		})
		ui.Column().Key("welcome-main").Style(
			s.Grow(1), s.MinWidth(0),
			s.Padding(paneMargin, paneMargin, paneMargin, paneMargin),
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
// window's title bar), the notices that need the user, the page's body,
// and the toast at its foot.
func (a *App) pane(h paneHead, body func()) {
	ui.Column().Key("pane").Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Radius(paneRadius), s.Overflow(s.Clip),
		s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: paneShadow}),
	).Children(func() {
		a.paneHeader(h)
		a.noticesView()
		ui.Column().Key("pane-body").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(body)
		a.toastView()
	})
}

// paneHeader is the pane's header, 44 points: its icon, title and line
// drag the window, as does the empty room after them (a double click
// maximizes it); then the actions and, on Windows, the window buttons.
// Notes: on Linux the desktop's buttons sit over its right end
// (titleRoom), which it keeps clear.
func (a *App) paneHeader(h paneHead) {
	ui.Row().Key("pane-head").Style(
		s.Height(paneHeaderH), s.NoShrink(true), s.Width(s.Fill),
		s.Padding(0, 8, 0, 14),
		s.PaddingRight(func() float32 { return max(8, a.titleRoom().Right-paneMargin) }),
		s.Gap(8), s.Align(s.Center),
	).Children(func() {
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
		a.windowButtons("win", false)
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

// railWidth is the width of the sidebar folded to its icons: on macOS the
// traffic lights' with their inset on either side, so that they and the
// icons share one centre line.
func railWidth() float32 {
	if runtime.GOOS == "darwin" {
		return railMacW
	}
	return railW
}

// sidebar switches between the full sidebar and the compact icon rail.
func (a *App) sidebar() {
	ui.Show(func() bool { return a.sig.prefs.Get().SidebarRail }, a.railView, a.sidebarFull)
}

// sidebarFull lists the networks (doc/en-us/gui.md, "Sidebar"): hide the
// sidebar and + at the top, after the traffic lights on macOS; Networks
// and how many; a row per network; and at the foot Activity, the
// appearance, Settings and the run mode.
func (a *App) sidebarFull() {
	sig := a.sig
	ui.Column().Key("sidebar").Style(s.Width(sidebarW), s.NoShrink(true), s.Height(s.Fill), s.Padding(10, 10, 10, 12), s.Gap(2)).Children(func() {
		ui.Row().Key("sb-top").Style(
			s.Height(sbTopH), s.NoShrink(true), s.Gap(2), s.Align(s.Center),
			s.PaddingLeft(func() float32 { return max(a.titleRoom().Left-12, 0) }),
		).Children(func() {
			iconButton("sb-hide", iconSidebar, L.SidebarHide(), nil, func() { a.setRail(true) })
			iconButton("sb-add", iconPlus, L.ActionAddNetwork(), nil, a.openCreate)
			ui.Box().Key("sb-drag").Style(s.Grow(1), s.Height(s.Fill)).DragWindow()
		})
		ui.Row().Key("sb-head").Style(s.Padding(14, 10, 6, 10)).Children(func() {
			ui.Text(L.SidebarNetworks()).Style(s.FontSize(sizeSmall), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted), s.Grow(1))
			ui.Text(func() string { return strconv.Itoa(len(sig.networks.Get())) }).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted))
		})
		ui.ScrollView().Key("sb-list").Style(s.Grow(1), s.Width(s.Fill), s.Gap(2)).Children(func() {
			ui.Show(func() bool { return len(sig.networks.Get()) == 0 }, func() {
				ui.Text(L.SidebarEmpty()).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.Padding(2, 10))
			})
			ui.For(sig.networks, func(n localapi.NetworkStatus) string { return n.ID }, func(n localapi.NetworkStatus) {
				a.sidebarNetwork(n)
			})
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
			a.runChip()
		})
	})
}

// sidebarNetwork is one network's row: its tile with the state's dot on
// the corner, its name, and its virtual address while connected, else its
// state in words. The network shown stands out.
func (a *App) sidebarNetwork(n localapi.NetworkStatus) {
	sig := a.sig
	isSelected := func() bool {
		pg := sig.page.Get()
		return (pg == pageNetwork || pg == pageEdit) && sig.selected.Get() == n.ID
	}
	shown := func() localapi.NetworkStatus {
		return shownStatus(n, sig.conn.Get().stale)
	}
	sub := func() string {
		ns := shown()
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
	row.Children(func() {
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
func (a *App) networkTile(n localapi.NetworkStatus, isSelected func() bool) {
	sig := a.sig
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
	badge := func() s.Color {
		ns := shownStatus(n, sig.conn.Get().stale)
		if ns.State == localapi.StateUnknown {
			return s.Palette.TextMuted
		}
		return stateColor(tok(), ns.State)
	}
	ui.Box().Style(
		s.Width(netTileSize), s.Height(netTileSize), s.NoShrink(true),
		s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.Background(face),
	).Children(func() {
		ui.Icon(networkIcon(n)).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(fg))
		ui.Box().Style(
			s.Width(netBadgeSize), s.Height(netBadgeSize),
			s.Position(s.Absolute), s.Right(-2), s.Bottom(-2),
			s.Radius(netBadgeSize/2), s.Background(badge),
			s.BorderWidth(2), s.BorderColor(ring),
		)
	})
}

// railView is the sidebar folded to its icons: show the sidebar and +, a
// tile per network (its name and state in the tooltip), then Activity, the
// appearance, Settings and the run mode's dot.
func (a *App) railView() {
	sig := a.sig
	ui.Column().Key("rail").Style(
		s.Width(func() float32 { return max(railWidth(), a.titleRoom().Left) }),
		s.NoShrink(true), s.Height(s.Fill), s.Padding(10, 0), s.Gap(4), s.Align(s.Center),
	).Children(func() {
		ui.Show(func() bool { return a.titleRoom().Left > 0 }, func() {
			ui.Box().Key("rail-lights").Style(
				s.Height(func() float32 { return max(sbTopH, a.titleRoom().Height-10) }),
				s.NoShrink(true), s.Width(s.Fill),
			).DragWindow()
		})
		iconButton("rail-show", iconSidebar, L.SidebarShow(), nil, func() { a.setRail(false) })
		iconButton("rail-add", iconPlus, L.ActionAddNetwork(), nil, a.openCreate)
		ui.Box().Style(s.Width(24), s.Height(1), s.NoShrink(true), s.Margin(6, 0), s.Background(s.Palette.Border))
		ui.ScrollView().Key("rail-list").Style(s.Grow(1), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.For(sig.networks, func(n localapi.NetworkStatus) string { return n.ID }, func(n localapi.NetworkStatus) {
				isSelected := func() bool {
					pg := sig.page.Get()
					return (pg == pageNetwork || pg == pageEdit) && sig.selected.Get() == n.ID
				}
				label := func() string {
					return n.Name + " — " + stateLabel(shownStatus(n, sig.conn.Get().stale))
				}
				b := ui.ButtonBase().Key("rail-net-"+n.ID).Style(
					s.Width(railButton), s.Height(railButton), s.Radius(9),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					s.When(isSelected, s.Background(s.Palette.Background), s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: paneShadow})),
				).Label(label).Tooltip(label).OnClick(func() {
					a.selectNetwork(n.ID)
				})
				b.Children(func() { a.networkTile(n, isSelected) })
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
	sig := a.sig
	eval := func() (string, s.Color) {
		cn := sig.conn.Get()
		p := sig.prefs.Get()
		st := sig.settings.Get()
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

// runChip is the run mode at the sidebar's foot: a dot and a word, which
// open Settings at the run mode.
func (a *App) runChip() {
	word, col := a.runState()
	ui.ButtonBase().Key("sb-run").Style(
		s.Height(paneButton), s.Padding(0, 10), s.Radius(7), s.Shrink(1), s.MinWidth(0),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(word).Tooltip(L.ActionOpenRunMode()).OnClick(func() {
		a.openSettings(setRunMode)
	}).Children(func() {
		ui.Row().Style(s.Gap(7), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.Width(runDot), s.Height(runDot), s.Radius(runDot/2), s.Background(col))
			ui.Text(word).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		})
	})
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

// toastView shows the latest message for a few seconds at the pane's foot.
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

	ui.Show(func() bool {
		t := sig.toast.Get()
		return t.text != "" && time.Since(t.at) <= 5*time.Second
	}, func() {
		ui.Dynamic(func() {
			t := sig.toast.Get()
			if t.text == "" {
				return
			}
			k := tok()
			col, text := s.Palette.Inverse, s.Palette.InverseText
			if t.err {
				col, text = k.bad, k.onBad
			}
			ui.Row().Key("toast").Style(s.Position(s.Absolute), s.Bottom(16), s.Left(16), s.Right(16)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Radius(10), s.Background(col), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(t.text).Style(s.TextColor(text), s.FontSize(sizeSmall), s.Grow(1))
					ui.Button(L.ActionDismiss()).OnClick(func() {
						a.update(func() { a.toast = "" })
					})
				})
			})
		})
	})
}
