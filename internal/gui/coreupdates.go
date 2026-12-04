package gui

import (
	"fmt"
	"slices"
	"time"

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
func (a *App) coreUpdateRows(c *ui.Context, r *rows, engine, name string) {
	t, k := c.Theme(), tok(c)
	a.mu.Lock()
	pol, uv, connected := updatePolicy(a.settings, engine), a.updView, a.connected
	busy := a.busy["core-policy"]
	a.mu.Unlock()
	if connected && !a.isBusy("core-updates") && (!uv.loaded || time.Since(uv.loadedAt) > updatesRefresh) {
		a.loadUpdates()
	}
	if uv.loaded {
		c.After(updatesRefresh)
	}
	off := !connected || busy
	channel := 0
	if pol.PreRelease {
		channel = 1
	}
	r.row(c, "upd-channel-"+engine, iconTag, L.UpdateChannel(), L.UpdateChannelAbout(), func() {
		if ui.Segmented(c.Key("upd-channel-seg-"+engine), &channel, L.ChannelStable(), L.ChannelPre()).Label(L.UpdateChannel()).Disabled(off).Changed() {
			pol.PreRelease = channel == 1
			a.setUpdatePolicy(engine, pol)
		}
	})
	about := L.AutoInstallCoreAbout()
	if engine == engineTailscale {
		about = L.AutoInstallTSAbout()
	}
	auto := pol.Auto
	r.row(c, "upd-auto-"+engine, iconDownload, L.AutoInstallCore(), about, func() {
		if ui.Switch(c.Key("upd-auto-sw-"+engine), &auto).Label(L.AutoInstallCore()).Disabled(off).Changed() {
			pol.Auto = auto
			a.setUpdatePolicy(engine, pol)
		}
	})
	if pol.Auto {
		// Any time (a day after the last check) or within an hour, like the
		// app's own automatic install.
		hours := []string{L.CoreInstallAnyTime()}
		for h := range 24 {
			hours = append(hours, fmt.Sprintf("%02d:00", h))
		}
		cur := hours[0]
		if pol.Daily {
			cur = hours[1+min(max(pol.Hour, 0), 23)]
		}
		r.row(c, "upd-hour-"+engine, iconClock, L.SettingsAutoInstallTime(), L.CoreInstallTimeAbout(), func() {
			if ui.Select(c.Key("upd-hour-sel-"+engine), &cur, hours).Width(hourSelectW).Label(L.SettingsAutoInstallTime()).Disabled(off).Changed() {
				i := slices.Index(hours, cur)
				pol.Daily, pol.Hour = i > 0, max(i-1, 0)
				a.setUpdatePolicy(engine, pol)
			}
		})
	}
	for _, u := range uv.list {
		if u.Engine != engine {
			continue
		}
		text, bad := updateStatusText(u, name)
		if text == "" {
			continue
		}
		col := ui.Color{}
		if bad {
			col = k.warn
		}
		r.rowIn(c, "upd-last-"+engine, iconRefresh, L.UpdateLast(), text, col, func() {
			if u.Failed == "" && u.Installed != "" && u.Untested {
				pill(c, L.CoreUntested(), k.warn)
			}
			if u.Failed != "" && u.Error != "" {
				ui.Text(c, u.Error).FontSize(sizeSmall).TextColor(t.TextMuted).MaxWidth(rowControlW).SingleLine().Selectable()
			}
		})
	}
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

// settingsCopy is the daemon's settings as last read.
func (a *App) settingsCopy() localapi.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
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
