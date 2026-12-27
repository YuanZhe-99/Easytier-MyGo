package gui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// phoneVPN is what the phone's VPN settings show, read from the VPN
// module and the phone's settings file (doc/en-us/android.md,
// "Lifecycle").
type phoneVPN struct {
	loaded         bool
	loading        bool
	pol            phonehost.Policy
	link           phonehost.Link
	alwaysOn       bool
	lockdown       bool
	locAccess      string
	batteryIgnored bool
	// apps are the phone's apps, read when their sheet opens (nil: not
	// read yet).
	apps []phonehost.App
	// note is the trusted Wi-Fi sheet's message ("" none).
	note string
}

// phonePolicyIO supplies the host operations for the phone settings view.
type phonePolicyIO struct {
	read           func() phonehost.Policy
	write          func(phonehost.Policy) bool
	begin          func() phonehost.ManualRequest
	consent        func(context.Context) bool
	stopAll        func()
	batteryIgnored func() bool
	powerStats     func() *phonehost.PowerStats
	requestBattery func()
	link           func() phonehost.Link
	// The view lock orders user actions. One writer drains the queue off the UI thread.
	edits      []func(*phonehost.Policy)
	generation uint64
}

// loadPhoneVPN reads the VPN, link/charging, and battery optimization settings off the UI thread.
// Side effects: fills a.phone.vpn through a.update.
func (a *App) loadPhoneVPN() {
	a.mu.Lock()
	busy := a.phone.vpn.loading
	version := a.policyIO.generation
	reading := len(a.policyIO.edits) == 0
	readFn := a.policyIO.read
	battFn := a.policyIO.batteryIgnored
	linkFn := a.policyIO.link
	a.phone.vpn.loading = true
	a.mu.Unlock()
	if busy {
		return
	}
	go func() {
		var pol phonehost.Policy
		if readFn != nil {
			pol = readFn()
		}
		var link phonehost.Link
		if linkFn != nil {
			link = linkFn()
		}
		on, lock := phonehost.AlwaysOn()
		loc := phonehost.LocationAccess()
		batt := true
		if battFn != nil {
			batt = battFn()
		}
		a.update(func() {
			if reading && version == a.policyIO.generation {
				a.phone.vpn.pol = pol
			}
			a.phone.vpn.link = link
			a.phone.vpn.alwaysOn, a.phone.vpn.lockdown, a.phone.vpn.locAccess, a.phone.vpn.batteryIgnored, a.phone.vpn.loaded, a.phone.vpn.loading = on, lock, loc, batt, true, false
			a.phoneVPNVer++
		})
	}()
}

// requestIgnoreBatteryOptimizations launches Android's battery optimization
// exemption prompt (or OEM fallback settings) and marks phone VPN state to
// refresh upon returning to the app.
func (a *App) requestIgnoreBatteryOptimizations() {
	a.mu.Lock()
	req := a.policyIO.requestBattery
	a.mu.Unlock()
	if req != nil {
		req()
	}
	a.update(func() { a.phone.vpn.loaded = false })
}

// setPolicy previews and queues an edit. The callback must only change its argument.
func (a *App) setPolicy(change func(p *phonehost.Policy)) {
	var start bool
	a.update(func() {
		a.phone.vpn.pol = editedPolicy(a.phone.vpn.pol, change)
		a.policyIO.generation++
		a.policyIO.edits = append(a.policyIO.edits, change)
		start = len(a.policyIO.edits) == 1
		a.phoneVPNVer++
	})
	if start {
		go a.savePhonePolicies()
	}
}

// editedPolicy isolates editable slices from published views and earlier requests.
func editedPolicy(p phonehost.Policy, change func(*phonehost.Policy)) phonehost.Policy {
	p.TrustedWiFi = slices.Clone(p.TrustedWiFi)
	p.WiFiOnly = slices.Clone(p.WiFiOnly)
	p.NoPassiveInbound = slices.Clone(p.NoPassiveInbound)
	p.Outside = slices.Clone(p.Outside)
	p.Inside = slices.Clone(p.Inside)
	change(&p)
	return p
}

// savePhonePolicies applies each queued edit to current disk state and reports failed writes.
func (a *App) savePhonePolicies() {
	for {
		a.mu.Lock()
		change := a.policyIO.edits[0]
		a.mu.Unlock()
		p := editedPolicy(a.policyIO.read(), change)
		saved := a.policyIO.write(p)
		if !saved {
			p = a.policyIO.read()
		}
		var done bool
		a.update(func() {
			a.policyIO.edits = slices.Delete(a.policyIO.edits, 0, 1)
			done = len(a.policyIO.edits) == 0
			if !saved {
				a.setToast(L.ToastVpnSaveFailed(), true)
			}
			if done {
				a.phone.vpn.pol = p
				a.phoneVPNVer++
			}
		})
		if done {
			return
		}
	}
}

// alwaysOnText is the Always-on row's state.
func (v phoneVPN) alwaysOnText() string {
	switch {
	case v.lockdown:
		return L.PhoneAlwaysOnLockdown()
	case v.alwaysOn:
		return L.PhoneAlwaysOnOn()
	}
	return L.PhoneAlwaysOnAbout()
}

// trustedText is the trusted Wi-Fi row's subtitle.
func (v phoneVPN) trustedText() string {
	if len(v.pol.TrustedWiFi) == 0 {
		return L.PhoneTrustedWifiAbout()
	}
	return strings.Join(v.pol.TrustedWiFi, ", ")
}

// appsText is the apps row's subtitle.
func (v phoneVPN) appsText() string {
	if len(v.pol.Outside) == 0 {
		return L.PhoneAppsAll()
	}
	return L.PhoneAppsOutside(len(v.pol.Outside))
}

func (v phoneVPN) powerText() string {
	if v.pol.KeepAwake {
		return L.PhonePowerSavingKeepAwake()
	}
	mins := v.pol.IdleMinutes
	if mins <= 0 {
		mins = 5
	}
	return L.PhonePowerSavingStandbyAfter(mins)
}

// inboundPowerText returns the localized label for the active InboundPowerMode.
func (v phoneVPN) inboundPowerText() string {
	return inboundPowerLabel(v.pol.EffectiveInboundPower())
}

// inboundPowerLabel maps an InboundPowerMode to its localized option title.
func inboundPowerLabel(mode phonehost.InboundPowerMode) string {
	switch mode {
	case phonehost.InboundPowerAlways:
		return L.PhoneInboundPowerAlways()
	case phonehost.InboundPowerSleep:
		return L.PhoneInboundPowerSleep()
	default:
		return L.PhoneInboundPowerWiFiOrCharging()
	}
}

// inboundPowerAbout maps an InboundPowerMode to its localized option subtitle.
func inboundPowerAbout(mode phonehost.InboundPowerMode) string {
	switch mode {
	case phonehost.InboundPowerAlways:
		return L.PhoneInboundPowerAlwaysAbout()
	case phonehost.InboundPowerSleep:
		return L.PhoneInboundPowerSleepAbout()
	default:
		return L.PhoneInboundPowerWiFiOrChargingAbout()
	}
}

// evalPhonePowerTier computes the live 3-tier power state from current
// networks, App Network Assistant state, and phone VPN policy/link state.
func evalPhonePowerTier(nets []localapi.NetworkStatus, as assistantSummary, v phoneVPN) phonehost.PowerTierState {
	var hasRunning, hasStandby, hasExit, acceptsInbound bool
	for _, n := range nets {
		if !n.Run || n.State == localapi.StateStopped {
			continue
		}
		if n.State == localapi.StateStandby {
			hasStandby = true
			continue
		}
		hasRunning = true
		acceptsInbound = acceptsInbound || !slices.Contains(v.pol.NoPassiveInbound, n.ID)
		if n.ExitNode != nil && (n.ExitNode.State == localapi.ExitNodeActive || n.ExitNode.ActingAsExit) {
			hasExit = true
		}
	}
	hasRegServices := false
	for _, app := range as.apps {
		if len(app.Services) > 0 {
			hasRegServices = true
			break
		}
	}
	return phonehost.EvaluatePowerTier(phonehost.PowerTierInput{
		Policy:                v.pol,
		Link:                  v.link,
		HasRunning:            hasRunning,
		HasStandby:            hasStandby,
		HasExitRoute:          hasExit,
		HasActiveLeases:       as.leases > 0,
		HasRegisteredServices: hasRegServices && (!hasRunning || acceptsInbound),
	})
}

// powerTierTitle returns the localized heading for one Android power tier.
func powerTierTitle(tier localapi.PowerTier) string {
	switch tier {
	case localapi.PowerTierPassiveInbound:
		return L.PhonePowerTier2Label()
	case localapi.PowerTierStandby:
		return L.PhonePowerTier3Label()
	default:
		return L.PhonePowerTier1Label()
	}
}

// powerTierReasonText translates a PowerTierReason into plain localized prose.
func powerTierReasonText(reason phonehost.PowerTierReason, idleMins int) string {
	if idleMins <= 0 {
		idleMins = 5
	}
	switch reason {
	case phonehost.PowerReasonTrustedWiFi:
		return L.PhonePowerReasonTrustedWiFi()
	case phonehost.PowerReasonActiveLease:
		return L.PhonePowerReasonActiveLease()
	case phonehost.PowerReasonKeepAwake:
		return L.PhonePowerReasonKeepAwake()
	case phonehost.PowerReasonExitNode:
		return L.PhonePowerReasonExitNode()
	case phonehost.PowerReasonActiveCellularWait:
		return L.PhonePowerReasonActiveCellularWait()
	case phonehost.PowerReasonActiveIdlePending:
		return L.PhonePowerReasonActiveIdlePending(idleMins)
	case phonehost.PowerReasonPassiveWiFi:
		return L.PhonePowerReasonPassiveWiFi()
	case phonehost.PowerReasonPassiveCharging:
		return L.PhonePowerReasonPassiveCharging()
	case phonehost.PowerReasonPassiveAlways:
		return L.PhonePowerReasonPassiveAlways()
	case phonehost.PowerReasonStandbyCellular:
		return L.PhonePowerReasonStandbyCellular()
	case phonehost.PowerReasonStandbyPolicySleep:
		return L.PhonePowerReasonStandbyPolicySleep()
	case phonehost.PowerReasonStandbyIdle:
		return L.PhonePowerReasonStandbyIdle()
	default:
		return L.PhonePowerReasonNone()
	}
}

// phoneVPNRows are the VPN section's rows of the phone's Settings.
func (a *App) phoneVPNRows(mc m3Colors) []func() {
	sig := a.sig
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
	return []func(){
		func() {
			m3ListRow(mc, "set-always", iconPower, L.PhoneAlwaysOn(), func() string { return vpnFn().alwaysOnText() }, true, func() {
				go phonehost.OpenSettings()
				a.update(func() { a.phone.vpn.loaded = false }) // read again on return
			})
		},
		func() {
			m3ListRow(mc, "set-power", iconClock, L.PhonePowerSaving(), func() string { return vpnFn().powerText() }, true, func() {
				a.update(func() { a.phone.sheets.power = true })
			})
		},
		func() {
			m3ListRow(mc, "set-wifi", iconWifi, L.PhoneTrustedWifi(), func() string { return vpnFn().trustedText() }, true, func() {
				a.update(func() {
					a.phone.sheets.wifi, a.phone.vpn.note = true, ""
					a.phoneVPNVer++
				})
			})
		},
		func() {
			m3ListRow(mc, "set-apps", iconPhone, L.PhoneApps(), func() string { return vpnFn().appsText() }, true, func() {
				a.update(func() { a.phone.sheets.apps = true })
				go func() {
					apps := phonehost.Apps()
					a.update(func() {
						a.phone.vpn.apps = apps
						a.phoneVPNVer++
					})
				}()
			})
		},
	}
}

// addTrustedWiFi adds a Wi-Fi by name, or the one the phone uses when
// name is empty, asking for the location permission its name needs.
func (a *App) addTrustedWiFi(name string) {
	if name = strings.TrimSpace(name); name != "" {
		a.trustWiFi(name)
		return
	}
	go func() {
		ssid := phonehost.CurrentWiFi()
		if ssid == "" {
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
			if phonehost.AskLocation(ctx) {
				ssid = phonehost.CurrentWiFi()
			}
			cancel()
		}
		if ssid == "" {
			a.update(func() {
				a.phone.vpn.note = L.PhoneTrustedWifiNoName()
				a.phoneVPNVer++
			})
			return
		}
		a.trustWiFi(ssid)
	}()
}

// trustWiFi adds a Wi-Fi name to the trusted ones (once, ignoring case).
func (a *App) trustWiFi(ssid string) {
	a.update(func() {
		a.phone.vpn.note = ""
		a.phoneVPNVer++
	})
	a.setPolicy(func(p *phonehost.Policy) {
		if !slices.ContainsFunc(p.TrustedWiFi, func(s string) bool { return strings.EqualFold(s, ssid) }) {
			p.TrustedWiFi = append(p.TrustedWiFi, ssid)
		}
	})
}

// phoneVPNSheets are the trusted Wi-Fi and apps sheets
// (phoneState.sheets).
func (a *App) phoneVPNSheets(mc m3Colors) {
	sig := a.sig
	vpnFn := func() phoneVPN {
		_ = sig.phoneVPNVer.Get()
		a.mu.Lock()
		v := a.phone.vpn
		a.mu.Unlock()
		return v
	}
	phoneSheetOverlay(sig.phoneSheets.wifi, func() { a.update(func() { a.phone.sheets.wifi = false }) }, mobile.SheetOptions{Detents: []float32{0.6, 0.92}, Label: L.PhoneTrustedWifi()}, func() {
		ui.ScrollView().Key("wifi-scroll").Style(style.Width(style.Fill), style.Grow(1), style.Basis(0), style.MinHeight(0)).Children(func() {
			ui.Column().Key("wifi-col").Style(style.Width(style.Fill), style.Gap(m3Pad), style.Padding(m3Pad, m3Pad, m3Pad, m3Pad)).Children(func() {
				ui.Text(L.PhoneTrustedWifi()).Style(style.FontSize(22), style.TextColor(mc.OnSurface))
				ui.Text(L.PhoneTrustedWifiAbout()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				ui.Dynamic(func() {
					v := vpnFn()
					if v.lockdown {
						ui.Text(L.PhoneTrustedWifiLockdown()).Style(style.FontSize(14), style.TextColor(mc.Error))
					} else if v.alwaysOn {
						ui.Text(L.PhoneTrustedWifiAlwaysOn()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
					}
					if (v.alwaysOn || len(v.pol.TrustedWiFi) > 0) && v.locAccess != "" && v.locAccess != "background" {
						m3Card(mc, "wifi-bg-warn").Children(func() {
							ui.Text(L.PhoneTrustedWifiBgWarn()).Style(style.FontSize(13), style.TextColor(mc.Error))
							m3Button(mc, "wifi-bg-fix", L.PhoneTrustedWifiBgFix(), m3Tonal, false, func() {
								go func() {
									ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
									acc := phonehost.AskBackgroundLocation(ctx)
									cancel()
									a.update(func() {
										a.phone.vpn.locAccess = acc
										a.phoneVPNVer++
									})
								}()
							})
						})
					}
					if len(v.pol.TrustedWiFi) == 0 {
						ui.Text(L.PhoneTrustedWifiNone()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
					} else {
						var rows []func()
						for _, item := range v.pol.TrustedWiFi {
							ssid := item
							rows = append(rows, func() {
								ui.Row().Key("wifi-"+ssid).Style(style.Width(style.Fill), style.Gap(m3Pad), style.Align(style.Center), style.Padding(8, m3Pad, 8, m3Pad)).Children(func() {
									m3Avatar(iconWifi, 36, mc.OnSecondaryContainer, mc.SecondaryContainer)
									ui.Text(ssid).Style(style.FontSize(16), style.TextColor(mc.OnSurface), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
									m3Button(mc, "wifi-rm-"+ssid, L.ActionRemove(), m3Text, false, func() {
										a.setPolicy(func(p *phonehost.Policy) {
											p.TrustedWiFi = slices.DeleteFunc(p.TrustedWiFi, func(s string) bool { return s == ssid })
										})
									})
								})
							})
						}
						m3ListCard(mc, "wifi-list", rows...)
					}
					if v.note != "" {
						ui.Text(v.note).Style(style.FontSize(14), style.TextColor(mc.Error))
					}
				})
				m3Button(mc, "wifi-add", L.PhoneTrustedWifiAdd(), m3Filled, false, func() {
					a.addTrustedWiFi("")
				})
				ui.Text(L.PhoneTrustedWifiNameAbout()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				ui.Row().Key("wifi-name-row").Style(style.Width(style.Fill), style.Gap(8), style.Align(style.End)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
						m3Field(mc, "wifi-name", L.PhoneTrustedWifiName(), sig.phoneSheets.wifiName, "", false, func() {
							a.update(func() { a.phone.sheets.wifiName = sig.phoneSheets.wifiName.Peek() })
						})
					})
					m3Button(mc, "wifi-name-add", L.PhoneAdd(), m3Tonal, func() bool {
						return strings.TrimSpace(sig.phoneSheets.wifiName.Get()) == ""
					}, func() {
						name := sig.phoneSheets.wifiName.Peek()
						a.addTrustedWiFi(name)
						a.update(func() { a.phone.sheets.wifiName = "" })
					})
				})
				m3ListCard(mc, "wifi-resume-card", func() {
					m3SwitchRow(mc, "wifi-resume", iconWifi, L.PhoneTrustedWifiResume(), L.PhoneTrustedWifiResumeAbout(), func() bool {
						return !vpnFn().pol.TrustedStayOff
					}, false, func(back bool) {
						a.setPolicy(func(p *phonehost.Policy) { p.TrustedStayOff = !back })
					})
				})
			})
		})
	})
	phoneSheetOverlay(sig.phoneSheets.power, func() { a.update(func() { a.phone.sheets.power = false }) }, mobile.SheetOptions{Detents: []float32{0.68}, Label: L.PhonePowerSaving()}, func() {
		ui.ScrollView().Key("power-scroll").Style(style.Width(style.Fill), style.Grow(1), style.Basis(0), style.MinHeight(0)).Children(func() {
			ui.Column().Key("power-col").Style(style.Width(style.Fill), style.Gap(m3Pad), style.Padding(m3Pad, m3Pad, m3Pad, m3Pad)).Children(func() {
				ui.Text(L.PhonePowerSaving()).Style(style.FontSize(22), style.TextColor(mc.OnSurface))
				ui.Text(L.PhonePowerSavingAbout()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				m3ListCard(mc, "power-awake-card", func() {
					m3SwitchRow(mc, "power-awake", iconPower, L.PhonePowerSavingKeepAwake(), L.PhonePowerSavingKeepAwakeAbout(), func() bool {
						return vpnFn().pol.KeepAwake
					}, false, func(awake bool) {
						a.setPolicy(func(p *phonehost.Policy) { p.KeepAwake = awake })
					})
				})
				ui.Dynamic(func() {
					v := vpnFn()
					eff := v.pol.IdleMinutes
					if eff <= 0 {
						eff = 5
					}
					ui.Row().Key("power-mins").Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
						for _, item := range []int{1, 3, 5, 15} {
							mins := item
							kind := m3Tonal
							if !v.pol.KeepAwake && eff == mins {
								kind = m3Filled
							}
							m3Button(mc, "power-min-"+strconv.Itoa(mins), L.PhonePowerSavingMinutes(mins), kind, v.pol.KeepAwake, func() {
								a.setPolicy(func(p *phonehost.Policy) {
									p.KeepAwake = false
									p.IdleMinutes = mins
								})
							})
						}
					})
				})
				m3ListCard(mc, "power-inbound-card", func() {
					m3ListRow(mc, "power-inbound-row", iconBlocks, L.PhoneInboundPowerTitle(), func() string { return vpnFn().inboundPowerText() }, true, func() {
						a.update(func() {
							a.phone.sheets.power = false
							a.phone.sheets.inboundPower = true
						})
					})
				})
			})
		})
	})
	phoneSheetOverlay(sig.phoneSheets.inboundPower, func() { a.update(func() { a.phone.sheets.inboundPower = false }) }, mobile.SheetOptions{Detents: []float32{0.66, 0.88}, Label: L.PhoneInboundPowerTitle()}, func() {
		ui.ScrollView().Key("inbound-power-scroll").Style(style.Width(style.Fill), style.Grow(1), style.Basis(0), style.MinHeight(0)).Children(func() {
			ui.Column().Key("inbound-power-col").Style(style.Width(style.Fill), style.Gap(m3Pad), style.Padding(m3Pad, m3Pad, m3Pad, m3Pad)).Children(func() {
				ui.Text(L.PhoneInboundPowerTitle()).Style(style.FontSize(22), style.TextColor(mc.OnSurface))
				ui.Text(L.PhoneInboundPowerAbout()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				modes := []phonehost.InboundPowerMode{
					phonehost.InboundPowerWiFiOrCharging,
					phonehost.InboundPowerAlways,
					phonehost.InboundPowerSleep,
				}
				rows := make([]func(), 0, len(modes))
				for _, m := range modes {
					mode := m
					rows = append(rows, func() {
						selectedFn := func() bool { return vpnFn().pol.EffectiveInboundPower() == mode }
						row := ui.Row().Key("inbound-opt-"+string(mode)).Style(
							style.Width(style.Fill), style.MinHeight(72), style.Padding(12, m3Pad),
							style.Gap(12), style.Align(style.Center), style.Overflow(style.Clip),
							style.When(selectedFn, style.Background(mc.SecondaryContainer.Alpha(0.45))),
						).Label(inboundPowerLabel(mode)).OnClick(func() {
							a.setPolicy(func(p *phonehost.Policy) { p.InboundPower = mode })
							a.update(func() { a.phone.sheets.inboundPower = false })
						})
						mobile.Ink(row)
						row.Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
								ui.Text(inboundPowerLabel(mode)).Style(
									style.FontSize(15),
									style.FontWeight(func() style.Weight {
										if selectedFn() {
											return 600
										}
										return 500
									}),
									style.TextColor(mc.OnSurface),
								)
								ui.Text(inboundPowerAbout(mode)).Style(style.FontSize(13), style.TextColor(mc.OnSurfaceVariant))
							})
							ui.Show(selectedFn, func() {
								ui.Icon(iconCheck).Style(style.Width(20), style.Height(20), style.NoShrink(true), style.TextColor(mc.PrimaryText))
							})
						})
					})
				}
				m3ListCard(mc, "inbound-power-list", rows...)
			})
		})
	})
	phoneSheetOverlay(sig.phoneSheets.apps, func() { a.update(func() { a.phone.sheets.apps = false }) }, mobile.SheetOptions{Detents: []float32{0.92}, Label: L.PhoneApps()}, func() {
		ui.Column().Key("apps-head").Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(8), style.Padding(m3Pad, m3Pad, 8, m3Pad)).Children(func() {
			ui.Text(L.PhoneApps()).Style(style.FontSize(22), style.TextColor(mc.OnSurface))
			ui.Text(L.PhoneAppsAbout()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
			ui.Show(func() bool { return vpnFn().apps == nil }, func() {
				ui.Row().Key("apps-loading").Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Spinner()
					ui.Text(L.PhoneAppsLoading()).Style(style.FontSize(14), style.TextColor(mc.OnSurfaceVariant))
				})
			})
		})
		ui.Show(func() bool { return vpnFn().apps != nil }, func() {
			ui.ScrollView().Key("apps-scroll").Style(style.Width(style.Fill), style.Grow(1), style.Basis(0), style.MinHeight(0), style.Padding(0, m3Pad, m3Pad, m3Pad)).Children(func() {
				ui.Column().Key("apps-col").Style(style.Width(style.Fill)).Children(func() {
					ui.For(func() []phonehost.App { return vpnFn().apps }, func(app phonehost.App) string { return app.Package }, func(app phonehost.App) {
						ui.Row().Key("app-"+app.Package).Style(style.Width(style.Fill), style.Gap(m3Pad), style.Align(style.Center), style.Padding(8, 0, 8, 0)).Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
								ui.Text(app.Label).Style(style.FontSize(16), style.TextColor(mc.OnSurface), style.SingleLine(true), style.Ellipsis("…"))
								ui.Text(app.Package).Style(style.FontSize(12), style.TextColor(mc.OnSurfaceVariant), style.SingleLine(true), style.Ellipsis("…"))
							})
							syncMobileSwitch(func() bool {
								return !slices.Contains(vpnFn().pol.Outside, app.Package)
							}, app.Label, func(in bool) {
								a.setPolicy(func(p *phonehost.Policy) {
									p.Outside = slices.DeleteFunc(p.Outside, func(s string) bool { return s == app.Package })
									if !in {
										p.Outside = append(p.Outside, app.Package)
									}
								})
							}).Key("app-sw-" + app.Package)
						})
					})
				})
			})
		})
	})
}

// phoneRelayRow renders a prominent EasyTier toggle on a phone network screen
// to allow or disable relaying data traffic for other nodes (off by default).
func (a *App) phoneRelayRow(mc m3Colors, id string) {
	sig := a.sig
	busyFn := func() bool {
		return sig.busy.Get()["relay-"+id] || sig.conn.Get().stale
	}
	m3Card(mc, "net-relay").Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(m3Pad), style.Align(style.Center)).Children(func() {
			m3Avatar(iconRoute, 40, mc.OnSecondaryContainer, mc.SecondaryContainer)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Text(L.FieldRelayForOthers()).Style(style.FontSize(16), style.TextColor(mc.OnSurface))
				ui.Text(L.PhoneFieldRelayForOthersHint()).Style(style.FontSize(13), style.TextColor(mc.OnSurfaceVariant))
			})
			syncMobileSwitch(func() bool {
				n, ok := a.netStatusSig(id)
				return !ok || !n.RelayDisabled
			}, L.FieldRelayForOthers(), func(on bool) {
				a.setEasyTierRelay(id, on)
			}).Key("net-relay-sw").Disabled(busyFn)
		})
	})
}

// setEasyTierRelay writes flags.disable_relay_data on an EasyTier network's
// document and applies the change off the UI thread.
func (a *App) setEasyTierRelay(id string, allow bool) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	busyKey := "relay-" + id
	a.update(func() { a.busy[busyKey] = true })
	go func() {
		defer a.update(func() { delete(a.busy, busyKey) })
		resp, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		if err != nil {
			a.showToast(describeError(err), true)
			return
		}
		updated, err := configdoc.SetBool(resp.Config.Text, "flags.disable_relay_data", !allow)
		if err != nil {
			a.showToast(describeError(err), true)
			return
		}
		if _, err := c.Do(a.ctx, localapi.Request{
			Type:     localapi.RequestConfigSave,
			Network:  id,
			Text:     updated,
			Expected: resp.Config.Revision,
		}); err != nil {
			a.showToast(describeError(err), true)
			return
		}
		if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestApply, Network: id}); err != nil {
			a.showToast(describeError(err), true)
			return
		}
		a.showToast(L.ToastApplied(), false)
	}()
}

// phoneNetworkPolicyRows controls physical link and passive wake policy for one network.
func (a *App) phoneNetworkPolicyRows(mc m3Colors, id string) {
	sig := a.sig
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
	m3ListCard(mc, "net-link-policy", func() {
		m3SwitchRow(mc, "net-wifi-only", iconWifi, L.PhoneWifiOnly(), L.PhoneWifiOnlyAbout(), func() bool {
			return slices.Contains(vpnFn().pol.WiFiOnly, id)
		}, false, func(on bool) {
			a.setPolicy(func(p *phonehost.Policy) {
				p.WiFiOnly = slices.DeleteFunc(p.WiFiOnly, func(s string) bool { return s == id })
				if on {
					p.WiFiOnly = append(p.WiFiOnly, id)
				}
			})
		})
	}, func() {
		m3SwitchRow(mc, "net-passive-inbound", iconBlocks, L.PhoneNetworkInbound(), L.PhoneNetworkInboundAbout(), func() bool {
			return !slices.Contains(vpnFn().pol.NoPassiveInbound, id)
		}, false, func(on bool) {
			a.setPolicy(func(p *phonehost.Policy) {
				p.NoPassiveInbound = slices.DeleteFunc(p.NoPassiveInbound, func(s string) bool { return s == id })
				if !on {
					p.NoPassiveInbound = append(p.NoPassiveInbound, id)
				}
			})
		})
	})
}
