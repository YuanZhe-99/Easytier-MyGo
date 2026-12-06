package gui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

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
	loaded    bool
	loading   bool
	pol       phonehost.Policy
	alwaysOn  bool
	lockdown  bool
	locAccess string
	// apps are the phone's apps, read when their sheet opens (nil: not
	// read yet).
	apps []phonehost.App
	// note is the trusted Wi-Fi sheet's message ("" none).
	note string
}

// loadPhoneVPN reads the VPN settings off the UI thread.
// Side effects: fills a.phone.vpn through a.update.
func (a *App) loadPhoneVPN() {
	a.mu.Lock()
	busy := a.phone.vpn.loading
	a.phone.vpn.loading = true
	a.mu.Unlock()
	if busy {
		return
	}
	go func() {
		pol := phonehost.GetPolicy()
		on, lock := phonehost.AlwaysOn()
		loc := phonehost.LocationAccess()
		a.update(func() {
			a.phone.vpn.pol, a.phone.vpn.alwaysOn, a.phone.vpn.lockdown, a.phone.vpn.locAccess, a.phone.vpn.loaded, a.phone.vpn.loading = pol, on, lock, loc, true, false
		})
	}()
}

// setPolicy saves a changed policy and applies it.
// Side effects: phonehost.SetPolicy (a file write and a re-evaluation).
func (a *App) setPolicy(change func(p *phonehost.Policy)) {
	a.mu.Lock()
	p := a.phone.vpn.pol
	p.TrustedWiFi = slices.Clone(p.TrustedWiFi)
	p.WiFiOnly = slices.Clone(p.WiFiOnly)
	p.Outside = slices.Clone(p.Outside)
	change(&p)
	a.phone.vpn.pol = p
	a.mu.Unlock()
	go phonehost.SetPolicy(p)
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

// phoneVPNRows are the VPN section's rows of the phone's Settings.
func (a *App) phoneVPNRows(c *ui.Context, mc m3Colors) []func() {
	a.mu.Lock()
	v := a.phone.vpn
	a.mu.Unlock()
	if !v.loaded {
		a.loadPhoneVPN()
	}
	return []func(){
		func() {
			if m3ListRow(c, mc, "set-always", iconPower, L.PhoneAlwaysOn(), v.alwaysOnText(), true) {
				go phonehost.OpenSettings()
				a.update(func() { a.phone.vpn.loaded = false }) // read again on return
			}
		},
		func() {
			if m3ListRow(c, mc, "set-power", iconClock, L.PhonePowerSaving(), v.powerText(), true) {
				a.update(func() { a.phone.sheets.power = true })
			}
		},
		func() {
			if m3ListRow(c, mc, "set-wifi", iconWifi, L.PhoneTrustedWifi(), v.trustedText(), true) {
				a.update(func() { a.phone.sheets.wifi, a.phone.vpn.note = true, "" })
			}
		},
		func() {
			if m3ListRow(c, mc, "set-apps", iconPhone, L.PhoneApps(), v.appsText(), true) {
				a.update(func() { a.phone.sheets.apps = true })
				go func() {
					apps := phonehost.Apps()
					a.update(func() { a.phone.vpn.apps = apps })
				}()
			}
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
			a.update(func() { a.phone.vpn.note = L.PhoneTrustedWifiNoName() })
			return
		}
		a.trustWiFi(ssid)
	}()
}

// trustWiFi adds a Wi-Fi name to the trusted ones (once, ignoring case).
func (a *App) trustWiFi(ssid string) {
	a.update(func() { a.phone.vpn.note = "" })
	a.setPolicy(func(p *phonehost.Policy) {
		if !slices.ContainsFunc(p.TrustedWiFi, func(s string) bool { return strings.EqualFold(s, ssid) }) {
			p.TrustedWiFi = append(p.TrustedWiFi, ssid)
		}
	})
}

// phoneVPNSheets are the trusted Wi-Fi and apps sheets
// (phoneState.sheets).
func (a *App) phoneVPNSheets(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	v := a.phone.vpn
	a.mu.Unlock()
	s := &a.phone.sheets // the UI thread's alone (phoneSheets)
	mobile.Sheet(c, &s.wifi, mobile.SheetOptions{Detents: []float32{0.6, 0.92}, Label: L.PhoneTrustedWifi()}, func() {
		ui.Scroll(c.Key("wifi-scroll")).FillWidth().Grow(1).Basis(0).MinHeight(0).Children(func() {
			ui.Column(c.Key("wifi-col")).FillWidth().Gap(m3Pad).Padding(m3Pad, m3Pad, m3Pad, m3Pad).Children(func() {
				ui.Text(c, L.PhoneTrustedWifi()).FontSize(22).TextColor(mc.OnSurface)
				ui.Text(c, L.PhoneTrustedWifiAbout()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				if v.lockdown {
					ui.Text(c, L.PhoneTrustedWifiLockdown()).FontSize(14).TextColor(mc.Error)
				} else if v.alwaysOn {
					ui.Text(c, L.PhoneTrustedWifiAlwaysOn()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				}
				if (v.alwaysOn || len(v.pol.TrustedWiFi) > 0) && v.locAccess != "" && v.locAccess != "background" {
					m3Card(c, mc, "wifi-bg-warn").Children(func() {
						ui.Text(c, L.PhoneTrustedWifiBgWarn()).FontSize(13).TextColor(mc.Error)
						if m3Button(c, mc, "wifi-bg-fix", L.PhoneTrustedWifiBgFix(), m3Tonal, false) {
							go func() {
								ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
								acc := phonehost.AskBackgroundLocation(ctx)
								cancel()
								a.update(func() { a.phone.vpn.locAccess = acc })
							}()
						}
					})
				}
				if len(v.pol.TrustedWiFi) == 0 {
					ui.Text(c, L.PhoneTrustedWifiNone()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				}
				var rows []func()
				for _, ssid := range v.pol.TrustedWiFi {
					rows = append(rows, func() {
						ui.Row(c.Key("wifi-"+ssid)).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Padding(8, m3Pad, 8, m3Pad).Children(func() {
							m3Avatar(c, iconWifi, 36, mc.OnSecondaryContainer, mc.SecondaryContainer)
							ui.Text(c, ssid).FontSize(16).TextColor(mc.OnSurface).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if m3Button(c, mc, "wifi-rm-"+ssid, L.ActionRemove(), m3Text, false) {
								a.setPolicy(func(p *phonehost.Policy) {
									p.TrustedWiFi = slices.DeleteFunc(p.TrustedWiFi, func(s string) bool { return s == ssid })
								})
							}
						})
					})
				}
				if len(rows) > 0 {
					m3ListCard(c, mc, "wifi-list", rows...)
				}
				if v.note != "" {
					ui.Text(c, v.note).FontSize(14).TextColor(mc.Error)
				}
				if m3Button(c, mc, "wifi-add", L.PhoneTrustedWifiAdd(), m3Filled, false) {
					a.addTrustedWiFi("")
				}
				ui.Text(c, L.PhoneTrustedWifiNameAbout()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				ui.Row(c.Key("wifi-name-row")).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						m3Field(c, mc, "wifi-name", L.PhoneTrustedWifiName(), &s.wifiName, "", false)
					})
					if m3Button(c, mc, "wifi-name-add", L.PhoneAdd(), m3Tonal, strings.TrimSpace(s.wifiName) == "") {
						a.addTrustedWiFi(s.wifiName)
						s.wifiName = ""
					}
				})
				back := !v.pol.TrustedStayOff
				m3ListCard(c, mc, "wifi-resume-card", func() {
					if m3SwitchRow(c, mc, "wifi-resume", iconWifi, L.PhoneTrustedWifiResume(), L.PhoneTrustedWifiResumeAbout(), &back) {
						a.setPolicy(func(p *phonehost.Policy) { p.TrustedStayOff = !back })
					}
				})
			})
		})
	})
	mobile.Sheet(c, &s.power, mobile.SheetOptions{Detents: []float32{0.55}, Label: L.PhonePowerSaving()}, func() {
		ui.Scroll(c.Key("power-scroll")).FillWidth().Grow(1).Basis(0).MinHeight(0).Children(func() {
			ui.Column(c.Key("power-col")).FillWidth().Gap(m3Pad).Padding(m3Pad, m3Pad, m3Pad, m3Pad).Children(func() {
				ui.Text(c, L.PhonePowerSaving()).FontSize(22).TextColor(mc.OnSurface)
				ui.Text(c, L.PhonePowerSavingAbout()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				awake := v.pol.KeepAwake
				m3ListCard(c, mc, "power-awake-card", func() {
					if m3SwitchRow(c, mc, "power-awake", iconPower, L.PhonePowerSavingKeepAwake(), L.PhonePowerSavingKeepAwakeAbout(), &awake) {
						a.setPolicy(func(p *phonehost.Policy) { p.KeepAwake = awake })
					}
				})
				eff := v.pol.IdleMinutes
				if eff <= 0 {
					eff = 5
				}
				ui.Row(c.Key("power-mins")).FillWidth().Gap(8).Wrap().Children(func() {
					for _, mins := range []int{1, 3, 5, 15} {
						kind := m3Tonal
						if !v.pol.KeepAwake && eff == mins {
							kind = m3Filled
						}
						if m3Button(c, mc, "power-min-"+strconv.Itoa(mins), L.PhonePowerSavingMinutes(mins), kind, v.pol.KeepAwake) {
							m := mins
							a.setPolicy(func(p *phonehost.Policy) {
								p.KeepAwake = false
								p.IdleMinutes = m
							})
						}
					}
				})
			})
		})
	})
	mobile.Sheet(c, &s.apps, mobile.SheetOptions{Detents: []float32{0.92}, Label: L.PhoneApps()}, func() {
		ui.Column(c.Key("apps-head")).FillWidth().Shrink(0).Gap(8).Padding(m3Pad, m3Pad, 8, m3Pad).Children(func() {
			ui.Text(c, L.PhoneApps()).FontSize(22).TextColor(mc.OnSurface)
			ui.Text(c, L.PhoneAppsAbout()).FontSize(14).TextColor(mc.OnSurfaceVariant)
			if v.apps == nil {
				ui.Row(c.Key("apps-loading")).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c)
					ui.Text(c, L.PhoneAppsLoading()).FontSize(14).TextColor(mc.OnSurfaceVariant)
				})
			}
		})
		if v.apps == nil {
			return
		}
		ui.Scroll(c.Key("apps-scroll")).FillWidth().Grow(1).Basis(0).MinHeight(0).Padding(0, m3Pad, m3Pad, m3Pad).Children(func() {
			ui.Column(c.Key("apps-col")).FillWidth().Children(func() {
				for _, app := range v.apps {
					ui.Row(c.Key("app-"+app.Package)).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Padding(8, 0, 8, 0).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, app.Label).FontSize(16).TextColor(mc.OnSurface).SingleLine().Ellipsis("…")
							ui.Text(c, app.Package).FontSize(12).TextColor(mc.OnSurfaceVariant).SingleLine().Ellipsis("…")
						})
						in := !slices.Contains(v.pol.Outside, app.Package)
						if mobile.Switch(c.Key("app-sw-"+app.Package), &in).Label(app.Label).Changed() {
							a.setPolicy(func(p *phonehost.Policy) {
								p.Outside = slices.DeleteFunc(p.Outside, func(s string) bool { return s == app.Package })
								if !in {
									p.Outside = append(p.Outside, app.Package)
								}
							})
						}
					})
				}
			})
		})
	})
}

// phoneRelayRow renders a prominent EasyTier toggle on a phone network screen
// to allow or disable relaying data traffic for other nodes (off by default).
func (a *App) phoneRelayRow(c *ui.Context, mc m3Colors, n localapi.NetworkStatus) {
	a.mu.Lock()
	busy := a.busy["relay-"+n.ID]
	stale := a.stale()
	a.mu.Unlock()
	m3Card(c, mc, "net-relay").Children(func() {
		ui.Row(c).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Children(func() {
			m3Avatar(c, iconRoute, 40, mc.OnSecondaryContainer, mc.SecondaryContainer)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, L.FieldRelayForOthers()).FontSize(16).TextColor(mc.OnSurface)
				ui.Text(c, L.PhoneFieldRelayForOthersHint()).FontSize(13).TextColor(mc.OnSurfaceVariant)
			})
			on := !n.RelayDisabled
			if mobile.Switch(c.Key("net-relay-sw"), &on).Label(L.FieldRelayForOthers()).Disabled(busy || stale).Changed() {
				a.setEasyTierRelay(n.ID, on)
			}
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

// phoneWiFiOnlyRow is a network's "Wi-Fi only" switch.
func (a *App) phoneWiFiOnlyRow(c *ui.Context, mc m3Colors, n localapi.NetworkStatus) {
	a.mu.Lock()
	v := a.phone.vpn
	a.mu.Unlock()
	if !v.loaded {
		a.loadPhoneVPN()
	}
	m3Card(c, mc, "net-wifi-only").Children(func() {
		ui.Row(c).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Children(func() {
			m3Avatar(c, iconWifi, 40, mc.OnSecondaryContainer, mc.SecondaryContainer)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, L.PhoneWifiOnly()).FontSize(16).TextColor(mc.OnSurface)
				ui.Text(c, L.PhoneWifiOnlyAbout()).FontSize(13).TextColor(mc.OnSurfaceVariant)
			})
			on := slices.Contains(v.pol.WiFiOnly, n.ID)
			if mobile.Switch(c.Key("net-wifi-only-sw"), &on).Label(L.PhoneWifiOnly()).Changed() {
				a.setPolicy(func(p *phonehost.Policy) {
					p.WiFiOnly = slices.DeleteFunc(p.WiFiOnly, func(s string) bool { return s == n.ID })
					if on {
						p.WiFiOnly = append(p.WiFiOnly, n.ID)
					}
				})
			}
		})
	})
}
