// Package supervisor runs one network: it owns the network's engine
// process, checks it on a cadence through the engine (Engine: EasyTier's
// easytier-core and easytier-cli, or a tailscaled), feeds the health engine, performs
// the bounded recovery actions, applies new configuration revisions with
// rollback, and keeps the traffic curve. The daemon holds one Worker per
// network.
//
// All state changes run on the worker's own goroutine (Run); the exported
// methods send commands to it or read a snapshot under a lock.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Config describes one network's worker.
type Config struct {
	ID string
	// Engine drives the network's engine; nil builds the EasyTier engine
	// from CoreBin, CLIBin, RPC, Mini, ExtraArgs and the exit settings.
	Engine  Engine
	CoreBin string
	CLIBin  string
	// RPC is the core's management portal ("127.0.0.1:port"), always
	// explicit so the EasyTier default (15888) is never assumed.
	RPC string
	// Mini runs EasyTier mini: started with -c alone (its management port
	// is fixed, so RPC must be that port) and checked by configdoc.Parse
	// only, because it has no --check-config.
	Mini bool
	// Dir is the network's state directory (core.log, recovery.json).
	Dir string
	// ExtraArgs are appended to every core start (logging options).
	ExtraArgs []string
	Policy    health.Policy

	// FastInterval is the requested check cadence while a client displays the
	// network; SlowInterval otherwise; StartPollInterval (when > 0) speeds
	// up initial startup checks during StartupWindow; IdleInterval is used
	// when no GUI session is visible (tray/headless, defaults to max(30s, SlowInterval)).
	// Desktop CLI checks also observe the process launch budget.
	FastInterval, SlowInterval, StartPollInterval, IdleInterval time.Duration
	// StartupWindow treats an unreachable portal as "starting" after a
	// start; ConfirmWindow is how long a new revision must survive.
	StartupWindow, ConfirmWindow time.Duration
	// TrafficPoints is the curve's capacity.
	TrafficPoints int

	// OnEvent receives health and configuration events (synchronously).
	OnEvent func(health.Event)
	// OnApplied reports a revision confirmed running, so the store can
	// record it as applied.
	OnApplied func(revision string)
	// OnChange reports health, topology, DNS and route changes after publication.
	// Chart samples, counters, link measurements and poll times do not wake it.
	OnChange func()
	// OnPublished scopes work for consumers of the same committed snapshot.
	OnPublished func(Changes)
	Logf        func(string, ...any)
	// Now is the clock (tests).
	Now func() time.Time

	// Privileged reports whether OS exit routes may be managed.
	Privileged bool
	// Fusion runs this worker behind EasyTier-MyGo's Desktop Fusion multiplexer,
	// where the daemon owns OS exit routing rather than the per-network engine.
	Fusion bool
	// FusionExitState reports whether Desktop Privileged Fusion Mode currently
	// routes system traffic through this network's exit node (routed, ipv6Bypassed, errMsg).
	FusionExitState func() (routed, ipv6Bypassed bool, errMsg string)
	// IsGlobalExit reports whether this network is the computer's chosen global
	// exit node (nil defaults to true). When false, exit_nodes projected solely
	// for custom DNS queries do not trigger global OS exit routes or exit badges.
	IsGlobalExit func() bool
	// ExitAutoRoute is the initial setting for automatic OS exit-route
	// management when exit_nodes are configured.
	ExitAutoRoute bool
	// ExitBackend inspects and updates OS default routes (nil disables OS
	// route inspection/management).
	ExitBackend exitroute.Backend
	// ExitLease coordinates single-network ownership of OS exit routes.
	ExitLease exitroute.Lease
	// Underlay, when set, returns the other running networks' underlay
	// addresses (PLAN.md M3.3): peer URIs from their documents (host
	// names are resolved) and the remote addresses of their open
	// connections. While this network routes the computer through its
	// exit node, they keep the physical path like its own peers.
	Underlay func() (peerURIs, remoteAddrs []string)

	// Project, when set, rewrites the frozen revision for the core at each
	// start (MyGo DNS turns EasyTier's own MagicDNS off); changed=false
	// starts the frozen file itself. The user's document and the revision
	// stay as they are.
	Project func(text string) (out string, changed bool, err error)
}

func (c *Config) defaults() {
	if c.FastInterval <= 0 {
		c.FastInterval = time.Second
	}
	if c.SlowInterval <= 0 {
		c.SlowInterval = 10 * time.Second
	}
	if c.IdleInterval <= 0 {
		c.IdleInterval = max(30*time.Second, c.SlowInterval)
	}
	if c.StartupWindow <= 0 {
		c.StartupWindow = 15 * time.Second
	}
	if c.ConfirmWindow <= 0 {
		c.ConfirmWindow = 30 * time.Second
	}
	if c.TrafficPoints <= 0 {
		c.TrafficPoints = 900
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	if c.OnEvent == nil {
		c.OnEvent = func(health.Event) {}
	}
	if c.OnApplied == nil {
		c.OnApplied = func(string) {}
	}
	if c.OnChange == nil {
		c.OnChange = func() {}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// revision is a frozen configuration copy the core can be started with.
type revision struct {
	Path, Rev string
}

// candidate is a revision being confirmed after a start or an apply.
type candidate struct {
	revision
	previous revision // zero: nothing to roll back to
	deadline time.Time
}

type command struct {
	kind      string // "connect", "disconnect", "apply", "retry", "binaries", "rollback", "exit-auto-route", "restart"
	rev       revision
	prev      revision
	core      string
	cli       string
	autoRoute bool
	exitNode  string
	result    chan error
}

// Worker supervises one network.
type Worker struct {
	cfg    Config
	eng    Engine
	proc   runner
	engine *health.Engine
	ring   *telemetry.Ring
	track  *telemetry.Tracker
	core   health.Component
	inst   health.Component

	cmds      chan command
	done      chan struct{} // closed after the loop finishes and releases its engine
	fast      chan bool
	idle      chan bool
	pausePoll chan bool
	// poke asks for a check now (Refresh).
	poke chan struct{}

	// Owned by the Run goroutine.
	generation         uint64 // advances even when two launches have the same StartedAt
	priorSeq           uint64 // last traffic point from a previous process
	run                bool
	standby            bool
	waking             bool
	current            revision
	target             revision // requested revision even when initial start fails
	pending            *candidate
	recoveryAt         time.Time
	recoveryOf         health.Component
	isFast             bool
	isIdle             bool
	isPausePoll        bool
	lastCLI            time.Time
	cliFailures        int
	lastPublishedError string
	// rawCore/rawInst are the latest round's observations; the displayed
	// state follows them, while recovery follows the settled verdict.
	rawCore, rawInst health.Observation

	mu       sync.Mutex
	binary   string // executable referenced by the current runner, including a failed rollback
	snapshot snapshot
}

// snapshot is what readers see.
type snapshot struct {
	generation uint64
	status     localapi.NetworkStatus
	detail     localapi.NetworkDetail
}

// New creates a headless worker. SetIdle(false) enables visible polling and
// SetFast(true) selects the network for chart samples. Run starts the worker.
func New(cfg Config) *Worker {
	cfg.defaults()
	eng := cfg.Engine
	if eng == nil {
		eng = newEasyTier(cfg)
	}
	w := &Worker{
		isIdle:    true,
		cfg:       cfg,
		eng:       eng,
		proc:      newEngineProcess(eng, cfg.Dir),
		ring:      telemetry.NewRing(cfg.TrafficPoints),
		core:      health.Component{Kind: health.KindCore, ID: cfg.ID},
		inst:      health.Component{Kind: health.KindInstance, ID: cfg.ID},
		cmds:      make(chan command),
		done:      make(chan struct{}),
		fast:      make(chan bool, 1),
		idle:      make(chan bool, 1),
		pausePoll: make(chan bool, 1),
		poke:      make(chan struct{}, 1),
	}
	if ns, ok := eng.(interface{ SetNotify(func()) }); ok {
		ns.SetNotify(w.Refresh)
	}
	w.engine = health.New(cfg.Policy, health.WithClock(cfg.Now))
	w.engine.SetEventSink(func(e health.Event) {
		e.Detail = ScrubDetail(e.Detail)
		cfg.OnEvent(e)
	})
	w.engine.SetDesired(w.core, health.DesiredStop)
	w.engine.SetDesired(w.inst, health.DesiredStop)
	w.restoreAttempts()
	w.snapshot.status = localapi.NetworkStatus{ID: cfg.ID, Engine: eng.Kind(), State: localapi.StateStopped}
	w.binary = eng.Binary()
	return w
}

// Run is the worker's loop. It returns when ctx ends, after stopping the
// core.
func (w *Worker) Run(ctx context.Context) {
	defer close(w.done)
	if err := os.MkdirAll(w.cfg.Dir, 0o700); err != nil {
		w.cfg.Logf("network %s: state dir: %v", w.cfg.ID, err)
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		refresh := false
		select {
		case <-ctx.Done():
			w.eng.Withdraw()
			_ = w.proc.Stop(10 * time.Second)
			w.publish()
			return
		case cmd := <-w.cmds:
			cmd.result <- w.handle(ctx, cmd)
		case f := <-w.fast:
			if f == w.isFast {
				continue
			}
			w.isFast = f
			if !f || w.isIdle {
				w.stopTraffic()
				if d := w.nextWake(); d > 0 {
					timer.Reset(d)
				} else {
					timer.Stop()
				}
				continue
			}
			refresh = true
		case idle := <-w.idle:
			if idle == w.isIdle {
				continue
			}
			w.isIdle = idle
			// Entering idle stretches the timer without forcing an extra check;
			// leaving idle wakes immediately to refresh stale UI.
			if idle {
				w.stopTraffic()
				if d := w.nextWake(); d > 0 {
					timer.Reset(d)
				} else if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				continue
			}
			refresh = true
		case paused := <-w.pausePoll:
			if paused == w.isPausePoll {
				continue
			}
			w.isPausePoll = paused
			// Entering passive background pause disarms periodic FFI/status polling
			// once healthy; leaving pause wakes immediately for a fresh snapshot.
			if paused {
				w.stopTraffic()
				if d := w.nextWake(); d > 0 {
					timer.Reset(d)
				} else if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				continue
			}
			refresh = true
		case <-w.proc.Exited():
		case <-w.poke:
			refresh = true
		case <-timer.C:
		}
		if refresh {
			if d := w.refreshDelay(); d > 0 {
				timer.Reset(d)
				continue
			}
		}
		w.check(ctx)
		if d := w.nextWake(); d > 0 {
			timer.Reset(d)
		} else if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

// refreshDelay coalesces CLI wakeups without postponing a scheduled action.
// Process exits and commands bypass the gate and never replay cached evidence.
func (w *Worker) refreshDelay() time.Duration {
	if !w.run || w.lastCLI.IsZero() {
		return 0
	}
	now := w.cfg.Now()
	d := coreadapter.PollDelay(now, w.lastCLI, w.cliFailures)
	for _, at := range []time.Time{w.deadline(), w.recoveryAt} {
		if !at.IsZero() {
			d = min(d, at.Sub(now))
		}
	}
	return max(0, d)
}

// nextWake is the delay until the next check, recovery or confirmation.
// Returns 0 when stopped or in standby with no timers pending so idle
// workers never wake the CPU.
func (w *Worker) nextWake() time.Duration {
	if !w.run && w.pending == nil && w.recoveryAt.IsZero() {
		return 0
	}
	now := w.cfg.Now()
	d := w.cfg.SlowInterval
	elapsed := now.Sub(w.proc.StartedAt())
	// Displayed networks request FastInterval. Starting/waking networks use
	// StartPollInterval while the core settles and a brief mesh-settling cadence
	// within StartupWindow, then slow to SlowInterval in the background.
	switch {
	case w.run && w.rawCore.Level != health.LevelHealthy:
		d = w.cfg.FastInterval
		if w.cfg.StartPollInterval > 0 && elapsed < w.cfg.StartupWindow {
			d = w.cfg.StartPollInterval
		}
	case w.run && w.cfg.StartPollInterval > 0 && elapsed < w.cfg.StartupWindow:
		if w.rawInst.Level != health.LevelHealthy || w.waking || elapsed < 5*time.Second {
			d = min(w.cfg.FastInterval, 500*time.Millisecond)
		} else {
			d = w.cfg.FastInterval
		}
	case w.isFast && !w.isIdle && !w.isPausePoll:
		d = w.cfg.FastInterval
	case w.isPausePoll && w.run && w.pending == nil && w.recoveryAt.IsZero() &&
		w.rawCore.Level == health.LevelHealthy && w.rawInst.Level == health.LevelHealthy && !w.waking:
		// Zero-timer passive background mode (Android PassiveInbound with no
		// visible UI and no active bridge watch): disarm periodic Collect()/IPC
		// polls while still waking immediately on process exit, Refresh(), or
		// leaving pause.
		return 0
	case w.isIdle:
		d = w.cfg.IdleInterval
	}
	if w.run {
		d = max(d, coreadapter.PollDelay(now, w.lastCLI, w.cliFailures))
	}
	for _, t := range []time.Time{w.recoveryAt, w.deadline()} {
		if !t.IsZero() {
			if until := t.Sub(now); until < d {
				d = max(until, 10*time.Millisecond)
			}
		}
	}
	return d
}

func (w *Worker) deadline() time.Time {
	if w.pending == nil {
		return time.Time{}
	}
	return w.pending.deadline
}

// Done closes when the old engine can no longer publish or withdraw routes.
func (w *Worker) Done() <-chan struct{} { return w.done }

// send hands a command to the Run goroutine and waits for its result.
func (w *Worker) send(ctx context.Context, cmd command) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.result = make(chan error, 1)
	select {
	case w.cmds <- cmd:
	case <-w.done:
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-cmd.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Connect starts the network with a frozen revision (no-op when it already
// runs that revision).
func (w *Worker) Connect(ctx context.Context, path, rev string) error {
	return w.send(ctx, command{kind: "connect", rev: revision{path, rev}})
}

// Restore starts a previously requested network without granting a fresh budget.
func (w *Worker) Restore(ctx context.Context, path, rev string) error {
	return w.send(ctx, command{kind: "restore", rev: revision{path, rev}})
}

// Disconnect stops the network; recovery will not restart it.
func (w *Worker) Disconnect(ctx context.Context) error {
	return w.send(ctx, command{kind: "disconnect"})
}

// Drain stops an engine for replacement, keeping it supervised if the stop fails.
func (w *Worker) Drain(ctx context.Context) error {
	return w.send(ctx, command{kind: "drain"})
}

// Sleep puts a running network into on-demand standby by stopping its core
// while leaving its VPN routes active for packet or DNS wake.
func (w *Worker) Sleep(ctx context.Context) error {
	return w.send(ctx, command{kind: "sleep"})
}

// Wake resumes a network from standby (using the supplied or previous revision).
func (w *Worker) Wake(ctx context.Context, path, rev string) error {
	return w.send(ctx, command{kind: "wake", rev: revision{path, rev}})
}

// Apply restarts a running network with a new revision. If the new
// revision fails within the confirmation window, the worker returns to prev.
func (w *Worker) Apply(ctx context.Context, path, rev, prevPath, prevRev string) error {
	return w.send(ctx, command{kind: "apply", rev: revision{path, rev}, prev: revision{prevPath, prevRev}})
}

// SetBinaries switches the engine's executables (another release). A
// running network restarts with its current revision on the new ones.
func (w *Worker) SetBinaries(ctx context.Context, core, cli string) error {
	return w.send(ctx, command{kind: "binaries", core: core, cli: cli})
}

// RollBackBinaries returns to earlier executables after a failed core
// update: like SetBinaries, but an engine that keeps state across versions
// (Tailscale's identity) restores what it backed up before the change,
// with the core stopped. A network that should run starts again even when
// its process had already exited (the usual way a new version fails).
func (w *Worker) RollBackBinaries(ctx context.Context, core, cli string) error {
	return w.send(ctx, command{kind: "rollback", core: core, cli: cli})
}

// Restart restarts a running network with its current revision, so that
// Config.Project is applied again (no-op when stopped).
func (w *Worker) Restart(ctx context.Context) error {
	return w.send(ctx, command{kind: "restart"})
}

// GrantRetry re-authorizes automatic recovery after the budget ran out.
func (w *Worker) GrantRetry(ctx context.Context) error {
	return w.send(ctx, command{kind: "retry"})
}

// SetExitAutoRoute updates whether OS exit routes are managed for this
// network when exit_nodes are configured.
func (w *Worker) SetExitAutoRoute(ctx context.Context, on bool) error {
	return w.send(ctx, command{kind: "exit-auto-route", autoRoute: on})
}

// SetExitNode hands a Tailscale network the computer's exit node ("": not
// this network's); allowLAN keeps the local network reachable. EasyTier
// networks take theirs from the copy their core starts with instead.
func (w *Worker) SetExitNode(ctx context.Context, node string, allowLAN bool) error {
	return w.send(ctx, command{kind: "exit-node", exitNode: node, autoRoute: allowLAN})
}

// SetFast switches between the fast (displayed) and slow cadence.
func (w *Worker) SetFast(fast bool) {
	select {
	case w.fast <- fast:
	default:
		select {
		case <-w.fast:
		default:
		}
		w.fast <- fast
	}
}

// SetIdle switches between normal SlowInterval (window visible) and slower
// IdleInterval (tray/hidden/headless) to reduce background wakeups.
func (w *Worker) SetIdle(idle bool) {
	select {
	case w.idle <- idle:
	default:
		select {
		case <-w.idle:
		default:
		}
		w.idle <- idle
	}
}

// SetPausePoll disarms periodic status/FFI polling once a running network is
// settled and healthy (used in Android background PassiveInbound mode when no
// UI client or bridge watch subscriber is attached). Leaving pause wakes the
// worker immediately for a fresh check.
func (w *Worker) SetPausePoll(paused bool) {
	select {
	case w.pausePoll <- paused:
	default:
		select {
		case <-w.pausePoll:
		default:
		}
		w.pausePoll <- paused
	}
}

// Refresh requests an early check without blocking. Desktop CLI wakeups share
// the next permitted observation, while sign-in changes can refresh immediately.
func (w *Worker) Refresh() {
	select {
	case w.poke <- struct{}{}:
	default:
	}
}

// Binary returns the worker's actual executable without consulting mutable engine state.
func (w *Worker) Binary() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.binary
}

// Status returns the latest summary.
func (w *Worker) Status() localapi.NetworkStatus {
	w.mu.Lock()
	s := w.snapshot.status
	w.mu.Unlock()
	return cloneStatus(s)
}

// Detail returns the latest peers and node facts.
func (w *Worker) Detail() localapi.NetworkDetail {
	w.mu.Lock()
	d := w.snapshot.detail
	d.Status = w.snapshot.status
	w.mu.Unlock()
	return cloneDetail(d)
}

// Underlay returns underlay URIs and literal remote addresses reported by the
// worker's engine (such as Tailscale control servers, DERP relays, peer relays,
// and direct endpoints) so exit routing keeps them on the physical path.
func (w *Worker) Underlay() (uris, addrs []string) {
	if u, ok := w.eng.(interface{ Underlay() ([]string, []string) }); ok {
		return u.Underlay()
	}
	return nil, nil
}

// Traffic returns the curve's points after seq.
func (w *Worker) Traffic(since uint64) []localapi.TrafficPoint {
	pts := w.ring.Since(since)
	out := make([]localapi.TrafficPoint, len(pts))
	for i, p := range pts {
		out[i] = localapi.TrafficPoint{Seq: p.Seq, Time: p.Time, Rx: p.RxBytesPS, Tx: p.TxBytesPS, Gap: p.Gap}
	}
	return out
}

func (w *Worker) handle(ctx context.Context, cmd command) error {
	switch cmd.kind {
	case "connect", "restore", "wake":
		if cmd.rev.Path == "" {
			cmd.rev = w.current
		}
		if cmd.rev.Path == "" {
			cmd.rev = w.target
		}
		if alive, _ := w.proc.Alive(); alive && w.run && w.current.Rev == cmd.rev.Rev {
			return nil
		}
		if err := w.eng.Preflight(ctx, cmd.rev.Path); err != nil {
			w.setError(err.Error())
			return err
		}
		wasStandby := w.standby
		w.standby = false
		w.waking = wasStandby || cmd.kind == "wake"
		w.target = cmd.rev
		if cmd.kind == "connect" {
			w.engine.GrantRetry(w.core)
			w.engine.GrantRetry(w.inst)
			w.saveAttempts()
		}
		w.setRun(true)
		return w.start(cmd.rev, revision{})
	case "sleep":
		if w.standby {
			return nil
		}
		if !w.run {
			// A trusted link can put a desired network to sleep before the
			// consent gate opens. It must still be visible to the wake policy.
			w.standby = true
			return nil
		}
		sleeper, ok := w.proc.(interface{ Sleep(time.Duration) error })
		if !ok {
			return errors.New("engine does not support standby")
		}
		if err := sleeper.Sleep(10 * time.Second); err != nil {
			w.setError(err.Error())
			return err
		}
		w.setRun(false)
		w.standby = true
		w.waking = false
		w.pending = nil
		w.recoveryAt = time.Time{}
		w.rawCore, w.rawInst = health.Observation{}, health.Observation{}
		w.setError("")
		return nil
	case "disconnect", "drain":
		if cmd.kind == "drain" {
			if err := w.proc.Stop(10 * time.Second); err != nil {
				return err
			}
		}
		w.standby = false
		w.waking = false
		w.target = revision{}
		w.setRun(false)
		w.pending = nil
		w.recoveryAt = time.Time{}
		w.eng.Stopped()
		var err error
		if cmd.kind == "disconnect" {
			err = w.proc.Stop(10 * time.Second)
		}
		// The last round described the stopped core: a restart starts
		// from no evidence, never from the old verdict.
		w.rawCore, w.rawInst = health.Observation{}, health.Observation{}
		if err != nil {
			w.setError(err.Error())
			return err
		}
		w.setError("")
		return nil
	case "apply":
		if !w.run {
			return errors.New("network is not running")
		}
		if err := w.eng.Preflight(ctx, cmd.rev.Path); err != nil {
			return err
		}
		return w.start(cmd.rev, cmd.prev)
	case "binaries", "rollback":
		rb, rollsBack := w.eng.(interface{ RollBack(core, cli string) error })
		pair, checksPair := w.eng.(interface{ usesBinaries(string, string) bool })
		alive, _ := w.proc.Alive()
		if checksPair && pair.usesBinaries(cmd.core, cmd.cli) && (cmd.kind != "rollback" || alive || !w.run || w.current.Path == "") {
			return nil
		}
		if err := w.proc.Stop(10 * time.Second); err != nil {
			w.setError(err.Error())
			return err
		}
		if cmd.kind == "rollback" && rollsBack {
			if err := rb.RollBack(cmd.core, cmd.cli); err != nil {
				w.setError(err.Error())
				return err
			}
		} else if err := w.eng.SetBinaries(cmd.core, cmd.cli); err != nil {
			w.setError(err.Error())
			return err
		}
		w.proc = newEngineProcess(w.eng, w.cfg.Dir)
		w.mu.Lock()
		w.binary = w.eng.Binary()
		w.mu.Unlock()
		// A rollback starts the earlier version whenever the network should
		// run: the failed version has usually exited, and waiting for a
		// recovery restart would leave the network failed meanwhile.
		if w.run && (alive || cmd.kind == "rollback") && w.current.Path != "" {
			w.recoveryAt = time.Time{}
			if err := w.eng.Preflight(ctx, w.current.Path); err != nil {
				w.setError(err.Error())
				return err
			}
			return w.start(w.current, revision{})
		}
		return nil
	case "retry":
		w.engine.GrantRetry(w.core)
		w.engine.GrantRetry(w.inst)
		w.saveAttempts()
		return nil
	case "exit-node":
		if e, ok := w.eng.(interface{ SetExitNode(string, bool) }); ok {
			e.SetExitNode(cmd.exitNode, cmd.autoRoute)
		}
		return nil
	case "exit-auto-route":
		if e, ok := w.eng.(interface{ SetExitAutoRoute(bool) }); ok {
			e.SetExitAutoRoute(cmd.autoRoute)
		}
		return nil
	case "restart":
		if alive, _ := w.proc.Alive(); !w.run || !alive || w.current.Path == "" {
			return nil
		}
		return w.start(w.current, revision{})
	}
	return fmt.Errorf("unknown command %q", cmd.kind)
}

// setRun sets desired state independently of manual retry authorization.
func (w *Worker) setRun(run bool) {
	w.run = run
	d := health.DesiredStop
	if run {
		d = health.DesiredRun
	}
	w.engine.SetDesired(w.core, d)
	w.engine.SetDesired(w.inst, d)
}

// start (re)starts the core with rev; prev, when set, is the rollback
// target if rev fails during the confirmation window.
func (w *Worker) start(rev, prev revision) error {
	w.eng.Withdraw()
	if err := w.proc.Stop(10 * time.Second); err != nil {
		w.setError(err.Error())
		return err
	}
	path, err := w.runPath(rev.Path)
	if err == nil {
		err = w.eng.Prepare(rev.Path)
	}
	if err == nil {
		err = w.proc.Start(w.eng.Args(path))
	}
	if err != nil {
		w.setError(err.Error())
		return err
	}
	w.current = rev
	w.target = rev
	// The engine learns what the core runs: the started copy, which may
	// differ from the revision (MyGo DNS, the computer's exit node).
	w.started(path)
	w.pending = &candidate{revision: rev, previous: prev, deadline: w.cfg.Now().Add(w.cfg.ConfirmWindow)}
	w.engine.Grace(w.core)
	w.engine.Grace(w.inst)
	w.setError("")
	w.cfg.Logf("network %s: core started (revision %.12s)", w.cfg.ID, rev.Rev)
	return nil
}

// started separates observations from successive launches without relying on clock precision.
// Notes: the chart retains previous samples, but live rates need two samples of this launch.
func (w *Worker) started(path string) {
	w.generation++
	if last, ok := w.ring.Last(); ok {
		w.priorSeq = last.Seq
	}
	w.track = nil
	w.lastCLI, w.cliFailures = time.Time{}, 0
	w.rawCore, w.rawInst = health.Observation{}, health.Observation{}
	w.eng.Started(path)
}

// runPath is the file the core starts with: the frozen revision itself,
// or its copy rewritten by Config.Project (core.toml in the network's state
// directory, 0600: it holds the network secret).
func (w *Worker) runPath(path string) (string, error) {
	if w.cfg.Project == nil {
		return path, nil
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	out, changed, err := w.cfg.Project(string(text))
	if err != nil {
		return "", err
	}
	run := filepath.Join(w.cfg.Dir, "core.toml")
	if !changed {
		_ = os.Remove(run)
		return path, nil
	}
	if err := fsutil.WriteFileAtomic(run, []byte(out), 0o600); err != nil {
		return "", err
	}
	return run, nil
}

// rollback returns from a failed candidate to its previous revision.
func (w *Worker) rollback(reason string) {
	c := w.pending
	w.pending = nil
	w.cfg.OnEvent(health.Event{Time: w.cfg.Now(), Component: w.inst, Kind: health.EventConfigRollback,
		Revision: c.Rev, PreviousRevision: c.previous.Rev, Reason: "rollback", Detail: ScrubDetail(reason)})
	msg := "The new configuration failed (" + reason + "); returned to the previous one."
	if err := w.start(c.previous, revision{}); err != nil {
		msg = "The new configuration failed and the previous one could not start: " + err.Error()
	}
	w.setError(msg)
}

// check runs one observation round.
func (w *Worker) check(ctx context.Context) {
	now := w.cfg.Now()
	if !w.run {
		w.publish()
		return
	}
	observed := w.generation
	traffic := w.isFast && !w.isIdle && !w.isPausePoll
	alive, why := w.proc.Alive()
	var r Round
	switch {
	case !alive:
		w.eng.Withdraw()
		r.Core = health.Observation{Lifecycle: health.LifecycleStopped, Level: health.LevelFailed,
			Cause: health.CauseLocalFault, Reason: "process-exited", Detail: why}
		r.Instance = health.Observation{Lifecycle: health.LifecycleStopped, Level: health.LevelUnknown, Reason: "core-not-running"}
		if w.pending != nil && w.pending.previous.Path != "" {
			w.rollback("the core exited")
			w.publish()
			return
		}
	default:
		starting := now.Sub(w.proc.StartedAt()) < w.cfg.StartupWindow
		if e, ok := w.eng.(interface {
			observe(context.Context, bool, bool) Round
		}); ok {
			r = e.observe(ctx, starting, traffic)
		} else {
			r = w.eng.Observe(ctx, starting)
		}
		if _, cli := w.eng.(*easyTier); cli {
			w.lastCLI = now
			if r.Core.Level == health.LevelHealthy {
				w.cliFailures = 0
			} else {
				w.cliFailures = min(7, w.cliFailures+1)
			}
		}
	}
	r.Core.Component, r.Instance.Component = w.core, w.inst
	if traffic {
		w.sampleTraffic(now, r)
	} else {
		w.stopTraffic()
	}
	w.rawCore, w.rawInst = r.Core, r.Instance

	actions := append(w.engine.Observe(r.Core), w.engine.Observe(r.Instance)...)
	if !w.recoveryAt.IsZero() {
		if st, ok := w.engine.State(w.recoveryOf); !ok || st.Recovery != health.RecoveryScheduled {
			w.recoveryAt = time.Time{}
		}
	}
	if len(actions) > 0 && w.recoveryAt.IsZero() {
		a := actions[0]
		w.recoveryAt, w.recoveryOf = now.Add(a.After), a.Component
	}
	if !w.recoveryAt.IsZero() && !now.Before(w.recoveryAt) {
		w.recover()
		if observed != w.generation {
			w.publish()
			return
		}
	}
	if c := w.pending; c != nil {
		st, _ := w.engine.State(w.core)
		switch {
		case st.Level == health.LevelFailed && st.Cause == health.CauseLocalFault && c.previous.Path != "":
			w.rollback(st.Reason)
		case !now.Before(c.deadline):
			if alive, _ := w.proc.Alive(); alive {
				w.pending = nil
				w.cfg.OnApplied(c.Rev)
				w.cfg.OnEvent(health.Event{Time: now, Component: w.inst, Kind: health.EventConfigApplied,
					Revision: c.Rev, PreviousRevision: c.previous.Rev, Reason: "applied"})
			}
		}
	}
	if observed != w.generation {
		// Rollback replaced the process that supplied this round.
		w.publish()
		return
	}
	w.eng.Finish(&r, w.run, alive)
	w.publishWith(&r, now)
	if w.run && w.waking {
		s := w.Status()
		timedOut := now.Sub(w.proc.StartedAt()) >= 5*time.Second
		ready := s.State == localapi.StateConnected || s.PeerCount > 0 || timedOut
		if w.eng.Kind() != "tailscale" {
			if peers := w.Detail().Peers; len(peers) > 0 {
				ready = hasMeshPeer(peers) || timedOut
			}
		}
		if ready {
			if rdy, ok := w.eng.(interface{ Ready() bool }); ok {
				if rdy.Ready() {
					w.waking = false
				}
			} else {
				w.waking = false
			}
		}
	}
}

// hasMeshPeer reports whether peers includes at least one non-local,
// non-public-relay node so wake packet flushes wait for actual mesh routes.
func hasMeshPeer(peers []localapi.PeerInfo) bool {
	for _, p := range peers {
		if !p.Local && !p.PublicServer {
			return true
		}
	}
	return false
}

// recover runs the scheduled recovery action: a core restart with the
// current (or initially requested) revision.
func (w *Worker) recover() {
	comp := w.recoveryOf
	w.recoveryAt = time.Time{}
	if _, ok := w.engine.BeginRecovery(comp); !ok {
		return
	}
	w.saveAttempts()
	err := w.proc.Stop(10 * time.Second)
	rev := w.current
	hadCurrent := rev.Path != ""
	if !hadCurrent {
		rev = w.target
	}
	var path string
	if err == nil {
		if rev.Path == "" {
			err = errors.New("no configuration revision to start")
		} else {
			path, err = w.runPath(rev.Path)
		}
	}
	if err == nil {
		err = w.eng.Prepare(rev.Path)
	}
	if err == nil {
		err = w.proc.Start(w.eng.Args(path))
	}
	if err == nil {
		w.current = rev
		w.started(path)
		if !hadCurrent && w.pending == nil && rev.Rev != "" {
			w.pending = &candidate{revision: rev, deadline: w.cfg.Now().Add(w.cfg.ConfirmWindow)}
		}
		w.setError("")
	} else {
		w.setError(err.Error())
	}
	w.engine.EndRecovery(comp, err)
	w.engine.Grace(w.core)
	w.engine.Grace(w.inst)
}

// stopTraffic drops the baseline so a later subscription cannot average over idle time.
func (w *Worker) stopTraffic() {
	if w.track == nil {
		return
	}
	w.track = nil
	if last, ok := w.ring.Last(); ok {
		w.priorSeq = last.Seq
	}
	w.mu.Lock()
	w.snapshot.status.RxRate, w.snapshot.status.TxRate = 0, 0
	w.mu.Unlock()
}

// sampleTraffic feeds a round's counters (or a gap) into the curve.
func (w *Worker) sampleTraffic(now time.Time, r Round) {
	if w.track == nil {
		w.track = telemetry.NewTracker(w.cfg.FastInterval, 2)
	}
	sample := telemetry.Sample{Time: now, Generation: w.current.Rev + w.proc.StartedAt().String(), Conns: r.Conns}
	if !r.Answered || !r.Counted {
		sample.Missing = true
	}
	if pt, ok := w.track.Observe(sample); ok {
		w.ring.Add(pt)
	}
}

func (w *Worker) setError(msg string) {
	w.mu.Lock()
	w.snapshot.status.Error = ScrubDetail(msg)
	w.mu.Unlock()
}

func (w *Worker) publish() { w.publishWith(nil, w.cfg.Now()) }

// publishWith refreshes the snapshot from the health engine and, when a
// round answered, from its facts and peer list.
// Notes: a stopped network publishes no health verdict (level unknown,
// no reason), so a green state never outlives its evidence.
func (w *Worker) publishWith(r *Round, now time.Time) {
	coreSt, _ := w.engine.State(w.core)
	w.mu.Lock()
	before := w.snapshot
	w.mu.Unlock()
	after := before
	before.status.Error = w.lastPublishedError
	s := &after.status
	s.Run = w.run
	s.Applied = w.current.Rev
	s.Lifecycle = coreSt.Lifecycle
	s.Recovery = coreSt.Recovery
	changed := before.generation != w.generation
	after.generation = w.generation
	s.StartedAt = w.proc.StartedAt()
	if w.run {
		s.CheckedAt = now
	}
	pick := w.rawCore
	if pick.Level == health.LevelHealthy {
		pick = w.rawInst
	}
	if coreSt.Level == health.LevelFailed {
		pick = health.Observation{Level: coreSt.Level, Cause: coreSt.Cause, Reason: coreSt.Reason}
	}
	s.Level, s.Cause, s.Reason = pick.Level, pick.Cause, pick.Reason
	if w.standby {
		s.State = localapi.StateStandby
	} else {
		s.State = stateOf(w.run, coreSt, w.rawCore, w.rawInst)
	}
	s.ExitNode = nil
	if changed || !w.run || (r != nil && !r.Answered) {
		s.Hostname, s.VirtualIPv4, s.CoreVersion, s.NATType, s.PeerCount = "", "", "", "", 0
		s.RxRate, s.TxRate, s.Tailscale = 0, 0, nil
		after.detail = localapi.NetworkDetail{}
	}
	if r != nil {
		s.ExitNode = r.Facts.Exit
	}
	if r != nil && r.Answered {
		f := r.Facts
		s.Hostname, s.VirtualIPv4, s.CoreVersion, s.NATType, s.PeerCount = f.Hostname, f.VirtualIPv4, f.CoreVersion, f.NATType, f.PeerCount
		s.Tailscale = f.Tailscale
		after.detail = cloneDetail(r.Detail)
		after.detail.SampledAt = now
	}
	if !w.run {
		// A stopped network has no verdict; the engine keeps the last one
		// for recovery bookkeeping only.
		s.Lifecycle = health.LifecycleStopped
		if alive, _ := w.proc.Alive(); alive {
			s.Lifecycle = health.LifecycleStopping
		}
		s.Level, s.Cause, s.Reason = health.LevelUnknown, health.CauseNone, ""
		s.VirtualIPv4, s.PeerCount, s.RxRate, s.TxRate = "", 0, 0, 0
		s.ExitNode, s.Tailscale = nil, nil
		after.detail = localapi.NetworkDetail{}
	}
	if last, ok := w.ring.Last(); ok {
		s.LastSeq = last.Seq
		s.RxRate, s.TxRate = 0, 0
		if w.run && !last.Gap && last.Seq > w.priorSeq {
			s.RxRate, s.TxRate = last.RxBytesPS, last.TxBytesPS
		}
	}
	if r != nil {
		*s = cloneStatus(*s)
	}
	w.lastPublishedError = s.Error
	w.mu.Lock()
	w.snapshot = after
	w.mu.Unlock()
	if !sameNetwork(before, after) {
		if w.cfg.OnPublished != nil {
			w.cfg.OnPublished(publicationChanges(before, after))
		}
		w.cfg.OnChange()
	}
}

// stateOf maps the latest round to the plain-language state. Failed
// needs the settled verdict, so one bad round never shows as a failure.
func stateOf(run bool, settled health.State, core, inst health.Observation) localapi.State {
	switch {
	case !run:
		return localapi.StateStopped
	case settled.Level == health.LevelFailed:
		return localapi.StateFailed
	case core.Level == health.LevelUnknown && core.Cause == health.CauseCollector:
		return localapi.StateUnknown
	case core.Level != health.LevelHealthy:
		return localapi.StateStarting
	case inst.Level == health.LevelHealthy:
		return localapi.StateConnected
	case inst.Cause == health.CauseAwaiting:
		return localapi.StateConnecting
	case inst.Level == health.LevelUnknown:
		return localapi.StateStarting
	default:
		return localapi.StateDegraded
	}
}

// attemptsPath persists the recovery budget so a daemon restart cannot
// hand out fresh attempts.
func (w *Worker) attemptsPath() string { return filepath.Join(w.cfg.Dir, "recovery.json") }

func (w *Worker) saveAttempts() {
	if err := fsutil.WriteJSON(w.attemptsPath(), w.engine.Attempts()); err != nil {
		w.cfg.Logf("network %s: save recovery budget: %v", w.cfg.ID, err)
	}
}

func (w *Worker) restoreAttempts() {
	var snaps []health.AttemptSnapshot
	if ok, err := fsutil.ReadJSON(w.attemptsPath(), &snaps); !ok || err != nil {
		return
	}
	for _, s := range snaps {
		w.engine.SeedAttempts(s.Component, s.Times)
	}
}
