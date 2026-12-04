package gui

import (
	"time"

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
func (a *App) computersPage(c *ui.Context) {
	t, k := c.Theme(), tok(c)
	r := a.settingsRows(c)
	a.mu.Lock()
	cv, connected, busy, loading := a.compView, a.connected, a.busy["computers"], a.busy["computers-load"]
	settings := a.settings
	a.mu.Unlock()
	if connected && !busy && !loading && (!cv.loaded || time.Since(cv.loadedAt) > computersRefresh) {
		a.loadComputers()
	}
	if cv.loaded {
		c.After(computersRefresh)
	}
	pageColumn(c, "set-computers", pageColumnW, func() {
		pageIntro(c, L.SettingsComputers(), L.SettingsComputersAbout())
		if !connected {
			ui.Box(c).Height(14)
			callout(c, "comp-offline", k.warn, iconAlert, msgNotConnected(), nil)
			return
		}
		v := cv.view
		if v != nil {
			if msg := balanceMessage(v); msg != "" {
				ui.Box(c).Height(14)
				callout(c, "comp-state", t.Accent, iconInfo, msg, nil)
			}
		}
		on := !settings.NoBalance
		r.section(c, "comp-balance", L.SectionBalancing(), nil, func(r *rows) {
			r.row(c, "comp-balance-row", iconSplit, L.BalanceSwitch(), L.BalanceSwitchAbout(), func() {
				if ui.Switch(c.Key("comp-balance-sw"), &on).Label(L.BalanceSwitch()).Disabled(busy).Changed() {
					a.setBalance(func(s *localapi.Settings) { s.NoBalance = !on })
				}
			})
		})
		switch {
		case cv.err != "":
			ui.Box(c).Height(14)
			callout(c, "comp-err", k.warn, iconAlert, cv.err, nil)
			return
		case v == nil:
			ui.Row(c.Key("comp-loading")).Gap(8).AlignItems(ui.Center).Margin(18, 4, 0, 4).Children(func() { ui.Spinner(c) })
			return
		}
		if len(v.List) == 0 {
			r.section(c, "comp-none", L.SettingsComputers(), nil, func(r *rows) {
				r.row(c, "comp-none-row", iconMonitor, L.ComputersNone(), L.ComputersNoneAbout(), nil)
			})
			return
		}
		for _, pc := range v.List {
			title := friendlyName(pc.Name)
			if title == "" {
				title = pc.ID
			}
			aside := func() {
				if pc.Balanced && !pc.Excluded {
					pill(c, L.ComputerSpreading(), k.good)
				}
			}
			r.section(c, "comp-"+pc.ID, title, aside, func(r *rows) {
				for _, p := range pc.Paths {
					r.row(c, "comp-"+pc.ID+"-"+p.Network+"-"+p.Addr, iconNetwork, p.NetworkName, pathAbout(p), nil)
				}
				include := !pc.Excluded
				r.row(c, "comp-"+pc.ID+"-sw-row", iconSplit, L.ComputerBalance(), "", func() {
					if ui.Switch(c.Key("comp-"+pc.ID+"-sw"), &include).Label(L.ComputerBalance()).Disabled(busy || settings.NoBalance).Changed() {
						id := pc.ID
						a.setBalance(func(s *localapi.Settings) {
							s.NoBalanceComputers = without(s.NoBalanceComputers, id)
							if !include {
								s.NoBalanceComputers = append(s.NoBalanceComputers, id)
							}
						})
					}
				})
			})
		}
	})
}

// balanceMessage says why connections are not spread, or "".
func balanceMessage(v *localapi.Computers) string {
	switch v.Balance {
	case localapi.BalanceNeedsHelper:
		return L.BalanceNeedsHelper()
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
