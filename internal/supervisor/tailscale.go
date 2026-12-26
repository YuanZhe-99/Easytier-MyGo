package supervisor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// prefsRecheck is how often the enforced preferences are read back.
const prefsRecheck = time.Minute

// TailscaleConfig describes one Tailscale network's engine.
type TailscaleConfig struct {
	ID string
	// Daemon and CLI are the installed core's tailscaled and tailscale
	// ("" when none is installed: the network cannot start).
	Daemon, CLI string
	// Socket is the instance's LocalAPI: a Unix socket path inside a 0700
	// directory, or a named pipe on Windows (tailscaled runs with
	// --windows-mode=dev, which makes it this account's alone).
	Socket string
	// Identity is the network's tailscaled.state and its backups.
	Identity tsstate.Identity
	// Helper reports a privileged daemon, the only one that may run the
	// TUN mode.
	Helper bool
	// Fusion runs this Tailscale instance in userspace behind EasyTier-MyGo's
	// Fusion network multiplexer, where ExitNodeID is served via tailscaled's
	// userspace proxy without touching OS routes.
	Fusion bool
	// FusionSOCKS5 is the loopback address tailscaled's --socks5-server listens
	// on in Desktop Fusion mode.
	FusionSOCKS5 netip.AddrPort
	// FusionExitState reports Desktop Privileged Fusion Mode's exit-route state
	// for this network (routed, ipv6Bypassed, errMsg).
	FusionExitState func() (routed, ipv6Bypassed bool, errMsg string)
	// IsGlobalExit reports whether this network is the computer's chosen global
	// exit node (nil defaults to true). When false, ExitNodeID configured
	// solely for custom DNS queries does not publish global exit status,
	// ExitDNS, or Android 0.0.0.0/0 VPN routes.
	IsGlobalExit func() bool
	// ExitNode is the computer's exit node when it belongs to this network
	// (a stable node ID; "": none); ExitAllowLAN keeps the local network
	// reachable while it is used.
	ExitNode     string
	ExitAllowLAN bool
	// Host runs the node inside this process (Android; nil: tailscaled runs
	// as a child process); Tun then carries its packets.
	Host TailscaleHost
	Tun  TunHost
	Logf func(string, ...any)
	Now  func() time.Time
}

// tailscale is the Tailscale engine: a tailscaled of the network's own,
// observed through its LocalAPI, with the document's preferences enforced
// and its identity protected (PLAN.md D2, D3).
type tailscale struct {
	id           string
	daemon       string
	cli          string
	client       *ts.Client
	socket       string
	ident        tsstate.Identity
	helper       bool
	fusion       bool
	fusionSOCKS5 netip.AddrPort
	fusionExit   func() (routed, ipv6Bypassed bool, errMsg string)
	isGlobalExit func() bool
	goos         string
	logf         func(string, ...any)
	now          func() time.Time

	// next is the revision Prepare read for Args; settings the running one.
	next, settings tsdoc.Settings
	flags          daemonFlags
	// prefsDue asks the next answered round to enforce the preferences;
	// prefsAt is when they were last confirmed.
	prefsDue bool
	prefsAt  time.Time
	// backedKey is the node key of the newest identity backup.
	backedKey string
	// upgradeBackup is the backup taken before the last core change, what
	// RollBack restores ("": none).
	upgradeBackup string
	// control is the control URL in tailscaled's preferences, as last read.
	control string
	// dnsCfg is the tailnet's DNS config, read every dnsRecheck while the
	// node runs (nil otherwise); dnsAt is when.
	dnsCfg *ts.DNSConfig
	dnsAt  time.Time
	// derpMap is the tailnet's DERP relay map, cached so Fusion exit routing
	// bypasses every active DERP server on the physical gateway.
	derpMap *ts.DERPMap
	derpAt  time.Time
	// underlayMu guards the latest underlay URIs and literal IPv4 endpoints
	// computed from Status + DERPMap for exit-route bypass planning.
	underlayMu    sync.Mutex
	underlayURIs  []string
	underlayAddrs []string
	// exitNode and exitLAN are the computer's exit node when it is this
	// network's (PLAN.md D7).
	exitNode string
	exitLAN  bool
	// host and tun run the node in this process (Android).
	host TailscaleHost
	tun  TunHost

	// watchMu guards the push-based WatchIPNBus goroutine that calls onNotify
	// (Worker.Refresh) immediately on Tailscale state/pref/health changes.
	watchMu     sync.Mutex
	onNotify    func()
	watchCancel context.CancelFunc
}

// dnsRecheck is how often a running node's DNS config is read again.
const dnsRecheck = 30 * time.Second

// derpRecheck is how often a running node's DERP map is read again.
const derpRecheck = 5 * time.Minute

// tsRound is one round's status, kept for Finish.
type tsRound struct{ st *ts.Status }

// NewTailscale builds the engine of a Tailscale network.
func NewTailscale(c TailscaleConfig) Engine {
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &tailscale{
		id: c.ID, daemon: c.Daemon, cli: c.CLI, socket: c.Socket,
		client: &ts.Client{Socket: c.Socket},
		ident:  c.Identity, helper: c.Helper, fusion: c.Fusion, fusionSOCKS5: c.FusionSOCKS5, fusionExit: c.FusionExitState, isGlobalExit: c.IsGlobalExit, goos: runtime.GOOS, logf: c.Logf, now: c.Now,
		exitNode: c.ExitNode, exitLAN: c.ExitAllowLAN,
		host: c.Host, tun: c.Tun,
	}
}

// TailscaleClient is the LocalAPI client of a Tailscale engine: the one
// its rounds use, which reaches a node inside this process (Android) as
// well as a tailscaled's socket.
// Returns: nil when e is not a Tailscale engine.
func TailscaleClient(e Engine) *ts.Client {
	if t, ok := e.(*tailscale); ok {
		return t.client
	}
	return nil
}

// SetExitNode makes a node of this network the computer's exit node ("":
// none here); the next answered round writes it.
func (e *tailscale) SetExitNode(node string, allowLAN bool) {
	e.exitNode, e.exitLAN = node, allowLAN
	e.prefsDue = true
}

// wantExit returns the exit node ID tailscaled should configure.
// Returns: the chosen exit node ID in Fusion mode, Android in-process mode,
// or non-macOS Independent TUN mode; "" otherwise.
// Notes: on macOS in Independent TUN mode, standalone tailscaled uses
// userspaceBSDRouter (/sbin/route without -ifscope), whose route teardown
// deletes en0's global default and LAN routes; macOS Tailscale exit nodes
// therefore require Fusion mode.
func (e *tailscale) wantExit() string {
	if e.fusion || e.host != nil {
		return e.exitNode
	}
	if e.settings.Mode != tsdoc.ModeTUN {
		// In Independent mode, a userspace Tailscale network with its own
		// SOCKS5 proxy can carry DNS-only exit queries without touching OS
		// routes.
		if e.settings.SOCKS5.IsValid() && e.isGlobalExit != nil && !e.isGlobalExit() {
			return e.exitNode
		}
		return ""
	}
	if e.goos == "darwin" {
		return ""
	}
	return e.exitNode
}

func (e *tailscale) globalExitActive() bool {
	return e.isGlobalExit == nil || e.isGlobalExit()
}

// Kind names the engine.
func (e *tailscale) Kind() string { return string(profiles.EngineTailscale) }

// Binary is tailscaled.
func (e *tailscale) Binary() string { return e.daemon }

// usesBinaries checks the current pair without reading or backing up a live identity.
func (e *tailscale) usesBinaries(core, cli string) bool { return core == e.daemon && cli == e.cli }

// SetBinaries switches to another installed Tailscale version.
// Side effects: backs the identity up first (a newer tailscaled may
// rewrite the state in a form an older one cannot read).
func (e *tailscale) SetBinaries(core, cli string) error {
	if e.usesBinaries(core, cli) {
		return nil
	}
	name, err := e.ident.BackupForUpgrade(e.now())
	if err != nil {
		return fmt.Errorf("back up identity before core change: %w", err)
	}
	e.upgradeBackup = name
	e.daemon, e.cli = core, cli
	return nil
}

// RollBack goes back to an earlier Tailscale version after a failed
// upgrade: the binaries, and the identity as backed up before the change
// (PLAN.md D6).
// Side effects: replaces the state file with that backup (the replaced one
// is kept); takes no new backup.
// Notes: the worker calls it with tailscaled stopped, which writes its
// state on exit.
func (e *tailscale) RollBack(core, cli string) error {
	if e.usesBinaries(core, cli) {
		return nil
	}
	name := e.upgradeBackup
	if name == "" {
		e.daemon, e.cli = core, cli
		return nil
	}
	if err := e.ident.Restore(name, e.now()); err != nil {
		return fmt.Errorf("restore identity backup %s: %w", name, err)
	}
	e.daemon, e.cli = core, cli
	e.upgradeBackup = ""
	e.logf("network %s: Tailscale identity restored from backup %s after a failed upgrade", e.id, name)
	return nil
}

// errNoTailscale refuses a start while no Tailscale core is installed.
var errNoTailscale = errors.New("no Tailscale core is installed; install one in Settings → Cores")

// Preflight checks a revision: the document, the TUN mode's privilege,
// an installed tailscaled, and the proxies it can offer.
func (e *tailscale) Preflight(ctx context.Context, path string) error {
	s, err := readTSDoc(path)
	if err != nil {
		return err
	}
	return e.check(ctx, s)
}

// TailscalePreflight checks a Tailscale revision file without an engine
// (the daemon's apply): the document alone.
func TailscalePreflight(path string) error {
	_, err := readTSDoc(path)
	return err
}

func readTSDoc(path string) (tsdoc.Settings, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return tsdoc.Settings{}, err
	}
	s, err := tsdoc.Parse(string(text))
	if err != nil {
		return tsdoc.Settings{}, &ConfigError{Detail: ScrubDetail(err.Error())}
	}
	return s, nil
}

func (e *tailscale) check(ctx context.Context, s tsdoc.Settings) error {
	if e.host != nil {
		// Android: the node runs in this process, under the app's VPN.
		return nil
	}
	if s.Mode == tsdoc.ModeTUN && !e.helper && !e.fusion {
		return &ConfigError{Detail: `mode "tun" needs the privileged helper; use "userspace"`}
	}
	if e.daemon == "" {
		return errNoTailscale
	}
	if _, err := os.Stat(e.daemon); err != nil {
		return errNoTailscale
	}
	f, err := probeFlags(ctx, e.daemon)
	if err != nil {
		return fmt.Errorf("tailscaled: %w", err)
	}
	if (s.SOCKS5.IsValid() || (e.fusion && e.fusionSOCKS5.IsValid())) && !f.socks5 || s.HTTPProxy.IsValid() && !f.httpProxy {
		return &ConfigError{Detail: "this tailscaled was built without the proxies"}
	}
	e.flags = f
	return nil
}

// errStillRunning refuses a start while an earlier tailscaled of this
// network still answers (left behind by a daemon that crashed): two
// processes would run one identity.
var errStillRunning = errors.New("an earlier tailscaled of this network is still running; end it (or restart the computer) before connecting")

// Prepare reads the revision, refuses to run the identity twice, and
// checks the identity (restoring a missing or damaged file from its
// newest good backup; tsstate.Check).
func (e *tailscale) Prepare(path string) error {
	s, err := readTSDoc(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := e.check(ctx, s); err != nil {
		return err
	}
	probe, pcancel := context.WithTimeout(ctx, time.Second)
	err = errors.New("in process")
	if e.host == nil {
		_, err = e.client.Status(probe, false)
	}
	pcancel()
	if err == nil {
		return errStillRunning
	}
	restored, err := e.ident.Check(e.now())
	if err != nil {
		return err
	}
	if restored != "" {
		e.logf("network %s: Tailscale identity restored from backup %s", e.id, restored)
	}
	if owner, ok := identityOwner(); ok {
		if changed, err := e.ident.Adopt(owner, e.now()); err != nil {
			return err
		} else if changed {
			e.logf("network %s: Tailscale identity adopted for this account", e.id)
		}
	}
	e.next = s
	return nil
}

// identityOwner is the Windows account tailscaled sees this daemon as: its
// SID, or "" for LocalSystem (the privileged helper).
// Returns: ok false off Windows, where tailscaled keeps no per-account
// profiles, and when the account cannot be read (nothing is changed).
func identityOwner() (string, bool) {
	if runtime.GOOS != "windows" {
		return "", false
	}
	sid := localapi.CurrentSID()
	switch sid {
	case "":
		return "", false
	case "S-1-5-18":
		return "", true
	}
	return sid, true
}

// Args are tailscaled's arguments: the network's own state, socket, port
// and mode; the state is never encrypted with or bound to the TPM, so a
// TPM reset or a restore cannot invalidate the identity (PLAN.md D3).
func (e *tailscale) Args(string) []string {
	s := e.next
	args := []string{
		"--state=" + e.ident.StateFile(),
		"--statedir=" + e.ident.DataDir(),
		"--socket=" + e.socket,
		"--port=" + strconv.Itoa(int(s.Port)),
	}
	if !e.fusion && s.Mode == tsdoc.ModeTUN {
		args = append(args, "--tun="+tunName())
	} else {
		args = append(args, "--tun=userspace-networking")
	}
	if e.fusion && e.fusionSOCKS5.IsValid() {
		args = append(args, "--socks5-server="+e.fusionSOCKS5.String())
	} else if s.SOCKS5.IsValid() {
		args = append(args, "--socks5-server="+s.SOCKS5.String())
	}
	if !e.fusion && s.HTTPProxy.IsValid() {
		args = append(args, "--outbound-http-proxy-listen="+s.HTTPProxy.String())
	}
	if e.flags.encrypt {
		args = append(args, "--encrypt-state=false")
	}
	if e.flags.attest {
		args = append(args, "--hardware-attestation=false")
	}
	if runtime.GOOS == "windows" {
		args = append(args, "--windows-mode=dev")
	}
	return args
}

// tunName is the TUN device of the one TUN instance per computer; it
// differs from Tailscale's own ("tailscale0", "Tailscale").
func tunName() string {
	switch runtime.GOOS {
	case "windows":
		return "MyGo Tailscale"
	case "darwin":
		return "utun"
	default:
		return "tsmygo0"
	}
}

// env keeps tailscaled's own log buffers in the identity's data directory.
func (e *tailscale) env() []string { return []string{"TS_LOGS_DIR=" + e.ident.DataDir()} }

// SetNotify registers a non-blocking wake callback (Worker.Refresh) invoked
// whenever Tailscale's WatchIPNBus pushes a state, prefs, login, or health change.
func (e *tailscale) SetNotify(fn func()) {
	e.watchMu.Lock()
	e.onNotify = fn
	e.watchMu.Unlock()
}

// startWatch begins a background WatchIPNBus subscription to push Tailscale
// state changes immediately without waiting for the polling interval.
func (e *tailscale) startWatch() {
	e.watchMu.Lock()
	if e.watchCancel != nil {
		e.watchCancel()
		e.watchCancel = nil
	}
	fn := e.onNotify
	if fn == nil || e.client == nil {
		e.watchMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.watchCancel = cancel
	e.watchMu.Unlock()

	go e.watchIPNLoop(ctx, fn)
}

func (e *tailscale) stopWatch() {
	e.watchMu.Lock()
	cancel := e.watchCancel
	e.watchCancel = nil
	e.watchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// watchIPNLoop reconnects the bus after transport failures.
func (e *tailscale) watchIPNLoop(ctx context.Context, notify func()) {
	runIPNWatch(ctx, func(push func()) error {
		w, err := e.client.WatchIPNBus(ctx, ts.WatchInitialState)
		if err != nil {
			return err
		}
		defer w.Close()
		for ctx.Err() == nil {
			n, err := w.Next()
			if err != nil {
				return err
			}
			if n == nil {
				continue
			}
			if n.State != nil || n.Prefs != nil || n.Health != nil || (n.BrowseToURL != nil && *n.BrowseToURL != "") {
				push()
			}
		}
		return ctx.Err()
	}, notify)
}

// runIPNWatch backs off across dial and read failures. The timer flushes a
// pending change even while the reader is blocked waiting for the next event.
func runIPNWatch(ctx context.Context, stream func(func()) error, notify func()) {
	var mu sync.Mutex
	var timer *time.Timer
	var last time.Time
	flush := func() {
		mu.Lock()
		defer mu.Unlock()
		if timer != nil && ctx.Err() == nil {
			timer = nil
			last = time.Now()
			notify()
		}
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		if timer != nil {
			timer.Stop()
			timer = nil
		}
	}()
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		var connected time.Time
		err := stream(func() {
			mu.Lock()
			defer mu.Unlock()
			if connected.IsZero() {
				connected = time.Now()
			}
			if timer != nil || ctx.Err() != nil {
				return
			}
			if wait := 250*time.Millisecond - time.Since(last); wait > 0 {
				timer = time.AfterFunc(wait, flush)
				return
			}
			last = time.Now()
			notify()
		})
		if ctx.Err() != nil || ts.KindOf(err) == ts.ErrRejected {
			return
		}
		if !connected.IsZero() && time.Since(connected) >= 30*time.Second {
			backoff = 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 15*time.Second)
	}
}

// Started records the running revision; the next answered round enforces
// its preferences and starts push-based WatchIPNBus observation.
func (e *tailscale) Started(string) {
	e.settings = e.next
	e.prefsDue, e.prefsAt = true, time.Time{}
	e.dnsCfg, e.dnsAt = nil, time.Time{}
	e.derpMap, e.derpAt = nil, time.Time{}
	e.clearUnderlay()
	e.startWatch()
}

// Stopped forgets the revision and withdraws any TUN attachment.
// tailscaled removes its own routes when it exits; the identity stays.
func (e *tailscale) Stopped() {
	e.stopWatch()
	e.settings, e.prefsDue = tsdoc.Settings{}, false
	e.derpMap, e.derpAt = nil, time.Time{}
	e.clearUnderlay()
	if e.host != nil && e.tun != nil {
		e.tun.Detach(e.id)
	}
}

// Ready flushes any queued standby packets for this node's TUN attachment.
func (e *tailscale) Ready() bool {
	if e.host != nil {
		if st, ok := e.tun.(StandbyTunHost); ok {
			st.Ready(e.id)
		}
	}
	return true
}

// Withdraw has no system effects to remove (the exit node and DNS come in
// later milestones).
func (e *tailscale) Withdraw() {}

// Observe reads the instance's status once, enforces the preferences when
// due and backs the identity up when its node key is new.
func (e *tailscale) Observe(ctx context.Context, starting bool) Round {
	return e.observe(ctx, starting, true)
}

// observe maintains preferences and topology independently of chart demand.
func (e *tailscale) observe(ctx context.Context, starting, traffic bool) Round {
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning},
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := e.client.Status(qctx, true)
	if err != nil {
		observeTSError(&r.Core, &r.Instance, err, starting)
		return r
	}
	r.Core.Level = health.LevelHealthy
	e.enforce(qctx, st, &r.Core)
	e.backupIfNew(st)
	e.readDNS(qctx, st)
	e.readDERPMap(qctx, st)
	e.updateUnderlay(st)
	observeTSInstance(&r.Instance, st, e.now())
	if e.host != nil && e.tun != nil {
		addrs, routes := tsRangesFor(st, e.settings.AcceptRoutes, e.globalExitActive())
		if pt, ok := e.tun.(PeerRangesTunHost); ok {
			pt.SetRangesWithPeers(e.id, addrs, routes, tsPeers(st))
		} else {
			e.tun.SetRanges(e.id, addrs, routes)
		}
	}
	r.Answered, r.Counted = true, traffic
	r.data = tsRound{st: st}
	if !traffic {
		return r
	}
	for key, p := range st.Peer {
		if p == nil {
			continue
		}
		r.Conns = append(r.Conns, telemetry.ConnSample{ConnID: key, PeerID: uint32(p.NodeID),
			RxBytes: uint64(max(p.RxBytes, 0)), TxBytes: uint64(max(p.TxBytes, 0))})
	}
	return r
}

// observeTSError maps a failed status request. Inside the startup window
// a missing or refusing socket means "starting"; afterwards it is a local
// fault, and a timeout is an unresponsive tailscaled. Anything else blames
// the collector and restarts nothing.
func observeTSError(core, inst *health.Observation, err error, starting bool) {
	kind := ts.KindOf(err)
	switch {
	case starting && (kind == ts.ErrUnavailable || kind == ts.ErrUnreachable || kind == ts.ErrTimeout):
		core.Lifecycle, core.Level, core.Cause, core.Reason = health.LifecycleStarting, health.LevelDegraded, health.CauseAwaiting, "starting"
		inst.Level, inst.Reason = health.LevelUnknown, "core-starting"
		return
	case kind == ts.ErrTimeout:
		core.Level, core.Cause, core.Reason = health.LevelFailed, health.CauseUnresponsive, "localapi-timeout"
	case kind == ts.ErrUnavailable || kind == ts.ErrUnreachable:
		core.Level, core.Cause, core.Reason = health.LevelFailed, health.CauseLocalFault, "localapi-unreachable"
	default:
		core.Level, core.Cause, core.Reason = health.LevelUnknown, health.CauseCollector, "collector-"+kind.String()
	}
	core.Detail = ScrubDetail(ts.Redact(err.Error()))
	inst.Level, inst.Reason = health.LevelUnknown, "core-not-answering"
}

// observeTSInstance maps the backend state: connected with an online peer
// is healthy; signing in, waiting for approval, an expired key and no
// online peer are waits (never a restart).
func observeTSInstance(inst *health.Observation, st *ts.Status, now time.Time) {
	wait := func(reason string) {
		inst.Level, inst.Cause, inst.Reason = health.LevelDegraded, health.CauseAwaiting, reason
	}
	switch st.BackendState {
	case ts.StateRunning:
		switch {
		case st.Self != nil && (st.Self.Expired || st.Self.KeyExpiry != nil && st.Self.KeyExpiry.Before(now)):
			wait("key-expired")
		case onlinePeers(st) == 0:
			wait("no-peers")
		default:
			inst.Level = health.LevelHealthy
		}
	case ts.StateNeedsLogin:
		wait("needs-login")
	case ts.StateNeedsMachineAuth:
		wait("needs-approval")
	case ts.StateInUseOtherUser:
		inst.Level, inst.Cause, inst.Reason = health.LevelDegraded, health.CauseExternal, "in-use-other-user"
	case ts.StateStopped:
		wait("stopped")
	default:
		wait("connecting")
	}
}

// enforce makes the instance's preferences match the running document
// (tsdoc.Prefs) at the first answer after a start, every prefsRecheck, and
// whenever someone stopped the backend behind the daemon's back.
// Side effects: PATCH prefs; a refused change marks the core failed (a
// local fault, so a new revision is rolled back).
func (e *tailscale) enforce(ctx context.Context, st *ts.Status, core *health.Observation) {
	now := e.now()
	stopped := st.BackendState == ts.StateStopped
	if !e.prefsDue && !stopped && now.Sub(e.prefsAt) < prefsRecheck {
		return
	}
	have, err := e.client.Prefs(ctx)
	if err != nil {
		e.logf("network %s: read preferences: %v", e.id, err)
		return
	}
	e.control = have.ControlURL
	eff := e.settings
	if e.fusion {
		// Desktop Fusion runs tailscaled in userspace; CorpDNS=true keeps
		// LocalAPI dns-query active without modifying OS DNS.
		eff.Mode = tsdoc.ModeUserspace
	}
	want := tsdoc.Prefs(eff)
	if stopped && !have.LoggedOut {
		want.WantRunning, want.WantRunningSet = true, true
	}
	// The control server changes only while the node is signed out; a
	// signed-in node keeps its server until the next sign-in.
	if signedOut(st.BackendState) && !tsdoc.SameControl(have.ControlURL, e.settings.ControlURL) {
		want.ControlURL, want.ControlURLSet = e.settings.ControlURL, true
	}
	exit := e.wantExit()
	lan := exit != "" && e.exitLAN
	exitDrift := have.ExitNodeID != exit || have.ExitNodeIP.IsValid() || have.ExitNodeAllowLANAccess != lan
	if exitDrift {
		want.ExitNodeID, want.ExitNodeIDSet = exit, true
		want.ExitNodeIP, want.ExitNodeIPSet = netip.Addr{}, true
		want.ExitNodeAllowLANAccess, want.ExitNodeAllowLANAccessSet = lan, true
	}
	if !tsdoc.Holds(*have, want) || want.WantRunningSet || want.ControlURLSet || exitDrift {
		if _, err := e.client.EditPrefs(ctx, &want); err != nil {
			if ts.KindOf(err) == ts.ErrRejected {
				core.Level, core.Cause, core.Reason = health.LevelFailed, health.CauseLocalFault, "prefs-rejected"
				core.Detail = ScrubDetail(ts.Redact(err.Error()))
				e.prefsDue = true
				return
			}
			e.logf("network %s: set preferences: %v", e.id, err)
			return
		}
		if want.ControlURLSet {
			e.control = want.ControlURL
		}
	}
	e.prefsDue, e.prefsAt = false, now
}

// readDNS keeps the tailnet's DNS config while the node runs: read when it
// starts running and every dnsRecheck; gone at once otherwise, so names of
// a node that signed out or expired never stay.
func (e *tailscale) readDNS(ctx context.Context, st *ts.Status) {
	if st.BackendState != ts.StateRunning || st.Self == nil || st.Self.Expired {
		e.dnsCfg, e.dnsAt = nil, time.Time{}
		return
	}
	now := e.now()
	if e.dnsCfg != nil && now.Sub(e.dnsAt) < dnsRecheck {
		return
	}
	cfg, err := e.client.DNSConfig(ctx)
	if err != nil {
		if ts.KindOf(err) != ts.ErrNoNetmap {
			e.logf("network %s: read DNS config: %v", e.id, err)
		}
		return
	}
	e.dnsCfg, e.dnsAt = cfg, now
}

// readDERPMap caches tailscaled's DERP relay map while running so Desktop
// Fusion exit routing can bypass every active DERP server on the physical
// gateway (tailscaled --tun=userspace-networking disables netns).
func (e *tailscale) readDERPMap(ctx context.Context, st *ts.Status) {
	if st.BackendState != ts.StateRunning || st.Self == nil || st.Self.Expired {
		e.derpMap, e.derpAt = nil, time.Time{}
		return
	}
	now := e.now()
	missingCode := false
	if e.derpMap != nil {
		have := map[string]bool{}
		for _, reg := range e.derpMap.Regions {
			if reg != nil && reg.RegionCode != "" {
				have[strings.ToLower(reg.RegionCode)] = true
			}
		}
		if code := strings.ToLower(st.Self.Relay); code != "" && !have[code] {
			missingCode = true
		}
		for _, p := range st.Peer {
			if p != nil && p.Online {
				if code := strings.ToLower(p.Relay); code != "" && !have[code] {
					missingCode = true
					break
				}
			}
		}
	}
	if e.derpMap != nil && !missingCode && now.Sub(e.derpAt) < derpRecheck {
		return
	}
	dm, err := e.client.DERPMap(ctx)
	if err != nil {
		// Silently ignore unsupported/404 in minimal test stubs.
		if k := ts.KindOf(err); k != ts.ErrNoNetmap && k != ts.ErrNotFound && k != ts.ErrRejected {
			e.logf("network %s: read DERP map: %v", e.id, err)
		}
		return
	}
	e.derpMap, e.derpAt = dm, now
}

// Underlay returns the latest control-plane URIs, active DERP server IPv4s,
// peer relays, and direct peer endpoints so Fusion exit routing keeps all of
// tailscaled's encrypted transport off the Fusion TUN.
func (e *tailscale) Underlay() (uris, addrs []string) {
	e.underlayMu.Lock()
	defer e.underlayMu.Unlock()
	return slices.Clone(e.underlayURIs), slices.Clone(e.underlayAddrs)
}

func (e *tailscale) clearUnderlay() {
	e.underlayMu.Lock()
	e.underlayURIs, e.underlayAddrs = nil, nil
	e.underlayMu.Unlock()
}

func (e *tailscale) updateUnderlay(st *ts.Status) {
	if st == nil || st.BackendState != ts.StateRunning {
		e.clearUnderlay()
		return
	}
	var uris, addrs []string
	if host := tsdoc.ControlHost(e.control); host != "" {
		uris = append(uris, "https://"+host)
	} else {
		uris = append(uris, "https://controlplane.tailscale.com")
	}
	uris = append(uris, "https://log.tailscale.io")

	activeCodes := map[string]bool{}
	if st.Self != nil && st.Self.Relay != "" {
		activeCodes[strings.ToLower(st.Self.Relay)] = true
	}
	exitID := e.wantExit()
	for _, p := range st.Peer {
		if p == nil || !p.Online {
			continue
		}
		if p.Relay != "" {
			activeCodes[strings.ToLower(p.Relay)] = true
		}
		if p.CurAddr != "" {
			addrs = append(addrs, p.CurAddr)
		}
		if ip := peerRelayIP(p.PeerRelay); ip != "" {
			addrs = append(addrs, ip)
		}
		if (exitID != "" && p.ID == exitID) || p.Active {
			for _, a := range p.Addrs {
				if isPublicEndpointIPv4(a) {
					addrs = append(addrs, a)
				}
			}
		}
	}

	if e.derpMap != nil && len(e.derpMap.Regions) > 0 {
		addRegion := func(reg *ts.DERPRegion) {
			if reg == nil {
				return
			}
			for _, n := range reg.Nodes {
				if n == nil {
					continue
				}
				if ip, err := netip.ParseAddr(strings.TrimSpace(n.IPv4)); err == nil && ip.Is4() {
					addrs = append(addrs, ip.String())
				} else if n.HostName != "" {
					uris = append(uris, "https://"+n.HostName)
				}
			}
		}
		if len(e.derpMap.Regions) <= 8 {
			for _, reg := range e.derpMap.Regions {
				addRegion(reg)
			}
		} else {
			matched := false
			for _, reg := range e.derpMap.Regions {
				if reg != nil && activeCodes[strings.ToLower(reg.RegionCode)] {
					addRegion(reg)
					matched = true
				}
			}
			if !matched {
				ids := slices.Sorted(maps.Keys(e.derpMap.Regions))
				added := 0
				for _, rid := range ids {
					reg := e.derpMap.Regions[rid]
					if reg == nil || reg.Avoid || reg.NoMeasureNoHome {
						continue
					}
					addRegion(reg)
					added++
					if added >= 3 {
						break
					}
				}
			}
		}
	}

	slices.Sort(uris)
	uris = slices.Compact(uris)
	slices.Sort(addrs)
	addrs = slices.Compact(addrs)
	e.underlayMu.Lock()
	e.underlayURIs, e.underlayAddrs = uris, addrs
	e.underlayMu.Unlock()
}

// isPublicEndpointIPv4 reports whether raw ("ip:port" or "ip") carries a
// globally routable public IPv4 address. Unverified Tailscale candidate Addrs
// include remote peers' LAN, Docker, and other-mesh virtual IPs (e.g. EasyTier
// 192.168.x.y); excluding private/CGNAT addresses prevents physical /32
// bypasses from hijacking other virtual networks.
func isPublicEndpointIPv4(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	var ip netip.Addr
	if ap, err := netip.ParseAddrPort(raw); err == nil {
		ip = ap.Addr().Unmap()
	} else if a, err := netip.ParseAddr(raw); err == nil {
		ip = a.Unmap()
	} else {
		return false
	}
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if cgnatPrefix.Contains(ip) {
		return false
	}
	return true
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// peerRelayIP extracts the IP address from Tailscale's PeerRelay string
// ("203.0.113.5:40000:123" or "[2001:db8::1]:40000:123").
func peerRelayIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "[") {
		if end := strings.IndexByte(raw, ']'); end > 1 {
			if ip, err := netip.ParseAddr(raw[1:end]); err == nil {
				return ip.Unmap().String()
			}
		}
		return ""
	}
	host, _, _ := strings.Cut(raw, ":")
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return ""
}

// tailnetDNS is the detail's view of the DNS config (nil while there is
// none). Resolvers meant only for use with an exit node wait for the exit
// node page (PLAN.md M2.7).
func tailnetDNS(st *ts.Status, cfg *ts.DNSConfig) *localapi.TailnetDNS {
	if cfg == nil {
		return nil
	}
	d := &localapi.TailnetDNS{Domains: trimDots(cfg.Domains)}
	if st.CurrentTailnet != nil && st.CurrentTailnet.MagicDNSEnabled {
		d.Suffix = strings.TrimSuffix(st.CurrentTailnet.MagicDNSSuffix, ".")
	}
	servers := func(rs []*ts.Resolver) []string {
		var out []string
		for _, r := range rs {
			if r != nil && r.Addr != "" && !r.UseWithExitNode {
				out = append(out, r.Addr)
			}
		}
		return out
	}
	for _, s := range slices.Sorted(maps.Keys(cfg.Routes)) {
		d.Routes = append(d.Routes, localapi.TailnetRoute{Suffix: strings.TrimSuffix(s, "."), Servers: servers(cfg.Routes[s])})
	}
	d.Resolvers = servers(cfg.Resolvers)
	for _, r := range cfg.ExtraRecords {
		d.ExtraRecords = append(d.ExtraRecords, localapi.TailnetRecord{Name: strings.TrimSuffix(r.Name, "."), Type: r.Type, Value: r.Value})
	}
	return d
}

func trimDots(in []string) []string {
	var out []string
	for _, s := range in {
		out = append(out, strings.TrimSuffix(s, "."))
	}
	return out
}

// signedOut reports a backend with no signed-in node.
func signedOut(s ts.BackendState) bool {
	return s == ts.StateNeedsLogin || s == ts.StateNoState || s == ""
}

// account is the network's account from a status (no sign-in URL).
func (e *tailscale) account(st *ts.Status) *localapi.TailscaleAccount {
	a := &localapi.TailscaleAccount{State: string(st.BackendState), ControlHost: tsdoc.ControlHost(e.control)}
	a.ControlChanged = !signedOut(st.BackendState) && !tsdoc.SameControl(e.control, e.settings.ControlURL)
	if st.CurrentTailnet != nil {
		a.Tailnet = st.CurrentTailnet.Name
	}
	if self := st.Self; self != nil && !signedOut(st.BackendState) {
		if u, ok := st.User[self.UserID]; ok {
			a.LoginName, a.DisplayName = u.LoginName, u.DisplayName
		}
		a.NodeName = strings.TrimSuffix(self.DNSName, ".")
		a.CertDomain = certDomain(a.NodeName, st.CertDomains)
		a.KeyExpiry = self.KeyExpiry
		a.Expired = self.Expired || self.KeyExpiry != nil && self.KeyExpiry.Before(e.now())
	}
	return a
}

// backupIfNew backs the identity up the first time a node key is seen
// running: after signing in and after every key change.
func (e *tailscale) backupIfNew(st *ts.Status) {
	if st.BackendState != ts.StateRunning || st.Self == nil || st.Self.PublicKey == "" || st.Self.PublicKey == e.backedKey {
		return
	}
	why := "key-changed"
	if e.backedKey == "" {
		why = "signed-in"
	}
	name, err := e.ident.Backup(why, e.now())
	if err != nil {
		e.logf("network %s: identity backup: %v", e.id, err)
		return
	}
	e.backedKey = st.Self.PublicKey
	if name != "" {
		e.logf("network %s: Tailscale identity backed up (%s)", e.id, why)
	}
}

// Finish fills the facts and the peer list of an answered round.
func (e *tailscale) Finish(r *Round, run, _ bool) {
	d, _ := r.data.(tsRound)
	if !run || d.st == nil {
		return
	}
	st := d.st
	r.Facts = Facts{CoreVersion: st.Version, PeerCount: onlinePeers(st), Tailscale: e.account(st)}
	if st.Self != nil {
		r.Facts.Hostname = st.Self.HostName
	}
	if v4 := firstAddr(st.TailscaleIPs, true); v4.IsValid() {
		r.Facts.VirtualIPv4 = netip.PrefixFrom(v4, 32).String()
	}
	exit, exitDNS := e.exitStatus(st)
	r.Facts.Exit = exit
	r.Detail = tsDetail(st)
	r.Detail.Tailnet = tailnetDNS(st, e.dnsCfg)
	if r.Detail.Tailnet != nil {
		r.Detail.Tailnet.ExitDNS = exitDNS
	}
	for i := range r.Detail.Peers {
		if id := r.Detail.Peers[i].NodeID; id != "" && id == e.wantExit() && exit != nil && exit.State == localapi.ExitNodeActive {
			r.Detail.Peers[i].ExitNode = true
		}
	}
}

// tailnetIP are Tailscale's address ranges (an exit node's DNS proxy must
// be inside them: it is reached through the tailnet).
var tailnetIP = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// exitStatus reports the exit node this network uses, or offers as one.
// Returns: the status (nil when neither) and, while the exit node carries
// the computer's traffic, its DNS proxy URLs.
func (e *tailscale) exitStatus(st *ts.Status) (*localapi.ExitNodeStatus, []string) {
	exit := e.wantExit()
	if !e.globalExitActive() {
		exit = ""
	}
	if exit == "" && !e.settings.AdvertiseExitNode {
		return nil, nil
	}
	s := &localapi.ExitNodeStatus{ActingAsExit: e.settings.AdvertiseExitNode, AutoRoute: true}
	if exit == "" {
		return s, nil
	}
	s.State = localapi.ExitNodePeerOffline
	for _, p := range st.Peer {
		if p == nil || p.ID != exit {
			continue
		}
		name := localapi.TailnetName(p.HostName, p.DNSName)
		s.Configured = []string{name}
		s.ActiveHostname = name
		if a := firstAddr(p.TailscaleIPs, true); a.IsValid() {
			s.ActiveIP = a.String()
		}
		if !p.Online || st.ExitNodeStatus == nil || !st.ExitNodeStatus.Online {
			return s, nil
		}
		var dns []string
		for _, u := range p.PeerAPIURL {
			pu, err := url.Parse(u)
			if err != nil || pu.Scheme != "http" {
				continue
			}
			if a, err := netip.ParseAddr(pu.Hostname()); err == nil && slices.ContainsFunc(tailnetIP, func(p netip.Prefix) bool { return p.Contains(a) }) {
				dns = append(dns, strings.TrimRight(u, "/")+"/dns-query")
			}
		}
		if e.fusion {
			if !e.helper {
				// Desktop No-Privileges Fusion Mode routes exit traffic through
				// the Fusion SOCKS5/HTTP proxy rather than OS split routes.
				s.State, s.SystemRouted = localapi.ExitNodeActive, false
				return s, dns
			}
			if e.fusionExit != nil {
				routed, ipv6Bypassed, errMsg := e.fusionExit()
				s.SystemRouted = routed
				s.IPv6Bypassed = ipv6Bypassed
				s.Error = ScrubDetail(errMsg)
				switch {
				case routed:
					s.State = localapi.ExitNodeActive
				case errMsg != "":
					s.State = localapi.ExitNodeRouteFailed
				default:
					s.State = localapi.ExitNodeNoRoute
				}
				return s, dns
			}
		}
		s.State, s.SystemRouted = localapi.ExitNodeActive, true
		return s, dns
	}
	return s, nil
}

// onlinePeers counts the other nodes connected to the control server.
func onlinePeers(st *ts.Status) int {
	n := 0
	for _, p := range st.Peer {
		if p != nil && p.Online {
			n++
		}
	}
	return n
}

func firstAddr(addrs []netip.Addr, v4 bool) netip.Addr {
	for _, a := range addrs {
		if a.Is4() == v4 {
			return a
		}
	}
	return netip.Addr{}
}

// tsDetail is the peer list (this node first, then by name). Tailscale
// reports no latency, loss, cost or NAT type here, so none is shown.
func tsDetail(st *ts.Status) localapi.NetworkDetail {
	var d localapi.NetworkDetail
	if st.Self != nil {
		self := tsPeer(st.Self)
		self.Local, self.Offline = true, false
		self.Version = st.Version
		d.ProxyCIDRs = self.Subnets
		d.Peers = append(d.Peers, self)
	}
	var peers []localapi.PeerInfo
	for _, p := range st.Peer {
		if p != nil {
			peers = append(peers, tsPeer(p))
		}
	}
	slices.SortFunc(peers, func(a, b localapi.PeerInfo) int { return strings.Compare(a.Hostname, b.Hostname) })
	d.Peers = append(d.Peers, peers...)
	return d
}

func tsPeer(p *ts.PeerStatus) localapi.PeerInfo {
	pi := localapi.PeerInfo{
		Hostname:   p.HostName,
		Offline:    !p.Online,
		OS:         p.OS,
		NodeName:   strings.TrimSuffix(p.DNSName, "."),
		NodeID:     p.ID,
		ExitOption: p.ExitNodeOption,
		ExitNode:   p.ExitNode,
		RxBytes:    uint64(max(p.RxBytes, 0)),
		TxBytes:    uint64(max(p.TxBytes, 0)),
	}
	if pi.Hostname == "" {
		pi.Hostname, _, _ = strings.Cut(p.DNSName, ".")
	}
	if a := firstAddr(p.TailscaleIPs, true); a.IsValid() {
		pi.IPv4 = a.String()
	}
	if a := firstAddr(p.TailscaleIPs, false); a.IsValid() {
		pi.IPv6 = a.String()
	}
	for _, r := range p.PrimaryRoutes {
		if r.Bits() > 0 {
			pi.Subnets = append(pi.Subnets, r.String())
		}
	}
	switch {
	case p.CurAddr != "":
		pi.Direct, pi.Tunnel = true, "direct"
		pi.Conns = []localapi.ConnInfo{{Tunnel: "direct", Remote: p.CurAddr, RxBytes: pi.RxBytes, TxBytes: pi.TxBytes}}
	case p.PeerRelay != "":
		pi.Tunnel = "peer-relay"
	case p.Relay != "":
		pi.Tunnel = "derp-" + p.Relay
	}
	return pi
}

// logFilter keeps tailscaled's output but removes sign-in URLs and
// anything shaped like a key.
func (e *tailscale) logFilter() logFilter {
	return func(line []byte, _ *bool) []byte {
		out := signInURL.ReplaceAll(line, []byte("[sign-in URL]"))
		return []byte(ts.Redact(string(out)))
	}
}

// daemonFlags are the optional flags a tailscaled build has.
type daemonFlags struct {
	encrypt, attest, socks5, httpProxy bool
}

var flagCache sync.Map // "path|size|mtime" → daemonFlags

// probeFlags reads which optional flags a tailscaled has (`--help`):
// --encrypt-state and --hardware-attestation exist only in builds with
// TPM support, and the proxies can be left out of a build.
func probeFlags(ctx context.Context, bin string) (daemonFlags, error) {
	fi, err := os.Stat(bin)
	if err != nil {
		return daemonFlags{}, err
	}
	key := fmt.Sprintf("%s|%d|%d", bin, fi.Size(), fi.ModTime().UnixNano())
	if f, ok := flagCache.Load(key); ok {
		return f.(daemonFlags), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--help")
	cmd.SysProcAttr = managedProcessAttrs()
	out, err := cmd.CombinedOutput()
	if len(out) == 0 {
		if err == nil {
			err = errors.New("--help printed nothing")
		}
		return daemonFlags{}, err
	}
	help := string(out)
	has := func(name string) bool {
		return strings.Contains(help, "-"+name+" ") || strings.Contains(help, "-"+name+"\n") || strings.Contains(help, "-"+name+"\r\n")
	}
	f := daemonFlags{
		encrypt:   has("encrypt-state"),
		attest:    has("hardware-attestation"),
		socks5:    has("socks5-server"),
		httpProxy: has("outbound-http-proxy-listen"),
	}
	flagCache.Store(key, f)
	return f, nil
}

// certDomain is the node's own name when the tailnet offers HTTPS
// certificates for it (it is among the status's CertDomains, compared
// without trailing dots); "" otherwise.
func certDomain(node string, certDomains []string) string {
	node = strings.TrimSuffix(node, ".")
	if node == "" {
		return ""
	}
	for _, d := range certDomains {
		if strings.EqualFold(strings.TrimSuffix(d, "."), node) {
			return node
		}
	}
	return ""
}
