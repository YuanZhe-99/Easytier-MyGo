package gui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// assistantSummary projects the live App Network Assistant status into
// plain-language UI fields without exposing internal socket paths or hashes.
type assistantSummary struct {
	label     string
	col       s.Color
	dot       s.Color
	enabled   bool
	ready     bool
	userspace bool
	fallback  bool
	connected int
	leases    int
	dataplane localapi.AppDataplane
	apps      []localapi.ConnectedApp
	errMsg    string
}

// deviceNodeID returns this device's unified 4x4 formatted NodeID from Info
// (falling back to Computers.Self when provided), or "" if unavailable.
func deviceNodeID(info localapi.Info, comp *localapi.Computers) string {
	if id := localapi.FormatNodeID(info.NodeID); id != "" {
		return id
	}
	if comp != nil {
		if id := localapi.FormatNodeID(comp.Self); id != "" {
			return id
		}
	}
	return ""
}

// evalAssistant derives the localized App Network Assistant status, indicator
// color, active transport mode, and connected sibling apps from daemon state.
// Inputs: cn holds the current connection snapshot; st holds persisted settings.
// Returns: an assistantSummary ready for Desktop, Tray, and Android views.
func evalAssistant(cn connSnap, st localapi.Settings) assistantSummary {
	k := tok()
	if !cn.connected || cn.stale {
		return assistantSummary{
			label: L.StateUnknown(),
			col:   k.muted,
			dot:   s.Palette.TextMuted,
		}
	}
	as := cn.info.AppAssistant
	enabled := st.AppBridgeEnabled()
	if as != nil {
		enabled = as.Enabled
	}
	out := assistantSummary{
		enabled:   enabled,
		userspace: st.AndroidUserspaceHub,
	}
	if as != nil {
		out.ready = as.Ready
		out.dataplane = as.Dataplane
		out.userspace = out.userspace || as.AndroidUserspaceHub || as.Dataplane == localapi.DataplaneAndroidUserspace || as.VPNRevokedFallback
		out.fallback = as.VPNRevokedFallback
		out.connected = max(as.ConnectedCount, len(as.Apps))
		out.leases = as.ActiveLeases
		out.apps = as.Apps
		out.errMsg = strings.TrimSpace(as.Error)
	}
	switch {
	case !enabled:
		out.label = L.AssistantStatusOff()
		out.col, out.dot = k.muted, s.Palette.TextMuted
	case out.errMsg != "":
		out.label = L.AssistantStatusError()
		out.col, out.dot = k.warn, warnDot
	case out.connected > 0:
		out.label = L.AssistantStatusConnected(out.connected)
		out.col, out.dot = k.good, goodDot
		out.ready = true
	case as == nil || as.Ready:
		out.label = L.AssistantStatusReady()
		out.col, out.dot = k.good, goodDot
		out.ready = true
	default:
		out.label = L.AssistantStatusError()
		out.col, out.dot = k.warn, warnDot
	}
	return out
}

// assistantDataplaneLabel translates a wire AppDataplane value into everyday
// language for Settings views.
func assistantDataplaneLabel(dp localapi.AppDataplane) string {
	switch dp {
	case localapi.DataplaneTUN:
		return L.AssistantModeTUN()
	case localapi.DataplaneUserspaceSOCKS5:
		return L.AssistantModeProxy()
	case localapi.DataplaneAndroidVPN:
		return L.AssistantModeAndroidVPN()
	case localapi.DataplaneAndroidUserspace:
		return L.AssistantModeAndroidUserspace()
	case localapi.DataplaneStandby:
		return L.AssistantModeStandby()
	case localapi.DataplaneOff:
		return L.AssistantStatusOff()
	default:
		return ""
	}
}

// connectedAppDisplayName returns the human-readable name for an attached
// sibling MyGo application.
func connectedAppDisplayName(app localapi.ConnectedApp) string {
	if name := strings.TrimSpace(app.AppName); name != "" {
		return name
	}
	if id := strings.TrimSpace(app.AppID); id != "" {
		return friendlyName(id)
	}
	return L.StateUnknown()
}

// formatPeerServiceBadge returns a concise user-facing badge name for a
// registered MyGo application service without exposing internal IDs or hashes.
func formatPeerServiceBadge(svc localapi.PeerService) string {
	if name := strings.TrimSpace(svc.AppName); name != "" {
		return name
	}
	if name := strings.TrimSpace(svc.Service); name != "" {
		return friendlyName(name)
	}
	return ""
}

// peerServiceBadges returns the deduplicated list of user-facing service badge
// labels advertised by a verified MyGo peer.
func peerServiceBadges(svcs []localapi.PeerService) []string {
	var out []string
	for _, svc := range svcs {
		label := formatPeerServiceBadge(svc)
		if label == "" || slices.Contains(out, label) {
			continue
		}
		out = append(out, label)
	}
	return out
}

// formatConnectedAppSub describes the services and ports registered by an
// attached sibling MyGo app in plain language, never surfacing raw socket
// paths, PIDs, or UIDs.
func formatConnectedAppSub(app localapi.ConnectedApp) string {
	if len(app.Services) == 0 {
		return L.AssistantAppNoServices()
	}
	parts := make([]string, 0, len(app.Services))
	for _, svc := range app.Services {
		name := strings.TrimSpace(svc.Service)
		if name == "" {
			name = formatPeerServiceBadge(svc)
		}
		var item string
		switch {
		case name != "" && svc.Port > 0:
			item = L.AssistantServicePort(name, strconv.Itoa(int(svc.Port)))
		case name != "":
			item = name
		case svc.Port > 0:
			item = fmt.Sprintf(":%d", svc.Port)
		}
		if len(svc.Protos) > 0 && item != "" {
			upper := make([]string, 0, len(svc.Protos))
			for _, pr := range svc.Protos {
				if p := strings.ToUpper(strings.TrimSpace(pr)); p != "" {
					upper = append(upper, p)
				}
			}
			if len(upper) > 0 {
				item += " (" + strings.Join(upper, "/") + ")"
			}
		}
		if item != "" {
			parts = append(parts, item)
		}
	}
	if len(parts) == 0 {
		return L.AssistantAppNoServices()
	}
	return strings.Join(parts, " · ")
}

// copyNodeID copies a formatted 4x4 NodeID to the system clipboard and displays
// a confirmation toast.
// Side effects: writes to clipboard and triggers toast notification.
func (a *App) copyNodeID(raw string) {
	c := ui.Current()
	formatted := localapi.FormatNodeID(raw)
	if formatted == "" {
		return
	}
	c.WriteClipboard(formatted)
	a.update(func() { a.setToast(L.NodeIDCopied(), false) })
}

// setAppAssistant saves an updated App Network Assistant setting to the daemon
// and refreshes the live AppAssistantStatus snapshot immediately.
// Side effects: sends RequestSettingsSet and RequestAppAssistant to the daemon.
func (a *App) setAppAssistant(change func(*localapi.Settings)) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	st := a.settingsCopy()
	change(&st)
	a.update(func() { a.busy["assistant"] = true })
	go func() {
		resp, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &st})
		var assist *localapi.AppAssistantStatus
		if err == nil {
			if ar, aerr := c.Do(a.ctx, localapi.Request{Type: localapi.RequestAppAssistant}); aerr == nil && ar != nil {
				assist = ar.AppAssistant
			}
		}
		a.update(func() {
			delete(a.busy, "assistant")
			if err != nil {
				a.setToast(describeError(err), true)
				return
			}
			if resp != nil && resp.Settings != nil {
				a.settings = *resp.Settings
			}
			if assist != nil {
				a.info.AppAssistant = assist
			}
		})
	}()
}

// nodeIDRow appends a settings row displaying this device's 4x4 NodeID with a
// one-click Copy action and toast confirmation.
func (a *App) nodeIDRow(r *rows, key, about, nodeID string) {
	r.Row(key, iconIDCard, L.NodeIDLabel(), about, func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			text := nodeID
			col := s.Palette.Text
			if text == "" {
				text = L.NodeIDUnavailable()
				col = s.Palette.TextMuted
			}
			ui.Box().Style(
				s.Padding(4, 10), s.Radius(7), s.Background(tileBackground()),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Text(text).Style(
					s.FontSize(sizeSmall), s.FontWeight(s.Bold), s.FontFeatures("tnum"),
					s.TextColor(col), s.NoWrap(true),
				).Selectable()
			})
			ui.Button(L.ActionCopy()).Key(key + "-copy").Disabled(nodeID == "").OnClick(func() {
				a.copyNodeID(nodeID)
			})
		})
	})
}

// assistantPage renders Settings › App Network Assistant: this device's 4x4
// Node ID with one-click copy, the master enable switch, live transport mode,
// and currently connected sibling MyGo applications.
func (a *App) assistantPage() {
	sig, k := a.sig, tok()
	pageColumn("set-assistant", pageColumnW, func() {
		pageIntro(L.SettingsAssistant(), L.SettingsAssistantAbout())
		ui.Dynamic(func() {
			r := a.settingsRows()
			cn := sig.conn.Get()
			stSet := sig.settings.Get()
			busy := sig.busy.Get()["assistant"]
			as := evalAssistant(cn, stSet)

			if !cn.connected {
				ui.Box().Style(s.Height(14))
				callout("assist-offline", k.warn, iconAlert, msgNotConnected(), nil)
			}

			r.Section("assist-device", L.SectionThisDevice(), nil, func(r *rows) {
				a.nodeIDRow(r, "assist-node-id", L.NodeIDAbout(), deviceNodeID(cn.info, nil))
			})

			aside := func() {
				pill(as.label, as.col)
			}
			r.Section("assist-ctrl", L.SettingsAssistant(), aside, func(r *rows) {
				enabled := ui.NewSignal(stSet.AppBridgeEnabled())
				r.Row("assist-enable", iconBlocks, L.AssistantEnableTitle(), L.AssistantEnableAbout(), func() {
					ui.Switch(enabled, "").Key("assist-enable-sw").Label(L.AssistantEnableTitle()).Disabled(busy || !cn.connected).OnChange(func() {
						v := enabled.Peek()
						a.setAppAssistant(func(st *localapi.Settings) { st.SetAppBridge(v) })
					})
				})
				if as.enabled && cn.connected && !cn.stale {
					if dp := assistantDataplaneLabel(as.dataplane); dp != "" {
						about := ""
						if as.leases > 0 {
							about = L.PhoneAssistantLeasesActive(as.leases)
						}
						r.Row("assist-mode", iconLink, L.AssistantModeLabel(), about, func() {
							ui.Text(dp).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
						})
					}
				}
			})

			if as.enabled && as.errMsg != "" {
				ui.Box().Style(s.Height(14))
				callout("assist-err", k.warn, iconAlert, as.errMsg, nil)
			}

			r.Section("assist-apps", L.SectionConnectedApps(), nil, func(r *rows) {
				if !cn.connected || cn.stale {
					r.Row("assist-apps-unknown", iconUnplug, L.NoDataTitle(), L.NoDataBody(), nil)
					return
				}
				if !as.enabled {
					r.Row("assist-apps-disabled", iconBlocks, L.AssistantStatusOff(), L.AssistantOffHelp(), nil)
					return
				}
				if len(as.apps) == 0 {
					r.Row("assist-apps-empty", iconBlocks, L.AssistantNoAppsTitle(), L.AssistantNoAppsAbout(), nil)
					return
				}
				for _, app := range as.apps {
					app := app
					r.Row("assist-app-"+app.AppID, iconBlocks, connectedAppDisplayName(app), formatConnectedAppSub(app), func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							if app.ActiveLease {
								pill(L.AssistantAppLease(), s.Palette.Accent)
							}
							pill(L.AssistantAppAttached(), k.good)
						})
					})
				}
			})
		})
	})
}

// sidebarAssistantChip renders a compact, clickable App Network Assistant
// readiness badge at the bottom of the full desktop sidebar.
func (a *App) sidebarAssistantChip() {
	sig := a.sig
	eval := func() assistantSummary {
		return evalAssistant(sig.conn.Get(), sig.settings.Get())
	}
	tip := func() string {
		as := eval()
		base := L.SettingsAssistant() + " — " + as.label
		if id := deviceNodeID(sig.conn.Get().info, nil); id != "" {
			return base + "\n" + L.NodeIDLabel() + ": " + id
		}
		return base
	}
	ui.ButtonBase().Key("sb-assistant").Style(
		s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Radius(8), s.Padding(0, 10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(tileBackground()),
		s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(L.SettingsAssistant()).Tooltip(tip).OnClick(func() {
		a.openSettings(setAssistant)
	}).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.Width(runDot), s.Height(runDot), s.Radius(runDot/2), s.NoShrink(true),
				s.Background(func() s.Color { return eval().dot }))
			ui.Text(L.AssistantShort()).Style(
				s.FontSize(sizeSmall), s.FontWeight(500), s.TextColor(s.Palette.Text),
				s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
			ui.Text(func() string { return eval().label }).Style(
				s.FontSize(sizeSmall), s.TextColor(func() s.Color {
					as := eval()
					if as.connected > 0 {
						return as.col
					}
					return s.Palette.TextMuted
				}),
				s.NoWrap(true), s.NoShrink(true),
			)
		})
	})
}

// topAssistantButton renders a compact icon button with a live status dot for
// the desktop icon rail and top tab bar, opening Settings › App Network Assistant.
func (a *App) topAssistantButton(key string, rail bool) {
	sig := a.sig
	eval := func() assistantSummary {
		return evalAssistant(sig.conn.Get(), sig.settings.Get())
	}
	tip := func() string {
		as := eval()
		return L.SettingsAssistant() + " — " + as.label
	}
	sz := paneButton
	rad := float32(7)
	if rail {
		sz = railButton
		rad = 9
	}
	active := func() bool {
		return sig.settingsOpen.Get() && sig.settingsAt.Get() == setAssistant
	}
	ui.ButtonBase().Key(key).Group().Style(
		s.Width(sz), s.Height(sz), s.Radius(rad), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.When(active, s.Background(s.Palette.SurfaceHover)),
	).Label(L.SettingsAssistant()).Tooltip(tip).OnClick(func() {
		a.openSettings(setAssistant)
	}).Children(func() {
		ui.Box().Style(s.Width(navIconSize+2), s.Height(navIconSize+2), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Icon(iconBlocks).Style(
				s.Width(navIconSize), s.Height(navIconSize),
				s.TextColor(s.Palette.TextMuted),
				s.GroupHover(s.TextColor(s.Palette.Text)),
				s.When(active, s.TextColor(s.Palette.Text)),
			)
			ui.Box().Style(
				s.Position(s.Absolute), s.Right(-2), s.Bottom(-2),
				s.Width(tabDot), s.Height(tabDot), s.Radius(tabDot/2),
				s.BorderWidth(1.5), s.BorderColor(windowBase()),
				s.Background(func() s.Color { return eval().dot }),
			)
		})
	})
}
