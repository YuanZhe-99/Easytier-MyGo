package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Unattended core updates (PLAN.md D6). Each engine has a policy in the
// settings: its channel and whether this daemon installs updates by
// itself. Off (the default) it never downloads anything; the GUI's daily
// check only tells the user. On, once a day it takes the channel's newest
// release, verifies and installs it like a manual install, moves the
// networks to it, confirms every network that was up comes up again, and
// rolls everything back when one does not.
const (
	// updateFirst is how long after the daemon starts the first check
	// waits; updateTick how often it looks whether one is due (often
	// enough that a run of a few minutes never skips a whole hour);
	// updateEvery how often an engine is checked.
	updateFirst = 2 * time.Minute
	updateTick  = 10 * time.Minute
	updateEvery = 24 * time.Hour
	// updateConfirm is how long a restarted network has to come up again.
	updateConfirm = 2 * time.Minute
	// updatePoll is how often its state is read meanwhile.
	updatePoll = 2 * time.Second
)

// updateState is what unattended updates last did, per engine
// (<state>/core-updates.json).
type updateState struct {
	EasyTier  localapi.CoreUpdateStatus `json:"easytier"`
	Tailscale localapi.CoreUpdateStatus `json:"tailscale"`
}

// coreUpdater serializes unattended updates and holds their state.
type coreUpdater struct {
	run   sync.RWMutex // one update at a time, readers keep profiles stable during identity operations
	mu    sync.Mutex
	state updateState
	// running is the engine being checked or installed ("": none).
	running profiles.Engine
	// kick asks the loop to look at once (a policy was switched on).
	kick chan struct{}
}

// updatesPath is where unattended updates keep their state.
func (d *Daemon) updatesPath() string { return filepath.Join(d.opts.StateDir, "core-updates.json") }

// loadUpdates reads the state of unattended updates.
func (d *Daemon) loadUpdates() {
	d.upd.kick = make(chan struct{}, 1)
	if _, err := fsutil.ReadJSON(d.updatesPath(), &d.upd.state); err != nil {
		d.opts.Logf("core updates: %v", err)
	}
	d.upd.state.EasyTier.Engine = string(profiles.EngineEasyTier)
	d.upd.state.Tailscale.Engine = string(profiles.EngineTailscale)
	d.upd.state.Tailscale.Untested = false // Ignore the legacy label without losing rollback history.
}

// coreUpdates answers cores.updates: what each engine last did, whether
// it is being updated now and when its next check is due.
func (d *Daemon) coreUpdates() []localapi.CoreUpdateStatus {
	d.mu.Lock()
	s := d.settings
	d.mu.Unlock()
	now := time.Now()
	d.upd.mu.Lock()
	defer d.upd.mu.Unlock()
	et, ts := d.upd.state.EasyTier, d.upd.state.Tailscale
	et.Running = d.upd.running == profiles.EngineEasyTier
	ts.Running = d.upd.running == profiles.EngineTailscale
	et.Next = nextUpdate(s.EasyTierUpdates, et.Checked, now)
	ts.Next = nextUpdate(s.TailscaleUpdates, ts.Checked, now)
	return []localapi.CoreUpdateStatus{et, ts}
}

// setRunning records the engine being updated ("" when done).
func (d *Daemon) setRunning(e profiles.Engine) {
	d.upd.mu.Lock()
	d.upd.running = e
	d.upd.mu.Unlock()
}

// updateDue reports whether an engine's unattended check should run now.
// Inputs: pol is its policy; checked its last check.
// Notes: at any time it is a day after the last check; at an hour, once
// within that hour (local time) when the last check came before it.
func updateDue(pol localapi.CoreUpdatePolicy, checked, now time.Time) bool {
	switch {
	case !pol.Auto:
		return false
	case !pol.Daily:
		return now.Sub(checked) >= updateEvery
	}
	start := hourStart(now, pol.Hour)
	return now.Hour() == pol.Hour && checked.Before(start)
}

// nextUpdate is when an engine's next unattended check is due: zero when
// its automatic installs are off, now when it is due.
func nextUpdate(pol localapi.CoreUpdatePolicy, checked, now time.Time) time.Time {
	switch {
	case !pol.Auto:
		return time.Time{}
	case updateDue(pol, checked, now):
		return now
	case !pol.Daily:
		return checked.Add(updateEvery)
	}
	start := hourStart(now, pol.Hour)
	if !start.After(now) {
		start = hourStart(now.AddDate(0, 0, 1), pol.Hour)
	}
	return start
}

// hourStart is hour:00 local time on the day of t.
func hourStart(t time.Time, hour int) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), min(max(hour, 0), 23), 0, 0, 0, time.Local)
}

// record changes one engine's update state and saves it.
func (d *Daemon) record(engine profiles.Engine, change func(*localapi.CoreUpdateStatus)) {
	d.upd.mu.Lock()
	defer d.upd.mu.Unlock()
	s := &d.upd.state.EasyTier
	if engine == profiles.EngineTailscale {
		s = &d.upd.state.Tailscale
	}
	change(s)
	if err := fsutil.WriteJSON(d.updatesPath(), d.upd.state); err != nil {
		d.opts.Logf("core updates: %v", err)
	}
}

// kickUpdates asks the update loop to check the engines whose policy was
// just switched on, now rather than a day after their last check.
func (d *Daemon) kickUpdates(engines ...profiles.Engine) {
	for _, e := range engines {
		d.record(e, func(s *localapi.CoreUpdateStatus) { s.Checked = time.Time{} })
	}
	select {
	case d.upd.kick <- struct{}{}:
	default:
	}
}

// runCoreUpdates is the unattended-update loop: it looks every hour (and
// when a policy is switched on) whether an engine's daily check is due.
func (d *Daemon) runCoreUpdates(ctx context.Context) {
	t := time.NewTimer(updateFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.upd.kick:
		}
		d.updatesDue(ctx, time.Now())
		t.Reset(updateTick)
	}
}

// updatesDue runs each engine's check that is due (updateDue).
func (d *Daemon) updatesDue(ctx context.Context, now time.Time) {
	if d.opts.Cores == nil {
		return
	}
	d.mu.Lock()
	s := d.settings
	d.mu.Unlock()
	d.upd.mu.Lock()
	st := d.upd.state
	d.upd.mu.Unlock()
	// Both due at once (the same hour): EasyTier first, then Tailscale, each
	// confirmed or rolled back before the next starts.
	if updateDue(s.EasyTierUpdates, st.EasyTier.Checked, now) {
		d.setRunning(profiles.EngineEasyTier)
		d.updateEasyTier(ctx, s.EasyTierUpdates)
	}
	if updateDue(s.TailscaleUpdates, st.Tailscale.Checked, now) {
		d.setRunning(profiles.EngineTailscale)
		d.updateTailscale(ctx, s.TailscaleUpdates)
	}
	d.setRunning("")
}

// updateEasyTier installs the channel's newest EasyTier when it is newer
// than the selected core, selects it and confirms the networks that were
// up; on a failure it selects the previous core again.
// Notes: a custom build stays selected (the user chose it); EasyTier mini
// is not updated here.
func (d *Daemon) updateEasyTier(ctx context.Context, pol localapi.CoreUpdatePolicy) {
	d.upd.run.Lock()
	defer d.upd.run.Unlock()
	m := d.opts.Cores
	man, _ := third_party.EasyTier()
	goos := d.goos()
	if m.GOOS != "" {
		goos = m.GOOS
	}
	current := man.BundledFor(goos)
	if c, ok := d.selectedCore(); ok {
		if c.Source == cores.SourceCustom {
			d.record(profiles.EngineEasyTier, func(s *localapi.CoreUpdateStatus) { s.Checked, s.Skipped = time.Now(), "custom-core" })
			return
		}
		current = c.Release()
	}
	rels, err := m.ReleasesOf(ctx, cores.KindFull, pol.PreRelease)
	if err != nil {
		d.opts.Logf("core updates: EasyTier releases: %v", err)
		return // tried again at the next tick
	}
	d.upd.mu.Lock()
	failed := d.upd.state.EasyTier.Failed
	d.upd.mu.Unlock()
	var tags []string
	for _, r := range rels {
		tags = append(tags, r.Tag)
	}
	tag, ok := pickUpdate(tags, current, failed)
	if !ok {
		d.record(profiles.EngineEasyTier, func(s *localapi.CoreUpdateStatus) { s.Checked, s.Skipped = time.Now(), "" })
		return
	}
	r := rels[slices.Index(tags, tag)]
	if _, installed := m.Find(r.Tag); !installed {
		if _, err := m.Install(ctx, r); err != nil {
			d.opts.Logf("core updates: install EasyTier %s: %v", r.Tag, err)
			// Not marked as failed: a download can fail for a while.
			d.record(profiles.EngineEasyTier, func(s *localapi.CoreUpdateStatus) {
				s.Checked, s.Skipped, s.Error = time.Now(), "", err.Error()
			})
			return
		}
	}
	d.mu.Lock()
	old := d.settings.Core
	d.mu.Unlock()
	ids := d.upNetworks(func(e *workerEntry) bool { return !e.mini && e.engine != profiles.EngineTailscale })
	var since time.Time
	var switched bool
	err = rollout([]step{{
		apply: func() error {
			since = time.Now()
			err := d.selectCore(ctx, r.Tag, false)
			switched = err == nil
			return err
		},
		confirm: func() error { return d.confirmUp(ctx, ids, since) },
		undo: func() error {
			if !switched {
				return nil
			} // selectCore already unwound a failed switch.
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateConfirm)
			defer cancel()
			return d.selectCore(recovery, old, true)
		},
	}})
	d.finish(profiles.EngineEasyTier, r.Tag, !man.IsTested(r.Tag, goos), err)
}

// updateTailscale installs the channel's newest Tailscale when it is newer
// than the newest installed version (with the policy's Build, compiles the
// newest stable one here instead, keeping the build tools when
// Settings.KeepTailscaleBuild says so), then moves the networks that are not
// pinned to it one at a time, confirming each that was up; on a failure it
// moves every one back (identity included) before removing the new version.
// Notes: with no Tailscale version installed nothing uses one, and nothing
// is installed.
func (d *Daemon) updateTailscale(ctx context.Context, pol localapi.CoreUpdatePolicy) {
	d.upd.run.Lock()
	defer d.upd.run.Unlock()
	m := d.opts.Cores
	prev, available := d.tailscaleCore(profiles.Profile{})
	if !available {
		d.record(profiles.EngineTailscale, func(s *localapi.CoreUpdateStatus) { s.Checked, s.Skipped = time.Now(), "" })
		return
	}
	if prev.Origin() == cores.SourceHomebrew {
		// Homebrew keeps its own up to date; the user copies it in again.
		d.record(profiles.EngineTailscale, func(s *localapi.CoreUpdateStatus) { s.Checked, s.Skipped = time.Now(), "homebrew" })
		return
	}
	// The policy chooses: compile the newest stable version here, or
	// download it (MyGo's build on macOS), whichever way the version in
	// use came.
	build := pol.Build
	tracks := []string{cores.TrackStable}
	if pol.PreRelease && !build {
		tracks = append(tracks, cores.TrackUnstable)
	}
	var versions []string
	var rels []cores.TailscaleRelease
	for _, tr := range tracks {
		if build {
			v, err := m.TailscaleNewest(ctx, tr)
			if err != nil {
				d.opts.Logf("core updates: Tailscale %s: %v", tr, err)
				return
			}
			versions, rels = append(versions, v), append(rels, cores.TailscaleRelease{Version: v, Track: tr})
			continue
		}
		r, err := m.TailscaleLatest(ctx, tr)
		if errors.Is(err, cores.ErrNotBuilt) {
			continue // macOS: MyGo has not built it yet; a later check will find it
		}
		if err != nil {
			d.opts.Logf("core updates: Tailscale %s: %v", tr, err)
			return
		}
		versions, rels = append(versions, r.Version), append(rels, r)
	}
	d.upd.mu.Lock()
	failed := d.upd.state.Tailscale.Failed
	d.upd.mu.Unlock()
	v, ok := pickUpdate(versions, prev.Version, failed)
	if !ok {
		d.record(profiles.EngineTailscale, func(s *localapi.CoreUpdateStatus) { s.Checked, s.Skipped = time.Now(), "" })
		return
	}
	var next cores.TailscaleCore
	var err error
	if build {
		d.mu.Lock()
		keep := d.settings.KeepTailscaleBuild
		d.mu.Unlock()
		next, err = m.BuildTailscale(ctx, v, keep, func(f string, a ...any) { d.opts.Logf("core updates: Tailscale build: "+f, a...) })
	} else {
		next, err = m.InstallTailscale(ctx, rels[slices.Index(versions, v)])
	}
	if err != nil {
		d.opts.Logf("core updates: install Tailscale %s: %v", v, err)
		d.record(profiles.EngineTailscale, func(s *localapi.CoreUpdateStatus) {
			s.Checked, s.Skipped, s.Error = time.Now(), "", err.Error()
		})
		return
	}
	newDaemon, newCLI := next.Binaries()
	up := d.upNetworks(func(e *workerEntry) bool { return e.engine == profiles.EngineTailscale })
	var steps []step
	for _, p := range d.store.List() {
		if p.EngineKind() != profiles.EngineTailscale || p.TailscaleCore != "" {
			continue
		}
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		id, w := p.ID, e.w
		oldDaemon, oldCLI := prev.Binaries()
		if old, ok := d.workerTailscale(id); ok {
			oldDaemon, oldCLI = old.Binaries()
		}
		var since time.Time
		steps = append(steps, step{
			apply: func() error {
				since = time.Now()
				return w.SetBinaries(ctx, newDaemon, newCLI)
			},
			confirm: func() error {
				if !slices.Contains(up, id) {
					return nil
				}
				return d.confirmUp(ctx, []string{id}, since)
			},
			undo: func() error {
				return restoreTailscale(ctx, w, oldDaemon, oldCLI)
			},
		})
	}
	err = rollout(steps)
	if err != nil && !errors.Is(err, errRollback) {
		// Every network runs the previous version again: the new one
		// goes, so that "the newest installed" names the previous one.
		if rerr := m.RemoveTailscale(v); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove Tailscale %s: %w", v, rerr))
		}
	}
	d.notify()
	d.finish(profiles.EngineTailscale, v, false, err)
}

// finish records the outcome of an unattended install.
func (d *Daemon) finish(engine profiles.Engine, version string, untested bool, err error) {
	now := time.Now()
	if err != nil {
		d.opts.Logf("core updates: %s %s failed: %v", engine, version, err)
		d.record(engine, func(s *localapi.CoreUpdateStatus) {
			s.Checked, s.Skipped, s.Failed, s.Error = now, "", version, supervisor.ScrubDetail(err.Error())
		})
		return
	}
	d.opts.Logf("core updates: %s %s installed", engine, version)
	d.record(engine, func(s *localapi.CoreUpdateStatus) {
		s.Checked, s.Skipped, s.Failed, s.Error = now, "", "", ""
		s.Installed, s.InstalledAt, s.Untested = version, now, untested
	})
}

// selectCore makes tag the selected EasyTier core, saved like a choice in
// Settings, and moves the networks to it.
// Inputs: rollBack returns to tag after a failed update: networks that
// should run start on it even when the failed core had exited.
func (d *Daemon) selectCore(ctx context.Context, tag string, rollBack bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
	d.mu.Lock()
	old := d.settings
	s := d.settings
	d.mu.Unlock()
	oldCore, oldCLI := d.binaries()
	s.Core = tag
	if err := fsutil.WriteJSON(d.settingsPath(), s); err != nil {
		return err
	}
	d.mu.Lock()
	d.settings = s
	d.mu.Unlock()
	core, cli := d.binaries()
	if err := d.switchWorkers(ctx, false, core, cli, rollBack); err != nil {
		if rollBack {
			return err
		} // Never move successful recoveries back to the failed version.
		restoreErr := d.restoreWorkers(ctx, oldCore, oldCLI)
		d.mu.Lock()
		d.settings = old
		d.mu.Unlock()
		persistErr := fsutil.WriteJSON(d.settingsPath(), old)
		return errors.Join(err, restoreErr, persistErr)
	}
	return nil
}

// restoreWorkers gives recovery a bounded window independent of the failed request.
func (d *Daemon) restoreWorkers(ctx context.Context, core, cli string) error {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateConfirm)
	defer cancel()
	return d.switchWorkers(recovery, false, core, cli, true)
}

// restoreTailscale serializes an identity rollback behind any accepted, unfinished change.
func restoreTailscale(ctx context.Context, w *supervisor.Worker, core, cli string) error {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateConfirm)
	defer cancel()
	return w.RollBackBinaries(recovery, core, cli)
}

// upNetworks lists the networks of a kind that are up now: what an update
// must bring up again. A network that is starting, failing or stopped is
// not held against the update.
func (d *Daemon) upNetworks(kind func(*workerEntry) bool) []string {
	d.mu.Lock()
	ws := map[string]*supervisor.Worker{}
	for id, e := range d.workers {
		if kind(e) {
			ws[id] = e.w
		}
	}
	d.mu.Unlock()
	var out []string
	for id, w := range ws { // a worker's status is read outside d.mu
		if isUp(w.Status()) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// isUp reports a running network whose core answers: connected, connecting
// (a tailnet waiting for a sign-in included) or degraded by outside causes.
func isUp(s localapi.NetworkStatus) bool {
	switch s.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
		return s.Run
	}
	return false
}

// confirmUp waits until every network in ids came up again after since.
// Returns: an error naming the first one that failed or did not come up
// within updateConfirm.
func (d *Daemon) confirmUp(ctx context.Context, ids []string, since time.Time) error {
	deadline := time.Now().Add(updateConfirm)
	pending := slices.Clone(ids)
	for len(pending) > 0 {
		for i := 0; i < len(pending); i++ {
			d.mu.Lock()
			e := d.workers[pending[i]]
			d.mu.Unlock()
			if e == nil {
				pending = slices.Delete(pending, i, i+1)
				i--
				continue
			}
			done, err := upVerdict(e.w.Status(), since)
			if err != nil {
				return fmt.Errorf("%s: %w", d.networkName(pending[i]), err)
			}
			if done {
				pending = slices.Delete(pending, i, i+1)
				i--
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not come up again within %d minutes", d.networkName(pending[0]), int(updateConfirm/time.Minute))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(updatePoll):
		}
	}
	return nil
}

// networkName is a network's name for a message (its ID never reaches
// the interface).
func (d *Daemon) networkName(id string) string {
	if p, err := d.store.Get(id); err == nil && p.Name != "" {
		return p.Name
	}
	return "a network"
}

// upVerdict reads one network's state after an update restarted it.
// Returns: done when it is up on a core started after since (or the user
// stopped it meanwhile); an error when it failed.
func upVerdict(s localapi.NetworkStatus, since time.Time) (done bool, err error) {
	switch {
	case !s.Run:
		return true, nil
	case s.State == localapi.StateFailed:
		if s.Error != "" {
			return false, errors.New(s.Error)
		}
		return false, fmt.Errorf("it failed (%s)", s.Reason)
	case s.StartedAt.Before(since):
		return false, nil
	case s.Cause == health.CauseLocalFault || s.Cause == health.CauseUnresponsive || s.Cause == health.CauseCollector:
		return false, nil
	}
	return isUp(s), nil
}

// step is one change of an update: apply it, confirm it worked, undo it.
type step struct {
	apply, confirm, undo func() error
}

// errRollback prevents removal of binaries still needed after incomplete recovery.
var errRollback = errors.New("core rollback incomplete")

// rollout applies the steps in order, confirming each; when one fails it
// undoes that one and every earlier one, the newest first.
// Returns: the triggering failure joined with all rollback failures.
func rollout(steps []step) error {
	for i, s := range steps {
		err := s.apply()
		if err == nil && s.confirm != nil {
			err = s.confirm()
		}
		if err != nil {
			for j := i; j >= 0; j-- {
				if restoreErr := steps[j].undo(); restoreErr != nil {
					err = errors.Join(err, fmt.Errorf("%w: %w", errRollback, restoreErr))
				}
			}
			return err
		}
	}
	return nil
}

// pickUpdate chooses the version to install from a channel's newest
// releases: the newest of them when it is newer than current and is not
// the one that failed last (a failed version is skipped until a newer one
// appears).
// Returns: false when there is nothing to install.
func pickUpdate(candidates []string, current, failed string) (string, bool) {
	best := ""
	for _, v := range candidates {
		if best == "" || newerVersion(v, best) {
			best = v
		}
	}
	if best == "" || best == failed || !newerVersion(best, current) {
		return "", false
	}
	return best, true
}

// newerVersion reports whether version a ("v2.7.1", "1.106.3") is newer
// than b; a final release is newer than its own pre-release ("v2.7.0" >
// "v2.7.0-rc.1").
func newerVersion(a, b string) bool {
	na, sa := versionNumbers(a)
	nb, sb := versionNumbers(b)
	for i := range na {
		if na[i] != nb[i] {
			return na[i] > nb[i]
		}
	}
	return sa == "" && sb != ""
}

// versionNumbers splits "v2.7.0-rc.1" into its numbers and its suffix.
func versionNumbers(v string) ([3]int, string) {
	v = strings.TrimPrefix(v, "v")
	suffix := ""
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v, suffix = v[:i], v[i:]
	}
	var out [3]int
	for i, s := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out, suffix
}
