// Package daemon is the EasyTier MyGo daemon: it owns the network store,
// runs one supervisor.Worker per network, serves the local API, and decides
// which networks actually run.
//
// A network runs when the user wants it (profiles.Profile.Run) and the run
// mode allows it: a GUI session is attached, or the helper is in background
// mode. The same daemon runs in two hosts (localapi.Host): as the user's
// child of the GUI (no privileges, tied to the GUI by a lifeline) or as the
// privileged helper (started on demand by the OS, exits when idle unless in
// background mode).
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// Options configures a daemon.
type Options struct {
	Host     localapi.Host
	Version  string
	StateDir string
	// Listener, when set, is used instead of creating SocketPath (systemd
	// or launchd socket activation hands one over).
	Listener   net.Listener
	SocketPath string
	// Authorizer decides each connection's tier.
	Authorizer localapi.Authorizer
	// SocketGroup chowns a created socket to the helper's group (0: none).
	SocketGroup int
	// CoreBin/CLIBin are the fallback binaries when no core manager is set
	// or the selected core is missing.
	CoreBin string
	CLIBin  string
	// Cores manages selectable EasyTier cores (nil: only CoreBin/CLIBin).
	Cores *cores.Manager
	// RPCPortBase is the first port tried for cores' management portals.
	RPCPortBase int
	// Privileged reports whether cores may create TUN devices.
	Privileged bool
	// Lifeline ends the daemon when it reaches EOF (the GUI's pipe).
	Lifeline *os.File
	// ParentPID ends the daemon when that process exits (the GUI, on
	// systems where a pipe cannot be handed to a child).
	ParentPID int
	// IdleExit ends a helper that has no session, no running network and
	// is not in background mode for this long (0: never).
	IdleExit time.Duration
	Policy   health.Policy
	// OnBackground persists background mode with the OS (helper: start at
	// boot or not). Nil means nothing to do.
	OnBackground func(on bool) error
	// OnSelfUpdate replaces the helper from a signed bundle (helper only).
	OnSelfUpdate func(from string) error
	// Worker overrides cadences (tests); zero fields take defaults.
	Worker supervisor.Config
	// ExitBackend overrides OS route inspection/management (tests); nil
	// uses exitroute.DefaultBackend().
	ExitBackend exitroute.Backend
	// DNSSystem overrides how a privileged helper routes system DNS
	// (tests); nil uses dnsmanager.DefaultSystem(). On Android it is the
	// VPN's DNS (vpnmux.DNS).
	DNSSystem dnsmanager.System
	// EasyTierLib runs EasyTier networks inside this process (Android);
	// nil runs easytier-core.
	EasyTierLib supervisor.EasyTierLib
	// Tun carries the packets of networks that run inside this process
	// (Android's VPN).
	Tun supervisor.TunHost
	// TailscaleHost runs Tailscale nodes inside this process (Android; nil:
	// tailscaled runs as a child process).
	TailscaleHost supervisor.TailscaleHost
	Logf          func(string, ...any)
}

// daemonExitLease lets one network at a time own the computer's exit
// routes, and only the network of the computer's chosen exit node
// (PLAN.md D7), whatever its engine.
type daemonExitLease struct {
	mu    sync.Mutex
	owner string
	// allowed reports whether a network may own them (nil: any).
	allowed func(id string) bool
}

func (l *daemonExitLease) Acquire(id string) bool {
	if l.allowed != nil && !l.allowed(id) {
		l.Release(id)
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner == "" || l.owner == id {
		l.owner = id
		return true
	}
	return false
}

func (l *daemonExitLease) Release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner == id {
		l.owner = ""
	}
}

func (l *daemonExitLease) Owner() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.owner
}

// Daemon is a running daemon.
type Daemon struct {
	opts        Options
	store       *profiles.Store
	events      *eventStore
	startedAt   time.Time
	exitBackend exitroute.Backend
	exitLease   daemonExitLease

	mu       sync.Mutex
	workers  map[string]*workerEntry
	sessions map[string]*session
	settings localapi.Settings
	// changed wakes the session pushers.
	changed chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	ports   map[int]string
	lastUse time.Time
	// miniOwner is the mini network that last took EasyTier mini's fixed
	// port; it blocks other mini networks while the daemon wants it running.
	miniOwner string
	// certs is the certificate manager (nil when it could not open:
	// certErr says why).
	certs   *certmanager.Manager
	certErr error
	// dns is MyGo DNS (names of every running network); dnsDocs caches
	// the running revisions' facts it needs.
	dns     *dnsmanager.Manager
	dnsDocs dnsCache
	// exit is the computer's exit node (exit.json).
	exit exitState
	// upd runs unattended core updates (PLAN.md D6).
	upd coreUpdater
	// routes caches what the route overlap check reads (PLAN.md M3.3).
	routes routeState
	// same recognizes computers seen on several networks and balances
	// connections to them (same.go).
	same sameState

	docMu   sync.Mutex
	docMeta map[string]docSummary
}

type docSummary struct {
	rev              string
	networkName      string
	noTUN            bool
	disableRelayData *bool
	magicDNSZone     string
}

type workerEntry struct {
	w      *supervisor.Worker
	cancel context.CancelFunc
	port   int // 0 for mini, whose port is fixed (cores.MiniRPC)
	// mini runs the network on EasyTier mini; global core switches skip it.
	mini bool
	// engine is the network's engine; EasyTier core switches skip Tailscale.
	engine profiles.Engine
	// running is the daemon's decision: whether the worker should run now.
	running bool
	// sleeping marks a network put into on-demand standby so reconcile does
	// not immediately restart its engine.
	sleeping bool
	// ts is a Tailscale network's LocalAPI client, its engine's own (on
	// Android it reaches the node inside this process; there is no socket).
	ts *ts.Client
}

// Run starts the daemon and blocks until ctx ends, the lifeline closes,
// the idle timer fires, or a shutdown request arrives.
func Run(ctx context.Context, opts Options) error {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.RPCPortBase == 0 {
		opts.RPCPortBase = 25888
	}
	unlock, err := lockState(opts.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	store, err := profiles.Open(opts.StateDir)
	if err != nil {
		return err
	}
	events, err := newEventStore(opts.StateDir)
	if err != nil {
		return err
	}
	exitBackend := opts.ExitBackend
	if exitBackend == nil {
		exitBackend = exitroute.DefaultBackend()
	}
	if opts.Privileged && exitBackend != nil {
		if err := exitroute.CleanupAll(filepath.Join(opts.StateDir, "run"), exitBackend); err != nil {
			opts.Logf("exit route cleanup: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &Daemon{
		opts: opts, store: store, events: events, startedAt: time.Now(),
		exitBackend: exitBackend,
		settings:    localapi.Settings{NoBalance: true},
		workers:     map[string]*workerEntry{}, sessions: map[string]*session{},
		changed: make(chan struct{}, 1), ctx: ctx, cancel: cancel,
		ports: map[int]string{}, lastUse: time.Now(), docMeta: map[string]docSummary{},
	}
	if _, err := fsutil.ReadJSON(d.settingsPath(), &d.settings); err != nil {
		opts.Logf("settings: %v", err)
	}
	d.loadUpdates()

	ln := opts.Listener
	if ln == nil {
		ln, err = localapi.ListenWith(localapi.ListenOptions{Path: opts.SocketPath, Mode: socketMode(opts), Group: opts.SocketGroup})
		if err != nil {
			return err
		}
	}
	d.loadExit()
	d.openDNS()
	d.wg.Add(1)
	go func() { defer d.wg.Done(); d.dns.Run(ctx) }()
	for _, p := range store.List() {
		d.addWorker(p.ID)
	}
	d.reconcile()
	if opts.Host != localapi.HostAndroid {
		d.openCerts()
		if d.certs != nil {
			d.wg.Add(1)
			go func() { defer d.wg.Done(); d.certs.Run(ctx) }()
		}
		if d.initSame() {
			d.wg.Add(1)
			go func() { defer d.wg.Done(); d.runSame(ctx) }()
		}
	}
	if opts.Cores != nil {
		d.wg.Add(1)
		go func() { defer d.wg.Done(); d.runCoreUpdates(ctx) }()
	}

	if opts.Lifeline != nil {
		go func() {
			buf := make([]byte, 1)
			for {
				if _, err := opts.Lifeline.Read(buf); err != nil {
					opts.Logf("lifeline closed: stopping")
					cancel()
					return
				}
			}
		}()
	}
	if opts.ParentPID > 0 {
		go func() {
			watchParent(ctx, opts.ParentPID)
			if ctx.Err() == nil {
				opts.Logf("parent process exited: stopping")
				cancel()
			}
		}()
	}
	if opts.IdleExit > 0 {
		go d.idleWatch()
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- localapi.ServeWith(ctx, ln, d, opts.Authorizer) }()

	select {
	case <-ctx.Done():
		// Connection handlers may still reconcile (a session ending stops or
		// freezes networks); they finish before the state is released.
		<-serveErr
	case err = <-serveErr:
		cancel()
	}
	d.wg.Wait() // workers stop their cores
	if opts.Listener == nil {
		_ = os.Remove(opts.SocketPath)
	}
	return err
}

// socketMode: the helper's socket is reachable by every local user (each
// caller is authorized by its credentials); a user daemon's is private.
func socketMode(o Options) os.FileMode {
	if o.Host == localapi.HostHelper {
		return 0o666
	}
	return 0o600
}

func (d *Daemon) settingsPath() string { return filepath.Join(d.opts.StateDir, "settings.json") }

// addWorker creates and starts the worker for one stored network.
func (d *Daemon) addWorker(id string) {
	p, _ := d.store.Get(id)
	cfg := d.opts.Worker
	cfg.ID = id
	cfg.CoreBin, cfg.CLIBin = d.binariesFor(p)
	cfg.Mini = p.Mini
	cfg.Dir = filepath.Join(d.opts.StateDir, "run", id)
	cfg.Policy = d.opts.Policy
	cfg.Logf = d.opts.Logf
	cfg.OnEvent = d.events.appendEvent
	cfg.OnApplied = func(rev string) {
		if _, err := d.store.MarkApplied(id, rev); err != nil {
			d.opts.Logf("network %s: record applied revision: %v", id, err)
		}
	}
	cfg.OnChange = func() {
		d.notify()
		d.dnsFeed(id)
	}
	if cfg.Project == nil {
		cfg.Project = func(text string) (string, bool, error) { return d.project(id, text) }
	}
	cfg.Privileged = d.opts.Privileged
	cfg.ExitAutoRoute = !p.ExitAutoRouteOff
	if cfg.ExitBackend == nil {
		cfg.ExitBackend = d.exitBackend
	}
	if cfg.ExitLease == nil {
		cfg.ExitLease = &d.exitLease
	}
	if cfg.Underlay == nil {
		cfg.Underlay = func() ([]string, []string) { return d.underlayFor(id) }
	}
	port := 0
	switch {
	case p.EngineKind() == profiles.EngineTailscale:
		// tailscaled has its own socket and picks its own UDP port; MyGo
		// DNS's EasyTier projection does not apply.
		cfg.Engine = d.tailscaleEngine(p)
		cfg.Project = nil
	case p.Mini:
		cfg.RPC = cores.MiniRPC
	case d.opts.EasyTierLib != nil:
		// Android: the network runs in EasyTier's library, its packets
		// going to the VPN.
		cfg.Engine = supervisor.NewEasyTierLib(cfg, d.opts.EasyTierLib, d.opts.Tun)
	default:
		d.mu.Lock()
		port = d.allocPortLocked(id)
		d.mu.Unlock()
		cfg.RPC = fmt.Sprintf("127.0.0.1:%d", port)
	}
	w := supervisor.New(cfg)
	wctx, wcancel := context.WithCancel(d.ctx)
	d.mu.Lock()
	d.workers[id] = &workerEntry{w: w, cancel: wcancel, port: port, mini: p.Mini, engine: p.EngineKind(),
		ts: supervisor.TailscaleClient(cfg.Engine)}
	d.mu.Unlock()
	d.wg.Add(1)
	go func() { defer d.wg.Done(); w.Run(wctx) }()
}

// binaries returns the selected core's executables.
func (d *Daemon) binaries() (core, cli string) {
	c, ok := d.selectedCore()
	if ok {
		return c.Binaries()
	}
	return d.opts.CoreBin, d.opts.CLIBin
}

// selectedCore is the installed core networks run on (not found: the
// fallback binaries are used).
func (d *Daemon) selectedCore() (cores.Core, bool) {
	if d.opts.Cores == nil {
		return cores.Core{}, false
	}
	d.mu.Lock()
	tag := d.settings.Core
	d.mu.Unlock()
	c, ok := d.opts.Cores.Find(tag)
	return c, ok && c.Kind != cores.KindMini
}

// binariesFor returns the executables a network runs on: the newest
// EasyTier mini for a mini network ("" when none is installed), else the
// selected core.
func (d *Daemon) binariesFor(p profiles.Profile) (core, cli string) {
	if !p.Mini {
		return d.binaries()
	}
	if c, ok := d.miniCore(); ok {
		return c.Binaries()
	}
	return "", ""
}

// miniCore is the EasyTier mini core mini networks run on.
func (d *Daemon) miniCore() (cores.Core, bool) {
	if d.opts.Cores == nil {
		return cores.Core{}, false
	}
	return d.opts.Cores.NewestMini()
}

// coreRelease names the EasyTier release a network runs: what decides
// which settings it accepts ("" when unknown).
func (d *Daemon) coreRelease(p profiles.Profile) string {
	if p.Mini {
		c, _ := d.miniCore()
		return c.Release()
	}
	if c, ok := d.selectedCore(); ok {
		return c.Release()
	}
	man, _ := third_party.EasyTier()
	return man.Bundled // the fallback binaries are the bundled core
}

// allocPortLocked picks the lowest free management port from the base.
func (d *Daemon) allocPortLocked(id string) int {
	for port := d.opts.RPCPortBase; port < d.opts.RPCPortBase+1000; port++ {
		if _, used := d.ports[port]; used {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		ln.Close()
		d.ports[port] = id
		return port
	}
	return d.opts.RPCPortBase
}

// removeWorker stops and forgets one network's worker.
func (d *Daemon) removeWorker(id string) {
	d.mu.Lock()
	e := d.workers[id]
	delete(d.workers, id)
	if e != nil {
		delete(d.ports, e.port)
	}
	d.mu.Unlock()
	if e != nil {
		_ = e.w.Disconnect(context.Background())
		e.cancel()
	}
}

// allowsRunning reports whether the run mode lets networks run now.
func (d *Daemon) allowsRunningLocked() bool {
	return len(d.sessions) > 0 || d.opts.Host == localapi.HostAndroid || (d.opts.Host == localapi.HostHelper && d.settings.Background)
}

// reconcile starts and stops workers so that exactly the networks the user
// wants, and the mode allows, are running.
func (d *Daemon) reconcile() {
	d.mu.Lock()
	allowed := d.allowsRunningLocked()
	type change struct {
		id  string
		e   *workerEntry
		run bool
	}
	var changes []change
	for _, p := range d.store.List() {
		e := d.workers[p.ID]
		if e == nil {
			continue
		}
		want := p.Run && allowed
		if want && e.sleeping {
			continue
		}
		if !want && e.sleeping {
			e.sleeping = false
			changes = append(changes, change{p.ID, e, false})
			continue
		}
		if want != e.running {
			e.running = want
			changes = append(changes, change{p.ID, e, want})
		}
	}
	d.mu.Unlock()
	runChange := func(c change) {
		var err error
		if c.run {
			if err = d.startWorker(c.id, c.e.w); err != nil {
				d.mu.Lock()
				c.e.running = false
				d.mu.Unlock()
			}
		} else {
			err = c.e.w.Disconnect(d.ctx)
		}
		if err != nil && d.ctx.Err() == nil {
			d.opts.Logf("network %s: %v", c.id, err)
		}
	}
	if d.opts.Host == localapi.HostAndroid && len(changes) > 1 {
		var wg sync.WaitGroup
		for _, c := range changes {
			wg.Add(1)
			go func(c change) {
				defer wg.Done()
				runChange(c)
			}(c)
		}
		wg.Wait()
	} else {
		for _, c := range changes {
			runChange(c)
		}
	}
	d.notify()
}

// Sleep puts network id into on-demand standby while preserving its desired
// run intent so outbound packets or matching DNS queries can wake it later.
func (d *Daemon) Sleep(ctx context.Context, id string) error {
	e, p, fail := d.lookup(id)
	if fail != nil {
		return errors.New(fail.Error)
	}
	if !p.Run {
		return nil
	}
	d.mu.Lock()
	if e.sleeping {
		d.mu.Unlock()
		return nil
	}
	e.sleeping = true
	e.running = false
	d.mu.Unlock()
	err := e.w.Sleep(ctx)
	d.notify()
	d.dnsFeed(id)
	return err
}

// Wake resumes network id from on-demand standby if its desired run intent
// is still enabled.
func (d *Daemon) Wake(ctx context.Context, id string) error {
	e, p, fail := d.lookup(id)
	if fail != nil {
		return errors.New(fail.Error)
	}
	d.mu.Lock()
	if !p.Run || !d.allowsRunningLocked() {
		d.mu.Unlock()
		return nil
	}
	if !e.sleeping && e.running {
		d.mu.Unlock()
		return nil
	}
	e.sleeping = false
	e.running = true
	d.mu.Unlock()
	err := d.startWorker(id, e.w)
	if err != nil {
		d.mu.Lock()
		e.running = false
		d.mu.Unlock()
	}
	d.notify()
	return err
}

// stopWorkers stops every running core before a Windows helper self-update
// exits, keeping stored Run intents intact so the restarted helper brings
// them back without overlapping cores.
func (d *Daemon) stopWorkers() {
	d.mu.Lock()
	var ws []*supervisor.Worker
	for _, e := range d.workers {
		if e.running {
			e.running = false
			ws = append(ws, e.w)
		}
	}
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
	defer cancel()
	for _, w := range ws {
		_ = w.Disconnect(ctx)
	}
}

// startWorker connects a network with its applied revision (or the saved
// document when it was never applied).
func (d *Daemon) startWorker(id string, w *supervisor.Worker) error {
	p, err := d.store.Get(id)
	if err != nil {
		return err
	}
	if err := d.checkPrivilege(id); err != nil {
		return err
	}
	if p.Mini {
		if err := d.checkMini(id, w); err != nil {
			return err
		}
	}
	path, rev := "", p.Applied
	if rev != "" {
		if fp, ok := d.store.FrozenPath(id, rev); ok {
			path = fp
		}
	}
	if path == "" {
		if path, rev, err = d.store.Freeze(id); err != nil {
			return err
		}
	}
	return w.Connect(d.ctx, path, rev)
}

var (
	// errNoMini refuses a mini network while no EasyTier mini is installed.
	errNoMini = errors.New("EasyTier mini is not installed; download it in Settings → EasyTier cores")
	// errMiniBusy refuses a second mini network: mini's management port is
	// fixed, so one runs at a time.
	errMiniBusy = errors.New("another network is already running on EasyTier mini; only one can run at a time")
	// errMiniPort refuses a mini network while something else holds its port.
	errMiniPort = errors.New("EasyTier mini's management port 15888 is in use by another program")
)

// checkMini lets a mini network start: a mini core is installed (the
// worker moves to the newest one), no other mini network runs, and mini's
// fixed port is free.
func (d *Daemon) checkMini(id string, w *supervisor.Worker) error {
	c, ok := d.miniCore()
	if !ok {
		return errNoMini
	}
	d.mu.Lock()
	owner := d.workers[d.miniOwner]
	if d.miniOwner != id && owner != nil && owner.running {
		d.mu.Unlock()
		return errMiniBusy
	}
	// Our own core (a restart) may hold the port already.
	own := d.miniOwner == id && w.Status().State != localapi.StateStopped
	d.miniOwner = id
	d.mu.Unlock()
	if !own {
		ln, err := net.Listen("tcp", cores.MiniRPC)
		if err != nil {
			return errMiniPort
		}
		ln.Close()
	}
	core, cli := c.Binaries()
	return w.SetBinaries(d.ctx, core, cli)
}

// errNeedsHelper refuses a TUN network in a daemon without privileges.
var errNeedsHelper = errors.New("this network creates a virtual network device, which needs the privileged helper")

func (d *Daemon) checkPrivilege(id string) error {
	text, _, err := d.store.Config(id)
	if err != nil {
		return err
	}
	if p, err := d.store.Get(id); err == nil && p.EngineKind() == profiles.EngineTailscale {
		return d.checkTailscale(id, text)
	}
	if d.opts.Host == localapi.HostHelper {
		if err := checkHelperSafety(text); err != nil {
			return &supervisor.ConfigError{Detail: err.Error()}
		}
	}
	if d.opts.Privileged || d.opts.Host == localapi.HostAndroid {
		// Android's networks get their packets from the app's VPN.
		return nil
	}
	if sum, err := configdoc.Parse(text); err == nil && sum.NoTun {
		return nil
	}
	return errNeedsHelper
}

// notify wakes session pushers (coalesced).
func (d *Daemon) notify() {
	select {
	case d.changed <- struct{}{}:
	default:
	}
}

// idleWatch ends an on-demand helper nobody uses.
func (d *Daemon) idleWatch() {
	t := time.NewTicker(min(5*time.Second, max(d.opts.IdleExit/4, 10*time.Millisecond)))
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
		}
		d.mu.Lock()
		busy := d.allowsRunningLocked()
		for _, e := range d.workers {
			busy = busy || e.running
		}
		if busy {
			d.lastUse = time.Now()
		}
		idle := time.Since(d.lastUse)
		d.mu.Unlock()
		if idle >= d.opts.IdleExit {
			d.opts.Logf("idle for %v: exiting", idle.Round(time.Second))
			d.cancel()
			return
		}
	}
}

// touch records activity for the idle timer.
func (d *Daemon) touch() {
	d.mu.Lock()
	d.lastUse = time.Now()
	d.mu.Unlock()
}

// disconnectSameEngine disconnects, on Android, the running network of
// the same engine as id: a phone runs at most one EasyTier and one
// Tailscale network (PLAN.md Phase 5).
// Side effects: the other network's run intent is turned off.
func (d *Daemon) disconnectSameEngine(id string) {
	if d.opts.Host != localapi.HostAndroid {
		return
	}
	p, err := d.store.Get(id)
	if err != nil {
		return
	}
	for _, o := range d.store.List() {
		if o.ID == id || !o.Run || o.EngineKind() != p.EngineKind() {
			continue
		}
		if _, err := d.store.SetRun(o.ID, false); err != nil {
			d.opts.Logf("network %s: disconnect: %v", o.ID, err)
			continue
		}
		if err := d.applyIntent(o.ID); err != nil {
			d.opts.Logf("network %s: disconnect: %v", o.ID, err)
		}
	}
}
