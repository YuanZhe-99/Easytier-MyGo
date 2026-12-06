package gui

import (
	"maps"
	"slices"
	"strings"
	"time"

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
}

// dnsPage shows MyGo DNS.
// Side effects: reads the daemon's DNS state when it is missing or older
// than dnsRefresh.
func (a *App) dnsPage(c *ui.Context) {
	t, k := c.Theme(), tok(c)
	r := a.settingsRows(c)
	a.mu.Lock()
	ds, connected, busy := a.dnsView, a.connected, a.busy["dns"]
	a.mu.Unlock()
	if connected && !busy && (!ds.loaded || time.Since(ds.loadedAt) > dnsRefresh) {
		a.loadDNS()
	}
	if ds.loaded {
		c.After(dnsRefresh)
	}
	pageColumn(c, "set-dns", pageColumnW, func() {
		pageIntro(c, L.SettingsDNS(), a.str(L.SettingsDNSAbout, L.PhoneSettingsDNSAbout))
		st := ds.status
		switch {
		case !connected:
			ui.Box(c).Height(14)
			callout(c, "dns-offline", k.warn, iconAlert, msgNotConnected(), nil)
			return
		case ds.err != "":
			ui.Box(c).Height(14)
			callout(c, "dns-err", k.warn, iconAlert, ds.err, nil)
			return
		case st == nil:
			ui.Row(c.Key("dns-loading")).Gap(8).AlignItems(ui.Center).Margin(18, 4, 0, 4).Children(func() {
				ui.Spinner(c)
				ui.Text(c, L.DNSLoading()).TextColor(t.TextMuted)
			})
			return
		}
		s := st.Settings
		r.section(c, "dns-names", L.SectionDNSNames(), nil, func(r *rows) {
			on := !s.Off
			r.row(c, "dns-on", iconGlobe, L.DNSNamesTitle(), L.DNSNamesAbout(), func() {
				if ui.Switch(c.Key("dns-on-sw"), &on).Label(L.DNSNamesTitle()).Disabled(busy).Changed() {
					next := s
					next.Off = !on
					a.setDNS(next)
				}
			})
			title, about, col := dnsStateWords(st, k)
			r.rowIn(c, "dns-state", iconPulse, title, about, col, func() {
				if st.State == dnsmanager.StateUnavailable && ui.Button(c.Key("dns-runmode"), L.SettingsRunMode()).Clicked() {
					a.openSettings(setRunMode)
				}
			})
			all := s.All
			r.row(c, "dns-all", iconRoute, L.DNSAllTitle(), L.DNSAllAbout(), func() {
				if ui.Switch(c.Key("dns-all-sw"), &all).Label(L.DNSAllTitle()).Disabled(busy || s.Off).Changed() {
					next := s
					next.All = all
					a.setDNS(next)
				}
			})
		})
		r.section(c, "dns-nets", L.SectionDNSNetworks(), nil, func(r *rows) {
			if len(st.Networks) == 0 {
				r.row(c, "dns-nets-none", iconNetwork, L.DNSNoNetworks(), L.DNSNoNetworksAbout(), nil)
			}
			for _, n := range st.Networks {
				about := L.DNSNetworkNames(n.Zone)
				if n.LegacyZone != "" {
					about = L.DNSNetworkLegacy(n.Zone, n.LegacyZone)
				}
				col := ui.Color{}
				if n.NoTUN {
					about, col = about+" "+L.DNSNetworkNoTUN(), k.warn
				}
				r.rowIn(c, "dns-net-"+n.ID, iconNetwork, n.Title, about, col, func() {
					if ui.Button(c.Key("dns-label-"+n.ID), L.ActionRename()).Disabled(busy).Clicked() {
						label, auto := strings.TrimSuffix(n.Zone, "."+dnsmanager.Zone), dnsmanager.Label(n.Title)
						if n.LabelAuto {
							label, auto = "", label
						}
						a.update(func() { a.dnsDlg = &dnsDialog{network: n.ID, title: n.Title, label: label, auto: auto} })
					}
				})
			}
		})
		if len(st.Conflicts) > 0 {
			r.section(c, "dns-conflicts", L.SectionDNSConflicts(), nil, func(r *rows) {
				for _, cf := range st.Conflicts {
					about := L.DNSConflictAbout(strings.Join(uniq(cf.Hosts), ", "))
					if cf.Bound != "" {
						about = L.DNSConflictBound(networkTitle(st, cf.Bound))
					}
					r.rowIn(c, "dns-cf-"+cf.Name, iconAlert, cf.Name, about, k.warn, func() {
						// Choosing a network settles only a legacy name that
						// several networks claim; two nodes of one network
						// must be renamed.
						nets := uniq(cf.Networks)
						if !cf.Legacy || len(nets) < 2 {
							return
						}
						for _, id := range nets {
							if id == cf.Bound {
								continue
							}
							if ui.Button(c.Key("dns-bind-"+cf.Name+"-"+id), L.ActionUseNetwork(networkTitle(st, id))).Disabled(busy).Clicked() {
								a.dnsDo(localapi.Request{Type: localapi.RequestDNSBind, Network: id, DNS: &localapi.DNSRequest{Name: cf.Name}}, "", nil)
							}
						}
					})
				}
			})
		}
		a.dnsAliases(c, r, ds, busy)
		a.dnsForwarding(c, r, ds, busy)
		a.dnsLookup(c, r, ds, busy)
	})
}

// dnsAliases is the user's own names, each pointing at another name.
func (a *App) dnsAliases(c *ui.Context, r *rows, ds dnsState, busy bool) {
	s := ds.status.Settings
	r.section(c, "dns-aliases", L.SectionDNSAliases(), func() {
		if ui.Button(c.Key("dns-alias-add"), L.ActionAddAlias()).Disabled(busy).Clicked() {
			a.update(func() { a.dnsDlg = &dnsDialog{alias: true} })
		}
	}, func(r *rows) {
		if len(s.Aliases) == 0 {
			r.row(c, "dns-alias-none", iconTag, L.DNSAliasesNone(), L.DNSAliasesNoneAbout(), nil)
		}
		for _, name := range slices.Sorted(maps.Keys(s.Aliases)) {
			r.row(c, "dns-alias-"+name, iconTag, name, L.DNSAliasAbout(s.Aliases[name]), func() {
				if ui.Button(c.Key("dns-alias-rm-"+name), L.ActionRemove()).Disabled(busy).Clicked() {
					next := s
					next.Aliases = maps.Clone(s.Aliases)
					delete(next.Aliases, name)
					a.setDNS(next)
				}
			})
		}
	})
}

// dnsForwarding is the servers for other names and the forwarding rules.
func (a *App) dnsForwarding(c *ui.Context, r *rows, ds dnsState, busy bool) {
	st := ds.status
	s := st.Settings
	r.section(c, "dns-fwd", L.SectionDNSForwarding(), func() {
		if ui.Button(c.Key("dns-rule-add"), L.ActionAddRule()).Disabled(busy).Clicked() {
			a.update(func() { a.dnsDlg = &dnsDialog{} })
		}
	}, func(r *rows) {
		about := L.DNSServersAbout()
		if len(s.Upstreams) == 0 && len(st.Upstreams) > 0 {
			about = L.DNSServersSystem(strings.Join(st.Upstreams, ", "))
		}
		r.row(c, "dns-servers", iconServer, L.FieldDNSServers(), about, func() {
			// Bound to the page's state, edited on the UI thread only.
			in := ui.TextInput(c.Key("dns-servers-in"), &a.dnsView.upstreams).Placeholder(L.DNSServersPlaceholder()).
				Width(rowControlW - 70).Label(L.FieldDNSServers())
			if in.Changed() {
				a.mu.Lock()
				a.dnsView.edited = true
				a.mu.Unlock()
			}
			if ui.Button(c.Key("dns-servers-save"), L.ActionSave()).Disabled(busy || !ds.edited).Clicked() {
				next := s
				next.Upstreams = splitNames(ds.upstreams)
				a.setDNS(next)
			}
		})
		for _, rule := range s.Rules {
			r.row(c, "dns-rule-"+rule.Suffix, iconRoute, rule.Suffix, L.DNSRuleAbout(strings.Join(rule.Servers, ", ")), func() {
				if ui.Button(c.Key("dns-rule-rm-"+rule.Suffix), L.ActionRemove()).Disabled(busy).Clicked() {
					next := s
					next.Rules = slices.DeleteFunc(slices.Clone(s.Rules), func(x dnsmanager.ForwardRule) bool { return x.Suffix == rule.Suffix })
					a.setDNS(next)
				}
			})
		}
	})
}

// dnsLookup answers a name as MyGo DNS would, and says what answered it.
func (a *App) dnsLookup(c *ui.Context, r *rows, ds dnsState, busy bool) {
	t := c.Theme()
	r.section(c, "dns-lookup", L.SectionDNSLookup(), nil, func(r *rows) {
		r.row(c, "dns-lookup-row", iconSearch, L.DNSLookupTitle(), L.DNSLookupAbout(), func() {
			in := ui.TextInput(c.Key("dns-lookup-in"), &a.dnsView.lookup).Placeholder("nas.home.mygo.internal").
				Width(rowControlW - 70).Label(L.DNSLookupTitle())
			name := strings.TrimSpace(ds.lookup)
			if ui.Button(c.Key("dns-lookup-go"), L.ActionLookUp()).Disabled(busy || name == "").Clicked() || (in.Submitted() && name != "") {
				a.lookUpName(name)
			}
		})
		if q := ds.result; q != nil {
			r.block(c, "dns-lookup-result", func() {
				answers := L.DNSLookupNone()
				if len(q.Answers) > 0 {
					answers = strings.Join(q.Answers, ", ")
				}
				ui.Text(c, q.Name+"  →  "+answers).Selectable()
				ui.Text(c, dnsRuleWords(ds.status, q)).FontSize(sizeSmall).TextColor(t.TextMuted)
			})
		}
	})
}

// dnsStateWords says what MyGo DNS does now, for the state row.
func dnsStateWords(st *dnsmanager.Status, k tokens) (title, about string, col ui.Color) {
	switch st.State {
	case dnsmanager.StateActive:
		return L.DNSStateActive(), L.DNSStateActiveAbout(), ui.Color{}
	case dnsmanager.StateIdle:
		return L.DNSStateIdle(), L.DNSStateIdleAbout(), ui.Color{}
	case dnsmanager.StateOff:
		return L.DNSStateOff(), L.DNSStateOffAbout(), ui.Color{}
	case dnsmanager.StateUnavailable:
		return L.DNSStateUnavailable(), L.DNSStateUnavailableAbout(), ui.Color{}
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
func (a *App) dnsDialogView(c *ui.Context) {
	a.mu.Lock()
	d := a.dnsDlg
	busy := a.busy["dns"]
	var s dnsmanager.Settings
	if a.dnsView.status != nil {
		s = a.dnsView.status.Settings
	}
	a.mu.Unlock()
	if d == nil {
		return
	}
	k := tok(c)
	title := L.DNSRuleAddTitle()
	switch {
	case d.network != "":
		title = L.DNSLabelTitle(d.title)
	case d.alias:
		title = L.DNSAliasAddTitle()
	}
	a.dialog(c, "dns-dlg", title, func() { a.update(func() { a.dnsDlg = nil }) }, func(r *rows) {
		r.list(c, "dns-dlg-fields", func(r *rows) {
			if d.network != "" {
				label := strings.TrimSpace(d.label)
				if label == "" {
					label = d.auto
				}
				about := L.DNSLabelAbout(label+"."+dnsmanager.Zone) + " " + L.DNSLabelAutoAbout(d.auto)
				r.row(c, "dns-dlg-label", nil, L.FieldDNSLabel(), about, func() {
					ui.TextInput(c.Key("dns-dlg-label-in"), &d.label).Placeholder(d.auto).Width(rowControlW).AutoFocus()
				})
				return
			}
			if d.alias {
				r.row(c, "dns-dlg-alias", nil, L.FieldDNSAlias(), L.DNSAliasFieldAbout(), func() {
					ui.TextInput(c.Key("dns-dlg-alias-in"), &d.name).Placeholder("files.mygo.internal").Width(rowControlW).AutoFocus()
				})
				r.row(c, "dns-dlg-target", nil, L.FieldDNSTarget(), L.DNSTargetAbout(), func() {
					ui.TextInput(c.Key("dns-dlg-target-in"), &d.target).Placeholder("nas.home.mygo.internal").Width(rowControlW)
				})
				return
			}
			r.row(c, "dns-dlg-suffix", nil, L.FieldDNSSuffix(), L.DNSSuffixAbout(), func() {
				ui.TextInput(c.Key("dns-dlg-suffix-in"), &d.suffix).Placeholder("corp.example").Width(rowControlW).AutoFocus()
			})
			r.row(c, "dns-dlg-servers", nil, L.FieldDNSServers(), L.DNSRuleServersAbout(), func() {
				ui.TextInput(c.Key("dns-dlg-servers-in"), &d.servers).Placeholder("10.0.0.53").Width(rowControlW)
			})
		})
		if d.err != "" {
			ui.Text(c, d.err).FontSize(sizeSmall).TextColor(k.bad).Margin(10, 4, 0, 4)
		}
	}, func(close func()) {
		ui.Spacer(c)
		if ui.Button(c.Key("dns-dlg-cancel"), L.ActionCancel()).Clicked() {
			close()
		}
		if ui.PrimaryButton(c.Key("dns-dlg-save"), L.ActionSave()).Disabled(busy).MinWidth(88).Clicked() {
			done := func() { a.dnsDlg = nil }
			if d.network != "" {
				a.dnsDo(localapi.Request{Type: localapi.RequestDNSLabel, Network: d.network,
					DNS: &localapi.DNSRequest{Label: strings.TrimSpace(d.label)}}, L.ToastDNSSaved(), done)
				return
			}
			next := s
			if d.alias {
				next.Aliases = maps.Clone(s.Aliases)
				if next.Aliases == nil {
					next.Aliases = map[string]string{}
				}
				next.Aliases[dnsmanager.Canonical(strings.TrimSpace(d.name))] = strings.TrimSpace(d.target)
			} else {
				next.Rules = append(slices.Clone(s.Rules), dnsmanager.ForwardRule{Suffix: strings.TrimSpace(d.suffix), Servers: splitNames(d.servers)})
			}
			a.dnsDo(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &next}}, L.ToastDNSSaved(), done)
		}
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
