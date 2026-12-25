package gui

import (
	"runtime"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	sharedtray "github.com/YuanZhe-99/MyGo-UI/tray"
)

// trayPanelSurface returns the root container style for the desktop tray quick
// panel: transparent over macOS NSPopover vibrancy, solid surface on Windows 11
// (where DWM draws rounded corners, hairline border and shadow), and a rounded
// bordered surface elsewhere (Linux and view tests).
func trayPanelSurface(vibrant bool, goos string) s.Attr {
	return sharedtray.TrayPanelSurface(vibrant, goos, trayPanelW, trayPanelPad, trayPanelRadius)
}

// trayPanelView renders the desktop tray quick panel (doc/en-us/gui.md, "Tray"):
// aggregate status with live throughput, quick exit-node or Fusion proxy info,
// per-network toggles and one-click IP copy, and Open/Disconnect/Quit actions.
func (a *App) trayPanelView() {
	ts := a.initTraySignals()
	ui.Current().SetThemes(desktopLightTheme, desktopDarkTheme)
	c := ui.Current()
	k := tok()
	c.Root().Style(s.Background(s.Transparent))
	vibrant := c.Vibrancy()

	copiedKey := ui.NewSignal("")
	var cancelCopy func()
	cancelCopyTimer := func() {
		if cancelCopy != nil {
			cancelCopy()
			cancelCopy = nil
		}
	}
	ui.OnCleanup(cancelCopyTimer)
	copyWithFeedback := func(key, text string) {
		if text == "" {
			return
		}
		c.WriteClipboard(text)
		copiedKey.Set(key)
		cancelCopyTimer()
		cancelCopy = c.After(1500*time.Millisecond, func() {
			cancelCopy = nil
			if copiedKey.Peek() == key {
				copiedKey.Set("")
			}
		})
	}

	closeAndFocus := func() {
		a.Focus()
	}

	wordFn, runColFn := runStateOf(ts.conn, ts.prefs, ts.settings)

	type aggStatus struct {
		connected      int
		running        int
		failed         bool
		stale          bool
		daemonOn       bool
		rx, tx         float64
		exitNet        string
		exitPeer       string
		proxyAddr      string
		assistantApps  int
		assistantNames string
	}
	aggFn := func() aggStatus {
		cn := ts.conn.Get()
		nets := ts.networks.Get()
		var st aggStatus
		st.daemonOn = cn.connected
		st.stale = !cn.connected || cn.stale
		for _, n := range nets {
			if n.Run {
				st.running++
			}
			if !st.stale {
				if n.State == localapi.StateConnected {
					st.connected++
					st.rx += n.RxRate
					st.tx += n.TxRate
				}
				if n.State == localapi.StateFailed || n.Error != "" {
					st.failed = true
				}
				if n.ExitNode != nil && n.ExitNode.State == localapi.ExitNodeActive {
					st.exitNet = n.Name
					if n.ExitNode.ActiveHostname != "" {
						st.exitPeer = friendlyName(n.ExitNode.ActiveHostname)
					} else if n.ExitNode.ActiveIP != "" {
						st.exitPeer = n.ExitNode.ActiveIP
					}
				}
			}
		}
		if !st.stale && cn.info.Fusion != nil && cn.info.Fusion.Active && cn.info.Fusion.Ingress == "proxy" {
			st.proxyAddr = cn.info.Fusion.ProxyAddr
		}
		if !st.stale && cn.info.AppAssistant != nil && cn.info.AppAssistant.Enabled {
			as := cn.info.AppAssistant
			st.assistantApps = max(as.ConnectedCount, len(as.Apps))
			if len(as.Apps) > 0 {
				var names []string
				for _, ap := range as.Apps {
					if name := connectedAppDisplayName(ap); name != "" && !slices.Contains(names, name) {
						names = append(names, name)
					}
				}
				if len(names) > 0 {
					st.assistantNames = joinDot(names)
				}
			}
		}
		return st
	}

	ui.Column().Key("tray-panel").Style(s.Dynamic(func() s.Attr {
		return trayPanelSurface(vibrant.Get(), runtime.GOOS)
	})).Children(func() {
		// Header: app name + run mode dot/label + Open & Settings icon buttons.
		ui.Row().Key("tray-head").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(appTitle).Style(s.FontSize(sizeBody), s.FontWeight(600), s.SingleLine(true))
					ui.Show(func() bool {
						cn := ts.conn.Get()
						return cn.connected && !cn.stale && cn.info.Fusion != nil && cn.info.Fusion.Active
					}, func() {
						pill(L.NetworkModeFusionShort(), s.Palette.Accent)
					})
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(runDot), s.Height(runDot), s.Radius(runDot/2), s.Background(runColFn))
					ui.Text(wordFn).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
			})
			trayIconBtn("tray-open-btn", iconExternal, L.TrayShow(), closeAndFocus)
			trayIconBtn("tray-settings-btn", iconSettings, L.PageSettings(), func() {
				a.openSettings(setGeneral)
				a.Focus()
			})
		})

		// Aggregate status & live throughput card.
		ui.Row().Key("tray-summary").Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Radius(trayPanelRowRad),
			s.Background(tileBackground()), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(s.Width(runDot), s.Height(runDot), s.Radius(runDot/2), s.NoShrink(true), s.Background(func() s.Color {
				st := aggFn()
				switch {
				case !st.daemonOn || st.stale:
					return k.warn
				case st.failed:
					return k.bad
				case st.connected > 0:
					return k.good
				case st.running > 0:
					return k.warn
				default:
					return k.muted
				}
			}))
			ui.Text(func() string {
				st := aggFn()
				switch {
				case !st.daemonOn:
					return L.TrayDisconnected()
				case st.stale:
					return L.NoDataTitle()
				case st.connected == 0:
					return L.TrayNoneConnected()
				default:
					return L.TrayConnected(st.connected)
				}
			}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(sizeSmall), s.FontWeight(500), s.SingleLine(true), s.Ellipsis("…"))
			ui.Show(func() bool {
				st := aggFn()
				return !st.stale && st.connected > 0
			}, func() {
				ui.Row().Key("tray-rates").Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
						ui.Icon(iconDownload).Style(s.Width(12), s.Height(12), s.TextColor(k.download))
						ui.Text(func() string { return formatRate(aggFn().rx) }).Style(
							s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.FontFeatures("tnum"), s.SingleLine(true),
						)
					})
					ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
						ui.Icon(iconUpload).Style(s.Width(12), s.Height(12), s.TextColor(k.upload))
						ui.Text(func() string { return formatRate(aggFn().tx) }).Style(
							s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.FontFeatures("tnum"), s.SingleLine(true),
						)
					})
				})
			})
		})

		// Optional active exit node quick strip.
		ui.Show(func() bool { return aggFn().exitNet != "" }, func() {
			ui.Row().Key("tray-exit-strip").Style(
				s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(trayPanelRowRad),
				s.Background(s.Palette.Accent.Alpha(0.10)), s.Align(s.Center),
			).Children(func() {
				ui.Icon(iconExit).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.Accent))
				ui.Text(func() string {
					st := aggFn()
					if st.exitPeer != "" {
						return L.SidebarExitTag() + " · " + st.exitPeer
					}
					return L.SidebarExitTag() + " · " + st.exitNet
				}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(sizeSmall), s.SingleLine(true), s.Ellipsis("…"))
				ui.ButtonBase().Key("tray-exit-off").Style(
					s.Padding(2, 8), s.Radius(6),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).OnClick(func() {
					a.do("exit", localapi.Request{Type: localapi.RequestExitSet, Exit: &localapi.ExitChoice{}}, "", nil)
				}).Children(func() {
					ui.Text(L.TrayTurnOff()).Style(s.FontSize(sizeSmall), s.FontWeight(500), s.TextColor(s.Palette.Accent))
				})
			})
		})

		// Optional Fusion proxy quick copy strip (No privileges Fusion mode).
		ui.Show(func() bool { return aggFn().proxyAddr != "" }, func() {
			ui.Row().Key("tray-proxy-strip").Style(
				s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(trayPanelRowRad),
				s.Background(tileBackground()), s.Align(s.Center),
			).Children(func() {
				ui.Icon(iconSplit).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string { return L.TrayProxyLabel() + " · " + aggFn().proxyAddr }).Style(
					s.Grow(1), s.MinWidth(0), s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted),
					s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.ButtonBase().Key("tray-proxy-copy").Label(L.TrayCopyProxy()).Tooltip(L.TrayCopyProxy()).Style(
					s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).OnClick(func() {
					copyWithFeedback("proxy", aggFn().proxyAddr)
				}).Children(func() {
					ui.DynamicOn(func() bool { return copiedKey.Get() == "proxy" }, func(copied bool) {
						if copied {
							ui.Icon(iconCheck).Style(s.Width(13), s.Height(13), s.TextColor(k.good))
						} else {
							ui.Icon(iconCopy).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted))
						}
					})
				})
			})
		})

		// Optional App Network Assistant summary strip when sibling apps are attached.
		ui.Show(func() bool { return aggFn().assistantApps > 0 }, func() {
			btn := ui.ButtonBase().Key("tray-assistant-strip").Style(
				s.Width(s.Fill), s.Padding(7, 10), s.Radius(trayPanelRowRad),
				s.Background(k.good.Alpha(0.10)),
				s.Hover(s.Background(k.good.Alpha(0.16))),
			).Label(func() string { return L.TrayAssistantSummary(aggFn().assistantApps) }).OnClick(func() {
				a.openSettings(setAssistant)
				a.Focus()
			})
			btn.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Icon(iconBlocks).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(k.good))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(func() string { return L.TrayAssistantSummary(aggFn().assistantApps) }).Style(
							s.FontSize(sizeSmall), s.FontWeight(500), s.TextColor(s.Palette.Text),
							s.SingleLine(true), s.Ellipsis("…"),
						)
						ui.Show(func() bool { return aggFn().assistantNames != "" }, func() {
							ui.Text(func() string { return aggFn().assistantNames }).Style(
								s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted),
								s.SingleLine(true), s.Ellipsis("…"),
							)
						})
					})
					ui.Icon(iconChevronRight).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				})
			})
		})

		// Scrollable network list.
		ui.DynamicOn(func() bool { return len(ts.networks.Get()) == 0 }, func(empty bool) {
			if empty {
				ui.Column().Key("tray-empty").Style(
					s.Width(s.Fill), s.Padding(16, 12), s.Gap(8), s.Align(s.Center),
				).Children(func() {
					ui.Text(L.EmptyTitle()).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted))
					ui.PrimaryButton(L.ActionAddNetwork()).Key("tray-add-net").OnClick(func() {
						a.openCreate()
						a.Focus()
					})
				})
				return
			}
			ui.ScrollView().Key("tray-nets-scroll").Style(s.Width(s.Fill), s.MaxHeight(trayPanelListH)).Children(func() {
				ui.Column().Key("tray-nets").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.For(func() []string {
						ordered := orderNetworks(ts.networks.Get(), ts.prefs.Get().NetworkOrder)
						ids := make([]string, len(ordered))
						for i, n := range ordered {
							ids[i] = n.ID
						}
						return ids
					}, func(id string) string { return id }, func(id string) {
						a.trayPanelNetworkRow(ts, id, copiedKey, copyWithFeedback)
					})
				})
			})
		})

		// Footer: Open main window, optional Disconnect all, Quit.
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
		ui.Row().Key("tray-foot").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.ButtonBase().Key("tray-foot-open").Style(
				s.Padding(5, 8), s.Radius(6), s.NoShrink(true),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Tooltip(L.TrayShow()).OnClick(closeAndFocus).Children(func() {
				ui.Text(L.TrayOpenWindow()).Style(s.FontSize(sizeSmall), s.FontWeight(500), s.TextColor(s.Palette.Accent), s.SingleLine(true))
			})
			ui.Spacer()
			ui.Show(func() bool {
				st := aggFn()
				return !st.stale && st.running > 0
			}, func() {
				ui.ButtonBase().Key("tray-foot-stop-all").Style(
					s.Padding(5, 8), s.Radius(6), s.NoShrink(true),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).OnClick(func() {
					a.disconnectAllNetworks()
				}).Children(func() {
					ui.Text(L.TrayDisconnectAll()).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
			})
			ui.ButtonBase().Key("tray-foot-quit").Style(
				s.Padding(5, 8), s.Radius(6), s.NoShrink(true),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Tooltip(func() string {
				if currentChoiceOf(ts.prefs, ts.settings) == choiceBackground {
					return L.TrayQuitKeep()
				}
				return L.TrayQuit()
			}).OnClick(func() {
				a.Quit(false)
			}).Children(func() {
				ui.Text(L.CloseQuit()).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
	})
}

// trayPanelNetworkRow renders one network inside the tray quick panel: tile
// with state dot, name, virtual IP or state subtitle, quick IP copy button on
// hover, and a live Connect/Disconnect switch.
func (a *App) trayPanelNetworkRow(ts *trayPanelSignals, id string, copiedKey *ui.Signal[string], copyWithFeedback func(key, text string)) {
	k := tok()
	netFn := func() (localapi.NetworkStatus, bool) { return netStatusOf(ts.networks, id) }
	staleFn := func() bool {
		cn := ts.conn.Get()
		return !cn.connected || cn.stale
	}
	busyFn := func() bool { return ts.busy.Get()["connect-"+id] }
	ipFn := func() string {
		if staleFn() {
			return ""
		}
		n, ok := netFn()
		if !ok || n.State != localapi.StateConnected {
			return ""
		}
		return shortIP(n.VirtualIPv4)
	}

	ui.Row().Key("tray-net-"+id).Group().Style(
		s.Width(s.Fill), s.Padding(7, 8), s.Gap(10), s.Radius(trayPanelRowRad), s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Children(func() {
		// Clickable network body (tile + name + subtitle) focuses that network.
		ui.Row().Key("tray-net-open-"+id).Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).OnClick(func() {
			a.selectNetwork(id)
			a.Focus()
		}).Children(func() {
			// Icon tile with corner status dot.
			ui.Box().Style(
				s.Width(netTileSize), s.Height(netTileSize), s.Radius(7), s.NoShrink(true),
				s.Background(tileBackground()), s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.DynamicOn(func() bool {
					n, _ := netFn()
					return isTailscale(n)
				}, func(ts bool) {
					ic := iconNetwork
					if ts {
						ic = iconTailnet
					}
					ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				})
				ui.Box().Style(
					s.Position(s.Absolute), s.Right(-2), s.Bottom(-2),
					s.Width(netBadgeSize), s.Height(netBadgeSize), s.Radius(netBadgeSize/2),
					s.BorderWidth(2), s.BorderColor(s.Palette.Surface),
					s.Background(func() s.Color {
						if staleFn() {
							return k.muted
						}
						n, _ := netFn()
						return stateColor(k, n.State)
					}),
				)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					ui.Text(func() string {
						n, _ := netFn()
						return n.Name
					}).Style(s.FontSize(tabTextSize), s.FontWeight(600), s.SingleLine(true), s.Ellipsis("…"))
					ui.Show(func() bool {
						if staleFn() {
							return false
						}
						n, _ := netFn()
						return n.ExitNode != nil && n.ExitNode.State == localapi.ExitNodeActive
					}, func() {
						pill(L.SidebarExitTag(), s.Palette.Accent)
					})
				})
				ui.Text(func() string {
					if staleFn() {
						return L.StateUnknown()
					}
					n, ok := netFn()
					if !ok {
						return ""
					}
					if n.State == localapi.StateConnected && n.VirtualIPv4 != "" {
						return shortIP(n.VirtualIPv4) + " · " + L.TrayPeers(n.PeerCount)
					}
					return stateLabel(n)
				}).Style(
					s.FontSize(sizeSmall), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(func() s.Color {
						if staleFn() {
							return s.Palette.TextMuted
						}
						n, _ := netFn()
						switch n.State {
						case localapi.StateFailed:
							return k.bad
						case localapi.StateDegraded:
							return k.warn
						default:
							return s.Palette.TextMuted
						}
					}),
				)
			})
		})

		// Compact copy-IP button visible on hover when connected with an address.
		ui.Show(func() bool { return ipFn() != "" }, func() {
			ui.ButtonBase().Key("tray-net-copy-"+id).Label(L.PeerCopyIP()).Tooltip(L.PeerCopyIP()).Style(
				s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(tileBackground())),
			).OnClick(func() {
				copyWithFeedback("net-"+id, ipFn())
			}).Children(func() {
				ui.DynamicOn(func() bool { return copiedKey.Get() == "net-"+id }, func(copied bool) {
					if copied {
						ui.Icon(iconCheck).Style(s.Width(copyIconSz), s.Height(copyIconSz), s.TextColor(k.good))
					} else {
						ui.Icon(iconCopy).Style(s.Width(copyIconSz), s.Height(copyIconSz), s.TextColor(s.Palette.TextMuted))
					}
				})
			})
		})

		syncSwitch(func() bool {
			n, ok := netFn()
			return ok && n.Run
		}, "", func(on bool) {
			req := localapi.RequestDisconnect
			if on {
				req = localapi.RequestConnect
			}
			a.do("connect-"+id, localapi.Request{Type: req, Network: id}, "", nil)
		}).Key("tray-net-sw-" + id).Label(func() string {
			n, _ := netFn()
			return n.Name
		}).Disabled(func() bool { return busyFn() || staleFn() })
	})
}

// trayIconBtn renders a compact ghost icon button in the tray panel header.
func trayIconBtn(key string, ic *ui.SVG, label string, onClick func()) {
	ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(
		s.Width(trayPanelBtnSz), s.Height(trayPanelBtnSz), s.Radius(7),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).OnClick(onClick).Children(func() {
		ui.Icon(ic).Style(s.Width(navIconSize), s.Height(navIconSize), s.TextColor(s.Palette.TextMuted))
	})
}

// disconnectAllNetworks disconnects every running network from the tray panel.
func (a *App) disconnectAllNetworks() {
	a.mu.Lock()
	nets := slices.Clone(a.networks)
	a.mu.Unlock()
	for _, n := range nets {
		if n.Run {
			a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestDisconnect, Network: n.ID}, "", nil)
		}
	}
}
