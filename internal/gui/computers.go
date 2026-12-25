package gui

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// computersRefresh is how often Settings › Same computer reads the list.
const computersRefresh = 5 * time.Second

// computersState is Settings › Same computer's view state.
type computersState struct {
	loaded   bool
	loadedAt time.Time
	view     *localapi.Computers
	err      string
}

// computersPage is Settings › Same computer (doc/en-us/same-computer.md):
// the switch that spreads connections, why it cannot when it cannot, and
// every computer seen on two or more networks with its paths and its own
// switch. It reads the daemon's list every computersRefresh.
func (a *App) computersPage() {
	sig, k := a.sig, tok()
	loadIfStale := func() {
		a.mu.Lock()
		cv := a.compView
		connected, busy, loading := a.connected, a.busy["computers"], a.busy["computers-load"]
		a.mu.Unlock()
		if connected && !busy && !loading && (!cv.loaded || time.Since(cv.loadedAt) > computersRefresh) {
			a.loadComputers()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected {
			loadIfStale()
		}
	})
	refreshEvery(computersRefresh, loadIfStale)

	pageColumn("set-computers", pageColumnW, func() {
		pageIntro(L.SettingsComputers(), L.SettingsComputersAbout())
		ui.Dynamic(func() {
			c := ui.Current()
			r := a.settingsRows()
			cn := sig.conn.Get()
			if !cn.connected {
				ui.Box().Style(style.Height(14))
				callout("comp-offline", k.warn, iconAlert, msgNotConnected(), nil)
				return
			}
			_ = sig.compVer.Get()
			settings := sig.settings.Get()
			busyMap := sig.busy.Get()
			busy := busyMap["computers"]
			a.mu.Lock()
			cv := a.compView
			a.mu.Unlock()

			v := cv.view
			r.Section("comp-device", L.SectionThisDevice(), nil, func(r *rows) {
				a.nodeIDRow(r, "comp-node-id", L.NodeIDAbout(), deviceNodeID(cn.info, v))
			})
			fusionOn := settings.NetworkMode == localapi.ModeFusion
			if !fusionOn {
				ui.Box().Style(style.Height(14))
				callout("comp-state", style.Palette.Accent, iconInfo, L.BalanceNeedsFusion(), func() {
					ui.Button(L.ActionOpenRunMode()).Key("comp-runmode").OnClick(func() {
						a.openSettings(setRunMode)
					})
				})
			} else if v != nil {
				if msg := balanceMessage(v); msg != "" {
					ui.Box().Style(style.Height(14))
					callout("comp-state", style.Palette.Accent, iconInfo, msg, nil)
				}
			}
			on := ui.NewSignal(fusionOn && !settings.NoBalance)
			r.Section("comp-balance", L.SectionBalancing(), nil, func(r *rows) {
				r.Row("comp-balance-row", iconSplit, L.BalanceSwitch(), L.BalanceSwitchAbout(), func() {
					ui.Switch(on, "").Key("comp-balance-sw").Label(L.BalanceSwitch()).Disabled(busy || !fusionOn).OnChange(func() {
						v := on.Peek()
						a.setBalance(func(s *localapi.Settings) { s.NoBalance = !v })
					})
				})
			})
			switch {
			case cv.err != "":
				ui.Box().Style(style.Height(14))
				callout("comp-err", k.warn, iconAlert, cv.err, nil)
				return
			case v == nil:
				ui.Row().Key("comp-loading").Style(style.Gap(8), style.Align(style.Center), style.Margin(18, 4, 0, 4)).Children(func() { ui.Spinner() })
				return
			}
			multiIDs := make(map[string]bool, len(v.List))
			for _, pc := range v.List {
				multiIDs[pc.ID] = true
			}
			if len(v.List) == 0 {
				r.Section("comp-none", L.SettingsComputers(), nil, func(r *rows) {
					r.Row("comp-none-row", iconMonitor, L.ComputersNone(), L.ComputersNoneAbout(), nil)
				})
			} else {
				titles := computerTitles(v.List)
				for i, pc := range v.List {
					pc := pc
					nodeID := localapi.FormatNodeID(pc.NodeID)
					badges := peerServiceBadges(pc.Services)
					aside := func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
							for _, svc := range badges {
								pill(svc, style.Palette.Accent)
							}
							if pc.Balanced && !pc.Excluded {
								pill(L.ComputerSpreading(), k.good)
							}
						})
					}
					r.Section("comp-"+pc.ID, titles[i], aside, func(r *rows) {
						if nodeID != "" {
							r.Row("comp-"+pc.ID+"-id", iconIDCard, L.PeerNodeIDLabel(), "", func() {
								ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
									ui.Text(nodeID).Style(style.FontSize(sizeSmall), style.FontWeight(style.Bold), style.FontFeatures("tnum")).Selectable()
									ui.Button(L.ActionCopy()).Key("comp-" + pc.ID + "-copy").OnClick(func() {
										a.copyNodeID(c, nodeID)
									})
								})
							})
						}
						for _, p := range pc.Paths {
							r.Row("comp-"+pc.ID+"-"+p.Network+"-"+p.Addr, iconNetwork, p.NetworkName, pathAbout(p), nil)
						}
						include := ui.NewSignal(!pc.Excluded)
						r.Row("comp-"+pc.ID+"-sw-row", iconSplit, L.ComputerBalance(), "", func() {
							ui.Switch(include, "").Key("comp-" + pc.ID + "-sw").Label(L.ComputerBalance()).Disabled(busy || !fusionOn || settings.NoBalance).OnChange(func() {
								id := pc.ID
								inc := include.Peek()
								a.setBalance(func(s *localapi.Settings) {
									s.NoBalanceComputers = without(s.NoBalanceComputers, id)
									if !inc {
										s.NoBalanceComputers = append(s.NoBalanceComputers, id)
									}
								})
							})
						})
					})
				}
			}

			var singlePeers []localapi.ComputerInfo
			for _, pc := range v.Peers {
				if !multiIDs[pc.ID] {
					singlePeers = append(singlePeers, pc)
				}
			}
			if len(singlePeers) > 0 {
				peerTitles := computerTitles(singlePeers)
				r.Section("comp-peers", L.SectionRecognizedPeers(), nil, func(r *rows) {
					for i, pc := range singlePeers {
						pc := pc
						nodeID := localapi.FormatNodeID(pc.NodeID)
						badges := peerServiceBadges(pc.Services)
						var aboutParts []string
						if nodeID != "" {
							aboutParts = append(aboutParts, L.PeerNodeID(nodeID))
						}
						if len(pc.Paths) > 0 {
							aboutParts = append(aboutParts, pc.Paths[0].NetworkName+" · "+pc.Paths[0].Addr)
						}
						r.Row("comp-peer-"+pc.ID, iconMonitor, peerTitles[i], joinDot(aboutParts), func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								for _, svc := range badges {
									pill(svc, style.Palette.Accent)
								}
								if nodeID != "" {
									ui.Button(L.ActionCopyNodeID()).Key("comp-peer-" + pc.ID + "-copy").OnClick(func() {
										a.copyNodeID(c, nodeID)
									})
								}
							})
						})
					}
				})
			}
		})
	})
}

// computerTitle preserves chosen spelling and only strips the mDNS suffix
// from one valid machine label. Other domains and custom names stay intact.
func computerTitle(pc localapi.ComputerInfo) string {
	if name := strings.TrimSpace(pc.DisplayName); name != "" {
		return name
	}
	host := strings.TrimSpace(pc.Name)
	if label, suffix, ok := strings.Cut(strings.TrimSuffix(host, "."), "."); ok && strings.EqualFold(suffix, "local") && len(label) <= 63 && len(machineWords(label)) != 0 {
		host = label
	}
	return friendlyName(host)
}

// computerTitles disambiguates namesakes by path address. Overlapping addresses
// get a number in the daemon's stable computer order. IDs remain the action keys.
func computerTitles(list []localapi.ComputerInfo) []string {
	titles := make([]string, len(list))
	counts := make(map[string]int)
	for i, pc := range list {
		titles[i] = computerTitle(pc)
		counts[strings.ToLower(titles[i])]++
	}
	used := make(map[string]bool)
	for i, pc := range list {
		name := titles[i]
		if len(pc.Paths) != 0 && pc.Paths[0].Addr != "" {
			if name == "" {
				name = pc.Paths[0].Addr
			} else if counts[strings.ToLower(name)] > 1 {
				name += " · " + pc.Paths[0].Addr
			}
		}
		if name == "" {
			name = L.StateUnknown()
		}
		titles[i] = name
		for n := 2; used[strings.ToLower(titles[i])]; n++ {
			titles[i] = name + " (" + strconv.Itoa(n) + ")"
		}
		used[strings.ToLower(titles[i])] = true
	}
	return titles
}

// balanceMessage says why connections are not spread, or "".
func balanceMessage(v *localapi.Computers) string {
	switch v.Balance {
	case localapi.BalanceNeedsHelper:
		return L.BalanceNeedsHelper()
	case localapi.BalanceNeedsFusion:
		return L.BalanceNeedsFusion()
	case localapi.BalanceUnsupported:
		return L.BalanceUnsupported()
	case localapi.BalanceError:
		return L.BalanceError(v.Error)
	}
	return ""
}

// pathAbout is one path's line: its address, whether it works and how
// fast, relayed or direct, and the connections it carried.
func pathAbout(p localapi.ComputerPath) string {
	state := L.PathDown()
	if p.Up {
		state = L.PathWorking(formatLatency(p.RTTMS))
	}
	via := L.PeerDirect()
	if p.Relayed {
		via = L.PathRelayed()
	}
	parts := []string{p.Addr, state, via}
	if p.Connections > 0 {
		parts = append(parts, L.PathConnections(int(p.Connections)))
	}
	return joinDot(parts)
}

func without(xs []string, x string) []string {
	var out []string
	for _, v := range xs {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// loadComputers reads the computers seen on several networks.
func (a *App) loadComputers() {
	c := a.client()
	if c == nil {
		return
	}
	a.mu.Lock()
	a.busy["computers-load"] = true
	a.mu.Unlock()
	go func() {
		r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestComputers})
		a.update(func() {
			delete(a.busy, "computers-load")
			a.compView.loaded, a.compView.loadedAt, a.compView.err = true, time.Now(), ""
			if err != nil {
				a.compView.err = describeError(err)
				return
			}
			a.compView.view = r.Computers
		})
	}()
}

// setBalance changes the balancing settings and reads the list again.
func (a *App) setBalance(change func(*localapi.Settings)) {
	s := a.settingsCopy()
	change(&s)
	a.do("computers", localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, "", func(r *localapi.Response) {
		a.settings = *r.Settings
		a.compView.loadedAt = time.Time{}
	})
}
