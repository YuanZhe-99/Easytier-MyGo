package gui

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	handset "github.com/YuanZhe-99/MyGo-UI/mobile"
)

// Phone layout (doc/en-us/gui.md, "Phones"): the Android client's screens
// in Material Design 3 (phone_theme.go). Three destinations, Networks,
// Devices and Settings, in a bottom navigation bar, or a navigation rail
// with two panes on a wide screen (a tablet, an unfolded foldable).

// appTitle is the app's name.
const appTitle = "EasyTier MyGo"

// engineEasyTier is an EasyTier network's slot; engineTailscale is the
// Tailscale one.
const engineEasyTier = "easytier"

// The phone layout's destinations, in the navigation bar's order.
const (
	tabNetworks = iota
	tabDevices
	tabSettings
)

// phoneState is the phone layout's own state: the destination, what is
// open over it, and the sheet open over it.
type phoneState struct {
	// force shows the phone layout off Android (tests, previews).
	force bool
	// tab is the destination (tabNetworks, tabDevices, tabSettings).
	tab int
	// open is the network shown full screen on a narrow screen ("" none);
	// on a wide one the network beside the list is a.selected.
	open string
	// adding shows Add network.
	adding bool
	// page is a full screen opened over the rest ("" none): one of the
	// phonePage values, from Add network, Settings or a network.
	page string
	// sheets are the sheets open over the screens.
	sheets phoneSheets
	// vpn is what the VPN settings show (Android).
	vpn phoneVPN
}

// phoneSheets tracks whether each mobile sheet is open in App.phone.
// Notes: App.syncSignals mirrors these fields into appSignals.phoneSheets
// (*ui.Signal[bool]), and phoneSheetOverlay / phoneActionSheetOverlay sync
// user dismissals back so sheet animations and state persist across updates.
type phoneSheets struct {
	nav, rail, theme, badge, lang, wifi, apps, power, inboundPower bool
	// wifiName is the trusted Wi-Fi sheet's typed name.
	wifiName string
}

// anyOpen reports whether a sheet is open.
func (s phoneSheets) anyOpen() bool {
	return s.nav || s.rail || s.theme || s.badge || s.lang || s.wifi || s.apps || s.power || s.inboundPower
}

// phoneImportDocHeight is the height of Import a configuration's text.
const phoneImportDocHeight = 260

// The full screens a phone opens over its destinations (phoneState.page).
const (
	phonePageJoin      = "join"      // Add network › Join a network
	phonePageImport    = "import"    // Add network › Import a configuration
	phonePageDNS       = "dns"       // Settings › DNS
	phonePageExit      = "exit"      // Settings › Exit node, or a network's Exit node
	phonePagePriority  = "priority"  // Settings › Network priority
	phonePageAssistant = "assistant" // Settings › App Network Assistant
	phonePageAbout     = "about"     // Settings › About
)

// Navigation placements (Prefs.PhoneNav), as in MyApps UI: at the bottom
// everywhere (the default), at the side on wide screens, or at the side
// everywhere.
const (
	navBottom     = ""
	navSideOnWide = "side_on_wide"
	navSide       = "side"
)

// phoneLayout reports whether the window shows the phone's screens: always
// on Android, and when a test asks for them.
func (a *App) phoneLayout() bool {
	return runtime.GOOS == "android" || a.phone.force
}

// phoneWide selects the same split layout for navigation, back handling and content.
func phoneWide(size ui.Size, posture handset.Posture) bool {
	return handset.CanSplit(size.Width, size.Height, posture)
}

// phoneView mounts the active destination and its window-owned overlays.
// Back dismisses the innermost surface before returning to Networks.
func (a *App) phoneView() {
	c := ui.Current()
	sig := a.sig
	mc := m3Scheme(handset.ObserveDisplay(sig.posture))
	c.Root().Style(style.Background(mc.Surface))

	wideFn := func() bool { return phoneWide(c.Size().Get(), sig.posture.Get()) }
	ui.Effect(func() {
		wide := wideFn()
		a.mu.Lock()
		a.split = wide
		a.syncWatchLocked()
		a.mu.Unlock()
	})
	back := handset.BackRouter{func() bool {
		wide := phoneWide(c.Size().Peek(), sig.posture.Peek())
		if !a.phoneCanBack(wide) {
			return false
		}
		a.phoneBack(wide)
		return true
	}}
	prevent := func() bool {
		s := sig.phoneSheets
		return sig.dnsDlgOpen.Get() || s.nav.Get() || s.rail.Get() || s.theme.Get() || s.badge.Get() || s.lang.Get() || s.wifi.Get() || s.apps.Get() || s.power.Get() || s.inboundPower.Get()
	}
	ui.Box().Key("phone").Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		sig.phoneRouter = back.FollowStack(func() []string { return a.phonePaths(wideFn()) }, prevent, func(route *ui.Route) {
			route.Page().Style(style.Background(mc.Surface))
			mode := route.Path()
			switch {
			case mode == "/signin":
				a.phoneSignIn(mc)
			case mode == "/edit":
				a.phoneEdit(mc)
			case strings.HasPrefix(mode, "/page/"):
				a.phonePage(mc, strings.TrimPrefix(mode, "/page/"))
			case mode == "/add":
				a.phoneAdd(mc)
			case strings.HasPrefix(mode, "/network/"):
				a.phoneNetworkScreen(mc, strings.TrimPrefix(mode, "/network/"), true)
			default:
				tab := tabNetworks
				if mode == "/settings" {
					tab = tabSettings
				} else if mode == "/devices" {
					tab = tabDevices
				}
				a.phoneDestination(mc, wideFn, tab, route)
			}
		})
	})
	a.phoneOverlays(mc)
}

// phonePaths returns the screens in the same order that phoneBack dismisses them.
func (a *App) phonePaths(wide bool) []string {
	sig := a.sig
	paths := []string{"/"}
	switch sig.phoneTab.Get() {
	case tabSettings:
		paths = append(paths, "/settings")
	case tabDevices:
		paths = append(paths, "/devices")
	}
	if id := sig.phoneOpen.Get(); !wide && id != "" {
		paths = append(paths, "/network/"+id)
	}
	if sig.phoneAdding.Get() {
		paths = append(paths, "/add")
	}
	if name := sig.phonePage.Get(); name != "" {
		paths = append(paths, "/page/"+name)
	}
	if sig.page.Get() == pageEdit {
		_ = sig.editorVer.Get()
		a.mu.Lock()
		editing := a.editor != nil
		a.mu.Unlock()
		if editing {
			paths = append(paths, "/edit")
		}
	}
	if sig.signDlgOpen.Get() {
		paths = append(paths, "/signin")
	}
	return paths
}

// phoneDestination keeps each preview's tab and content together through a back gesture.
func (a *App) phoneDestination(mc m3Colors, wideFn func() bool, tab int, route *ui.Route) {
	c := ui.Current()
	sig := a.sig
	selected := func() int {
		if route.Active() {
			return sig.phoneTab.Get()
		}
		return tab
	}
	ui.DynamicOn(func() string {
		prefs := sig.prefs.Get()
		if rail, right := handset.Placement(prefs.PhoneNav).Rail(wideFn(), prefs.PhoneRailRight); rail {
			return "rail:" + strconv.FormatBool(right)
		}
		return "bottom"
	}, func(mode string) {
		switch mode {
		case "rail:true", "rail:false":
			right := mode == "rail:true"
			ui.Row().Key("phone-rail-layout").Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				if !right {
					a.phoneRail(mc, selected)
					ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(mc.OutlineVariant.Alpha(0.5)))
				}
				ui.Column().Key("phone-body").Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
					a.phoneTab(mc, wideFn, tab)
				})
				if right {
					ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(mc.OutlineVariant.Alpha(0.5)))
					a.phoneRail(mc, selected)
				}
			})
		default:
			ui.Column().Key("phone-body").Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				a.phoneTab(mc, wideFn, tab)
			})
			ui.Show(func() bool { return !handset.KeyboardVisible(c.SafeArea().Get().Bottom) }, func() { a.phoneIsland(mc, selected) })
		}
	})
}

// phoneNavInset computes how much space phoneScroll reserves at its bottom for
// the floating navigation island when it is shown.
func (a *App) phoneNavInset() float32 {
	c := ui.Current()
	sig := a.sig
	wide := phoneWide(c.Size().Get(), sig.posture.Get())
	prefs := sig.prefs.Get()
	rail, _ := handset.Placement(prefs.PhoneNav).Rail(wide, prefs.PhoneRailRight)
	editing := sig.page.Get() == pageEdit && func() bool {
		_ = sig.editorVer.Get()
		a.mu.Lock()
		ok := a.editor != nil
		a.mu.Unlock()
		return ok
	}()
	full := sig.signDlgOpen.Get() || editing || sig.phonePage.Get() != "" || sig.phoneAdding.Get() || (!wide && sig.phoneOpen.Get() != "")
	if full {
		return 24
	}
	return handset.NavInset(rail, c.SafeArea().Get().Bottom)
}

// phoneCanBack reports whether Back has something to close.
func (a *App) phoneCanBack(wide bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ps := a.phone
	return a.dnsDlg != nil || ps.sheets.anyOpen() || a.signDlg != nil || a.page == pageEdit || ps.page != "" || ps.adding ||
		(!wide && ps.open != "") || ps.tab != tabNetworks
}

// phoneBack closes the innermost thing open: a sheet, a sign-in, the
// editor, a full screen page, Add network, the network, then the
// destination.
func (a *App) phoneBack(wide bool) {
	a.update(func() {
		ps := &a.phone
		switch {
		case a.dnsDlg != nil:
			a.dnsDlg = nil
		case ps.sheets.anyOpen():
			ps.sheets = phoneSheets{}
		case a.signDlg != nil:
			a.signDlg = nil
		case a.page == pageEdit:
			a.page, a.editor = pageNetwork, nil
		case ps.page != "":
			ps.page = ""
		case ps.adding:
			ps.adding = false
		case !wide && ps.open != "":
			ps.open = ""
		default:
			ps.tab = tabNetworks
		}
	})
}

// phoneDests supplies localized labels and host-owned artwork in tab order.
func phoneDests() []handset.Destination {
	return []handset.Destination{
		{Label: L.PhoneSectionNetworks(), Icon: iconNetwork},
		{Label: L.PhoneNavDevices(), Icon: iconLaptop},
		{Label: L.PageSettings(), Icon: iconSettings},
	}
}

// phoneSetTab switches to a destination.
func (a *App) phoneSetTab(i int) {
	a.update(func() { a.phone.tab = i })
}

// phoneIsland is Material 3 Expressive's floating navigation bar: a
// stadium of its items' width, centred above the system's gesture area
// and over the screen's bottom, on phones and unfolded foldables alike.
// The chosen destination is a tinted pill with its icon and label; the
// others show their icon, with the label as a tooltip.
func (a *App) phoneIsland(mc m3Colors, selected func() int) {
	colors := handset.IslandColors{SurfaceContainer: mc.SurfaceContainer, SecondaryContainer: mc.SecondaryContainer, OnSecondaryContainer: mc.OnSecondaryContainer, OnSurfaceVariant: mc.OnSurfaceVariant}
	// The MyGo root has already applied the bottom inset.
	handset.FloatingIsland("phone", colors, m3Pad, phoneDests(), selected, a.phoneSetTab, func() float32 { return 0 })
}

// b2f is 1 for true and 0 for false, an animation's target.
func b2f(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// phoneRail is the navigation rail: the destinations stacked in the
// middle of the window's side, each a pill over its label.
func (a *App) phoneRail(mc m3Colors, selected func() int) {
	pillAnimOpts := ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseInOut}
	ui.Column().Key("phone-rail").Style(
		style.Width(m3RailW), style.NoShrink(true), style.Height(style.Fill),
		style.Gap(12), style.Align(style.Center), style.Justify(style.Center),
		style.Background(mc.Surface),
	).Role(ui.RoleTabList).Children(func() {
		for i, d := range phoneDests() {
			idx := i
			dest := d
			onFn := func() bool { return selected() == idx }
			tint := ui.AnimateTo(func() float32 { return b2f(onFn()) }, pillAnimOpts)
			fgFn := func() style.Color {
				if onFn() {
					return mc.OnSecondaryContainer
				}
				return mc.OnSurfaceVariant
			}
			pillBgFn := func() style.Color {
				if v := tint.Get(); v > 0.01 {
					return mc.SecondaryContainer.Alpha(v)
				}
				return style.Transparent
			}
			item := ui.Column().Key(fmt.Sprint("phone-rail-", idx)).Style(style.Width(m3RailW), style.Gap(4), style.Align(style.Center)).
				Role(ui.RoleTab).Label(dest.Label).Checked(onFn).OnClick(func() {
				a.phoneSetTab(idx)
			})
			item.Children(func() {
				pill := ui.Box().Key(fmt.Sprint("phone-pill-", idx)).Style(
					style.Width(m3PillW), style.Height(m3PillH), style.Radius(m3PillH/2),
					style.Background(pillBgFn),
					style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip),
				)
				mobile.Ink(pill)
				pill.Children(func() {
					ui.Icon(dest.Icon).Style(style.Width(24), style.Height(24), style.TextColor(fgFn))
				})
				ui.Text(dest.Label).Style(style.FontSize(12), style.FontWeight(func() style.Weight {
					if onFn() {
						return 700
					}
					return 500
				}), style.TextColor(fgFn), style.NoWrap(true))
			})
		}
	})
}

// phoneTab is a destination's screen.
func (a *App) phoneTab(mc m3Colors, wideFn func() bool, tab int) {
	sig := a.sig
	if tab == tabDevices {
		a.phoneDevices(mc)
		return
	}
	if tab == tabSettings {
		a.phoneSettings(mc)
		return
	}
	modeFn := func() string {
		if wideFn() {
			return "split"
		}
		return "home"
	}
	ui.DynamicOn(modeFn, func(mode string) {
		switch mode {
		case "split":
			ui.Row().Key("phone-split").Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				c := ui.Current()
				listWidth := func() float32 {
					mid := c.Size().Get().Width / 2
					prefs := sig.prefs.Get()
					if rail, _ := handset.Placement(prefs.PhoneNav).Rail(true, prefs.PhoneRailRight); rail && !prefs.PhoneRailRight {
						mid -= m3RailW + 1
					}
					if p := sig.posture.Get(); p.HalfOpened && p.Vertical {
						return mid
					}
					return min(m3ListW, mid)
				}
				ui.Column().Key("phone-split-list").Style(style.Width(listWidth), style.NoShrink(true), style.Height(style.Fill)).Children(func() {
					a.phoneHome(mc, true)
				})
				ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(mc.OutlineVariant.Alpha(0.5)))
				ui.Column().Key("phone-split-detail").Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
					ui.DynamicOn(sig.selected.Get, func(id string) {
						a.phoneNetworkScreen(mc, id, false)
					})
				})
			})
		default:
			a.phoneHome(mc, false)
		}
	})
}

// phoneScroll is a screen's scrolling content below its top bar, centred
// and at most a readable width on a wide screen; its end clears the
// floating navigation bar.
func (a *App) phoneScroll(key string, body func()) {
	a.sig.phoneScroll.Track(ui.ScrollView().Key(key), key).Style(
		style.Grow(1), style.Width(style.Fill),
		style.PaddingTop(4), style.PaddingLeft(m3Pad), style.PaddingRight(m3Pad),
		style.PaddingBottom(a.phoneNavInset),
		style.Align(style.Center),
	).Children(func() {
		ui.Column().Key(key+"-col").Style(style.Width(style.Fill), style.MaxWidth(640), style.Gap(12)).Children(body)
	})
}

// networkByIDLocked is networkByID taking the lock itself, shown as stale
// when the daemon's data is.
func (a *App) networkByIDLocked(id string) (localapi.NetworkStatus, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.networkByID(id)
	if ok && a.stale() {
		n = shownStatus(n, true)
	}
	return n, ok
}

// vpnState is what the VPN card says: how many networks run, and the state
// of the least well among them (unknown while the daemon's data is stale).
func (a *App) vpnState() (running int, worst localapi.State) {
	a.mu.Lock()
	defer a.mu.Unlock()
	worst = localapi.StateStopped
	rank := map[localapi.State]int{
		localapi.StateStopped:    0,
		localapi.StateStandby:    1,
		localapi.StateConnected:  2,
		localapi.StateDegraded:   3,
		localapi.StateConnecting: 4,
		localapi.StateStarting:   4,
		localapi.StateUnknown:    4,
		localapi.StateFailed:     5,
	}
	for _, n := range a.networks {
		if !n.Run {
			continue
		}
		running++
		if rank[n.State] > rank[worst] {
			worst = n.State
		}
	}
	if a.stale() && running > 0 {
		worst = localapi.StateUnknown
	}
	return running, worst
}

// vpnStateSig derives the running count and worst state reactively.
func (a *App) vpnStateSig() (running int, worst localapi.State) {
	worst = localapi.StateStopped
	rank := map[localapi.State]int{
		localapi.StateStopped:    0,
		localapi.StateStandby:    1,
		localapi.StateConnected:  2,
		localapi.StateDegraded:   3,
		localapi.StateConnecting: 4,
		localapi.StateStarting:   4,
		localapi.StateUnknown:    4,
		localapi.StateFailed:     5,
	}
	for _, n := range a.sig.networks.Get() {
		if !n.Run {
			continue
		}
		running++
		if rank[n.State] > rank[worst] {
			worst = n.State
		}
	}
	if a.sig.conn.Get().stale && running > 0 {
		worst = localapi.StateUnknown
	}
	return running, worst
}

// hasSlotNetworkSig reports reactively whether at least one saved network exists.
func (a *App) hasSlotNetworkSig() bool {
	return len(a.sig.networks.Get()) > 0
}

// phoneHome is Networks: the unified Fusion VPN card, any active address
// conflicts, and the full list of saved EasyTier and Tailscale networks that
// can run concurrently under one VPN.
func (a *App) phoneHome(mc m3Colors, wide bool) {
	m3TopBar(mc, appTitle, nil, func() {
		m3IconButton("phone-add", iconPlus, L.PhoneAddTitle(), mc.OnSurfaceVariant, style.Transparent, func() {
			a.update(func() { a.phone.adding = true })
		})
	})
	a.phoneScroll("phone-home", func() {
		a.noticesView()
		a.vpnCard(mc)
		a.phoneUserspaceBanner(mc)
		a.phoneConflictBanner(mc)
		a.phoneHomeAssistantCard(mc)
		a.phoneNetworkList(mc, wide)
	})
}

// openPhoneAssistant opens the Android App Network Assistant screen and
// refreshes Android battery optimization & VPN state when running on Android.
func (a *App) openPhoneAssistant() {
	a.update(func() { a.phone.page = phonePageAssistant })
	if runtime.GOOS == "android" {
		a.loadPhoneVPN()
	}
}

// phoneUserspaceBanner informs the Android user when another VPN app (such as
// Clash) holds Android's VpnService slot and EasyTier MyGo has automatically
// fallen back to non-VPN userspace coexistence mode for sibling MyGo apps.
func (a *App) phoneUserspaceBanner(mc m3Colors) {
	sig := a.sig
	ui.Show(func() bool {
		return evalAssistant(sig.conn.Get(), sig.settings.Get()).fallback
	}, func() {
		m3Card(mc, "phone-userspace-fallback").Style(style.Background(mc.TertiaryContainer), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Icon(iconBlocks).Style(style.Width(20), style.Height(20), style.NoShrink(true), style.TextColor(mc.OnTertiaryContainer))
				ui.Text(L.PhoneUserspaceFallbackBanner()).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13), style.TextColor(mc.OnTertiaryContainer))
			})
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
				m3Button(mc, "phone-fallback-open", L.PhoneAssistantTitle(), m3Tonal, false, func() {
					a.openPhoneAssistant()
				})
			})
		})
	})
}

// phoneHomeAssistantCard displays the live App Network Assistant status badge
// and this phone's 4x4 Node ID with one-click copy on the Networks home screen.
func (a *App) phoneHomeAssistantCard(mc m3Colors) {
	sig := a.sig
	eval := func() assistantSummary {
		return evalAssistant(sig.conn.Get(), sig.settings.Get())
	}
	vpnFn := func() phoneVPN {
		_ = sig.phoneVPNVer.Get()
		a.mu.Lock()
		v := a.phone.vpn
		a.mu.Unlock()
		return v
	}
	ui.Watch(sig.phoneVPNVer.Get, func(_, _ uint64) {
		a.mu.Lock()
		need := !a.phone.vpn.loaded && !a.phone.vpn.loading
		a.mu.Unlock()
		if need {
			a.loadPhoneVPN()
		}
	})
	chipCol := func() style.Color {
		as := eval()
		switch {
		case !as.enabled:
			return mc.OnSurfaceVariant
		case as.errMsg != "":
			return mc.Warning
		case as.ready || as.connected > 0:
			return mc.Success
		default:
			return mc.Warning
		}
	}
	nodeIDFn := func() string { return deviceNodeID(sig.conn.Get().info, nil) }

	m3Card(mc, "phone-assistant-card").Style(style.Gap(10)).Children(func() {
		head := ui.Row().Key("phone-assist-head").Style(
			style.Width(style.Fill), style.Gap(12), style.Align(style.Center),
		).Label(L.PhoneAssistantTitle()).OnClick(func() {
			a.openPhoneAssistant()
		})
		mobile.Ink(head)
		head.Children(func() {
			ui.DynamicOn(func() bool { return eval().enabled }, func(enabled bool) {
				if enabled {
					m3Avatar(iconBlocks, 40, mc.OnPrimaryContainer, mc.PrimaryContainer)
				} else {
					m3Avatar(iconBlocks, 40, mc.OnSurfaceVariant, mc.SurfaceHigh)
				}
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				ui.Text(L.PhoneAssistantTitle()).Style(style.FontSize(15), style.FontWeight(600), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…"))
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
					m3Chip(mc, func() string { return eval().label }, chipCol)
					ui.Show(func() bool { return eval().userspace }, func() {
						m3Chip(mc, L.PhoneAssistantBadgeUserspace(), func() style.Color { return mc.Primary })
					})
					ui.Show(func() bool {
						v := vpnFn()
						return eval().enabled && v.loaded && !v.batteryIgnored
					}, func() {
						m3Chip(mc, L.PhoneAssistantBatteryBadge(), func() style.Color { return mc.Warning })
					})
				})
			})
			ui.Icon(iconChevronRight).Style(style.Width(20), style.Height(20), style.NoShrink(true), style.TextColor(mc.OnSurfaceVariant))
		})
		ui.Show(func() bool { return nodeIDFn() != "" }, func() {
			m3Tile(mc).Style(style.Width(style.Fill), style.Padding(10, 12)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Icon(iconIDCard).Style(style.Width(16), style.Height(16), style.NoShrink(true), style.TextColor(mc.PrimaryText))
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
						ui.Text(L.NodeIDLabel()).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true))
						ui.Text(nodeIDFn).Style(style.FontSize(15), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…")).Selectable()
					})
					m3IconButton("phone-home-copy-nid", iconCopy, L.ActionCopyNodeID(), mc.PrimaryText, mc.SurfaceHigh, func() {
						a.copyNodeID(nodeIDFn())
					})
				})
			})
		})
	})
}

// phoneConflictBanner shows a compact warning banner on Home when Fusion mode
// detects exact-IP or shared-subnet conflicts resolved by Network priority.
func (a *App) phoneConflictBanner(mc m3Colors) {
	sig := a.sig
	ui.Dynamic(func() {
		fs := sig.conn.Get().info.Fusion
		if fs == nil || len(fs.Conflicts) == 0 {
			return
		}
		cf := fs.Conflicts[0]
		winner := cf.WinnerName
		if winner == "" {
			winner = cf.Winner
		}
		shadowed := strings.Join(cf.ShadowedNames, ", ")
		if shadowed == "" {
			shadowed = strings.Join(cf.Shadowed, ", ")
		}
		m3Card(mc, "phone-conflicts").Style(style.Background(mc.ErrorContainer), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Icon(iconAlert).Style(style.Width(20), style.Height(20), style.TextColor(mc.OnErrorContainer))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(L.FusionConflictsSection()+": "+cf.Target).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(mc.OnErrorContainer))
					ui.Text(L.FusionConflictDetail(winner, shadowed)).Style(style.FontSize(13), style.TextColor(mc.OnErrorContainer))
				})
				m3Button(mc, "phone-conflicts-prio", L.PhonePriorityTitle(), m3Text, false, func() {
					a.update(func() { a.phone.page = phonePagePriority })
				})
			})
		})
	})
}

// phoneNetworkList displays every saved EasyTier and Tailscale network as a
// first-class card keyed by network ID, supporting arbitrary concurrent
// connections under Android's Fusion VPN.
func (a *App) phoneNetworkList(mc m3Colors, wide bool) {
	sig := a.sig
	ui.DynamicOn(func() bool { return len(sig.networks.Get()) == 0 }, func(empty bool) {
		if empty {
			ui.Row().Key("phone-nets-empty").Style(style.Width(style.Fill), style.Padding(m3Pad), style.Gap(m3Pad), style.Radius(m3CardRadius), style.BorderWidth(1), style.BorderColor(mc.OutlineVariant), style.BorderStyle(style.Dashed), style.Align(style.Center)).Children(func() {
				m3Avatar(iconNetwork, m3AvatarSz, mc.OnSurfaceVariant, mc.SurfaceHigh)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(L.PhoneSlotEmpty()).Style(style.FontSize(16), style.FontWeight(500), style.TextColor(mc.OnSurface))
					ui.Text(L.PhoneNetworksEmpty()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				})
				m3Button(mc, "phone-nets-add", L.PhoneAdd(), m3Tonal, false, func() {
					a.update(func() { a.phone.adding = true })
				})
			})
			return
		}
		ui.For(func() []string {
			nets := sig.networks.Get()
			ids := make([]string, len(nets))
			for i, n := range nets {
				ids[i] = n.ID
			}
			return ids
		}, func(id string) string { return id }, func(id string) {
			a.phoneNetworkCard(mc, id, wide)
		})
	})
}

// phoneNetworkCard renders one saved network's interactive M3 card on Home.
func (a *App) phoneNetworkCard(mc m3Colors, id string, wide bool) {
	sig := a.sig
	k := tok()
	netFn := func() (localapi.NetworkStatus, bool) { return a.netStatusSig(id) }
	busyFn := func() bool { return sig.busy.Get()["connect-"+id] }
	staleFn := func() bool { return sig.conn.Get().stale }
	runningFn := func() bool {
		n, ok := netFn()
		return ok && !staleFn() && n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby
	}
	selectedFn := func() bool { return wide && sig.selected.Get() == id }
	engineFn := func() string {
		n, _ := netFn()
		return engineOf(n)
	}

	box := m3Card(mc, "net-"+id).Label(func() string {
		n, _ := netFn()
		return n.Name
	}).Style(style.When(selectedFn, style.Background(mc.SecondaryContainer.Alpha(0.6)), style.BorderWidth(1.5), style.BorderColor(mc.Primary)))
	mobile.Ink(box)
	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(m3Pad), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(func() struct {
				running bool
				engine  string
			} {
				return struct {
					running bool
					engine  string
				}{runningFn(), engineFn()}
			}, func(st struct {
				running bool
				engine  string
			}) {
				if st.running {
					m3Avatar(engineIcon(st.engine), m3AvatarSz, mc.OnPrimaryContainer, mc.PrimaryContainer)
				} else {
					m3Avatar(engineIcon(st.engine), m3AvatarSz, mc.OnSurfaceVariant, mc.SurfaceHigh)
				}
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				ui.Text(func() string {
					n, _ := netFn()
					return n.Name
				}).Style(style.FontSize(16), style.FontWeight(500), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…"))
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
					m3Chip(mc, func() string {
						n, _ := netFn()
						return stateLabel(shownStatus(n, staleFn()))
					}, func() style.Color {
						n, _ := netFn()
						return phoneStateColor(mc, shownStatus(n, staleFn()).State)
					})
					ui.Text(func() string {
						if engineFn() == engineTailscale {
							return "Tailscale"
						}
						return "EasyTier"
					}).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant))
				})
			})
			ui.Show(func() bool {
				n, _ := netFn()
				return !staleFn() && n.State == localapi.StateStandby
			}, func() {
				m3Button(mc, "net-wake-"+id, L.PhoneActionWake(), m3Tonal, func() bool {
					return busyFn() || staleFn()
				}, func() {
					a.phoneActions(localapi.RequestWake, localapi.NetworkStatus{ID: id})
				})
			})
			syncMobileSwitch(func() bool {
				n, ok := netFn()
				return ok && n.Run
			}, L.ActionConnect(), func(on bool) {
				if n, ok := netFn(); ok {
					a.phoneConnect(n, on)
				}
			}).Key("net-sw-" + id).Label(func() string { n, _ := netFn(); return n.Name }).Disabled(func() bool { return busyFn() || staleFn() })
		})

		ui.Show(func() bool {
			n, ok := netFn()
			return ok && !staleFn() && n.State == localapi.StateStandby
		}, func() {
			ui.Text(L.PhoneStandbySub()).Style(style.FontSize(13), style.TextColor(mc.OnSurfaceVariant))
		})
		ui.Show(func() bool {
			n, ok := netFn()
			return ok && !staleFn() && !runningFn() && n.State != localapi.StateStandby && networkSub(n) != ""
		}, func() {
			ui.Text(func() string {
				n, _ := netFn()
				return networkSub(n)
			}).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
		})
		ui.Show(runningFn, func() {
			m3Tile(mc).Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
					slotFact(mc, L.TileVirtualIP(), func() string {
						n, _ := netFn()
						return orDash(shortIP(n.VirtualIPv4))
					}, 1.6)
					slotFact(mc, L.TilePeers(), func() string {
						n, _ := netFn()
						return fmt.Sprint(n.PeerCount)
					}, 1)
				})
				ui.Row().Key("net-traffic-"+id).Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Box().Key("net-spark-"+id).Style(style.Grow(1), style.MinWidth(0), style.Height(m3SparkH)).Children(func() {
						a.sparkline(id, k.download)
					})
					ui.Row().Style(style.NoShrink(true), style.Gap(4), style.Align(style.Center)).Label(L.TrafficDownload()).Children(func() {
						ui.Icon(iconDownload).Style(style.Width(14), style.Height(14), style.TextColor(k.download))
						ui.Text(func() string {
							n, _ := netFn()
							return formatRate(n.RxRate)
						}).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(mc.OnSurface), style.FontFeatures("tnum"), style.SingleLine(true))
					})
				})
			})
		})
	})
	box.OnClick(func() {
		a.update(func() {
			a.selected = id
			if !wide {
				a.phone.open = id
			}
		})
		a.selectNetwork(id)
	})
}

type vpnVisual struct {
	title, about     string
	ic               *ui.SVG
	bg, fg, sub      style.Color
	badgeBg, badgeFg style.Color
}

// vpnAvatar selects the shield icon and badge colors for the phone VPN card.
type vpnAvatar struct {
	ic     *ui.SVG
	fg, bg style.Color
}

func vpnVisualOf(mc m3Colors, running int, worst localapi.State, userspace bool) vpnVisual {
	switch {
	case running == 0:
		return vpnVisual{L.PhoneVPNOff(), L.PhoneVPNOffAbout(), iconShield, mc.SurfaceContainer, mc.OnSurface, mc.OnSurfaceVariant, mc.SurfaceHighest, mc.OnSurfaceVariant}
	case worst == localapi.StateStandby:
		return vpnVisual{L.PhoneVPNStandby(), L.PhoneVPNStandbyAbout(running), iconShield, mc.SurfaceHigh, mc.OnSurface, mc.OnSurfaceVariant, mc.SecondaryContainer, mc.OnSecondaryContainer}
	case worst == localapi.StateFailed:
		return vpnVisual{L.PhoneVPNTrouble(), L.PhoneVPNTroubleAbout(), iconAlert, mc.ErrorContainer, mc.OnErrorContainer, mc.OnErrorContainer.Alpha(0.8), mc.Error, mc.ErrorContainer}
	case userspace && worst == localapi.StateConnected:
		return vpnVisual{L.PhoneVPNUserspaceTitle(), L.PhoneVPNUserspaceAbout(running), iconBlocks, mc.SecondaryContainer, mc.OnSecondaryContainer, mc.OnSecondaryContainer.Alpha(0.82), mc.Primary, mc.OnPrimary}
	case worst == localapi.StateConnected:
		return vpnVisual{L.PhoneVPNOn(), L.PhoneVPNOnAbout(running), iconShieldCheck, mc.PrimaryContainer, mc.OnPrimaryContainer, mc.OnPrimaryContainer.Alpha(0.8), mc.Primary, mc.OnPrimary}
	default:
		return vpnVisual{L.PhoneVPNConnecting(), L.PhoneVPNOnAbout(running), iconShield, mc.TertiaryContainer, mc.OnTertiaryContainer, mc.OnTertiaryContainer.Alpha(0.8), mc.SurfaceHighest, mc.OnSurfaceVariant}
	}
}

// vpnCard is the VPN's state at the top of Networks, tinted by it: the
// primary container while connected, the secondary container in non-VPN
// assistant coexistence mode, and the error container when a network needs
// attention.
func (a *App) vpnCard(mc m3Colors) {
	sig := a.sig
	stale := func() bool { return sig.conn.Get().stale }
	visFn := func() vpnVisual {
		if stale() {
			return vpnVisual{L.StateUnknown(), L.NoDataBody(), iconUnplug, mc.SurfaceContainer, mc.OnSurface, mc.OnSurfaceVariant, mc.SurfaceHighest, mc.OnSurfaceVariant}
		}
		running, worst := a.vpnStateSig()
		userspace := evalAssistant(sig.conn.Get(), sig.settings.Get()).userspace
		return vpnVisualOf(mc, running, worst, userspace)
	}
	ui.Row().Key("vpn-card").Style(
		style.Width(style.Fill), style.Padding(20), style.Gap(m3Pad), style.Radius(28),
		style.Background(func() style.Color { return visFn().bg }),
		style.Align(style.Center),
	).Children(func() {
		ui.DynamicOn(func() vpnAvatar {
			vis := visFn()
			return vpnAvatar{vis.ic, vis.badgeFg, vis.badgeBg}
		}, func(av vpnAvatar) {
			m3Avatar(av.ic, 56, av.fg, av.bg)
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
			ui.Text(func() string { return visFn().title }).Style(
				style.FontSize(22), style.FontWeight(500),
				style.TextColor(func() style.Color { return visFn().fg }),
			)
			ui.Text(func() string { return visFn().about }).Style(
				style.FontSize(14),
				style.TextColor(func() style.Color { return visFn().sub }),
			)
		})
		ui.Show(a.hasSlotNetworkSig, func() {
			syncMobileSwitch(func() bool {
				running, _ := a.vpnStateSig()
				return running > 0
			}, L.PhoneAllNetworks(), a.phoneConnectAll).Key("vpn-all").Disabled(stale)
		})
	})
}

// phoneConnectAll starts saved networks or manually stops every active or held network.
func (a *App) phoneConnectAll(on bool) {
	if !on {
		a.policyIO.stopAll()
		return
	}
	a.mu.Lock()
	all := slices.Clone(a.networks)
	a.mu.Unlock()
	var targets []localapi.NetworkStatus
	for _, n := range all {
		if !n.Run {
			targets = append(targets, n)
		}
	}
	a.phoneActions(localapi.RequestConnect, targets...)
}

// phoneActions asks for consent once and runs the requested actions off the UI thread.
func (a *App) phoneActions(action localapi.RequestType, targets ...localapi.NetworkStatus) {
	if len(targets) == 0 {
		return
	}
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	send := a.policyIO.begin()
	a.update(func() {
		for _, n := range targets {
			a.busy["connect-"+n.ID] = true
		}
	})
	go func() {
		if action == localapi.RequestConnect && !a.policyIO.consent(a.ctx) {
			a.update(func() {
				for _, n := range targets {
					delete(a.busy, "connect-"+n.ID)
				}
				a.setToast(L.ToastVpnDenied(), true)
			})
			return
		}
		if action == localapi.RequestConnect {
			a.mu.Lock()
			if a.prefs.PhoneSlots == nil {
				a.prefs.PhoneSlots = map[string]string{}
			}
			for _, n := range targets {
				a.prefs.PhoneSlots[engineOf(n)] = n.ID
			}
			_ = savePrefs(a.prefs)
			a.mu.Unlock()
		}
		var wg sync.WaitGroup
		var errs []string
		var emu sync.Mutex
		for _, n := range targets {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				err := send(a.ctx, c, localapi.Request{Type: action, Network: id})
				a.update(func() { delete(a.busy, "connect-"+id) })
				if err != nil && !errors.Is(err, context.Canceled) {
					emu.Lock()
					if errors.Is(err, phonehost.ErrPolicySave) {
						errs = append(errs, L.ToastVpnSaveFailed())
					} else {
						errs = append(errs, describeError(err))
					}
					emu.Unlock()
				}
			}(n.ID)
		}
		wg.Wait()
		phonehost.Retry()
		if len(errs) > 0 {
			a.showToast(errs[0], true)
		}
	}()
}

// engineOf is a network's slot.
func engineOf(n localapi.NetworkStatus) string {
	if isTailscale(n) {
		return engineTailscale
	}
	return engineEasyTier
}

// engineIcon is an engine's icon.
func engineIcon(engine string) *ui.SVG {
	if engine == engineTailscale {
		return iconTailnet
	}
	return iconNetwork
}

// phoneStateColor is a network state's colour in the scheme.
func phoneStateColor(mc m3Colors, s localapi.State) style.Color {
	switch s {
	case localapi.StateConnected:
		return mc.Success
	case localapi.StateStarting, localapi.StateConnecting, localapi.StateDegraded:
		return mc.Warning
	case localapi.StateFailed:
		return mc.Error
	}
	return mc.OnSurfaceVariant
}

// networkSub is the line under a network's name: its EasyTier network
// name, or the account signed in to the tailnet.
func networkSub(n localapi.NetworkStatus) string {
	if isTailscale(n) && n.Tailscale != nil && n.Tailscale.LoginName != "" {
		return n.Tailscale.LoginName
	}
	return n.NetworkName
}

// slotFact is one small labelled value in a slot's tile, taking a share of
// the row by weight (an address needs more than a count).
func slotFact[V ui.StringValue](mc m3Colors, label string, value V, weight float32) {
	ui.Column().Style(style.Grow(weight), style.Basis(0), style.MinWidth(0), style.Gap(2)).Children(func() {
		ui.Text(label).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
		ui.Text(value).Style(style.FontSize(15), style.FontWeight(600), style.TextColor(mc.OnSurface), style.FontFeatures("tnum"), style.SingleLine(true), style.Ellipsis("…"))
	})
}

// sparkline draws the last minute of a network's download rate as a line
// over a soft area.
func (a *App) sparkline(id string, col style.Color) {
	sig := a.sig
	var latest []localapi.TrafficPoint
	box := ui.Box().Key("spark").Style(style.Width(style.Fill), style.Height(style.Fill))
	ui.Effect(func() {
		_ = sig.trafficVer.Get()
		a.mu.Lock()
		pts := slices.Clone(a.traffic[id])
		a.mu.Unlock()
		if len(pts) > 60 {
			pts = pts[len(pts)-60:]
		}
		latest = pts
		box.Repaint()
	})
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		pts := latest
		if len(pts) < 2 {
			return
		}
		c := p.Theme().Resolve(col)
		top := 1.0
		for _, pt := range pts {
			top = max(top, pt.Rx)
		}
		line, area := &ui.Path{}, &ui.Path{}
		area.MoveTo(r.X, r.Y+r.H)
		for i, pt := range pts {
			x := r.X + r.W*float32(i)/float32(len(pts)-1)
			y := r.Y + r.H - r.H*float32(pt.Rx/top)*0.9
			if i == 0 {
				line.MoveTo(x, y)
			} else {
				line.LineTo(x, y)
			}
			area.LineTo(x, y)
		}
		area.LineTo(r.X+r.W, r.Y+r.H)
		area.Close()
		p.FillPath(area, c.Alpha(0.14))
		p.StrokePath(line, 2, c)
	})
}

// phoneConnect changes one network's intent after any required consent.
// Side effects: remembers the network as its slot's choice (Prefs).
func (a *App) phoneConnect(n localapi.NetworkStatus, on bool) {
	req := localapi.RequestDisconnect
	if on {
		req = localapi.RequestConnect
	}
	a.phoneActions(req, n)
}

// phoneNetworkScreen is a network's screen with its top bar: full screen
// with Back on a narrow screen, the detail pane on a wide one.
func (a *App) phoneNetworkScreen(mc m3Colors, id string, back bool) {
	var leading func()
	if back {
		leading = func() {
			m3IconButton("phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, style.Transparent, func() {
				a.update(func() { a.phone.open = "" })
			})
		}
	}
	ui.DynamicOn(func() bool {
		_, ok := a.netStatusSig(id)
		return ok
	}, func(ok bool) {
		if !ok {
			m3TopBar(mc, "", leading, nil)
			centered("phone-none", iconNetwork, L.NetworkNoneSelected(), "", nil)
			return
		}
		m3TopBar(mc, func() string {
			n, _ := a.netStatusSig(id)
			return n.Name
		}, leading, func() {
			m3IconButton("phone-edit", iconPencil, L.EditConfiguration(), mc.OnSurfaceVariant, style.Transparent, func() {
				a.openEditor(id)
			})
		})
		a.phoneNetwork(mc, id)
	})
}

// phoneNetwork is a network's content: its state with the switch, what
// needs the user, traffic, four facts, its actions and its nodes.
func (a *App) phoneNetwork(mc m3Colors, id string) {
	sig, k := a.sig, tok()
	netFn := func() (localapi.NetworkStatus, bool) { return a.netStatusSig(id) }
	busyFn := func() bool { return sig.busy.Get()["connect-"+id] }
	staleFn := func() bool { return sig.conn.Get().stale }
	runningFn := func() bool {
		n, ok := netFn()
		return ok && n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby
	}
	type phoneHeadKey struct {
		running bool
		engine  string
	}
	type phoneActionsKey struct {
		ok, run, standby, running bool
	}

	a.phoneScroll("phone-net-"+id, func() {
		m3Card(mc, "net-head").Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(m3Pad), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() phoneHeadKey {
					n, ok := netFn()
					eng := "easytier"
					if ok {
						eng = engineOf(n)
					}
					return phoneHeadKey{running: runningFn(), engine: eng}
				}, func(head phoneHeadKey) {
					if head.running {
						m3Avatar(engineIcon(head.engine), 52, mc.OnPrimaryContainer, mc.PrimaryContainer)
					} else {
						m3Avatar(engineIcon(head.engine), 52, mc.OnSurfaceVariant, mc.SurfaceHigh)
					}
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
					m3Chip(mc, func() string {
						n, _ := netFn()
						return stateLabel(n)
					}, func() style.Color {
						n, _ := netFn()
						return phoneStateColor(mc, n.State)
					})
					ui.Dynamic(func() {
						n, _ := netFn()
						switch {
						case n.State == localapi.StateStandby:
							ui.Text(L.PhoneStandbySub()).Style(style.FontSize(13), style.TextColor(mc.OnSurfaceVariant))
						case networkSub(n) != "":
							ui.Text(networkSub(n)).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
						}
					})
				})
				syncMobileSwitch(func() bool {
					n, ok := netFn()
					return ok && n.Run
				}, L.ActionConnect(), func(on bool) {
					if n, ok := netFn(); ok {
						a.phoneConnect(n, on)
					}
				}).Key("net-sw").Disabled(func() bool { return busyFn() || staleFn() })
			})
		})

		ui.DynamicOn(staleFn, func(stale bool) {
			if stale {
				centered("phone-nodata", iconUnplug, L.NoDataTitle(), L.NoDataBody(), nil)
				return
			}
			ui.Dynamic(func() {
				if n, ok := netFn(); ok {
					a.networkNotes(n)
				}
			})
			ui.Show(runningFn, func() {
				m3Card(mc, "net-traffic").Children(func() {
					ui.Row().Style(style.Gap(24), style.Align(style.End)).Children(func() {
						trafficItem(L.TrafficDownload(), func() float64 {
							n, _ := netFn()
							return n.RxRate
						}, k.download, staleFn)
						trafficItem(L.TrafficUpload(), func() float64 {
							n, _ := netFn()
							return n.TxRate
						}, k.upload, staleFn)
					})
					a.trafficChart(id)
				})
				ui.Column().Key("net-tiles").Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						phoneTile(mc, iconPin, L.TileVirtualIP(), func() string {
							n, _ := netFn()
							return orDash(shortIP(n.VirtualIPv4))
						})
						phoneTile(mc, iconDevice, L.TilePeers(), func() string {
							n, _ := netFn()
							return fmt.Sprint(n.PeerCount)
						})
					})
					ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						ui.DynamicOn(func() bool {
							n, _ := netFn()
							return isTailscale(n)
						}, func(ts bool) {
							if ts {
								phoneTile(mc, iconTailnet, L.TileTailnet(), func() string {
									n, _ := netFn()
									if n.Tailscale != nil {
										return orDash(n.Tailscale.Tailnet)
									}
									return orDash("")
								})
							} else {
								phoneTile(mc, iconRoute, L.TileNatType(), func() string {
									n, _ := netFn()
									return natLabel(n.NATType)
								})
							}
						})
						phoneTile(mc, iconClock, L.TileUptime(), func() string {
							n, _ := netFn()
							return formatUptime(n.StartedAt)
						})
					})
				})
			})
			ui.DynamicOn(func() phoneActionsKey {
				n, ok := netFn()
				if !ok {
					return phoneActionsKey{}
				}
				return phoneActionsKey{
					ok:      true,
					run:     n.Run,
					standby: n.State == localapi.StateStandby,
					running: n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby,
				}
			}, func(act phoneActionsKey) {
				if !act.ok {
					return
				}
				rows := []func(){func() {
					m3ListRow(mc, "net-edit", iconPencil, L.EditConfiguration(), "", true, func() {
						a.openEditor(id)
					})
				}}
				if act.standby {
					rows = append(rows, func() {
						m3ListRow(mc, "net-wake", iconPower, L.PhoneActionWake(), L.PhoneStandbySub(), true, func() {
							if !busyFn() {
								a.phoneActions(localapi.RequestWake, localapi.NetworkStatus{ID: id})
							}
						})
					})
				} else if act.running && runtime.GOOS == "android" {
					rows = append(rows, func() {
						m3ListRow(mc, "net-sleep", iconClock, L.PhoneActionSleep(), L.PhoneStandbySub(), true, func() {
							if !busyFn() {
								a.do("connect-"+id, localapi.Request{Type: localapi.RequestSleep, Network: id}, "", func(*localapi.Response) { phonehost.Retry() })
							}
						})
					})
				}
				if act.run {
					rows = append(rows, func() {
						m3ListRow(mc, "net-exit", iconExit, L.SettingsExit(), L.PhoneExitAbout(), true, func() {
							a.update(func() { a.phone.page = phonePageExit })
						})
					})
				}
				m3ListCard(mc, "net-actions", rows...)
			})
			ui.Show(func() bool {
				n, ok := netFn()
				return ok && !isTailscale(n) && !n.Mini
			}, func() {
				a.phoneRelayRow(mc, id)
			})
			if runtime.GOOS == "android" {
				a.phoneWiFiOnlyRow(mc, id)
			}
			ui.Show(runningFn, func() {
				m3Section(mc, "net-peers-head", L.TabPeers(), nil)
				a.peerList(id)
			})
		})
	})
}

// phoneTile is one fact of a network: an icon, its label and its value.
func phoneTile[V ui.StringValue](mc m3Colors, icon *ui.SVG, label string, value V) {
	m3Tile(mc).Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(14, m3Pad), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Icon(icon).Style(style.Width(16), style.Height(16), style.TextColor(mc.PrimaryText))
			ui.Text(label).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
		})
		ui.Text(value).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(mc.OnSurface), style.FontFeatures("tnum"), style.SingleLine(true), style.Ellipsis("…"))
	})
}

// phoneDevices is Devices: this phone's 4x4 Node ID card followed by the
// nodes of every running network, network by network.
func (a *App) phoneDevices(mc m3Colors) {
	sig := a.sig
	m3TopBar(mc, L.PhoneNavDevices(), nil, nil)
	activeFn := func() []localapi.NetworkStatus {
		var nets []localapi.NetworkStatus
		for _, n := range sig.networks.Get() {
			if n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby {
				nets = append(nets, n)
			}
		}
		return nets
	}
	nodeIDFn := func() string { return deviceNodeID(sig.conn.Get().info, nil) }
	a.phoneScroll("phone-devices", func() {
		ui.Show(func() bool { return nodeIDFn() != "" }, func() {
			m3Card(mc, "phone-devices-self").Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					m3Avatar(iconIDCard, 40, mc.OnPrimaryContainer, mc.PrimaryContainer)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Text(L.NodeIDLabel()).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant))
						ui.Text(nodeIDFn).Style(style.FontSize(16), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…")).Selectable()
					})
					m3Button(mc, "phone-devices-copy-nid", L.ActionCopy(), m3Tonal, false, func() {
						a.copyNodeID(nodeIDFn())
					})
				})
			})
		})
		ui.DynamicOn(func() bool { return len(activeFn()) == 0 }, func(empty bool) {
			if empty {
				centered("phone-devices-none", iconLaptop, L.PhoneDevicesNone(), L.PhoneDevicesNoneAbout(), nil)
				return
			}
			ui.For(activeFn, func(n localapi.NetworkStatus) string { return n.ID }, func(n localapi.NetworkStatus) {
				m3Section(mc, "devices-head-"+n.ID, n.Name, nil)
				a.peerList(n.ID)
			})
		})
	})
}

// phoneSettings is Settings: the VPN, the networks' DNS and exit node, the
// app's look and language, and About, each a row opening its page or a
// sheet of choices.
func (a *App) phoneSettings(mc m3Colors) {
	sig := a.sig
	open := func(page string) { a.update(func() { a.phone.page = page }) }
	openSheet := func(fn func(*phoneSheets)) {
		a.update(func() { fn(&a.phone.sheets) })
	}
	m3TopBar(mc, L.PageSettings(), nil, nil)
	a.phoneScroll("phone-settings", func() {
		m3Section(mc, "set-appearance", L.SectionLook(), nil)
		ui.DynamicOn(func() bool { return sig.prefs.Get().PhoneNav != navBottom }, func(hasRail bool) {
			appRows := []func(){
				func() {
					m3ListRow(mc, "set-lang", prefLanguage, L.SettingsLanguage(), func() string { return languageName(sig.prefs.Get().Language) }, false, func() {
						openSheet(func(s *phoneSheets) { s.lang = true })
					})
				},
				func() {
					m3ListRow(mc, "set-theme", prefSystem, L.SettingsTheme(), func() string { return themeName(sig.prefs.Get().Theme) }, false, func() {
						openSheet(func(s *phoneSheets) { s.theme = true })
					})
				},
				func() {
					m3ListRow(mc, "set-nav", prefLayout, L.PhoneNavPlacement(), func() string { return navName(sig.prefs.Get().PhoneNav) }, false, func() {
						openSheet(func(s *phoneSheets) { s.nav = true })
					})
				},
			}
			if hasRail {
				appRows = append(appRows, func() {
					m3ListRow(mc, "set-rail", iconSplit, L.PhoneRailSide(), func() string { return railName(sig.prefs.Get().PhoneRailRight) }, false, func() {
						openSheet(func(s *phoneSheets) { s.rail = true })
					})
				})
			}
			m3ListCard(mc, "set-appearance-card", appRows...)
		})
		m3Section(mc, "set-vpn", L.PhoneSectionVPN(), nil)
		m3ListCard(mc, "set-vpn-card", a.phoneVPNRows(mc)...)
		m3Section(mc, "set-nets", L.PhoneSectionNetworks(), nil)
		m3ListCard(mc, "set-nets-card",
			func() {
				m3ListRow(mc, "set-assistant", iconBlocks, L.PhoneAssistantTitle(), func() string {
					as := evalAssistant(sig.conn.Get(), sig.settings.Get())
					if as.userspace && as.enabled {
						return L.PhoneAssistantBadgeUserspace() + " · " + as.label
					}
					return as.label
				}, true, func() {
					a.openPhoneAssistant()
				})
			},
			func() {
				m3ListRow(mc, "set-dns", iconGlobe, L.SettingsDNS(), L.PhoneDNSAbout(), true, func() {
					open(phonePageDNS)
				})
			},
			func() {
				m3ListRow(mc, "set-exit", iconExit, L.SettingsExit(), L.PhoneExitAbout(), true, func() {
					open(phonePageExit)
				})
			},
			func() {
				m3ListRow(mc, "set-prio", iconSplit, L.PhonePriorityTitle(), L.FusionPriorityAbout(), true, func() {
					open(phonePagePriority)
				})
			},
		)
		m3Section(mc, "set-display", L.SettingsNetworkList(), nil)
		m3ListCard(mc, "set-display-card",
			func() {
				row := ui.Row().Key("set-badge").Style(style.Width(style.Fill), style.MinHeight(72), style.Padding(12, m3Pad), style.Gap(m3Pad), style.Align(style.Center), style.Overflow(style.Clip)).
					Label(L.SettingsPathBadge()).
					OnClick(func() { openSheet(func(s *phoneSheets) { s.badge = true }) })
				mobile.Ink(row)
				row.Children(func() {
					m3Avatar(iconPulse, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
						ui.Text(L.SettingsPathBadge()).Style(style.FontSize(16), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…"))
						ui.Text(func() string { return pathBadgeName(sig.prefs.Get().PathBadge) }).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
						ui.Box().Style(style.Margin(2, 0, 0, 0)).Children(func() {
							pathBadgePreviewChips("phone-badge-sample", func() bool { return a.pathBadgeLayout() == badgeStacked })
						})
					})

				})
			},
			func() {
				m3SwitchRow(mc, "set-peer-version", iconTag, L.SettingsPeerVersion(), "", func() bool {
					return sig.prefs.Get().ShowPeerVersion
				}, false, func(show bool) {
					a.setShowPeerVersion(show)
				})
			},
		)
		m3Section(mc, "set-notifications", L.PhoneAlerts(), nil)
		vpnFn := func() phoneVPN {
			_ = sig.phoneVPNVer.Get()
			a.mu.Lock()
			v := a.phone.vpn
			a.mu.Unlock()
			return v
		}
		m3ListCard(mc, "set-notifications-card", func() {
			m3SwitchRow(mc, "set-vpn-notify", iconShield, L.PhoneVpnNotification(), L.PhoneVpnNotificationAbout(), func() bool {
				return !vpnFn().pol.HideStatusNotification
			}, false, func(show bool) {
				a.setPolicy(func(p *phonehost.Policy) { p.HideStatusNotification = !show })
			})
		},
			func() {
				m3SwitchRow(mc, "set-notify", iconBell, L.NotifyConnections(), L.NotifyConnectionsAbout(), func() bool {
					return sig.prefs.Get().Notify
				}, false, func(notify bool) {
					a.update(func() {
						a.prefs.Notify = notify
						_ = savePrefs(a.prefs)
					})
				})
			},
		)
		m3Section(mc, "set-app", L.PhoneSectionApp(), nil)
		m3ListCard(mc, "set-app-card", func() {
			m3ListRow(mc, "set-about", iconInfo, L.PhoneAbout(), appTitle+" "+version.Version, true, func() {
				open(phonePageAbout)
			})
		},
		)
		ui.Text(L.PhoneNotOnPhone()).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.Margin(4, 4, 0, 4))
	})
}

// themeName is an appearance's name ("" and "system": the system's).
func themeName(theme string) string {
	switch theme {
	case "light":
		return L.ThemeLight()
	case "dark":
		return L.ThemeDark()
	}
	return L.ThemeSystem()
}

// phoneAdd is Add network: an EasyTier network by a form or a document
// pasted or opened, a Tailscale network by signing in. Adding a
// Tailscale network shows its progress and errors here until its sign-in
// opens.
func (a *App) phoneAdd(mc m3Colors) {
	sig := a.sig
	busyFn := func() bool { return sig.busy.Get()["create"] }
	m3TopBar(mc, L.PhoneAddTitle(), func() {
		m3IconButton("phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, style.Transparent, func() {
			a.update(func() { a.phone.adding = false })
		})
	}, nil)
	a.phoneScroll("phone-add", func() {
		m3Section(mc, "add-et", "EasyTier", nil)
		m3ListCard(mc, "add-et-card",
			func() {
				m3ListRow(mc, "add-et-form", iconNetwork, L.PhoneAddETForm(), L.PhoneAddETFormAbout(), true, func() {
					a.openPhoneCreate(phonePageJoin)
				})
			},
			func() {
				m3ListRow(mc, "add-et-import", iconFile, L.PhoneAddETImport(), L.PhoneAddETImportAbout(), true, func() {
					a.openPhoneCreate(phonePageImport)
				})
			},
		)
		m3Section(mc, "add-ts", "Tailscale", nil)
		m3ListCard(mc, "add-ts-card",
			func() {
				m3ListRow(mc, "add-ts-signin", iconTailnet, L.PhoneAddTSSignIn(), L.PhoneAddTSSignInAbout(), true, func() {
					if !busyFn() {
						a.phoneAddTailscale()
					}
				})
			},
		)
		ui.DynamicOn(func() *createDialog {
			_ = sig.createVer.Get()
			a.mu.Lock()
			d := a.createDlg
			a.mu.Unlock()
			return d
		}, func(d *createDialog) {
			if d == nil || d.engine != 1 {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.createVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})
			ui.Show(busyFn, func() {
				ui.Row().Key("add-ts-progress").Style(style.Gap(8), style.Align(style.Center), style.Margin(0, 4, 0, 4)).Children(func() {
					ui.Spinner()
					ui.Text(func() string {
						if p := ds.progress.Get(); p != "" {
							return p
						}
						return L.PhoneTSAdding()
					}).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				})
			})
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(style.FontSize(14), style.TextColor(mc.Error), style.Margin(0, 4, 0, 4))
			})
		})
		ui.Text(L.PhoneOneEach()).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.Margin(4, 4, 0, 4))
	})
}

// phoneEdit is the editor full screen: Back, the network's name, the form
// or the raw document, and Save and Save and apply at the bottom.
func (a *App) phoneEdit(mc m3Colors) {
	sig := a.sig
	m3TopBar(mc, L.EditConfiguration(), func() {
		m3IconButton("phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, style.Transparent, func() {
			a.update(func() { a.page, a.editor = pageNetwork, nil })
		})
	}, nil)
	ui.DynamicOn(func() *configEditor {
		_ = sig.editorVer.Get()
		a.mu.Lock()
		e := a.editor
		a.mu.Unlock()
		return e
	}, func(e *configEditor) {
		if e == nil {
			return
		}
		es := e.ensureSignals()
		first := true
		ui.Watch(sig.editorVer.Get, func(_, _ uint64) {
			if first {
				first = false
				return
			}
			a.mu.Lock()
			e.syncToSignals()
			a.mu.Unlock()
		})
		busyFn := func() bool { return sig.busy.Get()["save-"+e.id] }
		loadedFn := func() bool { return es.loaded.Get() }

		ui.Column().Key("phone-edit").Style(style.Grow(1), style.Basis(0), style.Width(style.Fill), style.MinHeight(0), style.Padding(0, m3Pad, 0, m3Pad), style.Gap(12)).Children(func() {
			ui.Text(func() string {
				n, _ := a.netStatusSig(e.id)
				return n.Name
			}).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
			ui.Show(func() bool { return es.err.Get() != "" }, func() {
				ui.Text(es.err).Style(style.FontSize(14), style.TextColor(mc.Error))
			})
			ui.DynamicOn(loadedFn, func(loaded bool) {
				if !loaded {
					ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Spinner() })
					return
				}
				m3Segmented(mc, "edit-tab", es.tab, func() {
					a.mu.Lock()
					e.switchTab(es.tab.Peek())
					a.mu.Unlock()
				}, L.EditTabForm(), L.EditTabToml())
				ui.Show(func() bool { return es.tab.Get() == 1 }, func() {
					ui.Text(L.EditTomlHint()).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant))
					editor.View(&e.raw).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(m3TileRadius))
				})
				ui.Show(func() bool { return es.tab.Get() == 0 }, func() {
					ui.ScrollView().Key("phone-edit-form").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
						if e.tailscale {
							a.tsFormView(e)
							return
						}
						a.formView(e)
					})
				})
			})
		})
		ui.Row().Key("phone-edit-actions").Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(12, m3Pad, 16, m3Pad), style.Gap(8), style.Justify(style.End), style.Background(mc.SurfaceContainer)).Children(func() {
			saveOff := func() bool { return busyFn() || !loadedFn() }
			m3Button(mc, "edit-save", L.ActionSave(), m3Tonal, saveOff, func() {
				a.saveEditor(false)
			})
			m3Button(mc, "edit-apply", L.ActionSaveApply(), m3Filled, saveOff, func() {
				a.saveEditor(true)
			})
		})
	})
}

// phoneOverlays are what goes over a phone's screens: the sheets, the
// DNS page's dialog and the toast.
func (a *App) phoneOverlays(mc m3Colors) {
	a.phoneSheetsView(mc)
	a.dnsDialogView()
	a.toastView()
}

// phoneActionSheetOverlay mounts a mobile.ActionSheet whose dismissal
// notifies onClose so App.phone.sheets stays synchronized with open.
func phoneActionSheetOverlay(open *ui.Signal[bool], onClose func(), o mobile.ActionSheetOptions, actions ...mobile.Action) {
	handset.ActionSheetHost(open, onClose, o, actions...)
}

// phoneSheetsView draws the sheets: a slot's saved networks, where the
// navigation sits and on which side a rail does, the appearance, the latency
// badge layout, the language, and the VPN's trusted Wi-Fi and apps (Android).
// Side effects: a choice is saved in Prefs (and applied).
func (a *App) phoneSheetsView(mc m3Colors) {
	sig := a.sig
	choose := func(set func(p *Prefs)) func() {
		return func() {
			a.mu.Lock()
			set(&a.prefs)
			p := a.prefs
			a.mu.Unlock()
			a.setPrefs(p)
		}
	}
	cancel := L.ActionCancel()
	var navActs, railActs, themeActs, badgeActs, langActs []mobile.Action
	for _, v := range []string{navBottom, navSideOnWide, navSide} {
		navActs = append(navActs, mobile.Action{Label: navName(v), OnTap: choose(func(p *Prefs) { p.PhoneNav = v })})
	}
	for _, v := range []bool{false, true} {
		railActs = append(railActs, mobile.Action{Label: railName(v), OnTap: choose(func(p *Prefs) { p.PhoneRailRight = v })})
	}
	for _, v := range []string{"system", "light", "dark"} {
		themeActs = append(themeActs, mobile.Action{Label: themeName(v), OnTap: func() { a.setTheme(v) }})
	}
	for _, v := range []string{badgeInline, badgeStacked} {
		badgeActs = append(badgeActs, mobile.Action{Label: pathBadgeName(v), OnTap: func() { a.setPathBadgeLayout(v) }})
	}
	langActs = append(langActs, mobile.Action{Label: L.LanguageSystem(), OnTap: func() { a.setLanguage("") }})
	for _, l := range preferenceLanguages() {
		langActs = append(langActs, mobile.Action{Label: i18n.Autonym(l), OnTap: func() { a.setLanguage(l) }})
	}
	phoneActionSheetOverlay(sig.phoneSheets.nav, func() { a.update(func() { a.phone.sheets.nav = false }) },
		mobile.ActionSheetOptions{Title: L.PhoneNavPlacement(), Cancel: cancel}, navActs...)
	phoneActionSheetOverlay(sig.phoneSheets.rail, func() { a.update(func() { a.phone.sheets.rail = false }) },
		mobile.ActionSheetOptions{Title: L.PhoneRailSide(), Cancel: cancel}, railActs...)
	phoneActionSheetOverlay(sig.phoneSheets.theme, func() { a.update(func() { a.phone.sheets.theme = false }) },
		mobile.ActionSheetOptions{Title: L.SettingsTheme(), Cancel: cancel}, themeActs...)
	phoneActionSheetOverlay(sig.phoneSheets.badge, func() { a.update(func() { a.phone.sheets.badge = false }) },
		mobile.ActionSheetOptions{Title: L.SettingsPathBadge(), Cancel: cancel}, badgeActs...)
	phoneActionSheetOverlay(sig.phoneSheets.lang, func() { a.update(func() { a.phone.sheets.lang = false }) },
		mobile.ActionSheetOptions{Title: L.SettingsLanguage(), Cancel: cancel}, langActs...)
	a.phoneVPNSheets(mc)
}

// navName is a navigation placement's name.
func navName(place string) string {
	switch place {
	case navSideOnWide:
		return L.PhoneNavPlacementSideOnWide()
	case navSide:
		return L.PhoneNavPlacementSide()
	}
	return L.PhoneNavPlacementBottom()
}

// railName is the name of the side a rail sits on.
func railName(right bool) string {
	if right {
		return L.PhoneRailSideRight()
	}
	return L.PhoneRailSideLeft()
}

// languageName is the name of the language the app shows, in itself
// ("": the system's).
func languageName(tag string) string {
	if tag == "" {
		return L.LanguageSystem()
	}
	return i18n.Autonym(tag)
}
