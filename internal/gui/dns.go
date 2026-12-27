package gui

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// MyGo DNS (doc/en-us/gui.md, "Settings"; doc/en-us/dns.md): whether the
// daemon answers the names of the networks, what it routes, the names it
// answers, the ordered servers and query strategy for other names (including
// dynamic system DNS, Secure DNS DoH/DoT, and direct vs. independent exit-node
// routing), and a name looked up on request.

// dnsRefresh is how old the shown DNS state may be before the page reads
// it again (networks come and go meanwhile).
const dnsRefresh = 5 * time.Second

// dnsState is the DNS page's view state.
type dnsState struct {
	loaded   bool
	loadedAt time.Time
	status   *dnsmanager.Status
	err      string
	// lookup is the name to look up; result its last answer.
	lookup string
	result *dnsmanager.QueryLog
}

// setStatus shows a status the daemon answered with (under a.mu, on the
// UI thread).
func (ds *dnsState) setStatus(st *dnsmanager.Status) {
	ds.status, ds.err, ds.loadedAt = st, "", time.Now()
}

// dnsExitOption is one item in the custom DNS dialog's exit-node selector.
type dnsExitOption struct {
	network    string // "" means follow the computer's active global exit node
	node       string
	name       string
	label      string
	selectable bool
	reason     string
}

// dnsDialog renames a network's zone (network set), adds an alias (alias set),
// adds/edits a custom upstream DNS entry (upstream set), or adds a forwarding
// rule (none set).
type dnsDialog struct {
	network     string
	title       string
	label       string // the user's label; "" follows the network's name
	auto        string // the label the network's name gives
	alias       bool
	name        string
	target      string
	upstream    bool
	editIdx     int // -1 when adding a new custom upstream; >= 0 when editing
	address     string
	bootstrap   string
	routeIdx    int // 0 = direct (default), 1 = exit node
	exitLabel   string
	exitOptions []dnsExitOption
	suffix      string
	servers     string
	err         string
	sig         *dnsDialogSignals
}

// dnsDialogSignals holds reactive field signals backing dnsDialog.
type dnsDialogSignals struct {
	label, name, target, suffix, servers, address, bootstrap, exitLabel, err *ui.Signal[string]
	routeIdx                                                                 *ui.Signal[int]
}

// ensureSignals returns or initializes the reactive signals backing d.
func (d *dnsDialog) ensureSignals() *dnsDialogSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &dnsDialogSignals{
		label:     ui.NewSignal(d.label),
		name:      ui.NewSignal(d.name),
		target:    ui.NewSignal(d.target),
		suffix:    ui.NewSignal(d.suffix),
		servers:   ui.NewSignal(d.servers),
		address:   ui.NewSignal(d.address),
		bootstrap: ui.NewSignal(d.bootstrap),
		exitLabel: ui.NewSignal(d.exitLabel),
		err:       ui.NewSignal(d.err),
		routeIdx:  ui.NewSignal(d.routeIdx),
	}
	return d.sig
}

// syncToSignals copies async error updates into d's reactive signals.
func (d *dnsDialog) syncToSignals() {
	if d == nil || d.sig == nil {
		return
	}
	d.sig.label.Set(d.label)
	d.sig.name.Set(d.name)
	d.sig.target.Set(d.target)
	d.sig.suffix.Set(d.suffix)
	d.sig.servers.Set(d.servers)
	d.sig.address.Set(d.address)
	d.sig.bootstrap.Set(d.bootstrap)
	d.sig.exitLabel.Set(d.exitLabel)
	d.sig.routeIdx.Set(d.routeIdx)
	d.sig.err.Set(d.err)
}

var dnsStrategies = []dnsmanager.UpstreamStrategy{
	dnsmanager.StrategyFallback,
	dnsmanager.StrategyStrict,
	dnsmanager.StrategyParallel,
	dnsmanager.StrategyFastest,
}

func strategyLabel(s dnsmanager.UpstreamStrategy) string {
	switch dnsmanager.EffectiveStrategy(s) {
	case dnsmanager.StrategyStrict:
		return L.DNSStrategyStrict()
	case dnsmanager.StrategyParallel:
		return L.DNSStrategyParallel()
	case dnsmanager.StrategyFastest:
		return L.DNSStrategyFastest()
	default:
		return L.DNSStrategyFallback()
	}
}

func strategyFromLabel(label string) dnsmanager.UpstreamStrategy {
	switch label {
	case L.DNSStrategyStrict():
		return dnsmanager.StrategyStrict
	case L.DNSStrategyParallel():
		return dnsmanager.StrategyParallel
	case L.DNSStrategyFastest():
		return dnsmanager.StrategyFastest
	default:
		return dnsmanager.StrategyFallback
	}
}

func strategyAbout(s dnsmanager.UpstreamStrategy) string {
	switch dnsmanager.EffectiveStrategy(s) {
	case dnsmanager.StrategyStrict:
		return L.DNSStrategyStrictAbout()
	case dnsmanager.StrategyParallel:
		return L.DNSStrategyParallelAbout()
	case dnsmanager.StrategyFastest:
		return L.DNSStrategyFastestAbout()
	default:
		return L.DNSStrategyFallbackAbout()
	}
}

func needsBootstrapAddr(raw string) bool {
	p, err := dnsmanager.ParseUpstream(raw)
	return err == nil && p.NeedsBootstrap()
}

// buildDNSExitOptions constructs the selector options for a custom DNS entry's
// exit-node picker: "Follow global exit node" first, followed by every running
// network's exit candidates (preserving any previously saved target even if
// offline/removed so editing never silently drops it).
func buildDNSExitOptions(st *dnsmanager.Status, curNet, curNode, curName string) ([]dnsExitOption, int) {
	opts := []dnsExitOption{{
		network:    "",
		node:       "",
		name:       "",
		label:      L.DNSRouteExitGlobal(),
		selectable: true,
	}}
	selected := 0
	if st != nil {
		for _, c := range st.ExitCandidates {
			nodeTitle := friendlyName(c.Hostname)
			if c.Node == "" && c.Hostname != "" {
				nodeTitle = L.ExitListTitle(c.Hostname)
			}
			base := c.NetworkName + " · " + nodeTitle
			label := base
			if c.Global {
				label += " (" + L.ExitActivePill() + ")"
			}
			if !c.Online {
				label += " · " + L.PeerOffline()
			}
			if !c.Selectable && c.Reason != "" {
				label += " — " + dnsFallbackReason(c.Reason)
			}
			opts = append(opts, dnsExitOption{
				network:    c.Network,
				node:       c.Node,
				name:       base,
				label:      label,
				selectable: c.Selectable,
				reason:     c.Reason,
			})
			if curNet != "" && c.Network == curNet && c.Node == curNode {
				selected = len(opts) - 1
			}
		}
	}
	if curNet != "" && selected == 0 {
		name := curName
		if name == "" {
			name = networkTitle(st, curNet)
			if curNode != "" {
				name += " · " + curNode
			}
		}
		opts = append(opts, dnsExitOption{
			network:    curNet,
			node:       curNode,
			name:       name,
			label:      name + " (" + L.PeerOffline() + ")",
			selectable: true,
		})
		selected = len(opts) - 1
	}
	return opts, selected
}

// dnsPage shows MyGo DNS.
// Side effects: reads the daemon's DNS state when it is missing or older
// than dnsRefresh.
func (a *App) dnsPage() {
	sig, k := a.sig, tok()
	loadIfStale := func() {
		a.mu.Lock()
		ds, connected, busy := a.dnsView, a.connected, a.busy["dns"]
		a.mu.Unlock()
		if connected && !busy && (!ds.loaded || time.Since(ds.loadedAt) > dnsRefresh) {
			a.loadDNS()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected {
			loadIfStale()
		}
	})
	refreshEvery(dnsRefresh, loadIfStale)

	a.mu.Lock()
	initLookup := a.dnsView.lookup
	initStrat := strategyLabel("")
	if a.dnsView.status != nil {
		initStrat = strategyLabel(a.dnsView.status.Settings.UpstreamStrategy)
	}
	a.mu.Unlock()
	lookupSig := ui.NewSignal(initLookup)
	stratSig := ui.NewSignal(initStrat)
	firstSync := true
	ui.Watch(sig.dnsVer.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		a.mu.Lock()
		lu := a.dnsView.lookup
		st := a.dnsView.status
		a.mu.Unlock()
		if lookupSig.Peek() != lu {
			lookupSig.Set(lu)
		}
		if st != nil {
			lbl := strategyLabel(st.Settings.UpstreamStrategy)
			if stratSig.Peek() != lbl {
				stratSig.Set(lbl)
			}
		}
	})

	pageColumn("set-dns", pageColumnW, func() {
		pageIntro(L.SettingsDNS(), a.str(L.SettingsDNSAbout, L.PhoneSettingsDNSAbout))
		stateFn := func() string {
			if !sig.conn.Get().connected {
				return "offline"
			}
			_ = sig.dnsVer.Get()
			a.mu.Lock()
			ds := a.dnsView
			a.mu.Unlock()
			switch {
			case ds.err != "":
				return "err"
			case ds.status == nil:
				return "loading"
			default:
				return "ready"
			}
		}
		ui.DynamicOn(stateFn, func(mode string) {
			switch mode {
			case "offline":
				ui.Box().Style(style.Height(14))
				callout("dns-offline", k.warn, iconAlert, msgNotConnected(), nil)
				return
			case "err":
				ui.Dynamic(func() {
					_ = sig.dnsVer.Get()
					a.mu.Lock()
					errMsg := a.dnsView.err
					a.mu.Unlock()
					if errMsg == "" {
						return
					}
					ui.Box().Style(style.Height(14))
					callout("dns-err", k.warn, iconAlert, errMsg, nil)
				})
				return
			case "loading":
				ui.Row().Key("dns-loading").Style(style.Gap(8), style.Align(style.Center), style.Margin(18, 4, 0, 4)).Children(func() {
					ui.Spinner()
					ui.Text(L.DNSLoading()).Style(style.TextColor(style.Palette.TextMuted))
				})
				return
			}

			r := a.settingsRows()
			busyFn := func() bool { return sig.busy.Get()["dns"] }
			dnsSnapshot := func() (dnsState, bool) {
				_ = sig.dnsVer.Get()
				a.mu.Lock()
				ds := a.dnsView
				a.mu.Unlock()
				return ds, ds.status != nil
			}
			fusionActiveFn := func() bool {
				cn := sig.conn.Get()
				return cn.info.Fusion != nil && cn.info.Fusion.Active
			}
			currentSettings := func() (dnsmanager.Settings, bool) {
				a.mu.Lock()
				st := a.dnsView.status
				a.mu.Unlock()
				if st == nil {
					return dnsmanager.Settings{}, false
				}
				return st.Settings, true
			}

			r.Section("dns-names", L.SectionDNSNames(), nil, func(r *rows) {
				r.Row("dns-on", iconGlobe, L.DNSNamesTitle(), L.DNSNamesAbout(), func() {
					syncSwitch(func() bool {
						ds, ok := dnsSnapshot()
						return ok && !ds.status.Settings.Off
					}, "", func(on bool) {
						if s, ok := currentSettings(); ok {
							s.Off = !on
							a.setDNS(s)
						}
					}).Key("dns-on-sw").Label(L.DNSNamesTitle()).Disabled(func() bool {
						_, ok := dnsSnapshot()
						return !ok || busyFn()
					})
				})
				ui.Dynamic(func() {
					ds, ok := dnsSnapshot()
					if !ok {
						return
					}
					st := ds.status
					title, about, col := dnsStateWords(st, k)
					subR := rows{Count: 1}
					subR.RowIn("dns-state", iconPulse, title, about, col, func() {
						if st.State == dnsmanager.StateUnavailable {
							ui.Button(L.SettingsRunMode()).Key("dns-runmode").OnClick(func() {
								a.openSettings(setRunMode)
							})
						}
					})
				})
				ui.Dynamic(func() {
					ds, ok := dnsSnapshot()
					if !ok {
						return
					}
					st := ds.status
					fusionOn := fusionActiveFn()
					noPriv := st.State == dnsmanager.StateUnavailable
					about := L.DNSAllAbout()
					switch {
					case noPriv && fusionOn:
						about = L.DNSAllAboutNoPrivFusion()
					case noPriv:
						about = L.DNSAllAboutNoPriv()
					}
					disabled := busyFn() || st.Settings.Off || (noPriv && !fusionOn)
					sw := ui.NewSignal(st.Settings.All)
					subR := rows{Count: 1}
					subR.Row("dns-all", iconRoute, L.DNSAllTitle(), about, func() {
						ui.Switch(sw, "").Key("dns-all-sw").Label(L.DNSAllTitle()).Disabled(disabled).OnChange(func() {
							if s, ok := currentSettings(); ok {
								s.All = sw.Peek()
								a.setDNS(s)
							}
						})
					})
					if pAbout := dnsPausedWords(st.AllPaused); pAbout != "" {
						subR.RowIn("dns-all-paused", iconAlert, L.DNSAllPaused(), pAbout, k.warn, nil)
					}
				})
			})
			r.Section("dns-nets", L.SectionDNSNetworks(), nil, func(r *rows) {
				ui.Dynamic(func() {
					ds, ok := dnsSnapshot()
					if !ok {
						return
					}
					busy := busyFn()
					st := ds.status
					var sr rows
					if len(st.Networks) == 0 {
						sr.Row("dns-nets-none", iconNetwork, L.DNSNoNetworks(), L.DNSNoNetworksAbout(), nil)
					}
					for _, n := range st.Networks {
						net := n
						about := L.DNSNetworkNames(net.Zone)
						if net.LegacyZone != "" {
							about = L.DNSNetworkLegacy(net.Zone, net.LegacyZone)
						}
						col := style.Color{}
						if net.NoTUN {
							about, col = about+" "+L.DNSNetworkNoTUN(), k.warn
						}
						sr.RowIn("dns-net-"+net.ID, iconNetwork, net.Title, about, col, func() {
							ui.Button(L.ActionRename()).Key("dns-label-" + net.ID).Disabled(busy).OnClick(func() {
								label, auto := strings.TrimSuffix(net.Zone, "."+dnsmanager.Zone), dnsmanager.Label(net.Title)
								if net.LabelAuto {
									label, auto = "", label
								}
								a.update(func() {
									a.dnsDlg = &dnsDialog{network: net.ID, title: net.Title, label: label, auto: auto}
									a.dnsDlgVer++
								})
							})
						})
					}
				})
			})
			ui.Dynamic(func() {
				ds, ok := dnsSnapshot()
				if !ok || len(ds.status.Conflicts) == 0 {
					return
				}
				busy := busyFn()
				st := ds.status
				var sr rows
				sr.Section("dns-conflicts", L.SectionDNSConflicts(), nil, func(r *rows) {
					for _, conflict := range st.Conflicts {
						cf := conflict
						about := L.DNSConflictAbout(strings.Join(uniq(cf.Hosts), ", "))
						if cf.Bound != "" {
							about = L.DNSConflictBound(networkTitle(st, cf.Bound))
						}
						r.RowIn("dns-cf-"+cf.Name, iconAlert, cf.Name, about, k.warn, func() {
							// Choosing a network settles only a legacy name that
							// several networks claim; two nodes of one network
							// must be renamed.
							nets := uniq(cf.Networks)
							if !cf.Legacy || len(nets) < 2 {
								return
							}
							for _, netID := range nets {
								id := netID
								if id == cf.Bound {
									continue
								}
								ui.Button(L.ActionUseNetwork(networkTitle(st, id))).Key("dns-bind-" + cf.Name + "-" + id).Disabled(busy).OnClick(func() {
									a.dnsDo(localapi.Request{Type: localapi.RequestDNSBind, Network: id, DNS: &localapi.DNSRequest{Name: cf.Name}}, "", nil)
								})
							}
						})
					}
				})
			})
			a.dnsAliases(r, sig)
			a.dnsForwarding(r, sig, stratSig)
			a.dnsLookup(r, sig, lookupSig)
		})
	})
}

// dnsAliases is the user's own names, each pointing at another name.
func (a *App) dnsAliases(r *rows, sig *appSignals) {
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	r.Section("dns-aliases", L.SectionDNSAliases(), func() {
		ui.Button(L.ActionAddAlias()).Key("dns-alias-add").Disabled(busyFn).OnClick(func() {
			a.update(func() {
				a.dnsDlg = &dnsDialog{alias: true}
				a.dnsDlgVer++
			})
		})
	}, func(r *rows) {
		ui.Dynamic(func() {
			_ = sig.dnsVer.Get()
			busy := busyFn()
			a.mu.Lock()
			st := a.dnsView.status
			a.mu.Unlock()
			if st == nil {
				return
			}
			s := st.Settings
			var sr rows
			if len(s.Aliases) == 0 {
				sr.Row("dns-alias-none", iconTag, L.DNSAliasesNone(), L.DNSAliasesNoneAbout(), nil)
			}
			for _, kName := range slices.Sorted(maps.Keys(s.Aliases)) {
				name := kName
				sr.Row("dns-alias-"+name, iconTag, name, L.DNSAliasAbout(s.Aliases[name]), func() {
					ui.Button(L.ActionRemove()).Key("dns-alias-rm-" + name).Disabled(busy).OnClick(func() {
						next := s
						next.Aliases = maps.Clone(s.Aliases)
						delete(next.Aliases, name)
						a.setDNS(next)
					})
				})
			}
		})
	})
}

// dnsForwarding shows the query strategy, the ordered upstream DNS servers
// (dynamic system default DNS + custom direct/exit/DoH/DoT servers), and
// domain forwarding rules.
func (a *App) dnsForwarding(r *rows, sig *appSignals, stratSig *ui.Signal[string]) {
	k := tok()
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	openUpstreamDlg := func(editIdx int, entry dnsmanager.UpstreamEntry) {
		a.mu.Lock()
		st := a.dnsView.status
		a.mu.Unlock()
		routeIdx := 0
		if entry.Route == dnsmanager.RouteExit {
			routeIdx = 1
		}
		opts, exitIdx := buildDNSExitOptions(st, entry.ExitNetwork, entry.ExitNode, entry.ExitName)
		exitLbl := ""
		if exitIdx >= 0 && exitIdx < len(opts) {
			exitLbl = opts[exitIdx].label
		}
		a.update(func() {
			a.dnsDlg = &dnsDialog{
				upstream:    true,
				editIdx:     editIdx,
				address:     entry.Address,
				bootstrap:   entry.Bootstrap,
				routeIdx:    routeIdx,
				exitLabel:   exitLbl,
				exitOptions: opts,
			}
			a.dnsDlgVer++
		})
	}
	updateUpstreams := func(mutate func([]dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry) {
		a.mu.Lock()
		st := a.dnsView.status
		a.mu.Unlock()
		if st == nil {
			return
		}
		next := st.Settings
		list := mutate(dnsmanager.EffectiveUpstreams(st.Settings))
		if len(list) == 0 {
			next.UpstreamList = nil
		} else {
			next.UpstreamList = list
		}
		next.Upstreams = nil
		a.setDNS(next)
	}

	r.Section("dns-fwd", L.SectionDNSForwarding(), func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Dynamic(func() {
				_ = sig.dnsVer.Get()
				a.mu.Lock()
				st := a.dnsView.status
				a.mu.Unlock()
				if st == nil {
					return
				}
				hasSys := slices.ContainsFunc(dnsmanager.EffectiveUpstreams(st.Settings), func(e dnsmanager.UpstreamEntry) bool {
					return e.Kind == dnsmanager.UpstreamSystem
				})
				if !hasSys {
					ui.Button(L.ActionRestoreSystemDNS()).Key("dns-upstream-sys").Disabled(busyFn).OnClick(func() {
						updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
							return slices.Insert(list, 0, dnsmanager.UpstreamEntry{Kind: dnsmanager.UpstreamSystem})
						})
					})
				}
			})
			ui.Button(L.ActionAddDNS()).Key("dns-upstream-add").Disabled(busyFn).OnClick(func() {
				openUpstreamDlg(-1, dnsmanager.UpstreamEntry{Kind: dnsmanager.UpstreamCustom, Route: dnsmanager.RouteDirect})
			})
			ui.Button(L.ActionAddRule()).Key("dns-rule-add").Disabled(busyFn).OnClick(func() {
				a.update(func() {
					a.dnsDlg = &dnsDialog{}
					a.dnsDlgVer++
				})
			})
		})
	}, func(r *rows) {
		ui.Dynamic(func() {
			_ = sig.dnsVer.Get()
			cn := sig.conn.Get()
			fusionOn := cn.info.Fusion != nil && cn.info.Fusion.Active
			busy := busyFn()
			a.mu.Lock()
			st := a.dnsView.status
			a.mu.Unlock()
			if st == nil {
				return
			}
			s := st.Settings
			entries := dnsmanager.EffectiveUpstreams(s)
			var sr rows

			// Context hint when Handle all DNS is off or in No privileges mode.
			hint := ""
			switch {
			case st.State == dnsmanager.StateUnavailable && fusionOn && s.All:
				hint = L.DNSServersHintNoPrivFusion()
			case st.State == dnsmanager.StateUnavailable && !fusionOn:
				hint = L.DNSServersHintNoPriv()
			case !s.All:
				hint = L.DNSServersHintOff()
			}
			if hint != "" {
				sr.Block("dns-servers-hint", func() {
					ui.Text(hint).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
				})
			}

			// Query strategy selector with dynamic description matching the selected strategy.
			stratAbout := strategyAbout(s.UpstreamStrategy)
			hasDirect, hasExit := false, false
			for _, e := range entries {
				if e.Kind == dnsmanager.UpstreamSystem || e.Route != dnsmanager.RouteExit {
					hasDirect = true
				} else {
					hasExit = true
				}
			}
			if dnsmanager.EffectiveStrategy(s.UpstreamStrategy) == dnsmanager.StrategyParallel && hasDirect && hasExit {
				stratAbout += " " + L.DNSStrategyParallelMixedHint()
			}
			sr.Row("dns-strategy", iconSplit, L.DNSStrategyTitle(), stratAbout, func() {
				optsFn := func() []string {
					return []string{
						L.DNSStrategyFallback(),
						L.DNSStrategyStrict(),
						L.DNSStrategyParallel(),
						L.DNSStrategyFastest(),
					}
				}
				ui.Select(stratSig, optsFn).Key("dns-strategy-sel").Disabled(busyFn).Label(L.DNSStrategyTitle()).OnChange(func() {
					want := strategyFromLabel(stratSig.Peek())
					a.mu.Lock()
					cur := a.dnsView.status
					a.mu.Unlock()
					if cur == nil {
						return
					}
					next := cur.Settings
					next.UpstreamStrategy = want
					a.setDNS(next)
				})
			})

			// Ordered upstream server entries.
			for i, item := range entries {
				idx, entry := i, item
				var us dnsmanager.UpstreamState
				if idx < len(st.UpstreamStates) {
					us = st.UpstreamStates[idx]
				}
				if entry.Kind == dnsmanager.UpstreamSystem {
					about := L.DNSSystemDefaultNone()
					if len(st.SystemUpstreams) > 0 {
						about = L.DNSSystemDefaultAbout(strings.Join(st.SystemUpstreams, ", "))
					}
					sr.Row("dns-up-sys-"+strconv.Itoa(idx), iconGlobe, fmt.Sprintf("%d. %s", idx+1, L.DNSSystemDefault()), about, func() {
						ui.Row().Style(style.Gap(4)).Children(func() {
							ui.Button(L.FusionPriorityMoveUp()).Key("dns-up-mvup-sys").Disabled(busy || idx == 0).OnClick(func() {
								updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
									return swapUpstreams(list, idx, idx-1)
								})
							})
							ui.Button(L.FusionPriorityMoveDown()).Key("dns-up-mvdn-sys").Disabled(busy || idx == len(entries)-1).OnClick(func() {
								updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
									return swapUpstreams(list, idx, idx+1)
								})
							})
							ui.Button(L.ActionRemove()).Key("dns-up-rm-sys").Disabled(busy || len(entries) <= 1).OnClick(func() {
								updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
									return slices.Delete(list, idx, idx+1)
								})
							})
						})
					})
					continue
				}

				title := fmt.Sprintf("%d. %s", idx+1, entry.Address)
				if tag := protoBadge(us.Proto); tag != "" {
					title += " · " + tag
				}
				about := L.DNSRouteDirect()
				if entry.Route == dnsmanager.RouteExit {
					about = L.DNSRouteExitVia(dnsExitTargetLabel(st, entry))
				}
				if entry.Bootstrap != "" {
					about += " · " + entry.Bootstrap
				}
				col := style.Color{}
				if us.DirectFallback {
					about += " · " + L.DNSRouteFallbackAbout(dnsFallbackReason(us.Reason))
					col = k.warn
				}
				rowKey := "dns-up-" + strconv.Itoa(idx) + "-" + entry.Address
				sr.RowIn(rowKey, iconServer, title, about, col, func() {
					ui.Row().Style(style.Gap(4)).Children(func() {
						ui.Button(L.FusionPriorityMoveUp()).Key("dns-up-mvup-" + strconv.Itoa(idx)).Disabled(busy || idx == 0).OnClick(func() {
							updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
								return swapUpstreams(list, idx, idx-1)
							})
						})
						ui.Button(L.FusionPriorityMoveDown()).Key("dns-up-mvdn-" + strconv.Itoa(idx)).Disabled(busy || idx == len(entries)-1).OnClick(func() {
							updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
								return swapUpstreams(list, idx, idx+1)
							})
						})
						ui.Button(L.ActionEdit()).Key("dns-up-edit-" + strconv.Itoa(idx)).Disabled(busy).OnClick(func() {
							openUpstreamDlg(idx, entry)
						})
						ui.Button(L.ActionRemove()).Key("dns-up-rm-" + strconv.Itoa(idx)).Disabled(busy).OnClick(func() {
							updateUpstreams(func(list []dnsmanager.UpstreamEntry) []dnsmanager.UpstreamEntry {
								return slices.Delete(list, idx, idx+1)
							})
						})
					})
				})
			}

			// Domain forwarding rules.
			for _, rItem := range s.Rules {
				rule := rItem
				sr.Row("dns-rule-"+rule.Suffix, iconRoute, rule.Suffix, L.DNSRuleAbout(strings.Join(rule.Servers, ", ")), func() {
					ui.Button(L.ActionRemove()).Key("dns-rule-rm-" + rule.Suffix).Disabled(busy).OnClick(func() {
						next := s
						next.Rules = slices.DeleteFunc(slices.Clone(s.Rules), func(x dnsmanager.ForwardRule) bool { return x.Suffix == rule.Suffix })
						a.setDNS(next)
					})
				})
			}
		})
	})
}

func swapUpstreams(list []dnsmanager.UpstreamEntry, i, j int) []dnsmanager.UpstreamEntry {
	out := slices.Clone(list)
	if i >= 0 && i < len(out) && j >= 0 && j < len(out) {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func protoBadge(p dnsmanager.UpstreamProto) string {
	switch p {
	case dnsmanager.ProtoDoH:
		return "DoH"
	case dnsmanager.ProtoDoT:
		return "DoT"
	case dnsmanager.ProtoTCP:
		return "TCP"
	}
	return ""
}

func dnsExitTargetLabel(st *dnsmanager.Status, e dnsmanager.UpstreamEntry) string {
	if e.ExitNetwork == "" {
		return L.DNSRouteExitGlobal()
	}
	if st != nil {
		for _, c := range st.ExitCandidates {
			if c.Network == e.ExitNetwork && c.Node == e.ExitNode {
				nodeTitle := friendlyName(c.Hostname)
				if c.Node == "" && c.Hostname != "" {
					nodeTitle = L.ExitListTitle(c.Hostname)
				}
				return c.NetworkName + " · " + nodeTitle
			}
		}
	}
	if e.ExitName != "" {
		return e.ExitName
	}
	title := networkTitle(st, e.ExitNetwork)
	if e.ExitNode != "" {
		return title + " · " + e.ExitNode
	}
	return title
}

func dnsFallbackReason(reason string) string {
	switch reason {
	case "no-global-exit":
		return L.DNSFallbackNoGlobal()
	case "network-stopped":
		return L.DNSFallbackStopped()
	case "network-missing":
		return L.DNSFallbackMissing()
	case "peer-offline":
		return L.DNSFallbackOffline()
	case "needs-fusion":
		return L.DNSFallbackNeedsFusion()
	case "exit-conflict":
		return L.DNSFallbackConflict()
	case "android-global-only":
		return L.DNSFallbackAndroidGlobal()
	case "mini":
		return L.ExitReasonMini()
	case "no-tun":
		return L.ExitReasonNoTun()
	}
	return L.DNSFallbackOffline()
}

// dnsLookup answers a name as MyGo DNS would, and says what answered it.
func (a *App) dnsLookup(r *rows, sig *appSignals, lookupSig *ui.Signal[string]) {
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	goLookup := func() {
		name := strings.TrimSpace(lookupSig.Peek())
		if name != "" {
			a.lookUpName(name)
		}
	}
	r.Section("dns-lookup", L.SectionDNSLookup(), nil, func(r *rows) {
		r.Row("dns-lookup-row", iconSearch, L.DNSLookupTitle(), L.DNSLookupAbout(), func() {
			in := ui.TextInput(lookupSig).Placeholder("nas.home.mygo.internal").OnSubmit(goLookup).OnChange(func() {
				a.update(func() {
					a.dnsView.lookup = lookupSig.Peek()
					a.dnsVer++
				})
			})
			in.Key("dns-lookup-in").Style(style.Width(rowControlW - 70)).Label(L.DNSLookupTitle())
			ui.Button(L.ActionLookUp()).Key("dns-lookup-go").Disabled(func() bool {
				return busyFn() || strings.TrimSpace(lookupSig.Get()) == ""
			}).OnClick(goLookup)
		})
		ui.Dynamic(func() {
			_ = sig.dnsVer.Get()
			a.mu.Lock()
			q := a.dnsView.result
			st := a.dnsView.status
			a.mu.Unlock()
			if q == nil {
				return
			}
			var sr rows
			sr.Block("dns-lookup-result", func() {
				answers := L.DNSLookupNone()
				if len(q.Answers) > 0 {
					answers = strings.Join(q.Answers, ", ")
				}
				ui.Text(q.Name + "  →  " + answers).Selectable()
				ui.Text(dnsRuleWords(st, q)).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
			})
		})
	})
}

// dnsStateWords says what MyGo DNS does now, for the state row.
func dnsStateWords(st *dnsmanager.Status, k tokens) (title, about string, col style.Color) {
	switch st.State {
	case dnsmanager.StateActive:
		return L.DNSStateActive(), L.DNSStateActiveAbout(), style.Color{}
	case dnsmanager.StateIdle:
		return L.DNSStateIdle(), L.DNSStateIdleAbout(), style.Color{}
	case dnsmanager.StateOff:
		return L.DNSStateOff(), L.DNSStateOffAbout(), style.Color{}
	case dnsmanager.StateUnavailable:
		return L.DNSStateUnavailable(), L.DNSStateUnavailableAbout(), style.Color{}
	case dnsmanager.StateUnsupported:
		return L.DNSStateUnsupported(), L.DNSStateUnsupportedAbout(dnsReason(st.Error)), k.warn
	}
	return L.DNSStateFailed(), L.DNSStateFailedAbout(dnsReason(st.Error)), k.bad
}

// dnsPausedWords says why every other name is not handled although "handle
// all DNS" is on ("" when it is not paused).
func dnsPausedWords(p dnsmanager.Pause) string {
	switch p {
	case dnsmanager.PauseUnreachable:
		return L.DNSAllPausedUnreachable()
	case dnsmanager.PauseNoAnswer:
		return L.DNSAllPausedNoAnswer()
	case dnsmanager.PauseLoop:
		return L.DNSAllPausedLoop()
	}
	return ""
}

// dnsReason is the part of a daemon error after its generic prefix.
func dnsReason(err string) string {
	if _, after, ok := strings.Cut(err, dnsmanager.ErrUnsupported.Error()+": "); ok {
		return after
	}
	return err
}

// dnsRuleWords says what answered a looked-up name.
func dnsRuleWords(st *dnsmanager.Status, q *dnsmanager.QueryLog) string {
	switch q.Rule {
	case dnsmanager.RuleNetwork, dnsmanager.RuleReverse, dnsmanager.RuleTailnet:
		return L.DNSAnsweredNetwork(networkTitle(st, q.Network))
	case dnsmanager.RuleLegacy:
		return L.DNSAnsweredLegacy(networkTitle(st, q.Network))
	case dnsmanager.RuleAlias:
		return L.DNSAnsweredAlias(q.Suffix)
	case dnsmanager.RulePrivate:
		return L.DNSAnsweredPrivate()
	case dnsmanager.RuleForward, dnsmanager.RuleSplit:
		return L.DNSAnsweredRule(q.Suffix, q.Upstream)
	case dnsmanager.RuleExit:
		if q.RCode == "server-failure" {
			return L.DNSAnsweredNoServer()
		}
		return L.DNSAnsweredUpstreamExit(q.Upstream, networkTitle(st, q.Network))
	case dnsmanager.RuleUpstream:
		if q.RCode == "server-failure" {
			return L.DNSAnsweredNoServer()
		}
		if q.Network != "" {
			return L.DNSAnsweredUpstreamExit(q.Upstream, networkTitle(st, q.Network))
		}
		if q.DirectFallback {
			return L.DNSAnsweredUpstreamFallback(q.Upstream)
		}
		return L.DNSAnsweredUpstream(q.Upstream)
	}
	return L.DNSAnsweredRefused()
}

// networkTitle names a network of the status by its ID (never the ID).
func networkTitle(st *dnsmanager.Status, id string) string {
	if st != nil {
		for _, n := range st.Networks {
			if n.ID == id {
				return n.Title
			}
		}
		for _, c := range st.ExitCandidates {
			if c.Network == id && c.NetworkName != "" {
				return c.NetworkName
			}
		}
	}
	return L.DNSOtherNetwork()
}

func uniq(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

// loadDNS reads the daemon's DNS state.
// Notes: marks the state loaded at once so the page asks once per refresh.
func (a *App) loadDNS() {
	cl := a.client()
	if cl == nil {
		return
	}
	a.mu.Lock()
	a.busy["dns"] = true
	a.dnsView.loaded, a.dnsView.loadedAt = true, time.Now()
	a.mu.Unlock()
	go func() {
		resp, err := cl.Do(a.ctx, localapi.Request{Type: localapi.RequestDNSStatus})
		a.update(func() {
			delete(a.busy, "dns")
			a.dnsView.loadedAt = time.Now()
			if err != nil {
				a.dnsView.status, a.dnsView.err = nil, dnsError(err)
				return
			}
			a.dnsView.setStatus(resp.DNS)
		})
	}()
}

// dnsError words a failed DNS request; a daemon from before MyGo DNS
// answers "unknown request".
func dnsError(err error) string {
	if localapi.CodeOf(err) == "" && strings.Contains(err.Error(), "unknown request") {
		return L.DNSOldService()
	}
	return describeError(err)
}

// setDNS sends new settings; the daemon applies them before answering.
func (a *App) setDNS(s dnsmanager.Settings) {
	a.dnsDo(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &s}}, L.ToastDNSSaved(), nil)
}

// dnsDo runs a DNS request and shows the status it answers with; then
// runs under a.mu after success, before the status is shown.
func (a *App) dnsDo(req localapi.Request, ok string, then func()) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["dns"] = true })
	go func() {
		resp, err := cl.Do(a.ctx, req)
		a.update(func() {
			delete(a.busy, "dns")
			if err != nil {
				if a.dnsDlg != nil {
					a.dnsDlg.err = dnsError(err)
					a.dnsDlgVer++
				} else {
					a.setToast(dnsError(err), true)
				}
				return
			}
			if then != nil {
				then()
			}
			if resp.DNS != nil {
				a.dnsView.setStatus(resp.DNS)
			}
			if ok != "" {
				a.setToast(ok, false)
			}
		})
	}()
}

// lookUpName asks the daemon to answer a name.
func (a *App) lookUpName(name string) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["dns"] = true })
	go func() {
		resp, err := cl.Do(a.ctx, localapi.Request{Type: localapi.RequestDNSQuery, DNS: &localapi.DNSRequest{Name: name}})
		a.update(func() {
			delete(a.busy, "dns")
			if err != nil {
				a.setToast(dnsError(err), true)
				return
			}
			a.dnsView.result = resp.DNSQuery
		})
	}()
}

// dnsDialogView renames a network's zone, adds an alias, adds/edits a custom
// DNS server, or adds a forwarding rule.
func (a *App) dnsDialogView() {
	sig, k := a.sig, tok()
	closeDlg := func() {
		a.update(func() { a.dnsDlg = nil })
	}
	titleFn := func() string {
		_ = sig.dnsDlgVer.Get()
		a.mu.Lock()
		d := a.dnsDlg
		a.mu.Unlock()
		if d == nil {
			return ""
		}
		switch {
		case d.network != "":
			return L.DNSLabelTitle(d.title)
		case d.alias:
			return L.DNSAliasAddTitle()
		case d.upstream:
			if d.editIdx >= 0 {
				return L.DNSUpstreamEditTitle()
			}
			return L.DNSUpstreamAddTitle()
		}
		return L.DNSRuleAddTitle()
	}
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	a.dialog("dns-dlg", sig.dnsDlgOpen, titleFn, closeDlg, func(r *rows) {
		ui.DynamicOn(func() *dnsDialog {
			_ = sig.dnsDlgVer.Get()
			a.mu.Lock()
			d := a.dnsDlg
			a.mu.Unlock()
			return d
		}, func(d *dnsDialog) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.dnsDlgVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})

			r.List("dns-dlg-fields", func(r *rows) {
				switch {
				case d.network != "":
					r.Row("dns-dlg-label", nil, L.FieldDNSLabel(), L.DNSLabelAutoAbout(d.auto), func() {
						in := ui.TextInput(ds.label).Placeholder(d.auto).OnChange(func() { d.label = ds.label.Peek() })
						in.Key("dns-dlg-label-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.Block("dns-dlg-label-preview", func() {
						ui.Text(func() string {
							label := strings.TrimSpace(ds.label.Get())
							if label == "" {
								label = d.auto
							}
							return L.DNSLabelAbout(label + "." + dnsmanager.Zone)
						}).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
					})
				case d.alias:
					r.Row("dns-dlg-alias", nil, L.FieldDNSAlias(), L.DNSAliasFieldAbout(), func() {
						in := ui.TextInput(ds.name).Placeholder("files.mygo.internal").OnChange(func() { d.name = ds.name.Peek() })
						in.Key("dns-dlg-alias-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.Row("dns-dlg-target", nil, L.FieldDNSTarget(), L.DNSTargetAbout(), func() {
						in := ui.TextInput(ds.target).Placeholder("nas.home.mygo.internal").OnChange(func() { d.target = ds.target.Peek() })
						in.Key("dns-dlg-target-in").Style(style.Width(rowControlW))
					})
				case d.upstream:
					r.Row("dns-dlg-addr", nil, L.FieldDNSAddress(), L.DNSAddressAbout(), func() {
						in := ui.TextInput(ds.address).Placeholder("1.1.1.1 / tls://1.1.1.1 / https://1.1.1.1/dns-query").OnChange(func() { d.address = ds.address.Peek() })
						in.Key("dns-dlg-addr-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					ui.Show(func() bool { return needsBootstrapAddr(ds.address.Get()) }, func() {
						subR := rows{Count: 1}
						subR.Row("dns-dlg-boot", nil, L.FieldDNSBootstrap(), L.DNSBootstrapAbout(), func() {
							in := ui.TextInput(ds.bootstrap).Placeholder("8.8.8.8").OnChange(func() { d.bootstrap = ds.bootstrap.Peek() })
							in.Key("dns-dlg-boot-in").Style(style.Width(rowControlW))
						})
					})
					r.Row("dns-dlg-route", nil, L.FieldDNSRoute(), L.DNSRouteAbout(), func() {
						ui.Segmented(ds.routeIdx, L.DNSRouteDirect(), L.DNSRouteExit()).Key("dns-dlg-route-seg").Label(L.FieldDNSRoute()).OnChange(func() {
							d.routeIdx = ds.routeIdx.Peek()
						})
					})
					ui.Show(func() bool { return ds.routeIdx.Get() == 1 }, func() {
						labels := make([]string, len(d.exitOptions))
						needsFusion := false
						for i, o := range d.exitOptions {
							labels[i] = o.label
							if o.reason == "needs-fusion" {
								needsFusion = true
							}
						}
						subR := rows{Count: 1}
						subR.Row("dns-dlg-exit", nil, L.FieldDNSExitNode(), L.DNSExitNodeAbout(), func() {
							ui.Select(ds.exitLabel, labels).Key("dns-dlg-exit-sel").Style(style.Width(rowControlW)).Label(L.FieldDNSExitNode()).OnChange(func() {
								d.exitLabel = ds.exitLabel.Peek()
							})
						})
						if needsFusion {
							subR.Block("dns-dlg-fusion-hint", func() {
								ui.Text(L.DNSExitNeedsFusionHint()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
							})
						}
					})
				default:
					r.Row("dns-dlg-suffix", nil, L.FieldDNSSuffix(), L.DNSSuffixAbout(), func() {
						in := ui.TextInput(ds.suffix).Placeholder("corp.example").OnChange(func() { d.suffix = ds.suffix.Peek() })
						in.Key("dns-dlg-suffix-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.Row("dns-dlg-servers", nil, L.FieldDNSServers(), L.DNSRuleServersAbout(), func() {
						in := ui.TextInput(ds.servers).Placeholder("10.0.0.53").OnChange(func() { d.servers = ds.servers.Peek() })
						in.Key("dns-dlg-servers-in").Style(style.Width(rowControlW))
					})
				}
			})
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(style.FontSize(sizeSmall), style.TextColor(k.bad), style.Margin(10, 4, 0, 4))
			})
		})
	}, func(close func()) {
		ui.Spacer()
		ui.Button(L.ActionCancel()).Key("dns-dlg-cancel").OnClick(close)
		ui.PrimaryButton(L.ActionSave()).Key("dns-dlg-save").Disabled(busyFn).Style(style.MinWidth(88)).OnClick(func() {
			a.mu.Lock()
			d := a.dnsDlg
			var s dnsmanager.Settings
			if a.dnsView.status != nil {
				s = a.dnsView.status.Settings
			}
			if d == nil {
				a.mu.Unlock()
				return
			}
			network, label := d.network, d.label
			alias, name, target := d.alias, d.name, d.target
			upstream, editIdx := d.upstream, d.editIdx
			address, bootstrap := d.address, d.bootstrap
			routeIdx, exitLabel := d.routeIdx, d.exitLabel
			exitOptions := slices.Clone(d.exitOptions)
			suffix, servers := d.suffix, d.servers
			a.mu.Unlock()

			done := func() { a.dnsDlg = nil }
			if network != "" {
				a.dnsDo(localapi.Request{Type: localapi.RequestDNSLabel, Network: network,
					DNS: &localapi.DNSRequest{Label: strings.TrimSpace(label)}}, L.ToastDNSSaved(), done)
				return
			}
			next := s
			switch {
			case alias:
				next.Aliases = maps.Clone(s.Aliases)
				if next.Aliases == nil {
					next.Aliases = map[string]string{}
				}
				next.Aliases[dnsmanager.Canonical(strings.TrimSpace(name))] = strings.TrimSpace(target)
			case upstream:
				entry := dnsmanager.UpstreamEntry{
					Kind:      dnsmanager.UpstreamCustom,
					Address:   strings.TrimSpace(address),
					Bootstrap: strings.TrimSpace(bootstrap),
					Route:     dnsmanager.RouteDirect,
				}
				if !needsBootstrapAddr(entry.Address) {
					entry.Bootstrap = ""
				}
				if routeIdx == 1 {
					entry.Route = dnsmanager.RouteExit
					for _, opt := range exitOptions {
						if opt.label == exitLabel {
							entry.ExitNetwork = opt.network
							entry.ExitNode = opt.node
							entry.ExitName = opt.name
							break
						}
					}
				}
				list := dnsmanager.EffectiveUpstreams(s)
				if editIdx >= 0 && editIdx < len(list) {
					list[editIdx] = entry
				} else {
					list = append(list, entry)
				}
				next.UpstreamList = list
				next.Upstreams = nil
			default:
				next.Rules = append(slices.Clone(s.Rules), dnsmanager.ForwardRule{Suffix: strings.TrimSpace(suffix), Servers: splitNames(servers)})
			}
			a.dnsDo(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &next}}, L.ToastDNSSaved(), done)
		})
	})
}

// peerDNSName is the name a peer row copies: its MyGo name while MyGo DNS
// answers the network's names, else EasyTier's own MagicDNS name.
func peerDNSName(p localapi.PeerInfo, n localapi.NetworkStatus) string {
	if n.DNSZone != "" && p.DNSName != "" {
		return p.DNSName
	}
	if p.NodeName != "" {
		return p.NodeName
	}
	if n.DNSZone != "" {
		return ""
	}
	return magicDNSName(p.Hostname, n.MagicDNSZone)
}
