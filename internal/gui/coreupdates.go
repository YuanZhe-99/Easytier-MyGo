package gui

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// updatesRefresh is how often the core pages read what unattended updates
// did while one is shown.
const updatesRefresh = 10 * time.Second

// coreHoldAhead is how soon a due core update holds back the app's own
// automatic install (coresHold).
const coreHoldAhead = 15 * time.Minute

// updatesState is what the daemon's unattended core updates last did
// (cores.updates), read with the core pages.
type updatesState struct {
	loaded   bool
	loadedAt time.Time
	list     []localapi.CoreUpdateStatus
}

// loadUpdates reads what unattended updates last did.
func (a *App) loadUpdates() {
	a.mu.Lock()
	a.updView.loaded, a.updView.loadedAt = true, time.Now()
	a.mu.Unlock()
	a.do("core-updates", localapi.Request{Type: localapi.RequestCoreUpdates}, "", func(r *localapi.Response) {
		a.updView.list, a.updView.loadedAt = r.Updates, time.Now()
	})
}

// updatePolicy is an engine's update policy in the daemon's settings.
func updatePolicy(s localapi.Settings, engine string) localapi.CoreUpdatePolicy {
	if engine == engineTailscale {
		return s.TailscaleUpdates
	}
	return s.EasyTierUpdates
}

// setUpdatePolicy saves an engine's update policy in the daemon's
// settings; switching automatic installs on makes the daemon check at once.
func (a *App) setUpdatePolicy(engine string, pol localapi.CoreUpdatePolicy) {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	if engine == engineTailscale {
		s.TailscaleUpdates = pol
	} else {
		s.EasyTierUpdates = pol
	}
	a.do("core-policy", localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, "", func(r *localapi.Response) {
		a.settings = *r.Settings
	})
}

// coreUpdateRows are an engine's update rows: its channel, whether updates
// install by themselves, and what the last automatic update did.
// Inputs: engine is "easytier" or engineTailscale; name is the engine's
// name for the sentences.
func (a *App) coreUpdateRows(r *rows, engine, name string) {
	sig, k := a.sig, tok()
	loadIfStale := func() {
		a.mu.Lock()
		uv := a.updView
		connected, busy := a.connected, a.busy["core-updates"]
		a.mu.Unlock()
		if connected && !busy && (!uv.loaded || time.Since(uv.loadedAt) > updatesRefresh) {
			a.loadUpdates()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected {
			loadIfStale()
		}
	})
	refreshEvery(updatesRefresh, loadIfStale)

	polOf := func() localapi.CoreUpdatePolicy { return updatePolicy(sig.settings.Get(), engine) }
	offFn := func() bool { return !sig.conn.Get().connected || sig.busy.Get()["core-policy"] }

	r.Row("upd-channel-"+engine, iconTag, L.UpdateChannel(), L.UpdateChannelAbout(), func() {
		ch := syncSegmented(func() int {
			if polOf().PreRelease {
				return 1
			}
			return 0
		}, func(v int) {
			pol := updatePolicy(sig.settings.Peek(), engine)
			pol.PreRelease = v == 1
			a.setUpdatePolicy(engine, pol)
		}, L.ChannelStable(), L.ChannelPre())
		ch.Key("upd-channel-seg-" + engine).Label(L.UpdateChannel()).Disabled(offFn)
	})
	about := L.AutoInstallCoreAbout()
	if engine == engineTailscale {
		about = L.AutoInstallTSAbout()
	}
	r.Row("upd-auto-"+engine, iconDownload, L.AutoInstallCore(), about, func() {
		syncSwitch(func() bool { return polOf().Auto }, "", func(on bool) {
			pol := updatePolicy(sig.settings.Peek(), engine)
			pol.Auto = on
			a.setUpdatePolicy(engine, pol)
		}).Key("upd-auto-sw-" + engine).Label(L.AutoInstallCore()).Disabled(offFn)
	})
	hours := []string{L.CoreInstallAnyTime()}
	for h := range 24 {
		hours = append(hours, fmt.Sprintf("%02d:00", h))
	}
	ui.Show(func() bool { return polOf().Auto }, func() {
		hourR := rows{Count: 1, Focus: r.Focus}
		hourR.Row("upd-hour-"+engine, iconClock, L.SettingsAutoInstallTime(), L.CoreInstallTimeAbout(), func() {
			syncSelect(func() string {
				pol := polOf()
				if pol.Daily {
					return hours[1+min(max(pol.Hour, 0), 23)]
				}
				return hours[0]
			}, hours, func(cur string) {
				i := slices.Index(hours, cur)
				pol := updatePolicy(sig.settings.Peek(), engine)
				pol.Daily, pol.Hour = i > 0, max(i-1, 0)
				a.setUpdatePolicy(engine, pol)
			}).Key("upd-hour-sel-" + engine).Style(style.Width(hourSelectW)).Label(L.SettingsAutoInstallTime()).Disabled(offFn)
		})
	})
	ui.Dynamic(func() {
		_ = sig.updVer.Get()
		a.mu.Lock()
		uv := a.updView
		a.mu.Unlock()
		subR := rows{Count: 1, Focus: r.Focus}
		for _, u := range uv.list {
			if u.Engine != engine {
				continue
			}
			text, bad := updateStatusText(u, name)
			if text == "" {
				continue
			}
			col := style.Color{}
			if bad {
				col = k.warn
			}
			u := u
			subR.RowIn("upd-last-"+engine, iconRefresh, L.UpdateLast(), text, col, func() {
				if engine != engineTailscale && u.Failed == "" && u.Installed != "" && u.Untested {
					pill(L.CoreUntested(), k.warn)
				}
				if u.Failed != "" && u.Error != "" {
					ui.Text(u.Error).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.MaxWidth(rowControlW), style.SingleLine(true)).Selectable()
				}
			})
		}
	})
}

// coresHold reports whether the app's automatic install should wait for
// the daemon's core updates: one is running, or one is due within
// coreHoldAhead. Core updates go first, so a restart for the app never
// cuts one short before it has confirmed or rolled back its networks.
func coresHold(list []localapi.CoreUpdateStatus, now time.Time) bool {
	for _, u := range list {
		if u.Running || !u.Next.IsZero() && u.Next.Before(now.Add(coreHoldAhead)) {
			return true
		}
	}
	return false
}

// updateStatusText says what an engine's last automatic update did.
// Returns: the sentence ("" for nothing to say) and whether it is a
// problem.
func updateStatusText(u localapi.CoreUpdateStatus, name string) (string, bool) {
	day := func(t time.Time) string { return t.Local().Format("2006-01-02") }
	switch {
	case u.Running:
		return L.UpdateRunning(name), false
	case u.Failed != "":
		return L.UpdateRolledBack(name+" "+u.Failed, day(u.Checked)), true
	case u.Error != "":
		return L.UpdateDownloadFailed(day(u.Checked)), true
	case u.Skipped == "custom-core":
		return L.UpdateCustomCore(), false
	case u.Skipped == "homebrew":
		return L.UpdateHomebrew(), false
	case u.Installed != "" && !u.InstalledAt.Before(u.Checked.Add(-time.Minute)):
		return L.UpdateInstalledOn(name+" "+u.Installed, day(u.InstalledAt)), false
	case !u.Checked.IsZero():
		return L.UpdateCheckedOn(day(u.Checked)), false
	}
	return "", false
}

// settingsCopy is a deep copy of the daemon's settings as last read.
func (a *App) settingsCopy() localapi.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneSettings(a.settings)
}

// setKeepTSBuild saves whether Build here keeps its Go toolchain and
// Tailscale's source for the next build; switched off, the daemon deletes
// them.
func (a *App) setKeepTSBuild(keep bool) {
	s := a.settingsCopy()
	s.KeepTailscaleBuild = keep
	a.do("core-policy", localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}, "", func(r *localapi.Response) {
		a.settings = *r.Settings
		if !keep {
			a.tsView.buildTools = 0
		}
	})
}
