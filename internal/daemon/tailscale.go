package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/systs"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// identity is a Tailscale network's identity directory
// (<state>/identities/<id>); it outlives restarts and core changes and goes
// only with the network.
func (d *Daemon) identity(id string) tsstate.Identity {
	return tsstate.Identity{Root: filepath.Join(d.opts.StateDir, "identities", id)}
}

// tsSocket is a Tailscale network's LocalAPI: a Unix socket in the
// network's 0700 run directory, or on Windows a named pipe that
// tailscaled --windows-mode=dev makes this account's alone (the helper's
// under the prefix only administrators can create pipes in).
func (d *Daemon) tsSocket(id string) string {
	if runtime.GOOS == "windows" {
		if d.opts.Host == localapi.HostHelper {
			return ts.PipePrefix + `ProtectedPrefix\Administrators\easytier-mygo-ts-` + id
		}
		return ts.PipePrefix + "easytier-mygo-ts-" + id
	}
	return filepath.Join(d.opts.StateDir, "run", id, "tailscaled.sock")
}

// maxSocketPath keeps Unix socket paths within sun_path on every system.
const maxSocketPath = 100

// tailscaleCore is the installed Tailscale core a network runs on: its
// pinned version, else the newest installed one.
func (d *Daemon) tailscaleCore(p profiles.Profile) (cores.TailscaleCore, bool) {
	if d.opts.Cores == nil {
		return cores.TailscaleCore{}, false
	}
	if p.TailscaleCore != "" {
		return d.opts.Cores.FindTailscale(p.TailscaleCore)
	}
	all := d.opts.Cores.TailscaleCores()
	d.upd.mu.Lock()
	failed := d.upd.state.Tailscale.Failed
	d.upd.mu.Unlock()
	for _, c := range all {
		if c.Version != failed {
			return c, true
		}
	}
	return cores.TailscaleCore{}, false
}

// workerTailscale resolves the installed version actually selected by this worker.
func (d *Daemon) workerTailscale(id string) (cores.TailscaleCore, bool) {
	if d.opts.Cores == nil {
		return cores.TailscaleCore{}, false
	}
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e != nil {
		bin := e.w.Binary()
		for _, c := range d.opts.Cores.TailscaleCores() {
			if path, _ := c.Binaries(); bin == path {
				return c, true
			}
		}
	}
	return cores.TailscaleCore{}, false
}

// tailscaleEngine builds the engine of a Tailscale network.
func (d *Daemon) tailscaleEngine(p profiles.Profile) supervisor.Engine {
	c, _ := d.tailscaleCore(p)
	daemon, cli := "", ""
	if c.Dir != "" {
		daemon, cli = c.Binaries()
	}
	exit, lan := d.tailscaleExit(p.ID)
	desktopFusion := d.isFusion() && d.opts.Host != localapi.HostAndroid
	var fusionSOCKS5 netip.AddrPort
	var fusionExit func() (bool, bool, string)
	if desktopFusion {
		if port := d.allocFusionBridgePort(p.ID); port > 0 {
			fusionSOCKS5 = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port))
		}
		id := p.ID
		fusionExit = func() (bool, bool, string) { return d.fusionExitState(id) }
	}
	return supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID: p.ID, Daemon: daemon, CLI: cli, Socket: d.tsSocket(p.ID), Identity: d.identity(p.ID),
		Helper: d.opts.Host == localapi.HostHelper && d.opts.Privileged,
		Fusion: desktopFusion, FusionSOCKS5: fusionSOCKS5, FusionExitState: fusionExit,
		IsGlobalExit: func() bool { return d.exitChoice().Network == p.ID },
		Logf:         d.opts.Logf, ExitNode: exit, ExitAllowLAN: lan,
		Host: d.opts.TailscaleHost, Tun: d.opts.Tun,
	})
}

var (
	// errOneTUN refuses a second Tailscale network in TUN mode.
	errOneTUN = errors.New(`another Tailscale network already uses "tun" mode; only one can run at a time, use "userspace" for this one`)
	// errSystemTailscale refuses the TUN mode next to a running Tailscale
	// installation: tailscaled's start-up cleanup would break it (PLAN.md D8).
	errSystemTailscale = errors.New(`Tailscale's own app is running with its network device on this computer; use "userspace" mode for this network`)
	// errLongSocket refuses a state directory too deep for a Unix socket.
	errLongSocket = errors.New("the state directory's path is too long for tailscaled's socket")
)

// checkTailscaleFusion validates a Tailscale document for Fusion Mode: the
// document parses and the LocalAPI socket path fits; TUN privilege,
// single-TUN cap, and system-Tailscale checks do not apply because Fusion
// runs every tailscaled in userspace.
func (d *Daemon) checkTailscaleFusion(id, text string) error {
	if _, err := tsdoc.Parse(text); err != nil {
		return &supervisor.ConfigError{Detail: supervisor.ScrubDetail(err.Error())}
	}
	if sock := d.tsSocket(id); runtime.GOOS != "windows" && d.opts.TailscaleHost == nil && len(sock) > maxSocketPath {
		return errLongSocket
	}
	return nil
}

// checkTailscale lets a Tailscale network start: its document parses, the
// TUN mode runs only in the privileged helper, once per computer and not
// next to Tailscale's own TUN, and the socket path fits.
func (d *Daemon) checkTailscale(id, text string) error {
	s, err := tsdoc.Parse(text)
	if err != nil {
		return &supervisor.ConfigError{Detail: supervisor.ScrubDetail(err.Error())}
	}
	if sock := d.tsSocket(id); runtime.GOOS != "windows" && d.opts.TailscaleHost == nil && len(sock) > maxSocketPath {
		return errLongSocket
	}
	if s.Mode != tsdoc.ModeTUN || d.opts.Host == localapi.HostAndroid {
		// Android runs every node under the app's VPN.
		return nil
	}
	if !d.opts.Privileged || d.opts.Host != localapi.HostHelper {
		return errNeedsHelper
	}
	if systemTailscaleTUN() {
		return errSystemTailscale
	}
	d.mu.Lock()
	var others []string
	for oid, e := range d.workers {
		if oid != id && e.engine == profiles.EngineTailscale && e.running {
			others = append(others, oid)
		}
	}
	d.mu.Unlock()
	for _, oid := range others {
		if t, _, err := d.store.Config(oid); err == nil {
			if o, err := tsdoc.Parse(t); err == nil && o.Mode == tsdoc.ModeTUN {
				return errOneTUN
			}
		}
	}
	return nil
}

// systemTailscaleTUN reports Tailscale's own network device up
// (systs.TUNUp: "tailscale0" on Linux, "Tailscale" on Windows; not
// detected on macOS).
func systemTailscaleTUN() bool { return systs.TUNUp() }

// createNetwork adds a network of the requested engine; a Tailscale one
// may bring the identity it had in the other daemon (a run-mode change).
func (d *Daemon) createNetwork(req localapi.Request) (profiles.Profile, error) {
	engine := profiles.Engine(req.Engine)
	switch engine {
	case "", profiles.EngineEasyTier:
		if len(req.Identity) > 0 {
			return profiles.Profile{}, errors.New("only a Tailscale network has an identity to bring")
		}
		return d.store.Create(req.Name, req.Text)
	case profiles.EngineTailscale:
	default:
		return profiles.Profile{}, fmt.Errorf("unknown engine %q", req.Engine)
	}
	text := req.Text
	if text == "" {
		text = tsdoc.Template()
	}
	if _, err := tsdoc.Parse(text); err != nil {
		return profiles.Profile{}, err
	}
	p, err := d.store.CreateEngine(req.Name, text, profiles.EngineTailscale)
	if err != nil {
		return p, err
	}
	if len(req.Identity) > 0 {
		if err := d.identity(p.ID).Import(req.Identity, time.Now()); err != nil {
			_ = d.store.Delete(p.ID)
			_ = d.identity(p.ID).Remove()
			return profiles.Profile{}, fmt.Errorf("bring the Tailscale identity: %w", err)
		}
	}
	return p, nil
}

// exportIdentity returns a stopped Tailscale network's identity, so the
// other daemon can take it over (the caller then deletes this copy).
func (d *Daemon) exportIdentity(id string) localapi.Response {
	e, p, fail := d.lookup(id)
	if fail != nil {
		return *fail
	}
	if p.EngineKind() != profiles.EngineTailscale {
		return localapi.Fail("", "only a Tailscale network has an identity")
	}
	if st := e.w.Status(); st.State != localapi.StateStopped || st.Lifecycle == health.LifecycleStopping {
		return localapi.Fail(localapi.CodeBusy, "disconnect the network before moving its identity")
	}
	data, err := d.identity(id).Export()
	if errors.Is(err, tsstate.ErrNone) {
		return localapi.Response{OK: true}
	}
	if err != nil {
		return failOf(err)
	}
	return localapi.Response{OK: true, Identity: data}
}

// runningTailscale finds a Tailscale network whose tailscaled runs now and
// the document of the revision it runs.
func (d *Daemon) runningTailscale(id string) (*ts.Client, tsdoc.Settings, *localapi.Response) {
	e, p, fail := d.lookup(id)
	if fail != nil {
		return nil, tsdoc.Settings{}, fail
	}
	if p.EngineKind() != profiles.EngineTailscale {
		r := localapi.Fail("", "only a Tailscale network signs in")
		return nil, tsdoc.Settings{}, &r
	}
	st := e.w.Status()
	if !st.Run || st.State == localapi.StateStopped || st.Lifecycle != health.LifecycleRunning {
		r := localapi.Fail(localapi.CodeBusy, "connect the network first; it signs in once its Tailscale is running")
		return nil, tsdoc.Settings{}, &r
	}
	text := ""
	if path, ok := d.store.FrozenPath(id, st.Applied); ok && st.Applied != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(id)
	}
	s, _ := tsdoc.Parse(text)
	return d.tsClient(id), s, nil
}

// tsClient is a Tailscale network's LocalAPI client: its engine's, which
// reaches a node running inside this process (Android, no socket), else
// one on the network's socket.
func (d *Daemon) tsClient(id string) *ts.Client {
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e != nil && e.ts != nil {
		return e.ts
	}
	return &ts.Client{Socket: d.tsSocket(id)}
}

// tailscaleLogin signs a running Tailscale network in: with an auth key,
// or by returning a sign-in URL for the person to open (see
// ts.Client.SignIn). The URL and the key travel only in this request and
// its answer, never into a status, a log or an event.
func (d *Daemon) tailscaleLogin(ctx context.Context, req localapi.Request) localapi.Response {
	c, s, fail := d.runningTailscale(req.Network)
	if fail != nil {
		return *fail
	}
	var lr localapi.LoginRequest
	if req.Login != nil {
		lr = *req.Login
	}
	res, err := c.SignIn(ctx, ts.SignInOptions{AuthKey: lr.AuthKey, ControlURL: s.ControlURL, Force: lr.Force})
	if err != nil {
		return failOf(err)
	}
	d.refreshWorker(req.Network)
	return localapi.Response{OK: true, Login: &localapi.LoginResult{State: string(res.State), AuthURL: res.AuthURL,
		NeedsApproval: res.NeedsApproval, Done: res.Done}}
}

// tailscaleLogout signs a running Tailscale network out (or cancels a
// pending sign-in) and deletes its identity backups, which now hold a node
// the control server no longer accepts.
func (d *Daemon) tailscaleLogout(ctx context.Context, id string) localapi.Response {
	c, _, fail := d.runningTailscale(id)
	if fail != nil {
		return *fail
	}
	if err := c.Logout(ctx); err != nil {
		return failOf(err)
	}
	if err := d.identity(id).ClearBackups(); err != nil {
		d.opts.Logf("network %s: clear identity backups: %v", id, err)
	}
	d.refreshWorker(id)
	return localapi.Response{OK: true, Networks: d.statuses()}
}

// refreshWorker has a network checked now, so its status and its names in
// MyGo DNS follow a sign-in or sign-out at once.
func (d *Daemon) refreshWorker(id string) {
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e != nil {
		e.w.Refresh()
	}
	d.notify()
}

// tailscaleCoreList reports the installed Tailscale cores.
func (d *Daemon) tailscaleCoreList() []localapi.CoreInfo {
	if d.opts.Cores == nil {
		return nil
	}
	inUse := map[string]bool{}
	binaries := d.workerBinaries()
	for _, p := range d.store.List() {
		if p.EngineKind() == profiles.EngineTailscale {
			if c, ok := d.tailscaleCore(p); ok {
				inUse[c.Version] = true
			}
		}
	}
	var out []localapi.CoreInfo
	for _, c := range d.opts.Cores.TailscaleCores() {
		bin, _ := c.Binaries()
		out = append(out, localapi.CoreInfo{Tag: c.Version, Source: string(c.Origin()),
			Pre: c.Track == cores.TrackUnstable, InUse: inUse[c.Version] || binaries[bin], Engine: string(profiles.EngineTailscale)})
	}
	return out
}

// handleTailscaleCores answers the cores.* requests for Tailscale: the
// installed versions, the newest of each track (on macOS also a stable one
// EasyTier MyGo has not built yet, marked NotBuilt: Build here only), installing a version
// (downloaded and verified by this daemon itself, the helper included)
// and removing one no network uses.
func (d *Daemon) handleTailscaleCores(ctx context.Context, req localapi.Request) localapi.Response {
	if d.opts.Cores == nil {
		return localapi.Fail("", "core management is not available")
	}
	m := d.opts.Cores
	installedCores := func() localapi.Response {
		return localapi.Response{OK: true, Cores: d.tailscaleCoreList(), TailscaleAPI: localapi.TailscaleContract(), BuildTools: m.BuildToolsSize()}
	}
	switch req.Type {
	case localapi.RequestCores:
		return installedCores()
	case localapi.RequestReleases:
		man, _ := third_party.Tailscale()
		tracks := []string{cores.TrackStable}
		if req.Pre {
			tracks = append(tracks, cores.TrackUnstable)
		}
		var out []localapi.ReleaseInfo
		seen := map[string]bool{}
		add := func(v string, notBuilt bool) {
			if seen[v] {
				return
			}
			seen[v] = true
			_, installed := m.FindTailscale(v)
			out = append(out, localapi.ReleaseInfo{Tag: v, Prerelease: cores.TrackOf(v) == cores.TrackUnstable,
				Installed: installed, Engine: string(profiles.EngineTailscale),
				NotBuilt: notBuilt})
		}
		for _, tr := range tracks {
			r, err := m.TailscaleLatest(ctx, tr)
			if errors.Is(err, cores.ErrNotBuilt) {
				// macOS: no MyGo build of it yet. A stable version is still
				// listed, marked, since Build here compiles its tagged source;
				// a pre-release has none.
				if r.Version != "" {
					add(r.Version, true)
				}
				continue
			}
			if err != nil {
				return failOf(err)
			}
			add(r.Version, false)
		}
		if man.Pinned != "" {
			add(man.Pinned, false)
		}
		return localapi.Response{OK: true, Releases: out, TailscaleAPI: localapi.TailscaleContract()}
	case localapi.RequestCoreInstall:
		if req.Build {
			d.mu.Lock()
			keep := d.settings.KeepTailscaleBuild
			d.mu.Unlock()
			if _, err := m.BuildTailscale(ctx, req.Tag, keep, func(f string, a ...any) { d.opts.Logf("Tailscale build: "+f, a...) }); err != nil {
				return failOf(err)
			}
			if err := d.moveTailscale(ctx); err != nil {
				return failOf(err)
			}
			return installedCores()
		}
		r, err := m.TailscaleReleaseOf(req.Tag)
		if err != nil {
			return failOf(err)
		}
		if _, err := m.InstallTailscale(ctx, r); err != nil {
			return failOf(err)
		}
		if err := d.moveTailscale(ctx); err != nil {
			return failOf(err)
		}
		return installedCores()
	case localapi.RequestCoreAdd:
		if d.opts.Host == localapi.HostHelper {
			// Root must not take a binary from a user-writable directory without
			// an administrator's approval: `easytier-mygo-svc helper add-tailscale`.
			return localapi.Fail(localapi.CodeNeedsAdmin, "adding Homebrew's Tailscale to the helper needs administrator approval")
		}
		if _, err := m.AddHomebrewTailscale(); err != nil {
			return failOf(err)
		}
		if err := d.moveTailscale(ctx); err != nil {
			return failOf(err)
		}
		return installedCores()
	case localapi.RequestCoreRemove:
		for _, c := range d.tailscaleCoreList() {
			if c.Tag == strings.TrimPrefix(req.Tag, "v") && c.InUse {
				return localapi.Fail(localapi.CodeBusy, "a Tailscale network runs on or is pinned to this version; change it first")
			}
		}
		if err := m.RemoveTailscale(req.Tag); err != nil {
			return failOf(err)
		}
		return installedCores()
	}
	return localapi.Fail("", "unknown request %q", req.Type)
}

// pinTailscale runs a Tailscale network on an installed version ("": the
// newest installed one); a running network restarts on it, its identity
// backed up first.
func (d *Daemon) pinTailscale(ctx context.Context, id, version string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
	e, p, fail := d.lookup(id)
	if fail != nil {
		return errors.New(fail.Error)
	}
	if p.EngineKind() != profiles.EngineTailscale {
		return errors.New("only a Tailscale network runs on a Tailscale core")
	}
	if version != "" {
		if d.opts.Cores == nil {
			return errors.New("core management is not available")
		}
		if _, ok := d.opts.Cores.FindTailscale(version); !ok {
			return fmt.Errorf("Tailscale %s is not installed", version)
		}
	}
	old, hadOld := d.workerTailscale(id)
	p.TailscaleCore = version
	next, ok := d.tailscaleCore(p)
	if !ok {
		return errors.New("no Tailscale version is available")
	}
	daemon, cli := next.Binaries()
	err := e.w.SetBinaries(ctx, daemon, cli)
	if err == nil {
		_, err = d.store.SetTailscaleCore(id, version)
	}
	if err != nil {
		var oldDaemon, oldCLI string
		if hadOld {
			oldDaemon, oldCLI = old.Binaries()
		}
		return errors.Join(err, restoreTailscale(ctx, e.w, oldDaemon, oldCLI))
	}
	return nil
}

// moveTailscale moves every unpinned Tailscale network to the newest
// installed version, one at a time (each running one restarts).
func (d *Daemon) moveTailscale(ctx context.Context) error {
	d.lifecycle.Lock()
	defer d.lifecycle.Unlock()
	var failures error
	for _, p := range d.store.List() {
		if p.EngineKind() != profiles.EngineTailscale || p.TailscaleCore != "" {
			continue
		}
		c, ok := d.tailscaleCore(p)
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if !ok || e == nil {
			continue
		}
		daemon, cli := c.Binaries()
		if err := e.w.SetBinaries(ctx, daemon, cli); err != nil {
			d.opts.Logf("network %s: move to Tailscale %s: %v", p.ID, c.Version, err)
			failures = errors.Join(failures, err)
		}
	}
	d.notify()
	return failures
}

// decorateTailscale adds a Tailscale network's document facts and core.
func (d *Daemon) decorateTailscale(s *localapi.NetworkStatus, p profiles.Profile, text string) {
	s.CorePin = p.TailscaleCore
	if c, ok := d.tailscaleCore(p); ok {
		s.CoreRelease = c.Version
	}
	if st, err := tsdoc.Parse(text); err == nil {
		s.NoTUN = st.Mode != tsdoc.ModeTUN
	}
}
