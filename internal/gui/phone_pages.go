package gui

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// copyPhoneActivity copies only counters, keeping Android calls off the UI thread.
func (a *App) copyPhoneActivity() {
	c := ui.Current()
	read := a.policyIO.powerStats
	go func() {
		stats := read()
		data, err := json.MarshalIndent(stats, "", "  ")
		c.Post(func() {
			if err != nil || stats == nil {
				a.update(func() { a.setToast(L.PhoneActivityUnavailable(), true) })
				return
			}
			c.WriteClipboard(string(data))
			a.update(func() { a.setToast(L.PhoneActivityCopied(), false) })
		})
	}()
}

// The phone's full screens (doc/en-us/gui.md, "Phones"): Join a network
// and Import a configuration from Add network, DNS, Exit node and About
// from Settings, and a Tailscale network's sign-in.

// phonePage is a full screen page with Back in its top bar. DNS and Exit
// node are the desktop's Settings pages, whose rows wrap on a phone; they
// carry their own title.
func (a *App) phonePage(mc m3Colors, page string) {
	back := func() {
		m3IconButton("phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, s.Transparent, func() {
			a.update(func() { a.phone.page = "" })
		})
	}
	switch page {
	case phonePageJoin:
		m3TopBar(mc, L.PhoneAddETForm(), back, nil)
		a.phoneJoin(mc)
	case phonePageImport:
		m3TopBar(mc, L.PhoneAddETImport(), back, nil)
		a.phoneImport(mc)
	case phonePageDNS:
		m3TopBar(mc, "", back, nil)
		a.dnsPage()
	case phonePageExit:
		m3TopBar(mc, "", back, nil)
		a.exitPage()
	case phonePagePriority:
		m3TopBar(mc, L.PhonePriorityTitle(), back, nil)
		a.phonePriorityPage(mc)
	case phonePageAssistant:
		m3TopBar(mc, L.PhoneAssistantTitle(), back, nil)
		a.phoneAssistantPage(mc)
	case phonePageAbout:
		m3TopBar(mc, L.PhoneAbout(), back, nil)
		a.phoneAbout(mc)
	default:
		m3TopBar(mc, "", back, nil)
	}
}

// phonePriorityPage lets Android users inspect Fusion route conflicts and
// reorder network priority cleanly on touch screens.
func (a *App) phonePriorityPage(mc m3Colors) {
	sig := a.sig
	a.phoneScroll("phone-priority", func() {
		ui.Text(L.FusionPriorityAbout()).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
		ui.Dynamic(func() {
			nets := sig.networks.Get()
			stSet := sig.settings.Get()
			busy := sig.busy.Get()["fusion"]
			fs := sig.conn.Get().info.Fusion
			if fs != nil && len(fs.Conflicts) > 0 {
				m3Section(mc, "prio-conflicts", L.FusionConflictsSection(), nil)
				m3Card(mc, "prio-conflicts-card").Style(s.Gap(8)).Children(func() {
					for _, cf := range fs.Conflicts {
						winner := cf.WinnerName
						if winner == "" {
							winner = cf.Winner
						}
						shadowed := strings.Join(cf.ShadowedNames, ", ")
						if shadowed == "" {
							shadowed = strings.Join(cf.Shadowed, ", ")
						}
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							ui.Text(cf.Target).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(mc.OnSurface))
							ui.Text(L.FusionConflictDetail(winner, shadowed)).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
						})
					}
				})
			}
			ordered := orderedPriorityNetworks(nets, stSet.NetworkPriority)
			if len(ordered) == 0 {
				return
			}
			m3Section(mc, "prio-order", L.FusionPrioritySection(), nil)
			m3Card(mc, "prio-order-card").Style(s.Gap(10)).Children(func() {
				for i, n := range ordered {
					i, n := i, n
					ui.Row().Key("phone-prio-"+n.ID).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						m3Avatar(engineIcon(engineOf(n)), 36, mc.OnSurfaceVariant, mc.SurfaceHigh)
						ui.Textf("%d. %s", i+1, n.Name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(500), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"))
						upDisabled := busy || i == 0
						dnDisabled := busy || i == len(ordered)-1
						prioBtn := func(key string, icon *ui.SVG, label string, disabled bool, onClick func()) {
							fg, bg := mc.OnSecondaryContainer, mc.SecondaryContainer
							if disabled {
								fg, bg = mc.OnSurface.Alpha(0.32), mc.SurfaceHigh
							}
							b := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Disabled(disabled).Style(
								s.Width(40), s.Height(40), s.NoShrink(true), s.Background(bg),
								s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip), m3Morph(20),
							)
							if !disabled {
								b.OnClick(onClick)
								mobile.Ink(b)
							}
							b.Children(func() { ui.Icon(icon).Style(s.Width(20), s.Height(20), s.TextColor(fg)) })
						}
						prioBtn("phone-prio-up-"+n.ID, iconChevronUp, L.FusionPriorityMoveUp(), upDisabled, func() {
							next := swapPriorityOrder(ordered, i, i-1)
							a.setFusionSettings(func(st *localapi.Settings) { st.NetworkPriority = next })
						})
						prioBtn("phone-prio-dn-"+n.ID, iconChevron, L.FusionPriorityMoveDown(), dnDisabled, func() {
							next := swapPriorityOrder(ordered, i, i+1)
							a.setFusionSettings(func(st *localapi.Settings) { st.NetworkPriority = next })
						})
					})
				}
			})
		})
	})
}

// phoneAssistantPage renders the Android Material 3 App Network Assistant
// screen: this phone's 4x4 Node ID with one-click copy, master enable switch,
// non-VPN coexistence mode toggle & automatic Clash-fallback banner, and live
// connected sibling MyGo apps.
func (a *App) phoneAssistantPage(mc m3Colors) {
	sig := a.sig
	eval := func() assistantSummary {
		return evalAssistant(sig.conn.Get(), sig.settings.Get())
	}
	chipCol := func() s.Color {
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
	busyFn := func() bool { return sig.busy.Get()["assistant"] || !sig.conn.Get().connected }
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

	a.phoneScroll("phone-assistant", func() {
		// This phone's unified 4x4 Node ID card.
		m3Card(mc, "phone-assist-id").Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
				m3Avatar(iconIDCard, 44, mc.OnPrimaryContainer, mc.PrimaryContainer)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(L.NodeIDLabel()).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(mc.OnSurface))
					ui.Text(L.PhoneNodeIDAbout()).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
				})
			})
			m3Tile(mc).Style(s.Width(s.Fill), s.Padding(12, 14)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if nid := nodeIDFn(); nid != "" {
							return nid
						}
						return L.NodeIDUnavailable()
					}).Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(17), s.FontWeight(600),
						s.FontFeatures("tnum"), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"),
					).Selectable()
					m3Button(mc, "phone-assist-copy", L.ActionCopy(), m3Tonal, func() bool { return nodeIDFn() == "" }, func() {
						a.copyNodeID(nodeIDFn())
					})
				})
			})
		})

		// Non-VPN coexistence status banner (fallback or user-enabled).
		ui.Dynamic(func() {
			as := eval()
			switch {
			case as.fallback:
				m3Card(mc, "phone-assist-fallback").Style(s.Background(mc.TertiaryContainer)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Icon(iconInfo).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.TextColor(mc.OnTertiaryContainer))
						ui.Text(L.PhoneUserspaceFallbackBanner()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(mc.OnTertiaryContainer))
					})
				})
			case as.userspace:
				m3Card(mc, "phone-assist-userspace").Style(s.Background(mc.SecondaryContainer)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Icon(iconBlocks).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.TextColor(mc.OnSecondaryContainer))
						ui.Text(L.PhoneUserspaceActiveBanner()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(mc.OnSecondaryContainer))
					})
				})
			}
		})

		// Battery optimization & OEM auto-start / associated-launch guidance.
		ui.Dynamic(func() {
			v := vpnFn()
			if !v.loaded {
				return
			}
			if !v.batteryIgnored {
				m3Card(mc, "phone-assist-battery-warn").Style(s.Gap(10)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
						ui.Icon(iconPower).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.Margin(2, 0, 0, 0), s.TextColor(mc.PrimaryText))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
							ui.Text(L.PhoneAssistantBatteryWarnTitle()).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(mc.OnSurface))
							ui.Text(L.PhoneAssistantBatteryWarnBody()).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
						m3Button(mc, "phone-assist-battery-fix", L.PhoneAssistantBatteryAction(), m3Tonal, false, func() {
							go a.requestIgnoreBatteryOptimizations()
						})
					})
				})
				return
			}
			m3Card(mc, "phone-assist-battery-ok").Style(s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
					ui.Icon(iconShieldCheck).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.Margin(2, 0, 0, 0), s.TextColor(mc.Success))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
						ui.Text(L.PhoneAssistantBatteryOkTitle()).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(mc.OnSurface))
						ui.Text(L.PhoneAssistantBatteryOkBody()).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
					})
				})
			})
		})

		// Live 3-tier power saving status card (Active / Passive Inbound / Deep Standby).
		ui.Dynamic(func() {
			v := vpnFn()
			pt := evalPhonePowerTier(sig.networks.Get(), eval(), v)
			var avIcon *ui.SVG
			var avFg, avBg s.Color
			switch pt.Tier {
			case localapi.PowerTierPassiveInbound:
				avIcon, avFg, avBg = iconShieldCheck, mc.ChipSuccess, mc.Success.Alpha(0.16)
			case localapi.PowerTierStandby:
				avIcon, avFg, avBg = iconClock, mc.OnSecondaryContainer, mc.SecondaryContainer
			default:
				avIcon, avFg, avBg = iconActivity, mc.OnPrimaryContainer, mc.PrimaryContainer
			}
			m3Card(mc, "phone-assist-power-tier").Style(s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
					m3Avatar(avIcon, 40, avFg, avBg)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(L.PhonePowerTierSection()).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(mc.OnSurfaceVariant), s.SingleLine(true))
						ui.Text(powerTierTitle(pt.Tier)).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(mc.OnSurface))
					})
				})
				// Compact 3-tier indicator strip showing all 3 tiers side by side.
				ui.Row().Key("phone-power-tier-strip").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					tiers := []struct {
						tier  localapi.PowerTier
						label string
						bg    s.Color
						fg    s.Color
					}{
						{localapi.PowerTierActive, L.PhonePowerTier1Short(), mc.PrimaryContainer, mc.OnPrimaryContainer},
						{localapi.PowerTierPassiveInbound, L.PhonePowerTier2Short(), mc.Success.Alpha(0.18), mc.ChipSuccess},
						{localapi.PowerTierStandby, L.PhonePowerTier3Short(), mc.SecondaryContainer, mc.OnSecondaryContainer},
					}
					for _, item := range tiers {
						active := pt.Tier == item.tier
						bg, fg := mc.SurfaceContainer, mc.OnSurfaceVariant
						weight := s.Weight(500)
						if active {
							bg, fg = item.bg, item.fg
							weight = 600
						}
						ui.Box().Key("phone-tier-"+string(item.tier)).Style(
							s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(30), s.Padding(0, 6),
							s.Radius(15), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
						).Children(func() {
							ui.Text(item.label).Style(s.FontSize(12), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true), s.Ellipsis("…"))
						})
					}
				})
				ui.Text(powerTierReasonText(pt.Reason, v.pol.IdleMinutes)).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
				m3Button(mc, "phone-power-copy", L.PhoneCopyActivity(), m3Tonal, false, a.copyPhoneActivity)
			})
		})

		// Master enable, non-VPN coexistence mode, and background inbound power policy.
		m3ListCard(mc, "phone-assist-controls",
			func() {
				m3SwitchRow(mc, "phone-assist-enable", iconBlocks, L.AssistantEnableTitle(), L.AssistantEnableAbout(), func() bool {
					return sig.settings.Get().AppBridgeEnabled()
				}, busyFn, func(on bool) {
					a.setAppAssistant(func(st *localapi.Settings) { st.SetAppBridge(on) })
				})
			},
			func() {
				m3SwitchRow(mc, "phone-assist-hub", iconShield, L.PhoneUserspaceHubTitle(), L.PhoneUserspaceHubAbout(), func() bool {
					return sig.settings.Get().AndroidUserspaceHub
				}, busyFn, func(on bool) {
					a.setAppAssistant(func(st *localapi.Settings) { st.AndroidUserspaceHub = on })
				})
			},
			func() {
				m3ListRow(mc, "phone-assist-inbound-power", iconClock, L.PhoneInboundPowerTitle(), func() string {
					return vpnFn().inboundPowerText()
				}, true, func() {
					a.update(func() { a.phone.sheets.inboundPower = true })
				})
			},
		)

		// Live connected sibling MyGo apps.
		m3Section(mc, "phone-assist-apps-head", L.SectionConnectedApps(), func() {
			m3Chip(mc, func() string { return eval().label }, chipCol)
		})
		ui.Dynamic(func() {
			as := eval()
			if as.leases > 0 {
				ui.Text(L.PhoneAssistantLeasesActive(as.leases)).Style(s.FontSize(13), s.TextColor(mc.PrimaryText), s.Margin(0, 4, 0, 4))
			}
			if as.enabled && as.errMsg != "" {
				m3Card(mc, "phone-assist-err").Style(s.Background(mc.ErrorContainer)).Children(func() {
					ui.Text(as.errMsg).Style(s.FontSize(13), s.TextColor(mc.OnErrorContainer))
				})
			}
			if !as.enabled || len(as.apps) == 0 {
				m3Card(mc, "phone-assist-empty").Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
						m3Avatar(iconBlocks, 40, mc.OnSurfaceVariant, mc.SurfaceHigh)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(L.AssistantNoAppsTitle()).Style(s.FontSize(15), s.FontWeight(500), s.TextColor(mc.OnSurface))
							ui.Text(L.AssistantNoAppsAbout()).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
						})
					})
				})
				return
			}
			rows := make([]func(), 0, len(as.apps))
			for _, app := range as.apps {
				app := app
				rows = append(rows, func() {
					ui.Row().Key("phone-assist-app-"+app.AppID).Style(s.Width(s.Fill), s.MinHeight(68), s.Padding(12, m3Pad), s.Gap(12), s.Align(s.Center)).Children(func() {
						m3Avatar(iconBlocks, m3Badge, mc.OnPrimaryContainer, mc.PrimaryContainer)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
							ui.Text(connectedAppDisplayName(app)).Style(s.FontSize(16), s.FontWeight(500), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"))
							ui.Text(formatConnectedAppSub(app)).Style(s.FontSize(13), s.TextColor(mc.OnSurfaceVariant))
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
								m3Chip(mc, L.AssistantAppAttached(), func() s.Color { return mc.Success })
								if app.ActiveLease {
									m3Chip(mc, L.AssistantAppLease(), func() s.Color { return mc.Primary })
								}
							})
						})
					})
				})
			}
			m3ListCard(mc, "phone-assist-apps-list", rows...)
		})
	})
}

// openPhoneCreate opens Join a network or Import a configuration with
// empty fields.
func (a *App) openPhoneCreate(page string) {
	a.update(func() {
		a.createDlg, a.phone.page = &createDialog{}, page
		a.createVer++
	})
}

// phoneCreateFoot is a create page's error and its Create button.
func (a *App) phoneCreateFoot(mc m3Colors, key string, ds *createDialogSignals, busyFn func() bool, create func()) {
	ui.Show(func() bool { return ds.err.Get() != "" }, func() {
		ui.Text(ds.err).Style(s.FontSize(14), s.TextColor(mc.Error), s.Margin(0, 4, 0, 4))
	})
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
		m3Button(mc, key+"-create", L.ActionCreate(), m3Filled, busyFn, create)
	})
}

// phoneJoin is Join a network: the display name, the network's name and
// secret, and a peer to start from (createNetwork).
func (a *App) phoneJoin(mc m3Colors) {
	sig := a.sig
	busyFn := func() bool { return sig.busy.Get()["create"] }
	ui.DynamicOn(func() *createDialog {
		_ = sig.createVer.Get()
		a.mu.Lock()
		d := a.createDlg
		a.mu.Unlock()
		return d
	}, func(d *createDialog) {
		if d == nil {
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
		a.phoneScroll("phone-join", func() {
			m3Card(mc, "join-fields").Style(s.Gap(16)).Children(func() {
				m3Field(mc, "join-name", L.FieldDisplayName(), ds.name, L.CreateNamePlaceholder(), false, func() { d.name = ds.name.Peek() })
				m3Field(mc, "join-net", L.FieldNetworkName(), ds.netName, "", false, func() { d.netName = ds.netName.Peek() })
				m3Field(mc, "join-secret", L.FieldNetworkSecret(), ds.secret, "", true, func() { d.secret = ds.secret.Peek() })
				m3Field(mc, "join-peer", L.CreatePeer(), ds.peer, "tcp://public.easytier.cn:11010", false, func() { d.peer = ds.peer.Peek() })
				ui.Text(L.CreatePeerAbout()).Style(s.FontSize(12), s.TextColor(mc.OnSurfaceVariant))
				m3SwitchRow(mc, "join-relay", iconRoute, L.FieldRelayForOthers(), L.PhoneFieldRelayForOthersHint(), ds.allowRelay.Get, false, func(v bool) {
					d.allowRelay = v
				})
			})
			a.phoneCreateFoot(mc, "join-foot", ds, busyFn, a.createNetwork)
		})
	})
}

// phoneImport is Import a configuration: a display name and an EasyTier
// document, pasted or opened from a file, then Create.
func (a *App) phoneImport(mc m3Colors) {
	sig := a.sig
	busyFn := func() bool { return sig.busy.Get()["create"] }
	ui.DynamicOn(func() *createDialog {
		_ = sig.createVer.Get()
		a.mu.Lock()
		d := a.createDlg
		a.mu.Unlock()
		return d
	}, func(d *createDialog) {
		if d == nil {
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
		a.phoneScroll("phone-import", func() {
			m3Card(mc, "import-fields").Style(s.Gap(16)).Children(func() {
				m3Field(mc, "import-name", L.FieldDisplayName(), ds.name, L.CreateNamePlaceholder(), false, func() { d.name = ds.name.Peek() })
				ui.Column().Key("import-doc").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(L.PhoneImportDoc()).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(mc.OnSurfaceVariant))
					// A fixed height: the area scrolls a long document itself,
					// and Create stays reachable below it.
					ui.TextArea(ds.doc).Key("import-doc-in").Style(s.Width(s.Fill), s.Height(phoneImportDocHeight), s.FontSize(13)).OnChange(func() {
						d.doc = ds.doc.Peek()
					})
				})
				ui.Row().Key("import-src").Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
					m3Button(mc, "import-paste", L.PhoneActionPaste(), m3Tonal, busyFn, func() {
						go func() {
							text := mygo.Clipboard.ReadText()
							a.update(func() {
								d.doc, d.err = text, ""
								a.createVer++
							})
						}()
					})
					m3Button(mc, "import-open", L.ActionImport(), m3Tonal, busyFn, func() {
						a.openImportFile(d)
					})
				})
			})
			a.phoneCreateFoot(mc, "import-foot", ds, busyFn, func() { a.createImported(d) })
		})
	})
}

// openImportFile has the user choose a document and puts its text in
// Import a configuration (the name too, from the file's, when empty).
// Side effects: the system's document picker, which gives a copy.
func (a *App) openImportFile(d *createDialog) {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Title: L.ImportTitle(),
			Filters: []mygo.FileFilter{{Name: "EasyTier TOML", Extensions: []string{"toml"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		data, err := os.ReadFile(paths[0])
		a.update(func() {
			if err != nil {
				d.err = describeError(err)
				a.createVer++
				return
			}
			d.doc, d.err = string(data), ""
			if strings.TrimSpace(d.name) == "" {
				d.name = strings.TrimSuffix(paths[0][strings.LastIndexAny(paths[0], `/\`)+1:], ".toml")
			}
			a.createVer++
		})
	}()
}

// createImported creates an EasyTier network from Import a
// configuration's document (submitCreate; the daemon checks it).
func (a *App) createImported(d *createDialog) {
	a.mu.Lock()
	name, doc := strings.TrimSpace(d.name), d.doc
	a.mu.Unlock()
	switch {
	case name == "":
		a.update(func() { d.err = L.CreateMissingName(); a.createVer++ })
	case strings.TrimSpace(doc) == "":
		a.update(func() { d.err = L.PhoneImportMissing(); a.createVer++ })
	default:
		a.update(func() { d.err = ""; a.createVer++ })
		a.submitCreate(name, doc)
	}
}

// phoneAddTailscale adds a Tailscale network named after the engine
// (numbered when the name is taken) and opens its sign-in
// (createTailscale): the device name and the way to sign in are chosen
// there.
func (a *App) phoneAddTailscale() {
	a.mu.Lock()
	var names []string
	for _, n := range a.networks {
		names = append(names, n.Name)
	}
	a.mu.Unlock()
	name := "Tailscale"
	for i := 2; slices.Contains(names, name); i++ {
		name = fmt.Sprintf("Tailscale %d", i)
	}
	d := createDialog{engine: 1, name: name}
	a.update(func() {
		a.createDlg = &d
		a.createVer++
	})
	a.createTailscale(d)
}

// phoneSignIn is a Tailscale network's sign-in full screen, as the
// desktop's dialog (signInView): the device name and the browser or an
// auth key; then the link while the browser is used; then the account.
func (a *App) phoneSignIn(mc m3Colors) {
	c, sig := ui.Current(), a.sig
	closeFn := func() { a.update(func() { a.signDlg = nil }) }
	titleFn := func() string {
		_ = sig.signDlgVer.Get()
		a.mu.Lock()
		d := a.signDlg
		var n localapi.NetworkStatus
		if d != nil {
			n, _ = a.networkByID(d.network)
		}
		a.mu.Unlock()
		if d == nil {
			return ""
		}
		name := d.name
		if name == "" {
			if netSt, ok := a.netStatusSig(d.network); ok {
				name = netSt.Name
			} else {
				name = n.Name
			}
		}
		return L.SignInTitle(name)
	}
	m3TopBar(mc, titleFn, func() {
		m3IconButton("phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, s.Transparent, closeFn)
	}, nil)

	status := func(key string, icon *ui.SVG, title, about string, spin bool) {
		m3Card(mc, key).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(m3Pad), s.Align(s.Center)).Children(func() {
				m3Avatar(icon, 48, mc.OnPrimaryContainer, mc.PrimaryContainer)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Text(title).Style(s.FontSize(18), s.FontWeight(500), s.TextColor(mc.OnSurface))
					if about != "" {
						ui.Text(about).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
					}
				})
				if spin {
					ui.Spinner()
				}
			})
		})
	}
	buttons := func(key string, body func()) {
		ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.Wrap(true)).Children(body)
	}

	ui.DynamicOn(func() *signIn {
		_ = sig.signDlgVer.Get()
		a.mu.Lock()
		d := a.signDlg
		a.mu.Unlock()
		return d
	}, func(d *signIn) {
		if d == nil {
			return
		}
		ds := d.ensureSignals()
		first := true
		ui.Watch(sig.signDlgVer.Get, func(_, _ uint64) {
			if first {
				first = false
				return
			}
			a.mu.Lock()
			d.syncToSignals()
			a.mu.Unlock()
		})
		stageFn := func() string {
			phase := ds.phase.Get()
			apvSig := ds.approval.Get()
			netSt, _ := a.netStatusSig(d.network)
			acct := netSt.Tailscale
			done := phase == signDone || phase == signBrowser && acct != nil && acct.State == "Running"
			finishing := done && (acct == nil || acct.LoginName == "")
			approval := phase == signBrowser && (apvSig || acct != nil && acct.State == "NeedsMachineAuth")
			switch {
			case finishing:
				return "finishing"
			case done:
				return "done"
			case phase == signBrowser && approval:
				return "approval"
			case phase == signBrowser:
				return "browser"
			default:
				return "form"
			}
		}

		a.phoneScroll("phone-signin", func() {
			ui.DynamicOn(stageFn, func(stage string) {
				switch stage {
				case "finishing":
					status("signin-done", iconCheck, L.SignInFinishing(), "", true)
				case "done":
					ui.Dynamic(func() {
						netSt, _ := a.netStatusSig(d.network)
						acct := netSt.Tailscale
						if acct != nil {
							status("signin-done", iconCheck, L.SignInDone(), L.SignInDoneAbout(acct.LoginName, acct.Tailnet), false)
						}
					})
					buttons("signin-done-foot", func() {
						m3Button(mc, "signin-close", L.ActionClose(), m3Filled, false, closeFn)
					})
				case "approval":
					status("signin-wait", iconExternal, L.SignInDone(), L.SignInApproval(), false)
					buttons("signin-wait-foot", func() {
						m3Button(mc, "signin-close", L.ActionClose(), m3Filled, false, closeFn)
					})
				case "browser":
					status("signin-wait", iconExternal, L.SignInWaiting(), L.SignInWaitingAbout(), true)
					ui.Show(func() bool { return ds.url.Get() != "" }, func() {
						ui.Text(ds.url).Style(s.FontSize(12), s.TextColor(mc.OnSurfaceVariant), s.Margin(0, 4, 0, 4)).Selectable()
					})
					buttons("signin-wait-foot", func() {
						noURL := func() bool { return ds.url.Get() == "" }
						m3Button(mc, "signin-copy", L.ActionCopyLink(), m3Text, noURL, func() {
							u := ds.url.Peek()
							c.WriteClipboard(u)
							a.showToast(L.Copied(L.SignInLink()), false)
						})
						m3Button(mc, "signin-open", L.ActionOpenBrowser(), m3Filled, noURL, func() {
							url := ds.url.Peek()
							go func() { _ = mygo.Shell.OpenExternal(url) }()
						})
					})
				default:
					workingFn := func() bool { return ds.phase.Get() == signWorking }
					ui.Text(L.PhoneSignInAbout()).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant), s.Margin(0, 4, 0, 4))
					m3Card(mc, "signin-fields").Style(s.Gap(16)).Children(func() {
						m3Field(mc, "signin-host", L.FieldTSHostname(), ds.host, L.PhoneFieldHostnamePlaceholder(), false, func() { d.host = ds.host.Peek() })
						ui.Text(L.PhoneTSHostnameAbout()).Style(s.FontSize(12), s.TextColor(mc.OnSurfaceVariant))
						ui.Text(L.SignInMethod()).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(mc.OnSurfaceVariant))
						m3Segmented(mc, "signin-method", ds.method, func() { d.method = ds.method.Peek() }, L.SignInBrowser(), L.SignInAuthKey())
						ui.Show(func() bool { return ds.method.Get() == 1 }, func() {
							m3Field(mc, "signin-key", L.FieldAuthKey(), ds.key, "tskey-auth-…", true, func() { d.key = ds.key.Peek() })
							ui.Text(L.FieldAuthKeyAbout()).Style(s.FontSize(12), s.TextColor(mc.OnSurfaceVariant))
						})
					})
					ui.Show(func() bool { return ds.control.Get() != "" }, func() {
						ui.Text(func() string { return L.PhoneSignInControlWarn(ds.control.Get()) }).Style(s.FontSize(14), s.TextColor(mc.Warning), s.Margin(0, 4, 0, 4))
					})
					labelFn := func() string {
						if workingFn() {
							return L.ActionSigningIn()
						}
						return L.ActionSignIn()
					}
					goDisabledFn := func() bool {
						missingKey := ds.method.Get() == 1 && strings.TrimSpace(ds.key.Get()) == ""
						return workingFn() || !ds.loaded.Get() || missingKey
					}
					buttons("signin-foot", func() {
						ui.Show(workingFn, func() { ui.Spinner() })
						m3Button(mc, "signin-go", labelFn, m3Filled, goDisabledFn, func() {
							a.startSignIn(d)
						})
					})
				}
			})
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(s.FontSize(14), s.TextColor(mc.Error), s.Margin(0, 4, 0, 4))
			})
		})
	})
}

// phoneAbout shows the app and EasyTier versions, Tailscale interface, source
// code, the license of what the app includes, and the design's credit.
func (a *App) phoneAbout(mc m3Colors) {
	man, _ := third_party.EasyTier()
	bundled := man.BundledFor("android")
	etSource := man.SourceFor("android")
	open := func(url string) { go func() { _ = mygo.Shell.OpenExternal(url) }() }
	const source = "https://github.com/YuanZhe-99/Easytier-MyGo"
	a.phoneScroll("phone-about", func() {
		m3ListCard(mc, "about-app",
			func() {
				m3ListRow(mc, "about-version", iconNetwork, appTitle+" "+version.Version, L.AboutVersions(bundled), false, nil)
			},
			func() {
				api := localapi.TailscaleContract()
				m3ListRow(mc, "about-ts", iconTailnet, L.SettingsTailscale(), L.TSInApp(api.Version, api.Reference), false, nil)
			},
			func() {
				m3ListRow(mc, "about-source", iconExternal, L.AboutSource(), strings.TrimPrefix(source, "https://"), true, func() {
					open(source)
				})
			},
			func() {
				m3ListRow(mc, "about-et-source", iconExternal, L.AboutEasyTierSource(), strings.TrimPrefix(etSource, "https://"), true, func() {
					open(etSource)
				})
			},
		)
		m3ListCard(mc, "about-credits",
			func() {
				m3ListRow(mc, "about-license", iconFile, L.AboutLicenseTitle(), L.AboutLicenseAndroid(), false, nil)
			},
			func() {
				m3ListRow(mc, "about-design", iconHeart, L.AboutDesignTitle(), L.AboutDesign(), false, nil)
			},
		)
	})
}
