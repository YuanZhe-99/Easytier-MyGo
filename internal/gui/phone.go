package gui

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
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
// open over it, the sheet open over it, and the room the floating
// navigation bar takes at the bottom.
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
	// chooser is the slot whose saved networks sheets.chooser lists.
	chooser string
	// sheets are the sheets open over the screens.
	sheets phoneSheets
	// vpn is what the VPN settings show (Android).
	vpn phoneVPN
	// navInset is the room a screen leaves at its bottom for the floating
	// bar over it, this frame.
	navInset float32
}

// phoneSheets are whether each sheet is open. mobile.Sheet keeps a
// sheet's state (its position, whether it is shown) under the address of
// its bool, so each is a field that lives as long as the App: a bool of
// the frame would be a new sheet every frame, never up and animating
// forever. Only the UI thread reads and writes them.
type phoneSheets struct {
	chooser, nav, rail, theme, lang, wifi, apps, power bool
	// wifiName is the trusted Wi-Fi sheet's typed name.
	wifiName string
}

// anyOpen reports whether a sheet is open.
func (s phoneSheets) anyOpen() bool {
	return s.chooser || s.nav || s.rail || s.theme || s.lang || s.wifi || s.apps || s.power
}

// phoneImportDocHeight is the height of Import a configuration's text.
const phoneImportDocHeight = 260

// The full screens a phone opens over its destinations (phoneState.page).
const (
	phonePageJoin   = "join"   // Add network › Join a network
	phonePageImport = "import" // Add network › Import a configuration
	phonePageDNS    = "dns"    // Settings › DNS
	phonePageExit   = "exit"   // Settings › Exit node, or a network's Exit node
	phonePageAbout  = "about"  // Settings › About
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

// phoneView is the whole window on a phone: a sign-in, an editor, a full
// screen page, Add network or a network full screen when one is open,
// else the destination with the floating navigation bar over its bottom,
// or a navigation rail at its side (Prefs.PhoneNav, Prefs.PhoneRailRight).
// Back closes what is open, then returns to Networks.
func (a *App) phoneView(c *ui.Context) {
	mc := m3Scheme(c.Theme().Dark)
	c.SetTheme(m3Theme(c.Theme(), mc))
	c.Root().Background(mc.Surface)
	w, _ := c.Size()
	wide := w >= m3WideW
	if (c.Shortcut(0, ui.KeyBack) || c.Shortcut(0, ui.KeyEscape)) && a.phoneCanBack(wide) {
		a.phoneBack(wide)
	}
	_, _, safeBottom, _ := c.SafeArea()
	a.mu.Lock()
	editing := a.page == pageEdit && a.editor != nil
	signing := a.signDlg != nil
	place, right := a.prefs.PhoneNav, a.prefs.PhoneRailRight
	full := signing || editing || a.phone.page != "" || a.phone.adding || (!wide && a.phone.open != "")
	rail := place == navSide || (place == navSideOnWide && wide)
	a.phone.navInset = 0
	if !full && !rail {
		a.phone.navInset = m3IslandH + m3IslandBottom + safeBottom + 8
	}
	ps := a.phone
	a.mu.Unlock()
	ui.Box(c.Key("phone")).Fill().Children(func() {
		switch {
		case signing:
			a.phoneSignIn(c, mc)
		case editing:
			a.phoneEdit(c, mc)
		case ps.page != "":
			a.phonePage(c, mc, ps.page)
		case ps.adding:
			a.phoneAdd(c, mc)
		case !wide && ps.open != "":
			a.phoneNetworkScreen(c, mc, ps.open, true)
		case rail:
			ui.Row(c.Key("phone-rail-layout")).Fill().Children(func() {
				if !right {
					a.phoneRail(c, mc)
					ui.Box(c).Width(1).FillHeight().Background(mc.OutlineVariant.Alpha(0.5))
				}
				ui.Column(c.Key("phone-body")).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
					a.phoneTab(c, mc, ps.tab, wide)
				})
				if right {
					ui.Box(c).Width(1).FillHeight().Background(mc.OutlineVariant.Alpha(0.5))
					a.phoneRail(c, mc)
				}
			})
		default:
			ui.Column(c.Key("phone-body")).Fill().Children(func() {
				a.phoneTab(c, mc, ps.tab, wide)
			})
			a.phoneIsland(c, mc, safeBottom)
		}
	})
	a.phoneOverlays(c, mc)
}

// phoneCanBack reports whether Back has something to close.
func (a *App) phoneCanBack(wide bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ps := a.phone
	return ps.sheets.anyOpen() || a.signDlg != nil || a.page == pageEdit || ps.page != "" || ps.adding ||
		(!wide && ps.open != "") || ps.tab != tabNetworks
}

// phoneBack closes the innermost thing open: a sheet, a sign-in, the
// editor, a full screen page, Add network, the network, then the
// destination.
func (a *App) phoneBack(wide bool) {
	a.update(func() {
		ps := &a.phone
		switch {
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

// phoneDest is one destination of the navigation.
type phoneDest struct {
	label string
	icon  *ui.SVG
}

// phoneDests are the destinations, in tab order.
func phoneDests() []phoneDest {
	return []phoneDest{
		{L.PhoneSectionNetworks(), iconNetwork},
		{L.PhoneNavDevices(), iconLaptop},
		{L.PageSettings(), iconSettings},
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
func (a *App) phoneIsland(c *ui.Context, mc m3Colors, safeBottom float32) {
	a.mu.Lock()
	cur := a.phone.tab
	a.mu.Unlock()
	shadow := ui.RGBA(0, 0, 0, 0.18)
	if mc.Dark {
		shadow = ui.RGBA(0, 0, 0, 0.5)
	}
	ui.Row(c.Key("phone-island-wrap")).Absolute().Left(m3Pad).Right(m3Pad).Bottom(m3IslandBottom + safeBottom).
		Justify(ui.Center).Children(func() {
		ui.Row(c.Key("phone-island")).Height(m3IslandH).Padding(8).Gap(4).Radius(m3IslandH/2).
			Background(mc.SurfaceContainer).Shadow(0, 3, 10, 0, shadow).Role(ui.RoleTabList).Children(func() {
			for i, d := range phoneDests() {
				on := i == cur
				fg := mc.OnSurfaceVariant
				if on {
					fg = mc.OnSecondaryContainer
				}
				item := ui.Row(c.Key(fmt.Sprint("phone-nav-", i))).Height(m3IslandH - 16).Gap(8).
					Radius((m3IslandH - 16) / 2).AlignItems(ui.Center).Clip().Role(ui.RoleTab).Label(d.label).Checked(on)
				pad := float32(16)
				if on {
					pad = 20
				}
				item.PaddingX(item.Animate("pad", pad, 250*time.Millisecond))
				if v := item.Animate("tint", b2f(on), 250*time.Millisecond); v > 0.01 {
					item.Background(mc.SecondaryContainer.Alpha(v))
				}
				if !on {
					item.Tooltip(d.label)
				}
				mobile.Ink(item)
				item.Children(func() {
					ui.Icon(c, d.icon).Size(24, 24).TextColor(fg)
					if on {
						ui.Text(c, d.label).FontSize(14).FontWeight(600).TextColor(fg).NoWrap()
					}
				})
				if item.Clicked() {
					a.phoneSetTab(i)
				}
			}
		})
	})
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
func (a *App) phoneRail(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	cur := a.phone.tab
	a.mu.Unlock()
	ui.Column(c.Key("phone-rail")).Width(m3RailW).Shrink(0).FillHeight().Gap(12).
		AlignItems(ui.Center).Justify(ui.Center).Background(mc.Surface).Role(ui.RoleTabList).Children(func() {
		for i, d := range phoneDests() {
			on := i == cur
			fg, weight := mc.OnSurfaceVariant, 500
			if on {
				fg, weight = mc.OnSecondaryContainer, 700
			}
			item := ui.Column(c.Key(fmt.Sprint("phone-rail-", i))).Width(m3RailW).Gap(4).AlignItems(ui.Center).
				Role(ui.RoleTab).Label(d.label).Checked(on)
			item.Children(func() {
				pill := ui.Box(c.Key(fmt.Sprint("phone-pill-", i))).Size(m3PillW, m3PillH).Radius(m3PillH / 2).Center().Clip()
				mobile.Ink(pill)
				if v := pill.Animate("pill", b2f(on), 180*time.Millisecond); v > 0.01 {
					pill.Background(mc.SecondaryContainer.Alpha(v))
				}
				pill.Children(func() { ui.Icon(c, d.icon).Size(24, 24).TextColor(fg) })
				ui.Text(c, d.label).FontSize(12).FontWeight(weight).TextColor(fg).NoWrap()
			})
			if item.Clicked() {
				a.phoneSetTab(i)
			}
		}
	})
}

// phoneTab is a destination's screen.
func (a *App) phoneTab(c *ui.Context, mc m3Colors, tab int, wide bool) {
	switch tab {
	case tabDevices:
		a.phoneDevices(c, mc)
	case tabSettings:
		a.phoneSettings(c, mc)
	default:
		if !wide {
			a.phoneHome(c, mc, false)
			return
		}
		ui.Row(c.Key("phone-split")).Fill().Children(func() {
			ui.Column(c.Key("phone-split-list")).Width(m3ListW).Shrink(0).FillHeight().Children(func() {
				a.phoneHome(c, mc, true)
			})
			ui.Box(c).Width(1).FillHeight().Background(mc.OutlineVariant.Alpha(0.5))
			ui.Column(c.Key("phone-split-detail")).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
				a.mu.Lock()
				id := a.selected
				a.mu.Unlock()
				a.phoneNetworkScreen(c, mc, id, false)
			})
		})
	}
}

// phoneScroll is a screen's scrolling content below its top bar, centred
// and at most a readable width on a wide screen; its end clears the
// floating navigation bar.
func (a *App) phoneScroll(c *ui.Context, key string, body func()) {
	a.mu.Lock()
	inset := a.phone.navInset
	a.mu.Unlock()
	ui.Scroll(c.Key(key)).Grow(1).FillWidth().Padding(4, m3Pad, 24+inset, m3Pad).AlignItems(ui.Center).Children(func() {
		ui.Column(c.Key(key + "-col")).FillWidth().MaxWidth(640).Gap(12).Children(body)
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

// slotNetworks are the saved networks of one engine, in the order of the
// desktop's sidebar.
func (a *App) slotNetworks(engine string) []localapi.NetworkStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []localapi.NetworkStatus
	for _, n := range a.networks {
		if (engine == engineTailscale) == isTailscale(n) {
			out = append(out, n)
		}
	}
	return out
}

// slotNetwork is the network a slot shows: the one that runs, else the one
// chosen for the slot last, else the first saved.
// Returns: the network, how many of the engine are saved, and whether any.
func (a *App) slotNetwork(engine string) (localapi.NetworkStatus, int, bool) {
	nets := a.slotNetworks(engine)
	if len(nets) == 0 {
		return localapi.NetworkStatus{}, 0, false
	}
	for _, n := range nets {
		if n.Run {
			return n, len(nets), true
		}
	}
	a.mu.Lock()
	chosen := a.prefs.PhoneSlots[engine]
	a.mu.Unlock()
	for _, n := range nets {
		if n.ID == chosen {
			return n, len(nets), true
		}
	}
	return nets[0], len(nets), true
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

// phoneHome is Networks: the VPN's state, then the EasyTier and the
// Tailscale slot, each its network or a way to add one.
func (a *App) phoneHome(c *ui.Context, mc m3Colors, wide bool) {
	m3TopBar(c, mc, appTitle, nil, func() {
		if m3IconButton(c, "phone-add", iconPlus, L.PhoneAddTitle(), mc.OnSurfaceVariant, ui.Transparent) {
			a.update(func() { a.phone.adding = true })
		}
	})
	a.phoneScroll(c, "phone-home", func() {
		a.noticesView(c)
		a.vpnCard(c, mc)
		a.phoneSlot(c, mc, engineEasyTier, wide)
		a.phoneSlot(c, mc, engineTailscale, wide)
	})
}

// vpnCard is the VPN's state at the top of Networks, tinted by it: the
// primary container while connected, the error container when a network
// needs attention.
func (a *App) vpnCard(c *ui.Context, mc m3Colors) {
	running, worst := a.vpnState()
	title, about, ic := L.PhoneVPNOff(), L.PhoneVPNOffAbout(), iconShield
	bg, fg, sub := mc.SurfaceContainer, mc.OnSurface, mc.OnSurfaceVariant
	badgeBg, badgeFg := mc.SurfaceHighest, mc.OnSurfaceVariant
	switch {
	case running == 0:
	case worst == localapi.StateStandby:
		title, about, ic = L.PhoneVPNStandby(), L.PhoneVPNStandbyAbout(running), iconShield
		bg, fg, sub = mc.SurfaceHigh, mc.OnSurface, mc.OnSurfaceVariant
		badgeBg, badgeFg = mc.SecondaryContainer, mc.OnSecondaryContainer
	case worst == localapi.StateConnected:
		title, about, ic = L.PhoneVPNOn(), L.PhoneVPNOnAbout(running), iconShieldCheck
		bg, fg, sub = mc.PrimaryContainer, mc.OnPrimaryContainer, mc.OnPrimaryContainer.Alpha(0.8)
		badgeBg, badgeFg = mc.Primary, mc.OnPrimary
	case worst == localapi.StateFailed:
		title, about, ic = L.PhoneVPNTrouble(), L.PhoneVPNTroubleAbout(), iconAlert
		bg, fg, sub = mc.ErrorContainer, mc.OnErrorContainer, mc.OnErrorContainer.Alpha(0.8)
		badgeBg, badgeFg = mc.Error, mc.ErrorContainer
	default:
		title, about = L.PhoneVPNConnecting(), L.PhoneVPNOnAbout(running)
		bg, fg, sub = mc.TertiaryContainer, mc.OnTertiaryContainer, mc.OnTertiaryContainer.Alpha(0.8)
	}
	ui.Row(c.Key("vpn-card")).FillWidth().Padding(20).Gap(m3Pad).Radius(28).Background(bg).AlignItems(ui.Center).Children(func() {
		m3Avatar(c, ic, 56, badgeFg, badgeBg)
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, title).FontSize(22).FontWeight(500).TextColor(fg)
			ui.Text(c, about).FontSize(14).TextColor(sub)
		})
		if a.hasSlotNetwork() {
			on := running > 0
			if mobile.Switch(c.Key("vpn-all"), &on).Label(L.PhoneAllNetworks()).Changed() {
				a.phoneConnectAll(on)
			}
		}
	})
}

// hasSlotNetwork reports whether a slot has a network to turn on.
func (a *App) hasSlotNetwork() bool {
	for _, e := range []string{engineEasyTier, engineTailscale} {
		if _, _, ok := a.slotNetwork(e); ok {
			return true
		}
	}
	return false
}

// phoneConnectAll turns every slot's network on concurrently, or every
// running network off (the home card's switch).
func (a *App) phoneConnectAll(on bool) {
	var targets []localapi.NetworkStatus
	for _, e := range []string{engineEasyTier, engineTailscale} {
		if on {
			if n, _, ok := a.slotNetwork(e); ok && !n.Run {
				targets = append(targets, n)
			}
			continue
		}
		for _, n := range a.slotNetworks(e) {
			if n.Run {
				targets = append(targets, n)
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	if !on {
		for _, n := range targets {
			phonehost.Unpause(n.ID)
			a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestDisconnect, Network: n.ID}, "", nil)
		}
		return
	}
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.mu.Lock()
	if a.prefs.PhoneSlots == nil {
		a.prefs.PhoneSlots = map[string]string{}
	}
	for _, n := range targets {
		phonehost.Unpause(n.ID)
		a.prefs.PhoneSlots[engineOf(n)] = n.ID
		a.busy["connect-"+n.ID] = true
	}
	_ = savePrefs(a.prefs)
	a.mu.Unlock()
	a.update(func() {})
	go func() {
		if !phonehost.Consent(a.ctx) {
			a.update(func() {
				for _, n := range targets {
					delete(a.busy, "connect-"+n.ID)
				}
				a.setToast(L.ToastVpnDenied(), true)
			})
			return
		}
		var wg sync.WaitGroup
		var errs []string
		var emu sync.Mutex
		for _, n := range targets {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				_, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConnect, Network: id})
				a.update(func() { delete(a.busy, "connect-"+id) })
				if err != nil {
					emu.Lock()
					errs = append(errs, describeError(err))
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
func phoneStateColor(mc m3Colors, s localapi.State) ui.Color {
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

// phoneSlot is one engine's card on Networks: its network's name, state
// and switch; while it runs its address, nodes and download with a
// sparkline. With none saved, a way to add one; with several saved,
// Change lists them.
func (a *App) phoneSlot(c *ui.Context, mc m3Colors, engine string, wide bool) {
	label := "EasyTier"
	if engine == engineTailscale {
		label = "Tailscale"
	}
	n, saved, ok := a.slotNetwork(engine)
	m3Section(c, mc, "slot-head-"+engine, label, func() {
		if saved > 1 && !n.Run && m3Button(c, mc, "slot-change-"+engine, L.PhoneChange(), m3Text, false) {
			a.update(func() { a.phone.chooser, a.phone.sheets.chooser = engine, true })
		}
	})
	if !ok {
		ui.Row(c.Key("slot-empty-"+engine)).FillWidth().Padding(m3Pad).Gap(m3Pad).Radius(m3CardRadius).
			Border(1, mc.OutlineVariant).BorderStyle(ui.BorderDashed).AlignItems(ui.Center).Children(func() {
			m3Avatar(c, engineIcon(engine), m3AvatarSz, mc.OnSurfaceVariant, mc.SurfaceHigh)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, L.PhoneSlotEmpty()).FontSize(16).FontWeight(500).TextColor(mc.OnSurface)
				about := L.PhoneSlotEmptyET()
				if engine == engineTailscale {
					about = L.PhoneSlotEmptyTS()
				}
				ui.Text(c, about).FontSize(14).TextColor(mc.OnSurfaceVariant)
			})
			if m3Button(c, mc, "slot-add-"+engine, L.PhoneAdd(), m3Tonal, false) {
				a.update(func() { a.phone.adding = true })
			}
		})
		return
	}
	a.mu.Lock()
	busy := a.busy["connect-"+n.ID]
	stale := a.stale()
	pts := slices.Clone(a.traffic[n.ID])
	selected := wide && a.selected == n.ID
	a.mu.Unlock()
	k := tok(c)
	col := phoneStateColor(mc, n.State)
	running := n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby
	box := m3Card(c, mc, "slot-"+engine).Label(n.Name)
	if selected {
		box.Background(mc.SecondaryContainer.Alpha(0.6)).Border(1.5, mc.Primary)
	}
	mobile.Ink(box)
	box.Children(func() {
		ui.Row(c).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Children(func() {
			if running {
				m3Avatar(c, engineIcon(engine), m3AvatarSz, mc.OnPrimaryContainer, mc.PrimaryContainer)
			} else {
				m3Avatar(c, engineIcon(engine), m3AvatarSz, mc.OnSurfaceVariant, mc.SurfaceHigh)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, n.Name).FontSize(16).FontWeight(500).TextColor(mc.OnSurface).SingleLine().Ellipsis("…")
				m3Chip(c, mc, stateLabel(n), col)
			})
			if n.State == localapi.StateStandby {
				if m3Button(c, mc, "slot-wake-"+engine, L.PhoneActionWake(), m3Tonal, busy || stale) {
					a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestWake, Network: n.ID}, "", func(*localapi.Response) { phonehost.Retry() })
				}
			}
			on := n.Run
			if mobile.Switch(c.Key("slot-sw-"+engine), &on).Label(L.ActionConnect()).Disabled(busy || stale).Changed() {
				a.phoneConnect(n, on)
			}
		})
		if n.State == localapi.StateStandby {
			ui.Text(c, L.PhoneStandbySub()).FontSize(13).TextColor(mc.OnSurfaceVariant)
			return
		}
		if !running {
			if sub := networkSub(n); sub != "" {
				ui.Text(c, sub).FontSize(14).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
			}
			return
		}
		m3Tile(c, mc).FillWidth().Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(12).Children(func() {
				slotFact(c, mc, L.TileVirtualIP(), orDash(shortIP(n.VirtualIPv4)), 1.6)
				slotFact(c, mc, L.TilePeers(), fmt.Sprint(n.PeerCount), 1)
			})
			ui.Row(c.Key("slot-traffic-" + engine)).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c.Key("slot-spark-" + engine)).Grow(1).MinWidth(0).Height(m3SparkH).Children(func() {
					sparkline(c, pts, k.download)
				})
				ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Label(L.TrafficDownload()).Children(func() {
					ui.Icon(c, iconDownload).Size(14, 14).TextColor(k.download)
					ui.Text(c, formatRate(n.RxRate)).FontSize(14).FontWeight(600).TextColor(mc.OnSurface).FontFeatures("tnum").SingleLine()
				})
			})
		})
	})
	if box.Clicked() {
		a.update(func() {
			a.selected = n.ID
			if !wide {
				a.phone.open = n.ID
			}
		})
		a.selectNetwork(n.ID)
	}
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
func slotFact(c *ui.Context, mc m3Colors, label, value string, weight float32) {
	ui.Column(c).Grow(weight).Basis(0).MinWidth(0).Gap(2).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
		ui.Text(c, value).FontSize(15).FontWeight(600).TextColor(mc.OnSurface).FontFeatures("tnum").SingleLine().Ellipsis("…")
	})
}

// sparkline draws the last minute of a network's download rate as a line
// over a soft area.
func sparkline(c *ui.Context, pts []localapi.TrafficPoint, col ui.Color) {
	if len(pts) > 60 {
		pts = pts[len(pts)-60:]
	}
	ui.Box(c.Key("spark")).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
		if len(pts) < 2 {
			return
		}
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
		p.FillPath(area, col.Alpha(0.14))
		p.StrokePath(line, 2, col)
	})
}

// phoneConnect connects or disconnects a slot's network. Connecting one
// while another of its engine runs disconnects that one first: a phone
// runs one network of each engine.
// Side effects: remembers the network as its slot's choice (Prefs).
func (a *App) phoneConnect(n localapi.NetworkStatus, on bool) {
	phonehost.Unpause(n.ID) // the user decides again
	req := localapi.RequestDisconnect
	if on {
		req = localapi.RequestConnect
		a.mu.Lock()
		if a.prefs.PhoneSlots == nil {
			a.prefs.PhoneSlots = map[string]string{}
		}
		a.prefs.PhoneSlots[engineOf(n)] = n.ID
		_ = savePrefs(a.prefs)
		a.mu.Unlock()
	}
	if !on {
		a.do("connect-"+n.ID, localapi.Request{Type: req, Network: n.ID}, "", nil)
		return
	}
	// Android asks the user to allow the VPN the first time (and after
	// another app's VPN took over).
	go func() {
		if !phonehost.Consent(a.ctx) {
			a.showToast(L.ToastVpnDenied(), true)
			return
		}
		a.do("connect-"+n.ID, localapi.Request{Type: req, Network: n.ID}, "", func(*localapi.Response) { phonehost.Retry() })
	}()
}

// phoneNetworkScreen is a network's screen with its top bar: full screen
// with Back on a narrow screen, the detail pane on a wide one.
func (a *App) phoneNetworkScreen(c *ui.Context, mc m3Colors, id string, back bool) {
	n, ok := a.networkByIDLocked(id)
	var leading func()
	if back {
		leading = func() {
			if m3IconButton(c, "phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, ui.Transparent) {
				a.update(func() { a.phone.open = "" })
			}
		}
	}
	if !ok {
		m3TopBar(c, mc, "", leading, nil)
		centered(c, "phone-none", iconNetwork, L.NetworkNoneSelected(), "", nil)
		return
	}
	m3TopBar(c, mc, n.Name, leading, func() {
		if m3IconButton(c, "phone-edit", iconPencil, L.EditConfiguration(), mc.OnSurfaceVariant, ui.Transparent) {
			a.openEditor(n.ID)
		}
	})
	a.phoneNetwork(c, mc, n)
}

// phoneNetwork is a network's content: its state with the switch, what
// needs the user, traffic, four facts, its actions and its nodes.
func (a *App) phoneNetwork(c *ui.Context, mc m3Colors, n localapi.NetworkStatus) {
	k := tok(c)
	a.mu.Lock()
	busy := a.busy["connect-"+n.ID]
	stale := a.stale()
	d := a.details[n.ID]
	pts := slices.Clone(a.traffic[n.ID])
	a.mu.Unlock()
	engine := engineOf(n)
	running := n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby
	a.phoneScroll(c, "phone-net", func() {
		m3Card(c, mc, "net-head").Children(func() {
			ui.Row(c).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Children(func() {
				if running {
					m3Avatar(c, engineIcon(engine), 52, mc.OnPrimaryContainer, mc.PrimaryContainer)
				} else {
					m3Avatar(c, engineIcon(engine), 52, mc.OnSurfaceVariant, mc.SurfaceHigh)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					m3Chip(c, mc, stateLabel(n), phoneStateColor(mc, n.State))
					switch {
					case n.State == localapi.StateStandby:
						ui.Text(c, L.PhoneStandbySub()).FontSize(13).TextColor(mc.OnSurfaceVariant)
					case networkSub(n) != "":
						ui.Text(c, networkSub(n)).FontSize(14).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
					}
				})
				on := n.Run
				if mobile.Switch(c.Key("net-sw"), &on).Label(L.ActionConnect()).Disabled(busy || stale).Changed() {
					a.phoneConnect(n, on)
				}
			})
		})
		if stale {
			centered(c, "phone-nodata", iconUnplug, L.NoDataTitle(), L.NoDataBody(), nil)
			return
		}
		a.networkNotes(c, n)
		if running {
			m3Card(c, mc, "net-traffic").Children(func() {
				ui.Row(c).Gap(24).AlignItems(ui.End).Children(func() {
					trafficItem(c, L.TrafficDownload(), n.RxRate, k.download, stale)
					trafficItem(c, L.TrafficUpload(), n.TxRate, k.upload, stale)
				})
				a.trafficChart(c, pts)
			})
			ui.Column(c.Key("net-tiles")).FillWidth().Gap(8).Children(func() {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					phoneTile(c, mc, iconPin, L.TileVirtualIP(), orDash(shortIP(n.VirtualIPv4)))
					phoneTile(c, mc, iconDevice, L.TilePeers(), fmt.Sprint(n.PeerCount))
				})
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if isTailscale(n) {
						tailnet := ""
						if n.Tailscale != nil {
							tailnet = n.Tailscale.Tailnet
						}
						phoneTile(c, mc, iconTailnet, L.TileTailnet(), orDash(tailnet))
					} else {
						phoneTile(c, mc, iconRoute, L.TileNatType(), natLabel(n.NATType))
					}
					phoneTile(c, mc, iconClock, L.TileUptime(), formatUptime(n.StartedAt))
				})
			})
		}
		rows := []func(){func() {
			if m3ListRow(c, mc, "net-edit", iconPencil, L.EditConfiguration(), "", true) {
				a.openEditor(n.ID)
			}
		}}
		if n.State == localapi.StateStandby {
			rows = append(rows, func() {
				if m3ListRow(c, mc, "net-wake", iconPower, L.PhoneActionWake(), L.PhoneStandbySub(), true) && !busy {
					a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestWake, Network: n.ID}, "", func(*localapi.Response) { phonehost.Retry() })
				}
			})
		} else if running && runtime.GOOS == "android" {
			rows = append(rows, func() {
				if m3ListRow(c, mc, "net-sleep", iconClock, L.PhoneActionSleep(), L.PhoneStandbySub(), true) && !busy {
					a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestSleep, Network: n.ID}, "", func(*localapi.Response) { phonehost.Retry() })
				}
			})
		}
		if n.Run {
			rows = append(rows, func() {
				if m3ListRow(c, mc, "net-exit", iconExit, L.SettingsExit(), L.PhoneExitAbout(), true) {
					a.update(func() { a.phone.page = phonePageExit })
				}
			})
		}
		m3ListCard(c, mc, "net-actions", rows...)
		if !isTailscale(n) && !n.Mini {
			a.phoneRelayRow(c, mc, n)
		}
		if runtime.GOOS == "android" {
			a.phoneWiFiOnlyRow(c, mc, n)
		}
		if running {
			m3Section(c, mc, "net-peers-head", L.TabPeers(), nil)
			a.peerList(c, n, d)
		}
	})
}

// phoneTile is one fact of a network: an icon, its label and its value.
func phoneTile(c *ui.Context, mc m3Colors, icon *ui.SVG, label, value string) {
	m3Tile(c, mc).Grow(1).Basis(0).MinWidth(0).Padding(14, m3Pad).Gap(8).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(16, 16).TextColor(mc.Primary)
			ui.Text(c, label).FontSize(12).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
		})
		ui.Text(c, value).FontSize(16).FontWeight(600).TextColor(mc.OnSurface).FontFeatures("tnum").SingleLine().Ellipsis("…")
	})
}

// phoneDevices is Devices: the nodes of every running network, network by
// network.
func (a *App) phoneDevices(c *ui.Context, mc m3Colors) {
	m3TopBar(c, mc, L.PhoneNavDevices(), nil, nil)
	var nets []localapi.NetworkStatus
	for _, e := range []string{engineEasyTier, engineTailscale} {
		if n, _, ok := a.slotNetwork(e); ok && n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby {
			nets = append(nets, n)
		}
	}
	if len(nets) == 0 {
		centered(c, "phone-devices-none", iconLaptop, L.PhoneDevicesNone(), L.PhoneDevicesNoneAbout(), nil)
		return
	}
	a.phoneScroll(c, "phone-devices", func() {
		for _, n := range nets {
			a.mu.Lock()
			d := a.details[n.ID]
			a.mu.Unlock()
			m3Section(c, mc, "devices-head-"+n.ID, n.Name, nil)
			a.peerList(c, n, d)
		}
	})
}

// phoneSettings is Settings: the VPN, the networks' DNS and exit node, the
// app's look and language, and About, each a row opening its page or a
// sheet of choices.
func (a *App) phoneSettings(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	lang, theme, notify := a.prefs.Language, a.prefs.Theme, a.prefs.Notify
	place, right := a.prefs.PhoneNav, a.prefs.PhoneRailRight
	a.mu.Unlock()
	open := func(page string) { a.update(func() { a.phone.page = page }) }
	sheet := func(s *bool) { a.update(func() { *s = true }) }
	m3TopBar(c, mc, L.PageSettings(), nil, nil)
	a.phoneScroll(c, "phone-settings", func() {
		m3Section(c, mc, "set-vpn", L.PhoneSectionVPN(), nil)
		m3ListCard(c, mc, "set-vpn-card", a.phoneVPNRows(c, mc)...)
		m3Section(c, mc, "set-nets", L.PhoneSectionNetworks(), nil)
		m3ListCard(c, mc, "set-nets-card",
			func() {
				if m3ListRow(c, mc, "set-dns", iconGlobe, L.SettingsDNS(), L.PhoneDNSAbout(), true) {
					open(phonePageDNS)
				}
			},
			func() {
				if m3ListRow(c, mc, "set-exit", iconExit, L.SettingsExit(), L.PhoneExitAbout(), true) {
					open(phonePageExit)
				}
			},
		)
		m3Section(c, mc, "set-app", L.PhoneSectionApp(), nil)
		appRows := []func(){
			func() {
				if m3SwitchRow(c, mc, "set-notify", iconBell, L.NotifyConnections(), L.NotifyConnectionsAbout(), &notify) {
					a.update(func() {
						a.prefs.Notify = notify
						_ = savePrefs(a.prefs)
					})
				}
			},
			func() {
				if m3ListRow(c, mc, "set-theme", iconSunMoon, L.SettingsTheme(), themeName(theme), true) {
					sheet(&a.phone.sheets.theme)
				}
			},
			func() {
				if m3ListRow(c, mc, "set-nav", iconSidebar, L.PhoneNavPlacement(), navName(place), true) {
					sheet(&a.phone.sheets.nav)
				}
			},
		}
		if place != navBottom {
			appRows = append(appRows, func() {
				if m3ListRow(c, mc, "set-rail", iconSplit, L.PhoneRailSide(), railName(right), true) {
					sheet(&a.phone.sheets.rail)
				}
			})
		}
		appRows = append(appRows,
			func() {
				if m3ListRow(c, mc, "set-lang", iconLanguage, L.SettingsLanguage(), languageName(lang), true) {
					sheet(&a.phone.sheets.lang)
				}
			},
			func() {
				if m3ListRow(c, mc, "set-about", iconInfo, L.PhoneAbout(), appTitle+" "+version.Version, true) {
					open(phonePageAbout)
				}
			},
		)
		m3ListCard(c, mc, "set-app-card", appRows...)
		ui.Text(c, L.PhoneNotOnPhone()).FontSize(12).TextColor(mc.OnSurfaceVariant).Margin(4, 4, 0, 4)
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
func (a *App) phoneAdd(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	d := a.createDlg
	busy := a.busy["create"]
	a.mu.Unlock()
	m3TopBar(c, mc, L.PhoneAddTitle(), func() {
		if m3IconButton(c, "phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, ui.Transparent) {
			a.update(func() { a.phone.adding = false })
		}
	}, nil)
	a.phoneScroll(c, "phone-add", func() {
		m3Section(c, mc, "add-et", "EasyTier", nil)
		m3ListCard(c, mc, "add-et-card",
			func() {
				if m3ListRow(c, mc, "add-et-form", iconNetwork, L.PhoneAddETForm(), L.PhoneAddETFormAbout(), true) {
					a.openPhoneCreate(phonePageJoin)
				}
			},
			func() {
				if m3ListRow(c, mc, "add-et-import", iconFile, L.PhoneAddETImport(), L.PhoneAddETImportAbout(), true) {
					a.openPhoneCreate(phonePageImport)
				}
			},
		)
		m3Section(c, mc, "add-ts", "Tailscale", nil)
		m3ListCard(c, mc, "add-ts-card",
			func() {
				if m3ListRow(c, mc, "add-ts-signin", iconTailnet, L.PhoneAddTSSignIn(), L.PhoneAddTSSignInAbout(), true) && !busy {
					a.phoneAddTailscale()
				}
			},
		)
		if d != nil && d.engine == 1 {
			if busy {
				progress := d.progress
				if progress == "" {
					progress = L.PhoneTSAdding()
				}
				ui.Row(c.Key("add-ts-progress")).Gap(8).AlignItems(ui.Center).Margin(0, 4, 0, 4).Children(func() {
					ui.Spinner(c)
					ui.Text(c, progress).FontSize(14).TextColor(mc.OnSurfaceVariant)
				})
			}
			if d.err != "" {
				ui.Text(c, d.err).FontSize(14).TextColor(mc.Error).Margin(0, 4, 0, 4)
			}
		}
		ui.Text(c, L.PhoneOneEach()).FontSize(12).TextColor(mc.OnSurfaceVariant).Margin(4, 4, 0, 4)
	})
}

// phoneEdit is the editor full screen: Back, the network's name, the form
// or the raw document, and Save and Save and apply at the bottom.
func (a *App) phoneEdit(c *ui.Context, mc m3Colors) {
	t := c.Theme()
	a.mu.Lock()
	e := a.editor
	busy := a.busy["save-"+e.id]
	n, _ := a.networkByID(e.id)
	a.mu.Unlock()
	m3TopBar(c, mc, L.EditConfiguration(), func() {
		if m3IconButton(c, "phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, ui.Transparent) {
			a.update(func() { a.page, a.editor = pageNetwork, nil })
		}
	}, nil)
	ui.Column(c.Key("phone-edit")).Grow(1).Basis(0).FillWidth().MinHeight(0).Padding(0, m3Pad, 0, m3Pad).Gap(12).Children(func() {
		ui.Text(c, n.Name).FontSize(14).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
		if e.err != "" {
			ui.Text(c, e.err).FontSize(14).TextColor(mc.Error)
		}
		if !e.loaded {
			ui.Column(c).Grow(1).FillWidth().Center().Children(func() { ui.Spinner(c) })
			return
		}
		tab := e.tab
		if m3Segmented(c, mc, "edit-tab", &tab, L.EditTabForm(), L.EditTabToml()) {
			a.mu.Lock()
			e.switchTab(tab)
			a.mu.Unlock()
		}
		if e.tab == 1 {
			ui.Text(c, L.EditTomlHint()).FontSize(12).TextColor(mc.OnSurfaceVariant)
			editor.View(c, &e.raw).Grow(1).FillWidth().MinHeight(0).Border(1, t.Border).Radius(m3TileRadius)
			return
		}
		ui.Scroll(c.Key("phone-edit-form")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			if e.tailscale {
				a.tsFormView(c, e)
				return
			}
			a.formView(c, e)
		})
	})
	ui.Row(c.Key("phone-edit-actions")).FillWidth().Shrink(0).Padding(12, m3Pad, 16, m3Pad).Gap(8).
		Justify(ui.End).Background(mc.SurfaceContainer).Children(func() {
		if m3Button(c, mc, "edit-save", L.ActionSave(), m3Tonal, busy || !e.loaded) {
			a.saveEditor(false)
		}
		if m3Button(c, mc, "edit-apply", L.ActionSaveApply(), m3Filled, busy || !e.loaded) {
			a.saveEditor(true)
		}
	})
}

// phoneOverlays are what goes over a phone's screens: the sheets, the
// DNS page's dialog and the toast.
func (a *App) phoneOverlays(c *ui.Context, mc m3Colors) {
	a.phoneSheetsView(c, mc)
	a.dnsDialogView(c)
	a.toastView(c)
}

// phoneSheetsView draws the sheets: a slot's saved networks, where the
// navigation sits and on which side a rail does, the appearance, the
// language, and the VPN's trusted Wi-Fi and apps (Android).
// Side effects: a choice is saved in Prefs (and applied).
func (a *App) phoneSheetsView(c *ui.Context, mc m3Colors) {
	s := &a.phone.sheets // the UI thread's alone (phoneSheets)
	a.mu.Lock()
	engine := a.phone.chooser
	a.mu.Unlock()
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
	var chooseActs, navActs, railActs, themeActs, langActs []mobile.Action
	if engine != "" {
		for _, n := range a.slotNetworks(engine) {
			id := n.ID
			chooseActs = append(chooseActs, mobile.Action{Label: n.Name, OnTap: choose(func(p *Prefs) {
				if p.PhoneSlots == nil {
					p.PhoneSlots = map[string]string{}
				}
				p.PhoneSlots[engine] = id
			})})
		}
	}
	mobile.ActionSheet(c, &s.chooser, mobile.ActionSheetOptions{Title: L.PhoneChooseNetwork(), Cancel: cancel}, chooseActs...)
	for _, v := range []string{navBottom, navSideOnWide, navSide} {
		navActs = append(navActs, mobile.Action{Label: navName(v), OnTap: choose(func(p *Prefs) { p.PhoneNav = v })})
	}
	for _, v := range []bool{false, true} {
		railActs = append(railActs, mobile.Action{Label: railName(v), OnTap: choose(func(p *Prefs) { p.PhoneRailRight = v })})
	}
	for _, v := range []string{"system", "light", "dark"} {
		themeActs = append(themeActs, mobile.Action{Label: themeName(v), OnTap: func() { a.setTheme(v) }})
	}
	langActs = append(langActs, mobile.Action{Label: L.LanguageSystem(), OnTap: func() { a.setLanguage("") }})
	for _, l := range mygo.App.Languages() {
		langActs = append(langActs, mobile.Action{Label: i18n.Autonym(l), OnTap: func() { a.setLanguage(l) }})
	}
	mobile.ActionSheet(c, &s.nav, mobile.ActionSheetOptions{Title: L.PhoneNavPlacement(), Cancel: cancel}, navActs...)
	mobile.ActionSheet(c, &s.rail, mobile.ActionSheetOptions{Title: L.PhoneRailSide(), Cancel: cancel}, railActs...)
	mobile.ActionSheet(c, &s.theme, mobile.ActionSheetOptions{Title: L.SettingsTheme(), Cancel: cancel}, themeActs...)
	mobile.ActionSheet(c, &s.lang, mobile.ActionSheetOptions{Title: L.SettingsLanguage(), Cancel: cancel}, langActs...)
	a.phoneVPNSheets(c, mc)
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
