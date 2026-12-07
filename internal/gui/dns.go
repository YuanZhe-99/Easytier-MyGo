package gui

import (
	"maps"
	"slices"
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
// answers, the servers for other names, and a name looked up on request.

// dnsRefresh is how old the shown DNS state may be before the page reads
// it again (networks come and go meanwhile).
const dnsRefresh = 5 * time.Second

// dnsState is the DNS page's view state.
type dnsState struct {
	loaded   bool
	loadedAt time.Time
	status   *dnsmanager.Status
	err      string
	// upstreams is the servers field; edited marks it as the user's, so a
	// refresh does not overwrite it.
	upstreams string
	edited    bool
	// lookup is the name to look up; result its last answer.
	lookup string
	result *dnsmanager.QueryLog
}

// setStatus shows a status the daemon answered with (under a.mu, on the
// UI thread); the servers field follows it unless the user edits it.
func (ds *dnsState) setStatus(st *dnsmanager.Status) {
	ds.status, ds.err, ds.loadedAt = st, "", time.Now()
	if st != nil && !ds.edited {
		ds.upstreams = strings.Join(st.Settings.Upstreams, ", ")
	}
}

// dnsDialog renames a network's zone (label, network set), adds an alias
// (alias set) or adds a forwarding rule (neither).
type dnsDialog struct {
	network string
	title   string
	label   string // the user's label; "" follows the network's name
	auto    string // the label the network's name gives
	alias   bool
	name    string
	target  string
	suffix  string
	servers string
	err     string
	sig     *dnsDialogSignals
}

// dnsDialogSignals holds reactive field signals backing dnsDialog.
type dnsDialogSignals struct {
	label, name, target, suffix, servers, err *ui.Signal[string]
}

// ensureSignals returns or initializes the reactive signals backing d.
func (d *dnsDialog) ensureSignals() *dnsDialogSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &dnsDialogSignals{
		label:   ui.NewSignal(d.label),
		name:    ui.NewSignal(d.name),
		target:  ui.NewSignal(d.target),
		suffix:  ui.NewSignal(d.suffix),
		servers: ui.NewSignal(d.servers),
		err:     ui.NewSignal(d.err),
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
	d.sig.err.Set(d.err)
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
	initUpstreams := a.dnsView.upstreams
	initLookup := a.dnsView.lookup
	a.mu.Unlock()
	upstreamsSig := ui.NewSignal(initUpstreams)
	lookupSig := ui.NewSignal(initLookup)
	firstSync := true
	ui.Watch(sig.dnsVer.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		a.mu.Lock()
		up, lu := a.dnsView.upstreams, a.dnsView.lookup
		a.mu.Unlock()
		if upstreamsSig.Peek() != up {
			upstreamsSig.Set(up)
		}
		if lookupSig.Peek() != lu {
			lookupSig.Set(lu)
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
			currentSettings := func() (dnsmanager.Settings, bool) {
				a.mu.Lock()
				st := a.dnsView.status
				a.mu.Unlock()
				if st == nil {
					return dnsmanager.Settings{}, false
				}
				return st.Settings, true
			}

			r.section("dns-names", L.SectionDNSNames(), nil, func(r *rows) {
				r.row("dns-on", iconGlobe, L.DNSNamesTitle(), L.DNSNamesAbout(), func() {
					syncSwitch(func() bool {
						ds, ok := dnsSnapshot()
						return !ok || !ds.status.Settings.Off
					}, L.DNSNamesTitle(), func(on bool) {
						if s, ok := currentSettings(); ok {
							s.Off = !on
							a.setDNS(s)
						}
					}).Key("dns-on-sw").Disabled(busyFn)
				})
				ui.Dynamic(func() {
					ds, ok := dnsSnapshot()
					if !ok {
						return
					}
					st := ds.status
					title, about, col := dnsStateWords(st, k)
					subR := rows{n: 1}
					subR.rowIn("dns-state", iconPulse, title, about, col, func() {
						if st.State == dnsmanager.StateUnavailable {
							ui.Button(L.SettingsRunMode()).Key("dns-runmode").OnClick(func() {
								a.openSettings(setRunMode)
							})
						}
					})
				})
				r.row("dns-all", iconRoute, L.DNSAllTitle(), L.DNSAllAbout(), func() {
					syncSwitch(func() bool {
						ds, ok := dnsSnapshot()
						return ok && ds.status.Settings.All
					}, L.DNSAllTitle(), func(all bool) {
						if s, ok := currentSettings(); ok {
							s.All = all
							a.setDNS(s)
						}
					}).Key("dns-all-sw").Disabled(func() bool {
						ds, ok := dnsSnapshot()
						return busyFn() || (ok && ds.status.Settings.Off)
					})
				})
			})
			r.section("dns-nets", L.SectionDNSNetworks(), nil, func(r *rows) {
				ui.Dynamic(func() {
					ds, ok := dnsSnapshot()
					if !ok {
						return
					}
					busy := busyFn()
					st := ds.status
					var sr rows
					if len(st.Networks) == 0 {
						sr.row("dns-nets-none", iconNetwork, L.DNSNoNetworks(), L.DNSNoNetworksAbout(), nil)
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
						sr.rowIn("dns-net-"+net.ID, iconNetwork, net.Title, about, col, func() {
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
				sr.section("dns-conflicts", L.SectionDNSConflicts(), nil, func(r *rows) {
					for _, conflict := range st.Conflicts {
						cf := conflict
						about := L.DNSConflictAbout(strings.Join(uniq(cf.Hosts), ", "))
						if cf.Bound != "" {
							about = L.DNSConflictBound(networkTitle(st, cf.Bound))
						}
						r.rowIn("dns-cf-"+cf.Name, iconAlert, cf.Name, about, k.warn, func() {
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
			a.dnsForwarding(r, sig, upstreamsSig)
			a.dnsLookup(r, sig, lookupSig)
		})
	})
}

// dnsAliases is the user's own names, each pointing at another name.
func (a *App) dnsAliases(r *rows, sig *appSignals) {
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	r.section("dns-aliases", L.SectionDNSAliases(), func() {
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
				sr.row("dns-alias-none", iconTag, L.DNSAliasesNone(), L.DNSAliasesNoneAbout(), nil)
			}
			for _, kName := range slices.Sorted(maps.Keys(s.Aliases)) {
				name := kName
				sr.row("dns-alias-"+name, iconTag, name, L.DNSAliasAbout(s.Aliases[name]), func() {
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

// dnsForwarding is the servers for other names and the forwarding rules.
func (a *App) dnsForwarding(r *rows, sig *appSignals, upstreamsSig *ui.Signal[string]) {
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	editedFn := func() bool {
		_ = sig.dnsVer.Get()
		a.mu.Lock()
		ed := a.dnsView.edited
		a.mu.Unlock()
		return ed
	}
	r.section("dns-fwd", L.SectionDNSForwarding(), func() {
		ui.Button(L.ActionAddRule()).Key("dns-rule-add").Disabled(busyFn).OnClick(func() {
			a.update(func() {
				a.dnsDlg = &dnsDialog{}
				a.dnsDlgVer++
			})
		})
	}, func(r *rows) {
		r.row("dns-servers", iconServer, L.FieldDNSServers(), L.DNSServersAbout(), func() {
			// Bound to the page's signal, edited on the UI thread only.
			in := ui.TextInput(upstreamsSig).Placeholder(L.DNSServersPlaceholder()).OnChange(func() {
				a.update(func() {
					a.dnsView.upstreams = upstreamsSig.Peek()
					a.dnsView.edited = true
					a.dnsVer++
				})
			})
			in.Key("dns-servers-in").Style(style.Width(rowControlW - 70)).Label(L.FieldDNSServers())
			ui.Button(L.ActionSave()).Key("dns-servers-save").Disabled(func() bool {
				return busyFn() || !editedFn()
			}).OnClick(func() {
				a.mu.Lock()
				st := a.dnsView.status
				if st == nil {
					a.mu.Unlock()
					return
				}
				next := st.Settings
				next.Upstreams = splitNames(a.dnsView.upstreams)
				a.mu.Unlock()
				a.setDNS(next)
			})
		})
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
			if len(s.Upstreams) == 0 && len(st.Upstreams) > 0 {
				var sr rows
				sr.block("dns-servers-sys", func() {
					ui.Text(L.DNSServersSystem(strings.Join(st.Upstreams, ", "))).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
				})
			}
			for _, rItem := range s.Rules {
				rule := rItem
				sr := rows{n: 1}
				sr.row("dns-rule-"+rule.Suffix, iconRoute, rule.Suffix, L.DNSRuleAbout(strings.Join(rule.Servers, ", ")), func() {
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

// dnsLookup answers a name as MyGo DNS would, and says what answered it.
func (a *App) dnsLookup(r *rows, sig *appSignals, lookupSig *ui.Signal[string]) {
	busyFn := func() bool { return sig.busy.Get()["dns"] }
	goLookup := func() {
		name := strings.TrimSpace(lookupSig.Peek())
		if name != "" {
			a.lookUpName(name)
		}
	}
	r.section("dns-lookup", L.SectionDNSLookup(), nil, func(r *rows) {
		r.row("dns-lookup-row", iconSearch, L.DNSLookupTitle(), L.DNSLookupAbout(), func() {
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
			sr.block("dns-lookup-result", func() {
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
	case dnsmanager.RuleNetwork, dnsmanager.RuleReverse:
		return L.DNSAnsweredNetwork(networkTitle(st, q.Network))
	case dnsmanager.RuleLegacy:
		return L.DNSAnsweredLegacy(networkTitle(st, q.Network))
	case dnsmanager.RuleAlias:
		return L.DNSAnsweredAlias(q.Suffix)
	case dnsmanager.RulePrivate:
		return L.DNSAnsweredPrivate()
	case dnsmanager.RuleForward:
		return L.DNSAnsweredRule(q.Suffix, q.Upstream)
	case dnsmanager.RuleUpstream:
		if q.RCode == "server-failure" {
			return L.DNSAnsweredNoServer()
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
	a.dnsDo(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &s}}, L.ToastDNSSaved(), func() {
		a.dnsView.edited = false
	})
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

// dnsDialogView renames a network's zone or adds a forwarding rule.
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

			r.list("dns-dlg-fields", func(r *rows) {
				switch {
				case d.network != "":
					r.row("dns-dlg-label", nil, L.FieldDNSLabel(), L.DNSLabelAutoAbout(d.auto), func() {
						in := ui.TextInput(ds.label).Placeholder(d.auto).OnChange(func() { d.label = ds.label.Peek() })
						in.Key("dns-dlg-label-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.block("dns-dlg-label-preview", func() {
						ui.Text(func() string {
							label := strings.TrimSpace(ds.label.Get())
							if label == "" {
								label = d.auto
							}
							return L.DNSLabelAbout(label + "." + dnsmanager.Zone)
						}).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
					})
				case d.alias:
					r.row("dns-dlg-alias", nil, L.FieldDNSAlias(), L.DNSAliasFieldAbout(), func() {
						in := ui.TextInput(ds.name).Placeholder("files.mygo.internal").OnChange(func() { d.name = ds.name.Peek() })
						in.Key("dns-dlg-alias-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.row("dns-dlg-target", nil, L.FieldDNSTarget(), L.DNSTargetAbout(), func() {
						in := ui.TextInput(ds.target).Placeholder("nas.home.mygo.internal").OnChange(func() { d.target = ds.target.Peek() })
						in.Key("dns-dlg-target-in").Style(style.Width(rowControlW))
					})
				default:
					r.row("dns-dlg-suffix", nil, L.FieldDNSSuffix(), L.DNSSuffixAbout(), func() {
						in := ui.TextInput(ds.suffix).Placeholder("corp.example").OnChange(func() { d.suffix = ds.suffix.Peek() })
						in.Key("dns-dlg-suffix-in").Style(style.Width(rowControlW)).AutoFocus()
					})
					r.row("dns-dlg-servers", nil, L.FieldDNSServers(), L.DNSRuleServersAbout(), func() {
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
			suffix, servers := d.suffix, d.servers
			a.mu.Unlock()

			done := func() { a.dnsDlg = nil }
			if network != "" {
				a.dnsDo(localapi.Request{Type: localapi.RequestDNSLabel, Network: network,
					DNS: &localapi.DNSRequest{Label: strings.TrimSpace(label)}}, L.ToastDNSSaved(), done)
				return
			}
			next := s
			if alias {
				next.Aliases = maps.Clone(s.Aliases)
				if next.Aliases == nil {
					next.Aliases = map[string]string{}
				}
				next.Aliases[dnsmanager.Canonical(strings.TrimSpace(name))] = strings.TrimSpace(target)
			} else {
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
