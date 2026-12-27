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
	"sync/atomic"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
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
	// On Windows it invokes drain after verification, before replacing files.
	OnSelfUpdate func(from string, drain func() error) error
	// Worker overrides cadences (tests); zero fields take defaults.
	Worker supervisor.Config
	// ExitBackend overrides OS route inspection/management (tests); nil
	// uses exitroute.DefaultBackend().
	ExitBackend exitroute.Backend
	// DNSSystem overrides how a privileged helper routes system DNS
	// (tests); nil uses dnsmanager.DefaultSystem(). On Android it is the
	// VPN's DNS (netmux.DNS).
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
	// AndroidReady reads the host's nonblocking consent gate before starting workers.
	AndroidReady func() bool
	// AndroidTrustedWiFi supplies the local pause decision without revealing SSIDs.
	AndroidTrustedWiFi func() bool
	// OnIntent asks the phone to recheck the notification and boot preference.
	OnIntent func()
	// BridgeSocketPath is the desktop AF_UNIX socket path for the App Network
	// Assistant (mygo-netbridge/v1). Empty skips binding a desktop socket while
	// keeping the in-process appbridge.Hub active (Android and tests).
	BridgeSocketPath string
	// UserspaceStack is Android's gVisor userspace TCP/UDP stack attached to
	// netmux.Mux for port 25880 discovery, Mode B SOCKS5, and inbound forwards.
	UserspaceStack *netmux.UserspaceStack
	// AndroidDataplane reports the phone host's active dataplane and whether
	// android_userspace is an automatic fallback after VPN revocation.
	AndroidDataplane func() (dp localapi.AppDataplane, revokedFallback bool)
	// AndroidCallerRouted reports whether an Android sibling package is routed
	// through VpnService tun0 under the current per-app VPN policy.
	AndroidCallerRouted func(pkg string) bool
	// AndroidNodeID supplies the live converged Android 16-hex NodeID when
	// MyGoIdentityConsensus updates without restarting the process.
	AndroidNodeID func() string
	// AndroidPowerTier reports the phone host's live Android 3-tier power state.
	AndroidPowerTier func() localapi.PowerTier
	// OnBridgeReady hands Android phonehost the live appbridge.Hub once created.
	OnBridgeReady func(*appbridge.Hub)
	// OnAssistantSettings notifies Android phonehost when AppBridge or
	// AndroidUserspaceHub settings change (and on initial daemon load).
	OnAssistantSettings func(appBridgeEnabled, androidUserspaceHub bool)
	Logf                func(string, ...any)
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
	// lifecycle serializes intent snapshots and their effects on workers.
	lifecycle   sync.Mutex
	settingsMu  sync.Mutex // serializes core selection and settings persistence
	opts        Options
	store       *profiles.Store
	events      *eventStore
	startedAt   time.Time
	exitBackend exitroute.Backend
	exitLease   daemonExitLease

	mu         sync.Mutex
	workers    map[string]*workerEntry
	sessions   map[string]*session
	settings   localapi.Settings
	restarting bool // Windows has committed an update and will exit shortly.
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
	// same recognizes computers seen on active networks, exchanges signed
	// NodeID/Services over port 25880, and balances multi-network paths (same.go).
	same sameState
	// appBridge serves the App Network Assistant (mygo-netbridge/v1) for sibling
	// MyGo apps (appbridge.go).
	appBridge *appbridge.Hub
	// serviceProxies tracks Android UserspaceStack loopback fallback ports
	// bound for registered sibling app TCP services.
	serviceProxiesMu sync.Mutex
	serviceProxies   map[uint16]bool
	// fusion holds the Fusion Mode multiplexer and ingress state (mode_fusion.go).
	fusion fusionState
	// physIf caches the best non-TUN IPv4 default-route interface for direct DNS dialing.
	physIf physIfCache
	// androidNodeID holds a live converged Android 16-hex NodeID override.
	androidNodeID atomic.Value

	docMu   sync.Mutex
	docMeta map[string]docSummary

	// targetOS overrides runtime.GOOS in tests ("" uses runtime.GOOS).
	targetOS string
}

type docSummary struct {
	rev              string
	networkName      string
	noTUN            bool
	disableRelayData *bool
	magicDNSZone     string
}

type workerEntry struct {
	loopback         atomic.Pointer[loopbackPolicy] // immutable policy of the latest desktop launch attempt
	loopbackOfficial atomic.Bool                    // provenance of the worker's actual executable pair
	dnsReady         atomic.Bool                    // readiness belongs to this worker generation
	w                *supervisor.Worker
	cancel           context.CancelFunc
	port             int // 0 for mini, whose port is fixed (cores.MiniRPC)
	// mini runs the network on EasyTier mini; global core switches skip it.
	mini bool
	// engine is the network's engine; EasyTier core switches skip Tailscale.
	engine profiles.Engine
	// running is the daemon's decision: whether the worker should run now.
	running bool
	// needsStop keeps a failed transition visible even when the desired state is off.
	needsStop bool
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
	if opts.Host != localapi.HostAndroid {
		fsutil.RaiseFileLimit(opts.Logf)
		supervisor.CleanupOrphans(opts.StateDir, opts.Logf)
		supervisor.HealBrokenWintun(opts.Privileged, false, opts.Logf)
	}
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
		settings:    localapi.Settings{NoBalance: true, AppBridge: new(true)},
		workers:     map[string]*workerEntry{}, sessions: map[string]*session{},
		changed: make(chan struct{}, 1), ctx: ctx, cancel: cancel,
		ports: map[int]string{}, lastUse: time.Now(), docMeta: map[string]docSummary{},
	}
	if _, err := fsutil.ReadJSON(d.settingsPath(), &d.settings); err != nil {
		opts.Logf("settings: %v", err)
	}
	if d.settings.AppBridge == nil {
		d.settings.SetAppBridge(true)
	}
	d.loadUpdates()

	ln := opts.Listener
	if ln == nil {
		ln, err = localapi.ListenWith(localapi.ListenOptions{
			Path:       opts.SocketPath,
			Mode:       socketMode(opts),
			Group:      opts.SocketGroup,
			Authorizer: opts.Authorizer,
		})
		if err != nil {
			return err
		}
	}
	d.loadExit()
	d.openDNS()
	d.initFusion()
	defer func() {
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		d.stopFusion()
	}()
	d.initAppBridge(ctx)
	defer d.stopAppBridge()
	if opts.OnAssistantSettings != nil {
		d.mu.Lock()
		abOn, uhOn := d.settings.AppBridgeEnabled(), d.settings.AndroidUserspaceHub
		d.mu.Unlock()
		opts.OnAssistantSettings(abOn, uhOn)
	}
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
	}
	if d.initSame() {
		d.wg.Add(1)
		go func() { defer d.wg.Done(); d.runSame(ctx) }()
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
	e := &workerEntry{mini: p.Mini, engine: p.EngineKind()}
	cfg := d.opts.Worker
	cfg.ID = id
	if !p.Mini && p.EngineKind() == profiles.EngineEasyTier {
		cfg.CoreBin, cfg.CLIBin = d.opts.CoreBin, d.opts.CLIBin
		if c, ok := d.selectedCore(); ok {
			cfg.CoreBin, cfg.CLIBin = c.Binaries()
			e.loopbackOfficial.Store(loopbackRelease(c))
		}
	} else {
		cfg.CoreBin, cfg.CLIBin = d.binariesFor(p)
	}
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
	var previous loopbackObservation
	cfg.OnPublished = func(c supervisor.Changes) {
		// The general bridge change mask omits listener-only and version-only updates.
		if e.loopback.Load() != nil && e.loopbackOfficial.Load() && previous.changed(e.w.Detail()) {
			c.Bridge = true
		}
		if c.DNS {
			d.dnsFeed(id)
		}
		if c.Routes {
			d.syncFusionBackend(id)
		}
		if c.Recognition {
			d.wakeSame()
		}
		if c.Bridge {
			d.notify()
		} else {
			d.notifySessions()
		}
	}
	if cfg.Project == nil {
		capture := (d.opts.Host == localapi.HostUser || d.opts.Host == localapi.HostHelper) &&
			e.engine == profiles.EngineEasyTier && !p.Mini && d.opts.EasyTierLib == nil &&
			cfg.Engine == nil && len(cfg.ExtraArgs) == 0
		cfg.Project = func(text string) (string, bool, error) {
			if capture {
				e.loopback.Store(nil)
			}
			out, changed, err := d.project(id, text)
			if capture && err == nil {
				if !changed {
					out = text
				}
				e.loopback.Store(newLoopbackPolicy(text, out))
			}
			return out, changed, err
		}
	}
	cfg.Privileged = d.opts.Privileged
	cfg.Fusion = d.isFusion() && d.opts.Host != localapi.HostAndroid
	if cfg.Fusion {
		cfg.FusionExitState = func() (bool, bool, string) { return d.fusionExitState(id) }
	}
	cfg.IsGlobalExit = func() bool { return d.exitChoice().Network == id }
	cfg.ExitAutoRoute = !p.ExitAutoRouteOff && !d.isFusion()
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
	e.w, e.cancel, e.port, e.ts = w, wcancel, port, supervisor.TailscaleClient(cfg.Engine)
	d.workers[id] = e
	d.mu.Unlock()
	d.wg.Add(1)
	go func() { defer d.wg.Done(); w.Run(wctx) }()
	d.applyWatch()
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
	goos := d.goos()
	if d.opts.Host == localapi.HostAndroid {
		goos = "android"
	}
	return man.BundledFor(goos) // the fallback binaries are the bundled core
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

// removeWorker stops the worker before committing removal of the profile.
// Notes: the caller holds lifecycle. Keep the worker reachable if either step fails.
func (d *Daemon) removeWorker(id string) error {
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e != nil {
		if err := d.disconnectWorker(e); err != nil {
			return err
		}
	}
	err := d.store.Delete(id)
	if err != nil {
		if _, lookup := d.store.Get(id); !errors.Is(lookup, profiles.ErrNotFound) {
			return err
		}
	}
	d.mu.Lock()
	delete(d.workers, id)
	if e != nil {
		delete(d.ports, e.port)
	}
	d.mu.Unlock()
	if e != nil {
		e.cancel()
	}
	return err
}

// disconnectWorker remembers unsuccessful stops so later permission checks can retry them.
func (d *Daemon) disconnectWorker(e *workerEntry) error {
	err := e.w.Disconnect(d.ctx)
	d.mu.Lock()
	e.sleeping, e.running, e.needsStop = false, false, err != nil
	d.mu.Unlock()
	return err
}

// allowsRunning reports whether the run mode lets networks run now.
func (d *Daemon) allowsRunningLocked() bool {
	if d.restarting {
		return false
	}
	if d.opts.Host == localapi.HostAndroid && d.opts.AndroidReady != nil {
		return d.opts.AndroidReady()
	}
	return len(d.sessions) > 0 || d.opts.Host == localapi.HostAndroid || (d.opts.Host == localapi.HostHelper && d.settings.Background)
}

// reconcile starts and stops workers so that exactly the networks the user
// wants, and the mode allows, are running.
// Returns: failed withdrawals, which must prevent a successful permission acknowledgement.
// Start errors belong to their individual networks and do not block healthy siblings.
func (d *Daemon) reconcile() error {
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
	return d.reconcileLocked()
}

// reconcileLocked applies intent while the caller owns the worker lifecycle.
func (d *Daemon) reconcileLocked() error {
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
		if want != e.running || (!want && (e.sleeping || e.needsStop)) {
			e.running = want
			changes = append(changes, change{p.ID, e, want})
		}
	}
	d.mu.Unlock()
	var stopErrors error
	var errMu sync.Mutex
	runChange := func(c change) {
		var err error
		if c.run {
			err = d.startWorker(c.id, c.e.w, false)
			d.mu.Lock()
			c.e.running, c.e.needsStop = err == nil, err != nil
			d.mu.Unlock()
		} else if err = d.disconnectWorker(c.e); err != nil {
			errMu.Lock()
			stopErrors = errors.Join(stopErrors, err)
			errMu.Unlock()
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
	d.wakeSame()
	return stopErrors
}

// Sleep puts network id into on-demand standby while preserving its desired
// run intent so outbound packets or matching DNS queries can wake it later.
func (d *Daemon) Sleep(ctx context.Context, id string) error {
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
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
	d.mu.Unlock()
	err := e.w.Sleep(ctx)
	if err == nil {
		d.mu.Lock()
		e.sleeping, e.running, e.needsStop = true, false, false
		d.mu.Unlock()
	}
	d.notify()
	d.dnsFeed(id)
	d.wakeSame()
	return err
}

// Wake resumes network id from on-demand standby if its desired run intent
// is still enabled.
func (d *Daemon) Wake(ctx context.Context, id string) error {
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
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
	err := d.startWorker(id, e.w, false)
	d.mu.Lock()
	e.running, e.needsStop = err == nil, err != nil
	d.mu.Unlock()
	d.notify()
	d.wakeSame()
	return err
}

// stopWorkers drains active engines without discarding their workers or stored intent.
// Notes: the caller holds lifecycle and reconciles any partial stop on failure.
func (d *Daemon) stopWorkers() error {
	d.mu.Lock()
	var ws []*workerEntry
	for _, e := range d.workers {
		if e.running || e.needsStop || e.sleeping {
			ws = append(ws, e)
		}
	}
	d.mu.Unlock()
	for _, e := range ws {
		if err := e.w.Drain(d.ctx); err != nil {
			return err
		}
		d.mu.Lock()
		e.running, e.needsStop, e.sleeping = false, false, false
		d.mu.Unlock()
	}
	return nil
}

// startWorker connects a network with its applied revision (or the saved
// document when it was never applied).
func (d *Daemon) startWorker(id string, w *supervisor.Worker, manual bool) error {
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
	// Re-validate the exact frozen revision right before launching a core in
	// the privileged helper so an older frozen file can never bypass safety rules.
	if d.opts.Host == localapi.HostHelper && p.EngineKind() != profiles.EngineTailscale {
		if frozenText, rerr := os.ReadFile(path); rerr == nil {
			if serr := checkHelperSafety(string(frozenText)); serr != nil {
				return &supervisor.ConfigError{Detail: serr.Error()}
			}
		}
	}
	if manual {
		return w.Connect(d.ctx, path, rev)
	}
	return w.Restore(d.ctx, path, rev)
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

// notify wakes session pushers and App Network Assistant watchers (coalesced).
func (d *Daemon) notify() {
	d.notifySessions()
	if d.appBridge != nil {
		d.appBridge.Notify()
	}
}

// notifySessions wakes local status subscribers without invalidating the bridge projection.
func (d *Daemon) notifySessions() {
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
