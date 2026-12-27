package gui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// netContentW is the network page's column, at most.
const netContentW float32 = 1120

// netStatusSig reads a network's status from the main window's networks signal.
func (a *App) netStatusSig(id string) (localapi.NetworkStatus, bool) {
	return netStatusOf(a.sig.networks, id)
}

// netStatusOf reads network id's status from the given reactive networks signal.
func netStatusOf(nets *ui.Signal[[]localapi.NetworkStatus], id string) (localapi.NetworkStatus, bool) {
	for _, n := range nets.Get() {
		if n.ID == id {
			return n, true
		}
	}
	return localapi.NetworkStatus{}, false
}

// networkView is the selected network's pane (doc/en-us/gui.md, "Network
// pane"): connected, its traffic, tiles and peers; disconnected, a summary
// of its configuration; without current data from the daemon, only its
// header and "No current data".
func (a *App) networkView() {
	sig := a.sig
	// Key structural switches (selection, presence, stale/running mode, and
	// rare header metadata) so live traffic, peer stats, and tab switches
	// update in place without rebuilding the page or resetting scroll.
	ui.DynamicOn(func() string {
		sel := sig.selected.Get()
		nets := sig.networks.Get()
		cn := sig.conn.Get()
		var cur localapi.NetworkStatus
		ok := false
		for _, n := range nets {
			if n.ID == sel {
				cur, ok = n, true
				break
			}
		}
		if len(nets) == 0 && cn.connected {
			return "empty"
		}
		if !ok {
			return "none"
		}
		cur = shownStatus(cur, cn.stale)
		running := cur.Run && cur.State != localapi.StateStopped
		subKey := cur.NetworkName
		if cur.Tailscale != nil {
			subKey = cur.Tailscale.Tailnet
		}
		return fmt.Sprintf("net|%s|%v|%v|%s|%s|%s|%v|%v", cur.ID, cn.stale, running, cur.Name, subKey, cur.CoreVersion, cur.NoTUN, cur.Run)
	}, func(_ string) {
		sel := ui.Untrack(sig.selected.Get)
		nets := ui.Untrack(sig.networks.Get)
		cn := ui.Untrack(sig.conn.Get)
		var cur localapi.NetworkStatus
		ok := false
		for _, n := range nets {
			if n.ID == sel {
				cur, ok = n, true
				break
			}
		}
		cur = shownStatus(cur, cn.stale)
		switch {
		case len(nets) == 0 && cn.connected:
			a.pane(paneHead{}, func() { a.emptyState() })
			return
		case !ok:
			a.pane(paneHead{}, func() {
				centered("none", iconNetwork, L.NetworkNoneSelected(), "", nil)
			})
			return
		}
		a.pane(a.networkHead(cur, cn.stale), func() {
			if cn.stale {
				a.mu.Lock()
				last := a.lastPush
				a.mu.Unlock()
				body := L.NoDataBody()
				if !last.IsZero() {
					body += "\n" + L.LastStatusAt(last.Local().Format("2006-01-02 15:04:05"))
				}
				centered("nodata", iconUnplug, L.NoDataTitle(), body, nil)
				return
			}
			running := cur.Run && cur.State != localapi.StateStopped
			if !running {
				a.stoppedView(cur.ID)
				return
			}
			ui.ScrollView().Key("network-page").Style(style.Grow(1), style.Width(style.Fill), style.Padding(4, 24, 24, 24), style.Align(style.Center)).Children(func() {
				ui.Column().Key("network-col").Style(style.Width(style.Fill), style.MaxWidth(netContentW), style.Gap(gap)).Children(func() {
					ui.Dynamic(func() {
						st, ok := a.netStatusSig(cur.ID)
						if !ok {
							return
						}
						a.networkNotes(shownStatus(st, sig.conn.Get().stale))
					})
					a.trafficCard(cur.ID)
					ui.Dynamic(func() {
						st, ok := a.netStatusSig(cur.ID)
						if !ok {
							return
						}
						a.infoTiles(shownStatus(st, sig.conn.Get().stale))
					})
					a.networkTabs(cur.ID)
				})
			})
		})
	})
}

// shownStatus is the status the network page shows: without current data
// from the daemon (no session, or no frame for staleAfter) the network's
// state is unknown, never its last reported one (regression: the
// page kept showing "Connected" and its uptime after the helper had gone).
func shownStatus(n localapi.NetworkStatus, stale bool) localapi.NetworkStatus {
	if stale {
		n.State, n.Reason, n.Error = localapi.StateUnknown, "", ""
	}
	return n
}

// networkHead is the pane header of a network: its name, its network
// name, core and whether it runs without a virtual device, the state as a
// pill; Edit and Connect or Disconnect. Without current data the actions
// are off.
func (a *App) networkHead(n localapi.NetworkStatus, stale bool) paneHead {
	sig := a.sig
	var sub []string
	switch {
	case isTailscale(n):
		if n.Tailscale != nil && n.Tailscale.Tailnet != "" {
			sub = append(sub, n.Tailscale.Tailnet)
		}
		if v := tsVersion(n.CoreVersion); v != "" && !stale {
			sub = append(sub, "Tailscale "+v)
		} else {
			sub = append(sub, "Tailscale")
		}
		if n.NoTUN {
			sub = append(sub, L.TSProxyOnly())
		}
	default:
		if n.NetworkName != "" {
			sub = append(sub, n.NetworkName)
		}
		if n.CoreVersion != "" && !stale {
			sub = append(sub, "EasyTier "+n.CoreVersion)
		}
		if n.NoTUN {
			sub = append(sub, L.HeaderNoTun())
		}
	}
	return paneHead{
		icon: networkIcon(n), title: n.Name, sub: joinDot(sub),
		badge: func() {
			statusBadge(func() localapi.NetworkStatus {
				cur, ok := a.netStatusSig(n.ID)
				if !ok {
					cur = n
				}
				return shownStatus(cur, sig.conn.Get().stale)
			})
		},
		actions: func() {
			iconButton("edit", iconPencil, L.EditConfiguration(), nil, func() {
				if !sig.conn.Peek().stale {
					a.openEditor(n.ID)
				}
			})
			label, req := L.ActionConnect(), localapi.RequestConnect
			if n.Run {
				label, req = L.ActionDisconnect(), localapi.RequestDisconnect
			}
			disabled := func() bool {
				return sig.busy.Get()["connect-"+n.ID] || sig.conn.Get().stale
			}
			var btn ui.Element
			if n.Run {
				btn = ui.Button(label).Key("disconnect")
			} else {
				btn = ui.PrimaryButton(label).Key("connect")
			}
			btn.Disabled(disabled).Style(style.MinWidth(104)).OnClick(func() {
				a.do("connect-"+n.ID, localapi.Request{Type: req, Network: n.ID}, "", nil)
			})
		},
	}
}

// networkNotes are the lines at the top of a network's page: why it is not
// fully connected (with Try again once automatic restarts gave up), and
// saved changes that are not applied yet, with Apply now.
func (a *App) networkNotes(n localapi.NetworkStatus) {
	k := tok()
	if d := stateDetail(n); d != "" && !needsSignIn(n) {
		ui.Row().Key("detail").Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Padding(0, 2)).Children(func() {
			ui.Text(d).Style(style.TextColor(stateColor(k, n.State)), style.Grow(1), style.MinWidth(0))
			if n.State == localapi.StateFailed && n.Recovery == health.RecoveryExhausted {
				ui.Button(L.ActionRetry()).OnClick(func() {
					a.do("retry-"+n.ID, localapi.Request{Type: localapi.RequestRetry, Network: n.ID}, "", nil)
				})
			}
		})
	}
	if n.Saved != "" && n.Applied != "" && n.Saved != n.Applied {
		callout("pending", style.Palette.Accent, iconInfo, L.HeaderPendingChanges(), func() {
			ui.Button(L.ActionApplyNow()).OnClick(func() {
				a.do("apply-"+n.ID, localapi.Request{Type: localapi.RequestApply, Network: n.ID}, L.ToastApplied(), nil)
			})
		})
	}
	if isTailscale(n) {
		a.tsNotes(n)
	}
	a.exitNotes(n)
	a.routeNotes(n)
}

// maxOverlapLines is how many overlaps the network page lists before
// "and N more".
const maxOverlapLines = 4

// routeNotes warns about ranges this network routes into the device that
// a local network or another running network also covers (PLAN.md M3.3).
func (a *App) routeNotes(n localapi.NetworkStatus) {
	if len(n.Overlaps) == 0 {
		return
	}
	var lines []string
	for i, o := range n.Overlaps {
		if i == maxOverlapLines {
			lines = append(lines, L.RouteOverlapMore(len(n.Overlaps)-i))
			break
		}
		node := friendlyName(o.Node)
		switch {
		case o.Kind == "lan" && o.Node == "":
			lines = append(lines, L.RouteOverlapLANOwn(o.Range, o.With, o.Other))
		case o.Kind == "lan":
			lines = append(lines, L.RouteOverlapLANNode(node, o.Range, o.With, o.Other))
		case o.Node == "":
			lines = append(lines, L.RouteOverlapNetOwn(o.Range, o.With, o.Other))
		default:
			lines = append(lines, L.RouteOverlapNetNode(node, o.Range, o.With, o.Other))
		}
	}
	lines = append(lines, a.str(L.RouteOverlapAbout, L.PhoneRouteOverlapAbout))
	callout("route-overlap-"+n.ID, tok().warn, iconAlert, strings.Join(lines, "\n"), nil)
}

// exitNotes displays the running network's exit-node state, IPv6 bypass
// reminder, acting-as-exit notice, and any user-triggered exit-test result.
func (a *App) exitNotes(n localapi.NetworkStatus) {
	ex := n.ExitNode
	if ex == nil {
		return
	}
	sig, k := a.sig, tok()
	priv := sig.conn.Get().info.Privileged
	busy := sig.busy.Get()
	_ = sig.exitTestsVer.Get()
	a.mu.Lock()
	testRes := a.exitTests[n.ID]
	a.mu.Unlock()
	testing := busy["exit-test-"+n.ID]
	enablingAuto := busy["exit-auto-"+n.ID]

	if len(ex.Configured) > 0 {
		peerName := ex.ActiveIP
		if ex.ActiveHostname != "" {
			peerName = friendlyName(ex.ActiveHostname)
		}
		var tone style.Color
		var icon *ui.SVG
		var msg string
		var actions func()
		switch ex.State {
		case localapi.ExitNodeActive:
			tone, icon = k.good, iconExit
			if ex.ActivePublicIP != "" {
				msg = L.ExitActivePublic(peerName, ex.ActiveIP, ex.ActivePublicIP)
			} else {
				msg = L.ExitActive(peerName, ex.ActiveIP)
			}
			actions = func() {
				lbl := L.ActionTestExit()
				if testing {
					lbl = L.ActionTestingExit()
				}
				ui.Button(lbl).Key("exit-test-" + n.ID).Disabled(testing).OnClick(func() {
					a.testExitNode(n.ID)
				})
				ui.Button(L.ActionEdit()).Key("exit-edit-" + n.ID).OnClick(func() {
					a.openEditor(n.ID)
				})
			}
		case localapi.ExitNodePeerOffline:
			tone, icon = k.warn, iconAlert
			msg = L.ExitPeerOffline(ex.Configured[0])
			actions = func() {
				ui.Button(L.ActionEdit()).Key("exit-edit-" + n.ID).OnClick(func() {
					a.openEditor(n.ID)
				})
			}
		case localapi.ExitNodeNoTUN:
			tone, icon = k.warn, iconAlert
			msg = L.ExitNoTun()
			actions = func() {
				ui.Button(L.ActionEdit()).Key("exit-edit-" + n.ID).OnClick(func() {
					a.openEditor(n.ID)
				})
			}
		case localapi.ExitNodeMini:
			tone, icon = k.warn, iconAlert
			msg = L.ExitMini()
		case localapi.ExitNodeNoRoute:
			tone, icon = k.warn, iconAlert
			switch {
			case !ex.AutoRoute:
				msg = L.ExitNoRouteOff(peerName)
				actions = func() {
					ui.Button(L.ActionEnableAutoRoute()).Key("exit-auto-" + n.ID).Disabled(enablingAuto).OnClick(func() {
						a.do("exit-auto-"+n.ID, localapi.Request{Type: localapi.RequestExitAutoRoute, Network: n.ID, AutoRoute: true}, L.ToastAutoRouteEnabled(), nil)
					})
				}
			case !priv:
				msg = L.ExitNoRouteHelper(peerName)
				actions = func() {
					ui.Button(L.ActionOpenRunMode()).Key("exit-mode-" + n.ID).OnClick(func() {
						a.openSettings(setRunMode)
					})
				}
			default:
				msg = L.ExitNoRouteSystem(peerName)
				actions = func() {
					ui.Button(L.ActionEdit()).Key("exit-edit-" + n.ID).OnClick(func() {
						a.openEditor(n.ID)
					})
				}
			}
		case localapi.ExitNodeConflict:
			tone, icon = k.warn, iconAlert
			msg = L.ExitConflict()
		case localapi.ExitNodeRouteFailed:
			tone, icon = k.warn, iconAlert
			msg = L.ExitRouteFailed(ex.Error)
			actions = func() {
				ui.Button(L.ActionEdit()).Key("exit-edit-" + n.ID).OnClick(func() {
					a.openEditor(n.ID)
				})
			}
		}
		if msg != "" {
			callout("exit-status-"+n.ID, tone, icon, msg, actions)
		}
		if testRes != nil && (ex.State == localapi.ExitNodeActive || ex.State == localapi.ExitNodeNoRoute) {
			testMsg := L.ExitTestFailed(testRes.Error)
			testCol := k.warn
			if testRes.OK {
				testMsg = L.ExitTestOK(testRes.PublicIP, fmt.Sprintf("%.0f", testRes.LatencyMS))
				testCol = k.good
			}
			ui.Text(testMsg).Style(style.FontSize(sizeSmall), style.TextColor(testCol), style.Padding(0, 4))
		}
		if ex.State == localapi.ExitNodeActive && ex.IPv6Bypassed {
			ui.Text(L.ExitIPv6Note()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Padding(0, 4))
		}
	}
	if ex.ActingAsExit {
		ui.Row().Key("exit-acting-"+n.ID).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Padding(0, 4)).Children(func() {
			ui.Icon(iconGlobe).Style(style.Width(14), style.Height(14), style.TextColor(style.Palette.TextMuted))
			ui.Text(L.ExitActingNote()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Grow(1), style.MinWidth(0))
		})
	}
}

// testExitNode triggers a one-shot internet probe via the daemon.
func (a *App) testExitNode(id string) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	key := "exit-test-" + id
	a.mu.Lock()
	if a.busy[key] {
		a.mu.Unlock()
		return
	}
	a.busy[key] = true
	a.mu.Unlock()
	a.update(func() {})
	go func() {
		r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestExitNodeTest, Network: id})
		a.update(func() {
			delete(a.busy, key)
			if err != nil {
				a.setToast(describeError(err), true)
				return
			}
			if r.ExitTest != nil {
				a.exitTests[id] = r.ExitTest
			}
		})
	}()
}

// setExitNodePeer makes a peer the computer's exit node (ip "": none) from
// the peer list context menu (exit.set; the documents stay as they are).
// A daemon older than 0.4.0 has no exit.set: its document's exit_nodes is
// edited and applied instead (setExitNodeDoc).
func (a *App) setExitNodePeer(id, ip, peerName string) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	key := "exit-set-" + id
	a.mu.Lock()
	if a.busy[key] {
		a.mu.Unlock()
		return
	}
	a.busy[key] = true
	a.mu.Unlock()
	go func() {
		ch := &localapi.ExitChoice{}
		if ip != "" {
			ch = &localapi.ExitChoice{Network: id, Node: ip}
		}
		_, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestExitSet, Exit: ch})
		if err != nil && strings.Contains(err.Error(), "unknown request") {
			a.update(func() { delete(a.busy, key) })
			a.setExitNodeDoc(id, ip, peerName)
			return
		}
		defer a.update(func() { delete(a.busy, key) })
		if err != nil {
			a.showToast(describeError(err), true)
			return
		}
		a.update(func() {
			delete(a.exitTests, id)
			if ip == "" {
				a.setToast(L.ToastExitNodeCleared(), false)
			} else {
				a.setToast(L.ToastExitNodeSet(peerName), false)
			}
		})
	}()
}

// setExitNodeDoc saves and applies an updated exit_nodes list (a daemon
// older than 0.4.0).
func (a *App) setExitNodeDoc(id, ip, peerName string) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	key := "exit-set-" + id
	a.mu.Lock()
	if a.busy[key] {
		a.mu.Unlock()
		return
	}
	a.busy[key] = true
	a.mu.Unlock()
	go func() {
		defer a.update(func() { delete(a.busy, key) })
		doc, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		if err != nil || doc.Config == nil {
			a.showToast(describeError(err), true)
			return
		}
		base, err := configdoc.Extract(doc.Config.Text)
		if err != nil {
			a.showToast(L.EditFormUnavailable(), true)
			return
		}
		cur := base
		var next []string
		if ip != "" {
			next = []string{ip}
		}
		cur.ExitNodes = &next
		updated, err := configdoc.ApplyValues(doc.Config.Text, configdoc.Changes(base, cur))
		if err != nil {
			a.showToast(describeError(err), true)
			return
		}
		if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigSave, Network: id, Text: updated, Expected: doc.Config.Revision}); err != nil {
			a.showToast(describeError(err), true)
			return
		}
		if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestApply, Network: id}); err != nil {
			a.showToast(describeError(err), true)
			return
		}
		a.update(func() {
			delete(a.exitTests, id)
			if ip == "" {
				a.setToast(L.ToastExitNodeCleared(), false)
			} else {
				a.setToast(L.ToastExitNodeSet(peerName), false)
			}
		})
	}()
}

func joinDot(parts []string) string {
	return strings.Join(parts, " · ")
}

// centered is what a pane shows in place of its content: a round icon, a
// title, a sentence and actions, centred near its top.
func centered(key string, icon *ui.SVG, title, about string, actions func()) {
	ui.Column().Key("centered-"+key).Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Padding(emptyTop, 24, 24, 24), style.Gap(8)).Children(func() {
		ui.Box().Style(style.Width(emptyMark), style.Height(emptyMark), style.Radius(emptyMark/2), style.Align(style.Center), style.Justify(style.Center), style.Background(style.Palette.Accent.Alpha(0.12)), style.Margin(0, 0, 10, 0)).Children(func() {
			ui.Icon(icon).Style(style.Width(emptyMark/2.3), style.Height(emptyMark/2.3), style.TextColor(style.Palette.Accent))
		})
		ui.Text(title).Style(style.FontSize(sizeTitle), style.FontWeight(style.Bold), style.TextAlign(style.Center))
		if about != "" {
			ui.Text(about).Style(style.TextColor(style.Palette.TextMuted), style.TextAlign(style.Center), style.MaxWidth(emptyW))
		}
		if actions != nil {
			ui.Row().Style(style.Gap(10), style.Margin(14, 0, 0, 0)).Children(actions)
		}
	})
}

// emptyState invites the first network.
func (a *App) emptyState() {
	centered("empty", iconNetwork, L.EmptyTitle(), L.EmptyBody(), func() {
		ui.PrimaryButton(L.ActionAddNetwork()).OnClick(func() {
			a.openCreate()
		})
		ui.Button(L.ActionImport()).OnClick(func() {
			a.openCreate()
			a.importNetwork()
		})
	})
}

// netSummary is what a disconnected network's page shows of its saved
// configuration: never its secret. rev is the saved revision it was read
// from.
type netSummary struct {
	rev              string
	peers, listeners []string
	exits            []string
	actingExit       bool
	dhcp             bool
	ipv4             string
	failed           bool
	// ts is a Tailscale document's settings (nil for EasyTier).
	ts *tsdoc.Settings
}

// summaryOfEngine reads the summary of a network's configuration: a
// Tailscale document's settings, else summaryOf.
func summaryOfEngine(tailscale bool, text, rev string) netSummary {
	if !tailscale {
		return summaryOf(text, rev)
	}
	s, err := tsdoc.Parse(text)
	if err != nil {
		return netSummary{rev: rev, failed: true}
	}
	return netSummary{rev: rev, ts: &s}
}

// summaryOf reads a configuration's summary.
// Returns: failed set when the document cannot be read as a form.
func summaryOf(text, rev string) netSummary {
	v, err := configdoc.Extract(text)
	if err != nil {
		return netSummary{rev: rev, failed: true}
	}
	s := netSummary{rev: rev, dhcp: v.DHCP != nil && *v.DHCP, ipv4: str(v.IPv4), actingExit: v.Flags["enable_exit_node"]}
	if v.Peers != nil {
		for _, p := range *v.Peers {
			s.peers = append(s.peers, p.URI)
		}
	}
	if v.Listeners != nil {
		s.listeners = *v.Listeners
	}
	if v.ExitNodes != nil {
		s.exits = *v.ExitNodes
	}
	return s
}

// loadSummary reads a network's saved configuration for its summary, once
// per saved revision.
// Side effects: a daemon request in the background; the summary lands in
// a.summaries.
func (a *App) loadSummary(id, rev string) {
	c := a.client()
	key := "summary-" + id
	a.mu.Lock()
	if c == nil || a.busy[key] {
		a.mu.Unlock()
		return
	}
	a.busy[key] = true
	n, _ := a.networkByID(id)
	a.mu.Unlock()
	tailscale := isTailscale(n)
	go func() {
		doc, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		a.update(func() {
			delete(a.busy, key)
			if err != nil || doc.Config == nil {
				a.summaries[id] = netSummary{rev: rev, failed: true}
				return
			}
			a.summaries[id] = summaryOfEngine(tailscale, doc.Config.Text, rev)
		})
	}()
}

// stoppedView is a disconnected network's page: that it is not connected,
// the saved changes not applied yet, and a summary of its configuration
// with Edit configuration.
func (a *App) stoppedView(id string) {
	sig := a.sig
	pageColumn("stopped", pageColumnW, func() {
		ui.Dynamic(func() {
			n, ok := a.netStatusSig(id)
			if !ok {
				return
			}
			_ = sig.summariesVer.Get()
			mode := sig.prefs.Get().Mode
			bg := sig.settings.Get().Background
			a.mu.Lock()
			s, have := a.summaries[n.ID]
			a.mu.Unlock()
			if !have || s.rev != n.Saved {
				a.loadSummary(n.ID, n.Saved)
			}
			ui.Row().Key("stopped-head").Style(style.Width(style.Fill), style.Gap(16), style.Align(style.Center), style.Margin(14, 0, 0, 0)).Children(func() {
				ui.Box().Style(style.Width(48), style.Height(48), style.NoShrink(true), style.Radius(24), style.Align(style.Center), style.Justify(style.Center), style.Background(tileBackground())).Children(func() {
					ui.Icon(networkIcon(n)).Style(style.Width(22), style.Height(22), style.TextColor(style.Palette.TextMuted))
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					ui.Text(L.StoppedTitle(n.Name)).Style(style.FontSize(sizePageTitle), style.FontWeight(style.Bold))
					msg := L.StoppedBody()
					if n.Run && n.State == localapi.StateStopped {
						msg = L.StoppedWaiting()
					}
					ui.Text(msg).Style(style.TextColor(style.Palette.TextMuted))
				})
			})
			ui.Column().Key("stopped-notes").Style(style.Width(style.Fill), style.Gap(8), style.Margin(14, 0, 0, 0)).Children(func() { a.networkNotes(n) })
			var r rows
			r.Section("summary", L.SummaryTitle(), func() {
				ui.Button(L.EditConfiguration()).Key("summary-edit").OnClick(func() {
					a.openEditor(n.ID)
				})
			}, func(r *rows) {
				if have && s.ts != nil {
					a.tsSummary(r, *s.ts)
					return
				}
				r.Row("sum-name", iconTag, L.FieldNetworkName(), L.FieldSecretHint(), func() {
					ui.Text(orDash(n.NetworkName)).Selectable()
				})
				if !have || s.failed {
					r.Row("sum-more", iconInfo, L.SummaryUnavailable(), "", nil)
					return
				}
				r.Row("sum-peers", iconServer, L.FieldPeers(), L.SummaryPeersAbout(), func() {
					ui.Text(orDash(strings.Join(s.peers, "\n"))).Style(style.FontSize(sizeSmall), style.MaxWidth(rowControlW+80), style.TextAlign(style.End)).Selectable()
				})
				addr := L.SummaryAddressAuto()
				if !s.dhcp {
					addr = orDash(s.ipv4)
				}
				r.Row("sum-addr", iconPin, L.SummaryAddress(), L.SummaryAddressAbout(), func() { ui.Text(addr).Selectable() })
				device, about := L.StateOn(), L.SummaryDeviceOn()
				if n.NoTUN {
					device, about = L.StateOff(), L.FieldNoTunHint()
				}
				r.Row("sum-device", iconDevice, L.SummaryDevice(), about, func() { ui.Text(device) })
				r.Row("sum-listen", iconEar, L.FieldListeners(), L.SummaryListenersAbout(), func() {
					ui.Text(orDash(strings.Join(s.listeners, "\n"))).Style(style.FontSize(sizeSmall), style.MaxWidth(rowControlW+80), style.TextAlign(style.End)).Selectable()
				})
				if len(s.exits) > 0 || s.actingExit {
					var lines []string
					lines = append(lines, s.exits...)
					if s.actingExit {
						lines = append(lines, L.SummaryActingAsExit())
					}
					r.Row("sum-exit", iconExit, L.FieldExitNodes(), L.SummaryExitAbout(), func() {
						ui.Text(strings.Join(lines, "\n")).Style(style.FontSize(sizeSmall), style.MaxWidth(rowControlW+80), style.TextAlign(style.End)).Selectable()
					})
				}
			})
			if mode == ModeHelper && bg {
				ui.Text(L.StoppedBackgroundNote()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Margin(12, 4, 0, 4))
			}
		})
	})
}

// tsSummary is a disconnected Tailscale network's configuration: how it
// connects, its device name, its proxies and what it shares.
func (a *App) tsSummary(r *rows, s tsdoc.Settings) {
	mode, about := L.TSProxyOnly(), L.TSProxyOnlyAbout()
	if s.Mode == tsdoc.ModeTUN {
		mode, about = L.TSWholeComputer(), L.CreateTSWholeAbout()
	}
	r.Row("sum-ts-mode", iconDevice, L.FieldTSMode(), about, func() { ui.Text(mode) })
	r.Row("sum-ts-host", iconTag, L.FieldTSHostname(), L.FieldTSHostnameAbout(), func() {
		ui.Text(orDash(s.Hostname)).Selectable()
	})
	if s.Mode != tsdoc.ModeTUN {
		var px []string
		if s.SOCKS5.IsValid() {
			px = append(px, "SOCKS5 "+s.SOCKS5.String())
		}
		if s.HTTPProxy.IsValid() {
			px = append(px, "HTTP "+s.HTTPProxy.String())
		}
		r.Row("sum-ts-proxy", iconEar, L.SummaryTSProxies(), L.FieldTSProxyAbout(), func() {
			ui.Text(orDash(strings.Join(px, "\n"))).Style(style.FontSize(sizeSmall), style.TextAlign(style.End)).Selectable()
		})
	}
	var routes []string
	for _, p := range s.AdvertiseRoutes {
		routes = append(routes, p.String())
	}
	if s.AdvertiseExitNode {
		routes = append(routes, L.SummaryActingAsExit())
	}
	if len(routes) > 0 {
		r.Row("sum-ts-routes", iconRoute, L.FieldAdvertiseRoutes(), L.FieldAdvertiseRoutesAbout(), func() {
			ui.Text(strings.Join(routes, "\n")).Style(style.FontSize(sizeSmall), style.TextAlign(style.End)).Selectable()
		})
	}
	if s.ControlURL != "" {
		r.RowIn("sum-ts-control", iconServer, L.FieldControlURL(), a.str1(L.TSControlNote, L.PhoneTSControlNote, tsdoc.ControlHost(s.ControlURL)), tok().warn, nil)
	}
}

// trafficCard displays current rates above the node list. History is collected
// independently, so a collapsed chart does not miss samples or resolve an old cursor.
func (a *App) trafficCard(id string) {
	sig, k := a.sig, tok()
	expanded := ui.NewSignal(false)
	rxRate := func() float64 {
		n, _ := a.netStatusSig(id)
		return n.RxRate
	}
	txRate := func() float64 {
		n, _ := a.netStatusSig(id)
		return n.TxRate
	}
	stale := func() bool { return sig.conn.Get().stale }
	card().Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(gap), style.Align(style.Center), style.Wrap(true)).Children(func() {
			trafficItem(L.TrafficDownload(), rxRate, k.download, stale)
			trafficItem(L.TrafficUpload(), txRate, k.upload, stale)
			ui.Spacer()
			ui.Button(func() string {
				if expanded.Get() {
					return L.HideTrafficChart()
				}
				return L.ShowTrafficChart()
			}).Key("chart-toggle").Expanded(expanded).OnClick(func() {
				sig.chartSel.Set(-1)
				expanded.Set(!expanded.Peek())
			})
		})
		ui.Show(expanded, func() {
			ui.Segmented(sig.window5m, L.ChartWindow1m(), L.ChartWindow5m(), L.ChartWindow15m()).
				Key("chart-window").Label(L.ChartWindowLabel()).Style(style.AlignSelf(style.Start)).
				OnChange(func() {
					a.mu.Lock()
					a.window5m = sig.window5m.Peek()
					a.chartSel = -1
					a.mu.Unlock()
					sig.chartSel.Set(-1)
				})
			a.trafficChart(id)
		})
	})
}

// trafficItem is one big rate number, in a slot as wide as the widest rate
// (rateRoom) with tabular figures, so that the rate beside it stays put as
// the numbers change.
func trafficItem(label string, rate func() float64, col style.Color, stale func() bool) {
	ui.Column().Style(style.Gap(2)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			dot(col, 8)
			ui.Text(label).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
		})
		textSlot(rateRoom(), func() string {
			if stale() {
				return "–"
			}
			return formatRate(rate())
		}, slot{}, style.FontSize(sizeTitle), style.FontWeight(style.Bold), style.FontFeatures("tnum"))
	})
}

// infoTiles: virtual IP, NAT type, peers, uptime.
func (a *App) infoTiles(n localapi.NetworkStatus) {
	ui.Row().Style(style.Gap(gap), style.Width(style.Fill)).Children(func() {
		tile(L.TileVirtualIP(), orDash(shortIP(n.VirtualIPv4)))
		if isTailscale(n) {
			tailnet := ""
			if n.Tailscale != nil {
				tailnet = n.Tailscale.Tailnet
			}
			tile(L.TileTailnet(), orDash(tailnet))
		} else {
			tile(L.TileNatType(), natLabel(n.NATType))
		}
		tile(L.TilePeers(), fmt.Sprint(n.PeerCount))
		tile(L.TileUptime(), formatUptime(n.StartedAt))
	})
}

// tile keeps summary values aligned and offers the complete value on hover.
func tile(label, value string) {
	ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Background(style.Palette.Surface), style.Radius(cardRadius), style.Padding(gap), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Gap(4)).Children(func() {
		ui.Text(label).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
		ui.Text(value).Style(style.FontSize(sizeHeading), style.FontWeight(style.Bold), style.FontFeatures("tnum"), style.SingleLine(true), style.Ellipsis("…")).Tooltip(value).Selectable()
	})
}

func orDash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}

// networkTabs: peers and events of the network. On Nodes, the hint and
// the node list's order and filter (Prefs.PeerSort, Prefs.HideOffline).
func (a *App) networkTabs(id string) {
	sig := a.sig
	ui.Row().Key("net-tabs").Style(style.Width(style.Fill), style.Gap(gap), style.Align(style.Center), style.Margin(4, 0, 0, 0)).Children(func() {
		ui.Segmented(sig.netTab, L.TabPeers(), L.TabEvents()).Key("net-tab").OnChange(func() {
			a.mu.Lock()
			a.netTab = sig.netTab.Peek()
			a.syncWatchLocked()
			a.mu.Unlock()
		})
		ui.Box().Style(style.Grow(1))
		ui.Show(func() bool { return sig.netTab.Get() == 0 }, func() {
			ui.Dynamic(func() {
				n, ok := a.netStatusSig(id)
				if !ok {
					return
				}
				p := sig.prefs.Get()
				ui.Text(L.PeersHint()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
				ts := isTailscale(n)
				by := p.PeerSort
				if !slices.Contains(peerSorts(ts), by) {
					by = peerSortName
				}
				label := L.PeerSortLabel(peerSortLabel(by))
				if ts && p.HideOffline {
					label = L.PeerSortLabelOnline(peerSortLabel(by))
				}
				ui.MenuButton(label, func(m *ui.Menu) {
					for _, srt := range peerSorts(ts) {
						srt := srt
						m.Item(peerSortLabel(srt)).Checked(by == srt).OnClick(func() {
							next := sig.prefs.Peek()
							next.PeerSort = srt
							a.setPrefs(next)
						})
					}
					if ts {
						m.Separator()
						m.Item(L.PeerHideOffline()).Checked(p.HideOffline).OnClick(func() {
							next := sig.prefs.Peek()
							next.HideOffline = !next.HideOffline
							a.setPrefs(next)
						})
					} else {
						m.Separator()
						m.Item(L.PeerShowVersion()).Checked(p.ShowPeerVersion).OnClick(func() {
							a.setShowPeerVersion(!sig.prefs.Peek().ShowPeerVersion)
						})
					}
				}).Key("peer-sort").Style(style.NoShrink(true))
			})
		})
	})
	ui.Show(func() bool { return sig.netTab.Get() == 0 }, func() {
		a.peerList(id)
	}, func() {
		a.netEvents(id)
	})
}

// netEvents renders the event timeline filtered to network id.
func (a *App) netEvents(id string) {
	sig := a.sig
	ui.Dynamic(func() {
		_ = sig.eventsVer.Get()
		a.mu.Lock()
		var evs []health.Event
		for _, e := range a.events {
			if e.Component.ID == id {
				evs = append(evs, e)
			}
		}
		a.mu.Unlock()
		eventTimeline(evs, false)
	})
}
