package gui

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// appCheckEvery is how often the automatic app update check runs.
const appCheckEvery = 24 * time.Hour

// Automatic installs (Prefs.AutoInstall).
const (
	autoInstallIdle  = "idle"
	autoInstallDaily = "daily"
	// autoIdleAfter is how long without keyboard or mouse counts as idle.
	autoIdleAfter = 15 * time.Minute
	// autoRetryAfter keeps a failed automatic install from repeating.
	autoRetryAfter = 6 * time.Hour
	// appLoopEvery is how often the loop looks at checks and installs.
	appLoopEvery = 5 * time.Minute
)

// autoInstallDue reports whether an automatic install may start now.
// Inputs: mode and hour from the prefs; idle is the system's idle time (0
// when it does not tell); lastTry is the last automatic install attempt.
// Notes: a system that does not report idle time never counts as idle.
func autoInstallDue(mode string, hour int, now time.Time, idle time.Duration, lastTry time.Time) bool {
	if !lastTry.IsZero() && now.Sub(lastTry) < autoRetryAfter {
		return false
	}
	switch mode {
	case autoInstallIdle:
		return idle >= autoIdleAfter
	case autoInstallDaily:
		return now.Hour() == hour
	}
	return false
}

// appUpdateLoop runs the daily app update check while the GUI runs, the
// first one shortly after launch when one is due, and installs a found
// version when the automatic install's time has come.
func (a *App) appUpdateLoop() {
	if !mygo.Updater.Enabled() {
		return // a package manager or a development build
	}
	select {
	case <-a.ctx.Done():
		return
	case <-time.After(10 * time.Second):
	}
	var lastTry time.Time
	for {
		a.mu.Lock()
		due := a.prefs.CheckAppUpdates && time.Since(a.prefs.LastAppCheck) >= appCheckEvery
		a.mu.Unlock()
		if due {
			a.checkApp(false)
		}
		a.mu.Lock()
		found := a.appUpdate != nil && !a.updating && !a.busy["app-update"]
		mode, hour := a.prefs.AutoInstall, a.prefs.AutoInstallHour
		a.mu.Unlock()
		if found && mode != "" {
			var idle time.Duration
			if mode == autoInstallIdle {
				idle = mygo.Power.IdleTime()
			}
			if now := time.Now(); autoInstallDue(mode, hour, now, idle, lastTry) && !a.coreUpdatesHold(now) {
				lastTry = now
				a.installApp()
			}
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(appLoopEvery):
		}
	}
}

// coreUpdatesHold asks the daemon in use whether a core update is running
// or due soon (coresHold); the automatic install then waits for the
// loop's next look. A daemon that does not answer holds nothing back.
func (a *App) coreUpdatesHold(now time.Time) bool {
	cl := a.client()
	if cl == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	resp, err := cl.Do(ctx, localapi.Request{Type: localapi.RequestCoreUpdates})
	return err == nil && coresHold(resp.Updates, now)
}

// checkApp asks the GitHub release feed for a newer signed version.
// Inputs: manual is a check the user asked for: it reports "up to date"
// and failures, and shows a version the automatic check already announced.
// Side effects: records the check in the prefs; the automatic check
// notifies once per version.
func (a *App) checkApp(manual bool) {
	a.update(func() { a.busy["app-update"] = true })
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	up, err := mygo.Updater.Check(ctx)
	var announce bool
	a.update(func() {
		delete(a.busy, "app-update")
		if err != nil {
			if manual {
				a.setToast(L.AppUpdateCheckFailed(), true)
			}
			return
		}
		a.prefs.LastAppCheck = time.Now()
		a.appUpdate = up
		switch {
		case up == nil && manual:
			a.setToast(L.AppUpToDate(), false)
		case up != nil && !manual && a.prefs.AnnouncedApp != up.Version:
			a.prefs.AnnouncedApp = up.Version
			announce = true
		}
		_ = savePrefs(a.prefs)
	})
	if announce {
		a.notify("app-update", L.NotifyAppUpdateTitle(), L.AppUpdateAvailable(up.Version))
	}
}

// installApp downloads the found version, checks its signature, replaces
// the app and relaunches into it.
// Side effects: in No privileges mode the user daemon (and its networks)
// stops first, because Windows cannot move a folder whose programs run;
// it starts again with the new version. On failure it starts again at once.
// A window closed into the tray stays closed after the relaunch.
func (a *App) installApp() {
	a.mu.Lock()
	up, user := a.appUpdate, a.prefs.Mode != ModeHelper
	a.mu.Unlock()
	if up == nil {
		return
	}
	a.update(func() { a.busy["app-update"], a.updating, a.updateProgress = true, true, 0 })
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
		defer cancel()
		if user {
			a.user.stop()
			waitGone(ctx, localapi.UserSocketPath())
		}
		err := up.Install(ctx, func(done, total int64) {
			if total > 0 {
				a.update(func() { a.updateProgress = float64(done) / float64(total) })
			}
		})
		if err != nil {
			a.update(func() {
				delete(a.busy, "app-update")
				a.updating = false
				a.setToast(L.AppUpdateInstallFailed(), true)
			})
			a.reconnect()
			return
		}
		a.mu.Lock()
		a.quitting = true
		a.prefs.RelaunchHidden = !a.visible
		_ = savePrefs(a.prefs)
		a.mu.Unlock()
		mygo.App.Relaunch()
	}()
}

// appUpdateRows are About & updates' Updates rows: the state of the app's
// update (installing with its progress, a version found with Install and
// restart, else when it was last checked with Check for updates), then the
// daily check. A copy that cannot update itself says so instead.
func (a *App) appUpdateRows(r *rows) {
	if !mygo.Updater.Enabled() {
		r.Row("app-update", iconArrowUp, L.SectionUpdates(), L.AppUpdateUnavailable(), nil)
		return
	}
	sig := a.sig
	// Render the first row inside its own Dynamic scope (n == 0) so state
	// transitions update title/action without rebuilding the switches below.
	r.Count++
	ui.Dynamic(func() {
		u := sig.appUpd.Get()
		busy := sig.busy.Get()["app-update"]
		last := sig.prefs.Get().LastAppCheck
		subR := rows{Focus: r.Focus}
		switch {
		case u.updating:
			subR.Row("app-update", iconArrowUp, L.AppUpdateInstalling(int(u.progress*100)), L.AppUpdateInstallingAbout(), func() { ui.Spinner() })
		case u.available:
			subR.Row("app-update", iconArrowUp, L.AppUpdateAvailable(u.version), L.AppUpdateAvailableAbout(), func() {
				ui.PrimaryButton(L.ActionInstallUpdate()).Key("app-install").Disabled(busy).OnClick(func() {
					a.installApp()
				})
			})
		default:
			about := L.AppUpdateNeverChecked()
			if !last.IsZero() {
				about = L.AppUpdateLastChecked(last.Local().Format("2006-01-02 15:04"))
			}
			subR.Row("app-update", iconCheck, L.SectionUpdates(), about, func() {
				ui.Button(L.ActionCheckAppUpdate()).Key("app-check").Disabled(busy).OnClick(func() {
					go a.checkApp(true)
				})
			})
		}
	})
	r.Row("app-auto", iconRefresh, L.SettingsCheckAppUpdates(), L.SettingsCheckAppUpdatesHint(), func() {
		syncSwitch(func() bool { return sig.prefs.Get().CheckAppUpdates }, "", func(on bool) {
			p := sig.prefs.Peek()
			p.CheckAppUpdates = on
			a.setPrefs(p)
		}).Key("app-auto-sw").Label(L.SettingsCheckAppUpdates())
	})
	ui.Show(func() bool { return sig.prefs.Get().CheckAppUpdates }, func() {
		a.autoInstallRows(&rows{Count: 1, Focus: r.Focus})
	})
}

// autoInstallRows choose the automatic install: never, when idle, or daily
// at an hour (the hour row shows only for daily). They need the daily
// check, which finds what they install.
func (a *App) autoInstallRows(r *rows) {
	sig := a.sig
	modes := []string{"", autoInstallIdle, autoInstallDaily}
	r.Row("app-autoinstall", iconArrowUp, L.SettingsAutoInstall(), L.SettingsAutoInstallAbout(), func() {
		ch := syncSegmented(func() int {
			return max(slices.Index(modes, sig.prefs.Get().AutoInstall), 0)
		}, func(idx int) {
			p := sig.prefs.Peek()
			p.AutoInstall = modes[idx]
			a.setPrefs(p)
		}, L.AutoInstallOff(), L.AutoInstallIdle(), L.AutoInstallDaily())
		ch.Key("app-autoinstall-seg")
	})
	hours := make([]string, 24)
	for h := range hours {
		hours[h] = fmt.Sprintf("%02d:00", h)
	}
	ui.Show(func() bool { return sig.prefs.Get().AutoInstall == autoInstallDaily }, func() {
		hourR := rows{Count: 1, Focus: r.Focus}
		hourR.Row("app-autoinstall-hour", iconClock, L.SettingsAutoInstallTime(), L.SettingsAutoInstallTimeAbout(), func() {
			syncSelect(func() string {
				return hours[min(max(sig.prefs.Get().AutoInstallHour, 0), 23)]
			}, hours, func(cur string) {
				p := sig.prefs.Peek()
				p.AutoInstallHour = slices.Index(hours, cur)
				a.setPrefs(p)
			}).Key("app-autoinstall-hour-sel").Style(s.Width(hourSelectW)).Label(L.SettingsAutoInstallTime())
		})
	})
}
