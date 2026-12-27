package gui

import (
	_ "embed"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
	"github.com/YuanZhe-99/MyGo-UI/forms"
)

// appName is the product's name, a brand that is not translated.
const appName = "EasyTier MyGo"

//go:embed assets/icon.png
var appIconPNG []byte

// appIcon is the app's icon for the welcome page (nil if undecodable).
var appIcon, _ = ui.DecodeBitmap(appIconPNG)

// coresState is the core manager's view state.
type coresState struct {
	loaded   bool
	cores    []localapi.CoreInfo
	releases []localapi.ReleaseInfo
	checked  bool
	// mini and miniChecked are EasyTier mini's releases, checked apart.
	mini        []localapi.ReleaseInfo
	miniChecked bool
}

// settingsPage is a page of the Settings sheet.
type settingsPage int

const (
	setGeneral settingsPage = iota
	setRunMode
	setCore
	setCerts
	setDNS
	setAbout
	setTailscale
	setExit
	setAssistant
	setComputers
)

// settingsItem is a page in the sheet's sections.
type settingsItem struct {
	page  settingsPage
	icon  *ui.SVG
	label string
}

// settingsGroup is a group of the sheet's sections.
type settingsGroup struct {
	title string
	items []settingsItem
}

// settingsGroups are the sheet's sections (doc/en-us/gui.md, "Settings"):
// the app's preferences, this computer, and the app itself.
func settingsGroups() []settingsGroup {
	return []settingsGroup{
		{L.SettingsGroupPreferences(), []settingsItem{{setGeneral, iconSliders, L.SettingsGeneral()}}},
		{L.SettingsGroupComputer(), []settingsItem{
			{setRunMode, iconShield, L.SettingsRunMode()},
			{setCore, iconCPU, L.SettingsCores()},
			{setTailscale, iconTailnet, L.SettingsTailscale()},
			{setExit, iconExit, L.SettingsExit()},
			{setAssistant, iconBlocks, L.SettingsAssistant()},
			{setComputers, iconMonitor, L.SettingsComputers()},
			{setCerts, iconLock, L.SettingsCerts()},
			{setDNS, iconGlobe, L.SettingsDNS()},
		}},
		{appName, []settingsItem{{setAbout, iconInfo, L.SettingsAboutTitle()}}},
	}
}

// pageName is a Settings page's name in its sections.
func pageName(p settingsPage) string {
	for _, g := range settingsGroups() {
		for _, it := range g.items {
			if it.page == p {
				return it.label
			}
		}
	}
	return ""
}

// openSettings opens the Settings sheet at a page.
func (a *App) openSettings(p settingsPage) {
	a.update(func() {
		a.settingsOpen, a.settingsAt, a.settingsFocus = true, p, settingsFocus{}
	})
}

// settingsSheet is Settings (doc/en-us/gui.md, "Settings"): the top layer,
// a sheet over the whole window, sidebar included, over the window dimmed;
// its sections on the left under a search field, the page chosen beside
// them. Escape, a click outside or × closes it. The window's buttons stay
// where the pane's header holds them, over the dimming.
func (a *App) settingsSheet() {
	c := ui.Current()
	sig := a.sig
	closeSettings := func() {
		a.mu.Lock()
		wasOpen := a.settingsOpen
		a.settingsOpen, a.settingsFocus, a.modeErr = false, settingsFocus{}, ""
		a.mu.Unlock()
		if wasOpen {
			a.update(func() {})
		}
	}

	var cancelFocus func()
	cancelFocusFn := func() {
		if cancelFocus != nil {
			cancelFocus()
			cancelFocus = nil
		}
	}
	ui.OnCleanup(cancelFocusFn)
	ui.Watch(sig.settingsFocus.Get, func(f, _ settingsFocus) {
		cancelFocusFn()
		if f.title == "" {
			return
		}
		rem := time.Until(f.until)
		if rem <= 0 {
			c.Post(func() {
				a.update(func() {
					if a.settingsFocus.title == f.title && a.settingsFocus.until.Equal(f.until) {
						a.settingsFocus = settingsFocus{}
					}
				})
			})
			return
		}
		cancelFocus = c.After(rem, func() {
			a.update(func() {
				if a.settingsFocus.title == f.title && a.settingsFocus.until.Equal(f.until) {
					a.settingsFocus = settingsFocus{}
				}
			})
		})
	})

	dialogOverlay(sig.settingsOpen, closeSettings, func(back, panel ui.Element) {
		back.Style(mygostyle.Background(sheetScrim), mygostyle.Padding(sheetTop, sheetX, sheetBottom, sheetX))
		panel.Style(mygostyle.Radius(paneRadius), mygostyle.Background(mygostyle.Palette.Background), mygostyle.Shadow(mygostyle.BoxShadow{Y: 10, Blur: 30, Color: sheetShadow}), mygostyle.Overflow(mygostyle.Clip))
		ui.Column().Key("sheet").Style(
			mygostyle.Width(func() float32 { return max(c.Size().Get().Width-2*sheetX, 560) }),
			mygostyle.Height(func() float32 { return max(c.Size().Get().Height-sheetTop-sheetBottom, 400) }),
		).Children(func() {
			ui.Row().Key("sheet-head").Style(mygostyle.Height(sheetHeaderH), mygostyle.NoShrink(true), mygostyle.Padding(0, 12, 0, 20), mygostyle.Align(mygostyle.Center)).Children(func() {
				ui.Text(L.PageSettings()).Style(mygostyle.FontSize(sizeHeading), mygostyle.FontWeight(mygostyle.Bold), mygostyle.Grow(1))
				iconButton("sheet-close", iconClose, L.ActionClose(), nil, closeSettings)
			})
			ui.Divider()
			ui.Row().Key("sheet-body").Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Align(mygostyle.Stretch)).Children(func() {
				ui.ScrollView().Key("sheet-nav").Style(mygostyle.Width(settingsNavW), mygostyle.NoShrink(true), mygostyle.Padding(14, 12), mygostyle.Gap(2)).Children(func() {
					a.settingsNav()
				})
				ui.Box().Style(mygostyle.Width(1), mygostyle.NoShrink(true), mygostyle.Background(mygostyle.Palette.Border))
				ui.Column().Key("sheet-page").Style(mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
					ui.DynamicOn(sig.settingsAt.Get, a.settingsPageView)
				})
			})
		})
	})
	a.scrimWindowButtons("sheet-win", sig.settingsOpen)
}

// settingsPageView draws one page of the sheet.
func (a *App) settingsPageView(pg settingsPage) {
	switch pg {
	case setRunMode:
		a.runModePage()
	case setCore:
		a.corePage()
	case setCerts:
		a.certsPage()
	case setDNS:
		a.dnsPage()
	case setTailscale:
		a.tailscalePage()
	case setExit:
		a.exitPage()
	case setAssistant:
		a.assistantPage()
	case setComputers:
		a.computersPage()
	case setAbout:
		a.aboutPage()
	default:
		a.generalPage()
	}
}

// settingsNav is the sheet's navigation: the search field, then the
// sections, or while it holds words the settings they find, each with its
// page.
func (a *App) settingsNav() {
	sig := a.sig
	ui.Row().Key("sheet-search").Style(mygostyle.Height(searchH), mygostyle.NoShrink(true), mygostyle.Gap(8), mygostyle.Padding(0, 10), mygostyle.Radius(9), mygostyle.BorderWidth(1), mygostyle.BorderColor(mygostyle.Palette.Border), mygostyle.Align(mygostyle.Center), mygostyle.Margin(0, 0, 6, 0)).Children(func() {
		ui.Icon(iconSearch).Style(mygostyle.Width(14), mygostyle.Height(14), mygostyle.TextColor(mygostyle.Palette.TextMuted))
		ui.TextInputBase(sig.settingsQuery).Placeholder(L.SettingsSearch()).OnChange(func() {
			a.mu.Lock()
			a.settingsQuery = sig.settingsQuery.Peek()
			a.mu.Unlock()
		}).Key("sheet-search-in").Style(mygostyle.Grow(1)).Label(L.SettingsSearch())
	})
	ui.Dynamic(func() {
		q := sig.settingsQuery.Get()
		if strings.TrimSpace(q) != "" {
			hits := searchSettings(settingsHits(), q)
			if len(hits) == 0 {
				ui.Text(L.SettingsSearchNone()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted), mygostyle.Padding(10))
			}
			for i, h := range hits {
				h := h
				row := ui.ButtonBase().Key("sheet-hit-"+strconv.Itoa(i)).Style(
					mygostyle.Width(mygostyle.Fill), mygostyle.Radius(8), mygostyle.Padding(6, 10),
					mygostyle.Hover(mygostyle.Background(mygostyle.Palette.SurfaceHover)),
				).Label(h.title).OnClick(func() {
					foc := settingsFocus{title: h.title, until: time.Now().Add(focusTime)}
					a.mu.Lock()
					a.settingsAt, a.settingsFocus = h.page, foc
					a.mu.Unlock()
					sig.settingsAt.Set(h.page)
					sig.settingsFocus.Set(foc)
				})
				row.Children(func() {
					ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Gap(2)).Children(func() {
						ui.Text(h.title)
						ui.Text(pageName(h.page)).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted), mygostyle.SingleLine(true))
					})
				})
			}
			return
		}
		for gi, g := range settingsGroups() {
			ui.Text(g.title).Style(mygostyle.FontSize(sizeSmall), mygostyle.FontWeight(mygostyle.Bold), mygostyle.TextColor(mygostyle.Palette.TextMuted), mygostyle.Padding(12, 10, 4, 10))
			for _, it := range g.items {
				it := it
				activeFn := func() bool { return sig.settingsAt.Get() == it.page }
				row := ui.ButtonBase().Key("sheet-nav-"+strconv.Itoa(gi)+"-"+strconv.Itoa(int(it.page))).Group().Style(
					mygostyle.Height(navRowH), mygostyle.Width(mygostyle.Fill), mygostyle.Radius(8), mygostyle.Padding(0, 10),
					mygostyle.Hover(mygostyle.Background(mygostyle.Palette.SurfaceHover.Alpha(0.6))),
					mygostyle.When(activeFn, mygostyle.Background(mygostyle.Palette.SurfaceHover)),
				).Label(it.label).OnClick(func() {
					a.mu.Lock()
					a.settingsAt, a.settingsFocus = it.page, settingsFocus{}
					a.mu.Unlock()
					sig.settingsAt.Set(it.page)
					sig.settingsFocus.Set(settingsFocus{})
				})
				row.Children(func() {
					ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Gap(10), mygostyle.Align(mygostyle.Center)).Children(func() {
						ui.Icon(it.icon).Style(
							mygostyle.Width(navIconSize), mygostyle.Height(navIconSize),
							mygostyle.TextColor(mygostyle.Palette.TextMuted),
							mygostyle.When(activeFn, mygostyle.TextColor(mygostyle.Palette.Text)),
						)
						ui.Text(it.label).Style(
							mygostyle.TextColor(mygostyle.Palette.TextMuted),
							mygostyle.SingleLine(true),
							mygostyle.When(activeFn, mygostyle.TextColor(mygostyle.Palette.Text)),
							mygostyle.FontWeight(func() mygostyle.Weight {
								if activeFn() {
									return mygostyle.Bold
								}
								return mygostyle.Regular
							}),
						)
					})
				})
			}
		}
	})
}

// settingsFocus is the setting a search hit leads to: its title, until
// when its row stays tinted, and whether its page has scrolled it into
// view yet.
type settingsFocus struct {
	title string
	until time.Time
}

// focusTime is how long a setting found by search stays tinted.
const focusTime = 2 * time.Second

// settingsRows is a page's rows, tinting what a search leads to.
func (a *App) settingsRows() *rows {
	target := a.sig.settingsFocus
	return &rows{Focus: func(el ui.Element, title string, tint bool) {
		forms.BindFocus(el, target, func(f settingsFocus) bool { return f.title == title && time.Now().Before(f.until) }, tint)
	}}
}

// settingsHit is a setting search finds: the page it is on, its title (a
// row's or a section's), and more words that find it.
type settingsHit struct {
	page  settingsPage
	title string
	words string
}

// settingsHits are the settings search finds, each a row or section title
// of its page (TestSettingsHitsShow).
func settingsHits() []settingsHit {
	join := func(words ...string) string { return strings.Join(words, " ") }
	hits := []settingsHit{
		{setGeneral, L.SettingsLanguage(), L.SettingsLanguageAbout()},
		{setGeneral, L.SettingsTheme(), join(L.SettingsThemeAbout(), L.ThemeSystem(), L.ThemeLight(), L.ThemeDark())},
		{setGeneral, L.SettingsNavLayout(), join(L.SettingsNavLayoutAbout(), L.NavSidebar(), L.NavTopTabs())},
		{setGeneral, L.SettingsPathBadge(), join(L.SettingsPathBadgeAbout(), L.PathBadgeInline(), L.PathBadgeStacked(), L.PathBadgePreview(), "latency badge path chip")},
		{setGeneral, L.SettingsPeerVersion(), join(L.SettingsPeerVersionAbout(), L.PeerShowVersion(), "EasyTier version peer node")},
		{setGeneral, trayIconTitle(), join(L.SettingsTrayIconAbout(), L.TrayIconColor(), L.TrayIconMonochrome(), L.TrayIconWhite(), L.TrayIconCustom(), L.SettingsTrayIconFile(), L.SettingsTrayIconTemplate(), "status bar menu bar tray icon")},
		{setGeneral, L.SettingsLaunchAtLogin(), L.SettingsLaunchAtLoginHint()},
		{setGeneral, L.SettingsStartHidden(), L.SettingsStartHiddenAbout()},
		{setGeneral, L.SettingsCloseButton(), join(L.SettingsCloseAbout(), L.CloseHide(), L.CloseQuit())},
		{setGeneral, L.NotifyConnections(), join(L.SettingsNotifications(), L.NotifyConnectionsAbout())},
		{setRunMode, L.ModeUserTitle(), L.ModeUserBody()},
		{setRunMode, L.ModeFollowTitle(), L.ModeFollowBody()},
		{setRunMode, L.ModeBackgroundTitle(), L.ModeBackgroundBody()},
		{setRunMode, L.NetworkModeLabel(), join(L.SectionNetworkMode(), L.NetworkModeAbout(), L.NetworkModeIndependent(), L.NetworkModeFusion(), L.FusionPrioritySection(), L.FusionProxyLabel(), L.FusionAdapterTitle(), L.FusionSing(), L.FusionStack(), L.FusionAddress())},
		{setRunMode, L.TourRewatchTitle(), join(L.TourRewatchAbout(), L.TourRewatch())},
		{setRunMode, L.SectionHelper(), join(L.ActionUpdateHelper(), L.ActionUninstallHelper())},
		{setCore, L.SectionInstalled(), join(L.SettingsCores(), L.CoreBundled(), L.ActionUseCore())},
		{setCore, L.SettingsCheckUpdates(), L.SettingsCheckUpdatesHint()},
		{setCore, L.AutoInstallCore(), join(L.AutoInstallCoreAbout(), L.UpdateChannel(), L.ChannelPre(), "EasyTier")},
		{setCore, L.CoresAvailable(), join(L.ActionCheckReleases(), L.CoresShowPre())},
		{setCore, L.CoreMini(), join(L.CoresMiniTitle(), L.CoresMiniAbout())},
		{setTailscale, L.SectionTSAccounts(), join(L.SettingsTailscaleAbout(), L.ActionSignIn(), L.ActionSignOut(), L.ActionAddTailscale(), "Tailscale tailnet")},
		{setTailscale, L.SectionTSVersions(), join(L.TSVersionsAbout(), L.ActionCheckReleases(), "Tailscale")},
		{setTailscale, L.SettingsCheckTSUpdates(), L.SettingsCheckTSUpdatesHint()},
		{setTailscale, L.UpdateChannel(), join(L.AutoInstallCore(), L.AutoInstallTSAbout(), L.ChannelPre(), "Tailscale")},
		{setExit, L.SectionExitChoice(), join(L.SettingsExitAbout(), L.ExitNone(), L.ExitAllowLAN(), "exit node VPN")},
		{setAssistant, L.NodeIDLabel(), join(L.NodeIDAbout(), L.SectionThisDevice(), "node id nodeid 4x4")},
		{setAssistant, L.AssistantEnableTitle(), join(L.SettingsAssistant(), L.SettingsAssistantAbout(), L.AssistantEnableAbout(), "app bridge assistant sibling mygo")},
		{setAssistant, L.SectionConnectedApps(), join(L.AssistantNoAppsTitle(), L.AssistantNoAppsAbout(), "connected apps lease")},
		{setComputers, L.SectionBalancing(), join(L.SettingsComputersAbout(), L.BalanceSwitch(), L.ComputerBalance(), "load balancing multipath")},
		{setCerts, L.SectionCertAuthority(), join(L.SettingsCertsAbout(), L.CertExportTitle(), L.ActionImportCA(), L.CertNotTrusted())},
		{setCerts, L.SectionCerts(), join(L.ActionAddCert(), L.ActionRenewCert(), L.FieldCertHook(), "HTTPS MagicDNS")},
		{setDNS, L.DNSNamesTitle(), join(L.SettingsDNSAbout(), L.DNSNamesAbout(), "MagicDNS mygo.internal")},
		{setDNS, L.DNSAllTitle(), L.DNSAllAbout()},
		{setDNS, L.SectionDNSForwarding(), join(L.FieldDNSServers(), L.ActionAddDNS(), L.ActionAddRule(), L.DNSStrategyTitle(), L.DNSSystemDefault(), "DoH DoT Secure DNS parallel")},
		{setDNS, L.SectionDNSLookup(), join(L.DNSLookupTitle(), L.DNSLookupAbout())},
		{setDNS, L.SectionDNSAliases(), join(L.ActionAddAlias(), L.DNSAliasesNoneAbout())},
		{setAbout, L.AboutLicenseTitle(), join(L.AboutLicense(), L.AboutSource())},
		{setAbout, L.DiagFile(), join(L.ActionExportDiagnostics(), L.SettingsAdvancedHint())},
		{setAbout, L.DiagLogs(), join(L.ActionOpenLogs(), L.DiagLogsAbout())},
	}
	if runtime.GOOS == "darwin" {
		hits = append(hits, settingsHit{setGeneral, L.SettingsHideDock(), L.SettingsHideDockHint()})
	}
	if mygo.Updater.Enabled() {
		hits = append(hits, settingsHit{setAbout, L.SettingsCheckAppUpdates(), join(L.ActionCheckAppUpdate(), L.SectionUpdates())})
		hits = append(hits, settingsHit{setAbout, L.SettingsAutoInstall(), join(L.SettingsAutoInstallAbout(), L.AutoInstallIdle(), L.AutoInstallDaily())})
	}
	return hits
}

// searchSettings lists the settings whose title or words hold every word of
// q, ignoring case, titles that match first.
func searchSettings(all []settingsHit, q string) []settingsHit {
	return forms.Search(all, q, func(h settingsHit) (string, string) { return h.title, h.words })
}

// languageSelect picks the interface language: the system's, or one of the
// catalogs'. Settings › General and the tour show it.
// Side effects: switches the locale and remembers the choice.
func (a *App) languageSelect(key string, width float32) {
	sig := a.sig
	langs := mygo.App.Languages()
	options := []string{L.LanguageSystem()}
	for _, l := range langs {
		options = append(options, i18n.Autonym(l))
	}
	syncSelect(func() string {
		if i := slices.Index(langs, sig.prefs.Get().Language); i >= 0 {
			return options[i+1]
		}
		return options[0]
	}, options, func(cur string) {
		i := slices.Index(options, cur)
		lang := ""
		if i > 0 {
			lang = langs[i-1]
		}
		a.setLanguage(lang)
	}).Key(key).Style(mygostyle.Width(width)).Label(L.SettingsLanguage())
}

// setLanguage switches the interface language ("" the system's) and
// remembers it.
// Side effects: mygo.App.SetLocale, Prefs.
func (a *App) setLanguage(lang string) {
	mygo.App.SetLocale(lang)
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	p.Language = lang
	a.setPrefs(p)
}

// setOpenAtLogin turns the login item on or off (main thread), as Settings
// › General and the tour's startup step do.
// Side effects: a toast when the system refuses.
func (a *App) setOpenAtLogin(on bool) {
	if err := mygo.App.SetOpenAtLogin(on); err != nil {
		a.showToast(err.Error(), true)
		return
	}
	a.update(func() { a.openAtLogin = on })
}

// trayIconTitle returns the OS-appropriate title for the tray icon row.
func trayIconTitle() string {
	if runtime.GOOS == "darwin" {
		return L.SettingsMenuBarIcon()
	}
	return L.SettingsTrayIcon()
}

// generalPage: language and look, start and close, notifications.
func (a *App) generalPage() {
	sig := a.sig
	r := a.settingsRows()
	pageColumn("set-general", pageColumnW, func() {
		pageIntro(L.SettingsGeneral(), L.SettingsGeneralAbout())
		r.Section("look", L.SectionLook(), nil, func(r *rows) {
			r.Row("lang", iconLanguage, L.SettingsLanguage(), L.SettingsLanguageAbout(), func() {
				a.languageSelect("lang-select", traySelectW)
			})
			r.Row("theme", iconSunMoon, L.SettingsTheme(), L.SettingsThemeAbout(), func() {
				syncSegmented(func() int {
					return max(slices.Index([]string{"system", "light", "dark"}, sig.prefs.Get().Theme), 0)
				}, func(idx int) {
					a.setTheme([]string{"system", "light", "dark"}[idx])
				}, L.ThemeSystem(), L.ThemeLight(), L.ThemeDark()).Key("theme-seg")
			})
			navLayouts := []string{navSidebar, navTop}
			r.Row("nav-layout", iconSidebar, L.SettingsNavLayout(), L.SettingsNavLayoutAbout(), func() {
				syncSegmented(func() int {
					return max(slices.Index(navLayouts, a.navLayout()), 0)
				}, func(idx int) {
					a.setNavLayout(navLayouts[idx])
				}, L.NavSidebar(), L.NavTopTabs()).Key("nav-layout-seg")
			})
			badgeLayouts := []string{badgeInline, badgeStacked}
			r.Row("path-badge", iconPulse, L.SettingsPathBadge(), L.SettingsPathBadgeAbout(), func() {
				syncSegmented(func() int {
					return max(slices.Index(badgeLayouts, a.pathBadgeLayout()), 0)
				}, func(idx int) {
					a.setPathBadgeLayout(badgeLayouts[idx])
				}, L.PathBadgeInline(), L.PathBadgeStacked()).Key("path-badge-seg")
			})
			r.Block("path-badge-preview", func() {
				ui.Row().Key("path-badge-preview-box").Style(
					mygostyle.Width(mygostyle.Fill), mygostyle.Padding(8, 12), mygostyle.Radius(9),
					mygostyle.BorderWidth(1), mygostyle.BorderColor(mygostyle.Palette.Border),
					mygostyle.Background(mygostyle.Palette.Surface),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(8), mygostyle.Wrap(true),
				).Children(func() {
					ui.Text(L.PathBadgePreview()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted), mygostyle.Grow(1))
					pathBadgePreviewChips("set-badge-sample", func() bool { return a.pathBadgeLayout() == badgeStacked })
				})
			})
			r.Row("peer-version", iconTag, L.SettingsPeerVersion(), L.SettingsPeerVersionAbout(), func() {
				syncSwitch(func() bool { return sig.prefs.Get().ShowPeerVersion }, "", func(on bool) {
					a.setShowPeerVersion(on)
				}).Key("peer-version-sw").Label(L.SettingsPeerVersion())
			})
			trayValues := []string{TrayIconColor, TrayIconMonochrome, TrayIconWhite, TrayIconCustom}
			trayLabels := []string{L.TrayIconColor(), L.TrayIconMonochrome(), L.TrayIconWhite(), L.TrayIconCustom()}
			r.Row("tray-icon", iconTray, trayIconTitle(), L.SettingsTrayIconAbout(), func() {
				syncSelect(func() string {
					return trayLabels[max(slices.Index(trayValues, sig.prefs.Get().TrayIcon), 0)]
				}, trayLabels, func(curTray string) {
					if i := slices.Index(trayLabels, curTray); i >= 0 {
						a.setTrayIconStyle(trayValues[i])
					}
				}).Key("tray-icon-select").Style(mygostyle.Width(traySelectW)).Label(trayIconTitle())
			})
			ui.Show(func() bool { return sig.prefs.Get().TrayIcon == TrayIconCustom }, func() {
				ui.Dynamic(func() {
					_ = sig.customTrayGen.Get()
					p := sig.prefs.Get()
					a.mu.Lock()
					customPNG := a.customTrayPNG
					customBmp := a.customTrayBmp
					a.mu.Unlock()
					subR := rows{Count: 1, Focus: r.Focus}
					about := L.TrayIconCustomNone()
					if len(customPNG) > 0 {
						about = L.TrayIconCustomSet()
					}
					subR.Row("tray-custom", iconUpload, L.SettingsTrayIconFile(), about, func() {
						ui.Row().Style(mygostyle.Gap(8), mygostyle.Align(mygostyle.Center)).Children(func() {
							if customBmp != nil {
								ui.Box().Style(mygostyle.Width(trayPreviewTile), mygostyle.Height(trayPreviewTile), mygostyle.NoShrink(true), mygostyle.Radius(6), mygostyle.BorderWidth(1), mygostyle.BorderColor(mygostyle.Palette.Border), mygostyle.Background(trayPreviewBg), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center)).Children(func() {
									ui.Image(customBmp).Style(mygostyle.Width(trayPreviewIcon), mygostyle.Height(trayPreviewIcon))
								})
							}
							ui.Button(L.ActionChooseFile()).Key("tray-custom-pick").OnClick(func() {
								a.chooseCustomTrayIcon()
							})
							if len(customPNG) > 0 {
								ui.Button(L.ActionReset()).Key("tray-custom-reset").OnClick(func() {
									a.clearCustomTrayIcon()
								})
							}
						})
					})
					tpl := ui.NewSignal(p.TrayIconTemplate)
					subR.Row("tray-template", iconSunMoon, L.SettingsTrayIconTemplate(), L.SettingsTrayIconTemplateAbout(), func() {
						ui.Switch(tpl, "").Key("tray-template-sw").Label(L.SettingsTrayIconTemplate()).OnChange(func() {
							a.setTrayIconTemplate(tpl.Peek())
						})
					})
				})
			})
		})
		r.Section("start", L.SectionStart(), nil, func(r *rows) {
			r.Row("login", iconPower, L.SettingsLaunchAtLogin(), L.SettingsLaunchAtLoginHint(), func() {
				syncSwitch(sig.openAtLogin.Get, "", func(on bool) {
					a.setOpenAtLogin(on)
				}).Key("login-sw").Label(L.SettingsLaunchAtLogin())
			})
			r.Row("hidden", iconTray, L.SettingsStartHidden(), L.SettingsStartHiddenAbout(), func() {
				syncSwitch(func() bool { return sig.prefs.Get().StartHidden }, "", func(on bool) {
					p := sig.prefs.Peek()
					p.StartHidden = on
					a.setPrefs(p)
				}).Key("hidden-sw").Label(L.SettingsStartHidden())
			})
			r.Row("close", iconXSquare, L.SettingsCloseButton(), L.SettingsCloseAbout(), func() {
				syncSegmented(func() int {
					if sig.prefs.Get().CloseQuits {
						return 1
					}
					return 0
				}, func(idx int) {
					p := sig.prefs.Peek()
					p.CloseQuits = idx == 1
					a.setPrefs(p)
				}, L.CloseHide(), L.CloseQuit()).Key("close-seg")
			})
			if runtime.GOOS == "darwin" {
				ui.Show(func() bool { return !sig.prefs.Get().CloseQuits }, func() {
					dr := rows{Count: 1, Focus: r.Focus}
					dr.Row("dock", iconDock, L.SettingsHideDock(), L.SettingsHideDockHint(), func() {
						syncSwitch(func() bool { return sig.prefs.Get().HideDock }, "", func(on bool) {
							p := sig.prefs.Peek()
							p.HideDock = on
							a.setPrefs(p)
						}).Key("dock-sw").Label(L.SettingsHideDock())
					})
				})
			}
		})
		r.Section("notify", L.SettingsNotifications(), nil, func(r *rows) {
			r.Row("notify", iconBell, L.NotifyConnections(), L.NotifyConnectionsAbout(), func() {
				syncSwitch(func() bool { return sig.prefs.Get().Notify }, "", func(on bool) {
					p := sig.prefs.Peek()
					p.Notify = on
					a.setPrefs(p)
				}).Key("notify-sw").Label(L.NotifyConnections())
			})
		})
	})
}

// setPrefs stores the GUI preferences.
func (a *App) setPrefs(p Prefs) {
	a.update(func() {
		a.prefs = p
		if err := savePrefs(p); err != nil {
			a.setToast(err.Error(), true)
		}
	})
}

// setTheme applies and remembers the appearance.
func (a *App) setTheme(theme string) {
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	p.Theme = theme
	a.setPrefs(p)
	ApplyTheme(theme)
}

// setTrayIconStyle switches the tray icon style, saves it, and reloads the tray.
// Side effects: persists Prefs and updates the live tray icon.
func (a *App) setTrayIconStyle(style string) {
	a.mu.Lock()
	p := a.prefs
	p.TrayIcon = style
	a.trayGen++
	a.mu.Unlock()
	a.setPrefs(p)
	a.reloadTray()
}

// setTrayIconTemplate switches whether a custom tray icon uses template
// tinting, saves it, and reloads the tray.
// Side effects: persists Prefs and updates the live tray icon.
func (a *App) setTrayIconTemplate(on bool) {
	a.mu.Lock()
	p := a.prefs
	p.TrayIconTemplate = on
	a.trayGen++
	a.mu.Unlock()
	a.setPrefs(p)
	a.reloadTray()
}

// chooseCustomTrayIcon opens a file dialog off the UI thread, normalizes
// the chosen image to 64×64 PNG, saves it, and switches to custom mode.
// Side effects: writes tray-icon.png and updates Prefs via Window.Update.
func (a *App) chooseCustomTrayIcon() {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: w,
			Title:  L.SettingsTrayIconFile(),
			Filters: []mygo.FileFilter{{
				Name:       "Images",
				Extensions: []string{"png", "jpg", "jpeg", "gif"},
				MIMETypes:  []string{"image/png", "image/jpeg", "image/gif"},
			}},
		})
		if err != nil {
			a.showToast(err.Error(), true)
			return
		}
		if len(paths) == 0 {
			return
		}
		pngBytes, err := saveCustomTrayIcon(paths[0])
		if err != nil {
			a.showToast(err.Error(), true)
			return
		}
		bmp, err := ui.DecodeBitmap(pngBytes)
		if err != nil {
			a.showToast(err.Error(), true)
			return
		}
		a.update(func() {
			a.customTrayPNG = pngBytes
			a.customTrayBmp = bmp
			a.prefs.TrayIcon = TrayIconCustom
			a.trayGen++
			if err := savePrefs(a.prefs); err != nil {
				a.setToast(err.Error(), true)
			}
		})
	}()
}

// clearCustomTrayIcon deletes the saved custom icon and reloads the tray
// on the main thread, falling back to the built-in icon until another image
// is chosen.
func (a *App) clearCustomTrayIcon() {
	if err := removeCustomTrayIcon(); err != nil {
		a.showToast(err.Error(), true)
		return
	}
	a.update(func() {
		a.customTrayPNG = nil
		a.customTrayBmp = nil
		a.trayGen++
	})
	a.reloadTray()
}

// ApplyTheme sets the app's appearance ("system", "light", "dark").
func ApplyTheme(theme string) {
	switch theme {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

// runMode is a run mode as Settings and the welcome page offer it.
type runMode struct {
	choice            runChoice
	icon              *ui.SVG
	title, body, need string
	needIcon          *ui.SVG
}

// runModes are the three run modes, in order.
func runModes() []runMode {
	return []runMode{
		{choiceUser, iconUser, L.ModeUserTitle(), L.ModeUserBody(), L.ModeUserNeed(), iconCheck},
		{choiceFollow, iconLink, L.ModeFollowTitle(), L.ModeFollowBody(), L.ModeFollowNeed(), iconShield},
		{choiceBackground, iconServer, L.ModeBackgroundTitle(), L.ModeBackgroundBody(), L.ModeBackgroundNeed(), iconShield},
	}
}

// runModePage: the three run modes as rows, the one in use marked and the
// others with Switch; then the privileged helper.
func (a *App) runModePage() {
	sig, k := a.sig, tok()
	r := a.settingsRows()
	pageColumn("set-mode", pageColumnW, func() {
		pageIntro(L.SettingsRunMode(), L.SettingsRunModeHint())
		var draft *adapterDraft
		ui.Dynamic(func() {
			p := sig.prefs.Get()
			stSet := sig.settings.Get()
			cn := sig.conn.Get()
			busy := sig.busy.Get()["mode"]
			current := choiceUser
			if p.Mode == ModeHelper {
				if stSet.Background {
					current = choiceBackground
				} else {
					current = choiceFollow
				}
			}
			st, outdated, modeErr := cn.helperSt, cn.helperOutdated, cn.modeErr
			subR := rows{Focus: r.Focus}
			var modes []forms.ModeChoice[runChoice]
			for _, m := range runModes() {
				modes = append(modes, forms.ModeChoice[runChoice]{Value: m.choice, Key: "mode-" + strconv.Itoa(int(m.choice)), Icon: m.icon, Title: m.title, Description: m.body + " " + m.need})
			}
			forms.RunModeSection(&subR, "modes", L.SectionRunModes(), modes, current, func(runChoice) {
				pill(L.ModeCurrent(), desktopAccentInk)
			}, func(choice runChoice) {
				ui.Button(L.ActionSwitch()).Key("mode-switch-" + strconv.Itoa(int(choice))).Disabled(busy).OnClick(func() { a.chooseMode(choice) })
			}, func(r *rows) {
				r.Row("mode-tour", iconPlay, L.TourRewatchTitle(), L.TourRewatchAbout(), func() {
					ui.Button(L.TourRewatch()).Key("mode-tour-go").Disabled(busy).OnClick(func() {
						a.openTour()
					})
				})
			}, nil)
			ui.Row().Key("mode-note").Style(mygostyle.Gap(8), mygostyle.Align(mygostyle.Center), mygostyle.Margin(10, 4, 0, 4)).Children(func() {
				if busy {
					ui.Spinner()
					ui.Text(L.ModeSwitching()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted))
					return
				}
				if modeErr != "" {
					ui.Text(modeErr).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(k.bad))
					return
				}
				ui.Text(L.RunModeSwitchNote()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted))
			})
			subR.Section("helper", L.SectionHelper(), nil, func(r *rows) {
				if !st.Installed {
					r.Row("helper", iconShield, L.HelperNotInstalled(), L.HelperNotInstalledAbout(), nil)
					return
				}
				r.Row("helper", iconShield, L.HelperInstalled(st.Version), L.HelperAbout(), func() {
					if outdated {
						ui.PrimaryButton(L.ActionUpdateHelper()).Key("helper-update").Disabled(busy).OnClick(func() {
							a.reinstallHelper()
						})
					}
					ui.Button(L.ActionUninstallHelper()).Key("helper-remove").Disabled(busy).OnClick(func() {
						a.uninstallHelper(false)
					})
				})
			})
			if draft == nil || draft.saved != stSet.FusionAdapter {
				draft = newAdapterDraft(stSet.FusionAdapter)
			}
			a.fusionSettingsSection(&subR, stSet, cn, sig.networks.Get(), sig.busy.Get()["fusion"] || busy, draft)
		})
	})
}

// fusionSettingsSection renders Desktop's Independent vs Fusion mode selector,
// live Fusion ingress status, No-Privileges proxy address, priority order, and
// any active address conflicts inside Settings › Run mode.
func (a *App) fusionSettingsSection(r *rows, stSet localapi.Settings, cn connSnap, nets []localapi.NetworkStatus, busy bool, draft *adapterDraft) {
	k := tok()
	fusionOn := stSet.NetworkMode == localapi.ModeFusion
	fusionSt := cn.info.Fusion
	r.Section("network-mode", L.SectionNetworkMode(), nil, func(r *rows) {
		r.Row("net-mode", iconSplit, L.NetworkModeLabel(), L.NetworkModeAbout(), func() {
			idx := 0
			if fusionOn {
				idx = 1
			}
			sel := ui.NewSignal(idx)
			ui.Segmented(sel, L.NetworkModeIndependent(), L.NetworkModeFusion()).Key("net-mode-seg").Disabled(busy || !cn.connected).OnChange(func() {
				want := localapi.ModeIndependent
				if sel.Peek() == 1 {
					want = localapi.ModeFusion
				}
				a.setFusionSettings(func(s *localapi.Settings) { s.NetworkMode = want })
			})
		})
		if fusionOn && fusionSt != nil {
			switch {
			case fusionSt.Error != "":
				r.Row("fusion-err", iconAlert, L.NetworkModeFusion(), fusionSt.Error, nil)
			case fusionSt.Ingress == "tun" && fusionSt.Device != "":
				r.Row("fusion-ing", iconNetwork, L.FusionIngressTun(fusionSt.Device), strings.Trim(strings.Join([]string{fusionSt.IPv4, fusionSt.IPv6}, " · "), " ·"), nil)
			case fusionSt.Ingress == "proxy" && fusionSt.ProxyAddr != "":
				r.Row("fusion-ing", iconGlobe, L.FusionIngressProxy(fusionSt.ProxyAddr), "", nil)
			}
		}
		if fusionOn && !cn.info.Privileged {
			proxyVal := stSet.FusionProxy
			if proxyVal == "" {
				proxyVal = "127.0.0.1:10808"
			}
			proxySig := ui.NewSignal(proxyVal)
			r.Row("fusion-proxy", iconGlobe, L.FusionProxyLabel(), L.FusionProxyAbout(), func() {
				ui.Row().Style(mygostyle.Gap(8), mygostyle.Align(mygostyle.Center)).Children(func() {
					ui.TextInput(proxySig).Placeholder("127.0.0.1:10808").Key("fusion-proxy-in").Style(mygostyle.Width(160))
					ui.Button(L.ActionSave()).Key("fusion-proxy-save").Disabled(busy || !cn.connected).OnClick(func() {
						v := strings.TrimSpace(proxySig.Peek())
						a.setFusionSettings(func(s *localapi.Settings) { s.FusionProxy = v })
					})
				})
			})
		}
	})
	if !fusionOn {
		return
	}
	if cn.info.Privileged && fusionSt != nil && len(fusionSt.SingStacks) > 0 {
		a.fusionAdapterRows(r, draft, fusionSt, busy || !cn.connected)
	}
	if fusionSt != nil && len(fusionSt.Conflicts) > 0 {
		r.Section("fusion-conflicts", L.FusionConflictsSection(), nil, func(r *rows) {
			for _, cf := range fusionSt.Conflicts {
				winner := cf.WinnerName
				if winner == "" {
					winner = cf.Winner
				}
				shadowed := strings.Join(cf.ShadowedNames, ", ")
				if shadowed == "" {
					shadowed = strings.Join(cf.Shadowed, ", ")
				}
				r.Row("conflict-"+cf.Target, iconAlert, cf.Target, L.FusionConflictDetail(winner, shadowed), func() {
					pill(winner, k.warn)
				})
			}
		})
	}
	if len(nets) >= 2 {
		ordered := orderedPriorityNetworks(nets, stSet.NetworkPriority)
		r.Section("fusion-priority", L.FusionPrioritySection(), nil, func(r *rows) {
			for i, n := range ordered {
				i, n := i, n
				sub := "EasyTier"
				if isTailscale(n) {
					sub = "Tailscale"
				}
				if ip := shortIP(n.VirtualIPv4); ip != "" {
					sub += " · " + ip
				} else if extra := networkSub(n); extra != "" {
					sub += " · " + extra
				}
				r.Row("prio-"+n.ID, engineIcon(engineOf(n)), strconv.Itoa(i+1)+". "+n.Name, sub, func() {
					ui.Row().Style(mygostyle.Gap(6)).Children(func() {
						ui.Button(L.FusionPriorityMoveUp()).Key("prio-up-" + n.ID).Disabled(busy || i == 0).OnClick(func() {
							next := swapPriorityOrder(ordered, i, i-1)
							a.setFusionSettings(func(s *localapi.Settings) { s.NetworkPriority = next })
						})
						ui.Button(L.FusionPriorityMoveDown()).Key("prio-dn-" + n.ID).Disabled(busy || i == len(ordered)-1).OnClick(func() {
							next := swapPriorityOrder(ordered, i, i+1)
							a.setFusionSettings(func(s *localapi.Settings) { s.NetworkPriority = next })
						})
					})
				})
			}
		})
		ui.Text(L.FusionPriorityAbout()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted), mygostyle.Margin(8, 4, 0, 4))
	}
}

// setFusionSettings updates Fusion settings on the daemon and refreshes state.
func (a *App) setFusionSettings(change func(*localapi.Settings)) {
	s := a.settingsCopy()
	change(&s)
	a.do("fusion", localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, "", func(r *localapi.Response) {
		if r.Settings != nil {
			a.settings = *r.Settings
		}
		a.compView.loadedAt = time.Time{}
		a.exitView.loadedAt = time.Time{}
		a.dnsView.loadedAt = time.Time{}
	})
}

// orderedPriorityNetworks returns nets sorted according to prio (unlisted
// networks follow in their existing order).
func orderedPriorityNetworks(nets []localapi.NetworkStatus, prio []string) []localapi.NetworkStatus {
	byID := make(map[string]localapi.NetworkStatus, len(nets))
	for _, n := range nets {
		byID[n.ID] = n
	}
	seen := make(map[string]bool, len(nets))
	out := make([]localapi.NetworkStatus, 0, len(nets))
	for _, id := range prio {
		if n, ok := byID[id]; ok && !seen[id] {
			out = append(out, n)
			seen[id] = true
		}
	}
	for _, n := range nets {
		if !seen[n.ID] {
			out = append(out, n)
		}
	}
	return out
}

// swapPriorityOrder returns the ordered ID list after swapping indices i and j.
func swapPriorityOrder(ordered []localapi.NetworkStatus, i, j int) []string {
	ids := make([]string, len(ordered))
	for idx, n := range ordered {
		ids[idx] = n.ID
	}
	if i >= 0 && j >= 0 && i < len(ids) && j < len(ids) {
		ids[i], ids[j] = ids[j], ids[i]
	}
	return ids
}

// pill is a small rounded label in a color's tint.
func pill(text string, col mygostyle.Color) {
	ui.Row().Style(mygostyle.Height(22), mygostyle.Padding(0, 9), mygostyle.Radius(999), mygostyle.Align(mygostyle.Center), mygostyle.Background(col.Alpha(0.14)), mygostyle.NoShrink(true)).Children(func() {
		ui.Text(text).Style(mygostyle.FontSize(sizeSmall), mygostyle.FontWeight(mygostyle.Bold), mygostyle.TextColor(col), mygostyle.NoWrap(true))
	})
}

// corePage: the cores installed, the daily check, and the official
// releases with Download.
func (a *App) corePage() {
	sig, k := a.sig, tok()
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		a.mu.Lock()
		cs, busy := a.coresView, a.busy["cores"]
		a.mu.Unlock()
		if connected && !cs.loaded && !busy {
			a.loadCores(false)
		}
	})
	r := a.settingsRows()
	pageColumn("set-core", pageColumnW, func() {
		pageIntro(L.SettingsCores(), L.SettingsCoresHint())
		ui.Show(func() bool { return sig.appUpd.Get().coreUpdate != "" }, func() {
			ui.Box().Style(mygostyle.Height(14))
			ui.Dynamic(func() {
				callout("core-update", mygostyle.Palette.Accent, iconArrowUp, L.CoreUpdateFound(sig.appUpd.Get().coreUpdate), nil)
			})
		})
		r.Section("installed", L.SectionInstalled(), nil, func(r *rows) {
			ui.Dynamic(func() {
				_ = sig.coresVer.Get()
				busy := sig.busy.Get()["cores"]
				a.mu.Lock()
				cs := a.coresView
				a.mu.Unlock()
				subR := rows{Focus: r.Focus}
				if len(cs.cores) == 0 {
					subR.Row("cores-none", iconCPU, L.CoresWorking(), "", nil)
				}
				for _, core := range cs.cores {
					core := core
					about := L.CoreDownloadedAbout()
					switch {
					case core.Source == "bundled":
						about = L.CoreBundledAbout()
					case core.Mini:
						about = L.CoreMiniAbout()
					}
					subR.Row("core-"+core.Tag, iconCPU, core.Tag, about, func() {
						if core.IsTested() {
							pill(L.CoreTested(), k.good)
						} else {
							pill(L.CoreUntested(), k.warn)
						}
						if core.Pre {
							pill(L.CorePrerelease(), k.relay)
						}
						if core.Selected || core.InUse {
							pill(L.CoreInUse(), mygostyle.Palette.Accent)
						}
						if core.Selected {
							return
						}
						// A mini core is never selected: mini networks use the newest.
						if !core.Mini {
							ui.Button(L.ActionUseCore()).Key("use-" + core.Tag).Disabled(busy).OnClick(func() {
								a.selectCore(core.Tag)
							})
						}
						if core.Source != "bundled" {
							ui.Button(L.ActionRemove()).Key("rm-" + core.Tag).Disabled(busy).OnClick(func() {
								a.coreRequest(localapi.Request{Type: localapi.RequestCoreRemove, Tag: core.Tag})
							})
						}
					})
				}
			})
		})
		r.Section("core-updates", L.SectionUpdates(), nil, func(r *rows) {
			r.Row("core-auto", iconRefresh, L.SettingsCheckUpdates(), L.SettingsCheckUpdatesHint(), func() {
				syncSwitch(func() bool { return sig.prefs.Get().CheckCoreUpdates }, "", func(on bool) {
					p := sig.prefs.Peek()
					p.CheckCoreUpdates = on
					a.setPrefs(p)
				}).Key("core-auto-sw").Label(L.SettingsCheckUpdates())
			})
			a.coreUpdateRows(r, "easytier", "EasyTier")
		})
		r.Section("releases", L.CoresAvailable(), func() {
			ui.Row().Style(mygostyle.Gap(8), mygostyle.Align(mygostyle.Center)).Children(func() {
				syncSwitch(func() bool { return sig.prefs.Get().ShowPrereleases }, "", func(on bool) {
					p := sig.prefs.Peek()
					p.ShowPrereleases = on
					a.setPrefs(p)
					a.loadCores(true)
				}).Key("core-pre").Label(L.CoresShowPre())
				ui.Text(L.CoresShowPre()).Style(mygostyle.FontSize(sizeSmall))
			})
			ui.Button(L.ActionCheckReleases()).Key("core-check").Disabled(func() bool {
				return sig.busy.Get()["cores"] || !sig.conn.Get().connected
			}).OnClick(func() {
				a.loadCores(true)
			})
		}, func(r *rows) {
			ui.Dynamic(func() {
				_ = sig.coresVer.Get()
				busy := sig.busy.Get()["cores"]
				a.mu.Lock()
				cs := a.coresView
				a.mu.Unlock()
				subR := rows{Focus: r.Focus}
				switch {
				case busy:
					subR.Row("rel-busy", iconDownload, L.CoresWorking(), "", func() { ui.Spinner() })
				case !cs.checked:
					subR.Row("rel-unchecked", iconDownload, L.CoresUnchecked(), "", nil)
				case len(cs.releases) == 0:
					subR.Row("rel-none", iconDownload, L.CoresNone(), "", nil)
				}
				if !cs.checked {
					return
				}
				for _, rel := range cs.releases {
					rel := rel
					subR.Row("rel-"+rel.Tag, iconDownload, rel.Tag, L.CorePublished(rel.Published.Format("2006-01-02")), func() {
						if rel.Prerelease {
							pill(L.CorePrerelease(), k.relay)
						}
						if rel.IsTested() {
							pill(L.CoreTested(), k.good)
						}
						if rel.Installed {
							ui.Text(L.CoreInstalled()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted))
							return
						}
						ui.Button(L.ActionDownload(formatBytes(float64(rel.Size)))).Key("dl-" + rel.Tag).Disabled(busy).OnClick(func() {
							a.coreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag})
						})
					})
				}
			})
		})
		a.miniReleases(r)
	})
}

// miniReleases is the core manager's EasyTier mini section: the optional
// compact client, its releases (all of them: mini publishes most as
// pre-releases) with Download.
func (a *App) miniReleases(r *rows) {
	sig, k := a.sig, tok()
	r.Section("mini", L.CoreMini(), func() {
		ui.Button(L.ActionCheckReleases()).Key("mini-check").Disabled(func() bool {
			return sig.busy.Get()["cores"] || !sig.conn.Get().connected
		}).OnClick(func() {
			a.loadMini()
		})
	}, func(r *rows) {
		r.Row("mini-about", iconInfo, L.CoresMiniTitle(), L.CoresMiniAbout(), nil)
		ui.Dynamic(func() {
			_ = sig.coresVer.Get()
			busy := sig.busy.Get()["cores"]
			a.mu.Lock()
			cs := a.coresView
			a.mu.Unlock()
			subR := rows{Count: 1, Focus: r.Focus}
			if busy && !cs.miniChecked {
				subR.Row("mini-busy", iconDownload, L.CoresWorking(), "", func() { ui.Spinner() })
			}
			if cs.miniChecked && len(cs.mini) == 0 {
				subR.Row("mini-none", iconDownload, L.CoresNone(), "", nil)
			}
			for _, rel := range cs.mini {
				rel := rel
				subR.Row("mini-rel-"+rel.Tag, iconDownload, rel.Tag, L.CorePublished(rel.Published.Format("2006-01-02")), func() {
					if rel.Prerelease {
						pill(L.CorePrerelease(), k.relay)
					}
					if rel.IsTested() {
						pill(L.CoreTested(), k.good)
					}
					if rel.Installed {
						ui.Text(L.CoreInstalled()).Style(mygostyle.FontSize(sizeSmall), mygostyle.TextColor(mygostyle.Palette.TextMuted))
						return
					}
					ui.Button(L.ActionDownload(formatBytes(float64(rel.Size)))).Key("mini-dl-" + rel.Tag).Disabled(busy).OnClick(func() {
						a.coreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag, Mini: true})
					})
				})
			}
		})
	})
}

// loadMini reads EasyTier mini's releases.
func (a *App) loadMini() {
	a.do("cores", localapi.Request{Type: localapi.RequestReleases, Mini: true, Pre: true}, "", func(r *localapi.Response) {
		a.coresView.mini, a.coresView.miniChecked = r.Releases, true
	})
}

// loadCores reads the installed cores and, when asked, the releases.
func (a *App) loadCores(releases bool) {
	c := a.client()
	if c == nil {
		return
	}
	a.mu.Lock()
	pre := a.prefs.ShowPrereleases
	a.busy["cores"] = true
	a.coresView.loaded = true
	a.mu.Unlock()
	go func() {
		list, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestCores})
		var rels *localapi.Response
		if err == nil && releases {
			rels, err = c.Do(a.ctx, localapi.Request{Type: localapi.RequestReleases, Pre: pre})
		}
		a.update(func() {
			delete(a.busy, "cores")
			if err != nil {
				a.setToast(describeError(err), true)
				return
			}
			a.coresView.cores = list.Cores
			if rels != nil {
				a.coresView.releases, a.coresView.checked = rels.Releases, true
			}
		})
	}()
}

// coreRequest installs or removes a core, then refreshes the lists.
func (a *App) coreRequest(req localapi.Request) {
	a.do("cores", req, "", func(r *localapi.Response) {
		if req.Type == localapi.RequestCoreInstall && req.Tag == a.coreUpdate {
			a.coreUpdate = ""
		}
		a.coresView.cores = r.Cores
		installed := func(tag string) bool {
			return slices.ContainsFunc(r.Cores, func(c localapi.CoreInfo) bool { return c.Tag == tag })
		}
		for i := range a.coresView.releases {
			a.coresView.releases[i].Installed = installed(a.coresView.releases[i].Tag)
		}
		for i := range a.coresView.mini {
			a.coresView.mini[i].Installed = installed(cores.MiniPrefix + a.coresView.mini[i].Tag)
		}
	})
}

// selectCore makes a core the one networks run on.
func (a *App) selectCore(tag string) {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	s.Core = tag
	a.do("cores", localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, L.ToastCoreSwitched(), func(r *localapi.Response) {
		a.settings = *r.Settings
		for i := range a.coresView.cores {
			a.coresView.cores[i].Selected = a.coresView.cores[i].Tag == tag
		}
	})
}

// aboutPage: the app's version, license and credits with their links; its
// updates; and the diagnostics (export and the log folder).
func (a *App) aboutPage() {
	r := a.settingsRows()
	man, _ := third_party.EasyTier()
	link := func(key, label, url string) func() {
		return func() { ui.Link(label, url).Key(key) }
	}
	pageColumn("set-about", pageColumnW, func() {
		pageIntro(L.SettingsAboutTitle(), L.SettingsAboutAbout())
		r.Section("app", appName, nil, func(r *rows) {
			r.Row("version", iconNetwork, L.AboutVersion(version.Version), L.AboutVersions(man.Bundled),
				link("src", L.AboutSource(), "https://github.com/YuanZhe-99/Easytier-MyGo"))
			r.Row("license", iconFile, L.AboutLicenseTitle(), L.AboutLicense(), link("et-src", L.AboutEasyTierSource(), man.Source))
			r.Row("design", iconHeart, L.AboutDesignTitle(), L.AboutDesign(), link("ios", "EasyTier-iOS", "https://github.com/EasyTier/EasyTier-iOS"))
		})
		r.Section("updates", L.SectionUpdates(), nil, func(r *rows) { a.appUpdateRows(r) })
		r.Section("diag", L.SectionDiagnostics(), nil, func(r *rows) {
			r.Row("diag-file", iconPulse, L.DiagFile(), L.SettingsAdvancedHint(), func() {
				ui.Button(L.ActionExportDiagnostics()).Key("diag-export").OnClick(func() {
					a.exportDiagnostics()
				})
			})
			r.Row("diag-logs", iconFolder, L.DiagLogs(), L.DiagLogsAbout(), func() {
				ui.Button(L.ActionOpenLogs()).Key("diag-open").OnClick(func() {
					dir := userStateDir()
					go func() { _ = mygo.Shell.OpenPath(dir) }()
				})
			})
		})
	})
}
