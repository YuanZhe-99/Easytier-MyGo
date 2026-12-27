package gui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// coreCheckEvery is how often the automatic core update check runs.
const coreCheckEvery = 24 * time.Hour

// newerTag reports whether tag a (v2.7.0) is newer than b.
func newerTag(a, b string) bool {
	pa, pb := tagParts(a), tagParts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func tagParts(tag string) [3]int {
	var out [3]int
	for i, s := range strings.SplitN(strings.TrimPrefix(tag, "v"), ".", 3) {
		n, _ := strconv.Atoi(strings.TrimFunc(s, func(r rune) bool { return r < '0' || r > '9' }))
		out[i] = n
	}
	return out
}

// maybeCheckCores runs the daily check for a newer EasyTier and Tailscale
// on each engine's channel and tells the user once per release. It only
// reads release metadata; it never downloads. An engine whose updates the
// daemon installs by itself is not announced (PLAN.md D6).
func (a *App) maybeCheckCores(c *localapi.Client) {
	a.mu.Lock()
	p, s := a.prefs, a.settings
	a.mu.Unlock()
	if (!p.CheckCoreUpdates && !p.CheckTSUpdates) || time.Since(p.LastCoreCheck) < coreCheckEvery {
		return
	}
	a.mu.Lock()
	a.prefs.LastCoreCheck = time.Now()
	a.mu.Unlock()
	if p.CheckTSUpdates && !s.TailscaleUpdates.Auto {
		go a.checkTailscale(c, s.TailscaleUpdates.PreRelease)
	}
	if !p.CheckCoreUpdates || s.EasyTierUpdates.Auto {
		_ = savePrefs(a.prefsCopy())
		return
	}
	go func() {
		r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestReleases, Pre: s.EasyTierUpdates.PreRelease})
		if err != nil || len(r.Releases) == 0 {
			return
		}
		latest := r.Releases[0]
		man, _ := third_party.EasyTier()
		a.mu.Lock()
		announce := newerTag(latest.Tag, man.Bundled) && !latest.Installed && a.prefs.AnnouncedCore != latest.Tag
		if announce {
			a.prefs.AnnouncedCore = latest.Tag
			a.coreUpdate = latest.Tag
		}
		prefs := a.prefs
		a.mu.Unlock()
		_ = savePrefs(prefs)
		if announce {
			a.notify("core-update", L.NotifyCoreUpdateTitle(), L.CoreUpdateAvailable(latest.Tag))
			a.update(func() {})
		}
	}()
}

// checkTailscale tells the user once about a Tailscale newer than every
// installed version (nothing when none is installed: no network uses one).
func (a *App) checkTailscale(c *localapi.Client, pre bool) {
	ts := string(engineTailscale)
	list, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestCores, Engine: ts})
	if err != nil || len(list.Cores) == 0 {
		return
	}
	newest := list.Cores[0].Tag
	for _, core := range list.Cores {
		if newerTag(core.Tag, newest) {
			newest = core.Tag
		}
	}
	r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestReleases, Engine: ts, Pre: pre})
	if err != nil {
		return
	}
	latest := ""
	for _, rel := range r.Releases {
		if !rel.Installed && newerTag(rel.Tag, newest) && (latest == "" || newerTag(rel.Tag, latest)) {
			latest = rel.Tag
		}
	}
	a.mu.Lock()
	announce := latest != "" && a.prefs.AnnouncedTS != latest
	if announce {
		a.prefs.AnnouncedTS = latest
	}
	prefs := a.prefs
	a.mu.Unlock()
	_ = savePrefs(prefs)
	if announce {
		a.notify("ts-update", L.NotifyTSUpdateTitle(), L.TSUpdateAvailable(latest))
	}
}

// prefsCopy returns the preferences under the lock.
func (a *App) prefsCopy() Prefs {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prefs
}

// userStateDir is where the GUI and the user daemon keep logs and state.
func userStateDir() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "easytier-mygo")
}

// diagnostics is the exported support bundle. It holds states, versions,
// redacted core.log error tails and events; never configuration text or secrets.
type diagnostics struct {
	Created  time.Time                `json:"created"`
	App      string                   `json:"app"`
	Platform string                   `json:"platform"`
	Mode     Mode                     `json:"mode"`
	Daemon   localapi.Info            `json:"daemon"`
	Settings localapi.Settings        `json:"settings"`
	Networks []localapi.NetworkStatus `json:"networks"`
	Events   any                      `json:"events"`
	CoreLogs map[string][]string      `json:"core_logs,omitempty"`
	Power    *phonehost.PowerStats    `json:"android_power,omitempty"`
}

// buildDiagnostics assembles the redacted support bundle, fetching bounded
// scrubbed core.log tails from the connected daemon when available.
func (a *App) buildDiagnostics(ctx context.Context) diagnostics {
	a.mu.Lock()
	d := diagnostics{
		Created:  time.Now().UTC(),
		Power:    phonehost.GetPowerStats(),
		App:      version.Version,
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Mode:     a.prefs.Mode,
		Daemon:   a.info,
		Settings: a.settings,
		Networks: append([]localapi.NetworkStatus(nil), a.networks...),
		Events:   append(a.events[:0:0], a.events...),
	}
	a.mu.Unlock()
	if c := a.client(); c != nil {
		qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		resp, err := c.Do(qctx, localapi.Request{Type: localapi.RequestCoreLogs})
		cancel()
		if err == nil && resp != nil && len(resp.CoreLogs) > 0 {
			clean := make(map[string][]string, len(resp.CoreLogs))
			for id, lines := range resp.CoreLogs {
				scrubbed := make([]string, 0, len(lines))
				for _, line := range lines {
					if s := supervisor.ScrubDetail(line); s != "" {
						scrubbed = append(scrubbed, s)
					}
				}
				if len(scrubbed) > 0 {
					clean[id] = scrubbed
				}
			}
			if len(clean) > 0 {
				d.CoreLogs = clean
			}
		}
	}
	return d
}

// exportDiagnostics writes the bundle where the user chooses.
func (a *App) exportDiagnostics() {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		d := a.buildDiagnostics(a.ctx)
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: w, Title: L.ActionExportDiagnostics(),
			DefaultPath: "easytier-mygo-diagnostics-" + time.Now().Format("20060102-150405") + ".json"})
		if err != nil || path == "" {
			return
		}
		data, _ := json.MarshalIndent(d, "", "  ")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			a.showToast(err.Error(), true)
			return
		}
		a.showToast(L.ToastExported(), false)
	}()
}
