package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Handle answers one request (localapi.Handler).
func (d *Daemon) Handle(ctx context.Context, req localapi.Request, access localapi.Access) localapi.Response {
	d.touch()
	if !access.Allows(req.Type) {
		return localapi.Fail(localapi.CodeForbidden, "permission denied")
	}
	switch req.Type {
	case localapi.RequestNetworkCreate, localapi.RequestNetworkDelete, localapi.RequestIdentity, localapi.RequestTSLogin, localapi.RequestTSLogout, localapi.RequestMiniCopy:
		if !d.upd.run.TryRLock() {
			return localapi.Fail(localapi.CodeBusy, "a core update is running")
		}
		defer d.upd.run.RUnlock()
	case localapi.RequestCoreInstall, localapi.RequestCoreRemove, localapi.RequestCoreAdd, localapi.RequestNetworkCore, localapi.RequestHelperUpdate:
		if !d.upd.run.TryLock() {
			return localapi.Fail(localapi.CodeBusy, "a core update is running")
		}
		defer d.upd.run.Unlock()
	}
	switch req.Type {
	case localapi.RequestInfo:
		return localapi.Response{OK: true, Info: d.info(access)}
	case localapi.RequestNetworks:
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestDetail:
		e, p, fail := d.lookup(req.Network)
		if fail != nil {
			return *fail
		}
		detail := e.w.Detail()
		d.decorate(&detail.Status, p)
		for _, s := range d.statuses() {
			if s.ID == p.ID {
				detail.Status.Overlaps = s.Overlaps
			}
		}
		d.decorateDNS(&detail, p.ID)
		d.decorateSame(&detail, p.ID)
		return localapi.Response{OK: true, Detail: &detail}
	case localapi.RequestComputers:
		return localapi.Response{OK: true, Computers: d.computers()}
	case localapi.RequestAppAssistant:
		return localapi.Response{OK: true, AppAssistant: d.appAssistantStatus()}
	case localapi.RequestCoreLogs:
		return localapi.Response{OK: true, CoreLogs: d.coreLogs(req.Network)}
	case localapi.RequestTraffic:
		e, _, fail := d.lookup(req.Network)
		if fail != nil {
			return *fail
		}
		return localapi.Response{OK: true, Traffic: e.w.Traffic(req.Since)}
	case localapi.RequestEvents:
		return localapi.Response{OK: true, Events: d.events.recent(200)}
	case localapi.RequestConfigGet:
		text, entry, err := d.store.Config(req.Network)
		if err != nil {
			return failOf(err)
		}
		p, _ := d.store.Get(req.Network)
		return localapi.Response{OK: true, Config: &localapi.ConfigDoc{Text: text, Revision: entry.Revision, Applied: p.Applied}}
	case localapi.RequestConfigSave:
		entry, err := d.store.SaveConfig(req.Network, req.Text, req.Expected)
		if err != nil {
			return failOf(err)
		}
		d.invalidateDoc(req.Network)
		d.notify()
		p, _ := d.store.Get(req.Network)
		return localapi.Response{OK: true, Config: &localapi.ConfigDoc{Revision: entry.Revision, Applied: p.Applied}}
	case localapi.RequestNetworkCreate:
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		p, err := d.createNetwork(req)
		if err != nil {
			return failOf(err)
		}
		d.invalidateDoc(p.ID)
		d.addWorker(p.ID)
		d.reconcileLocked()
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestNetworkDelete:
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		if _, err := d.store.Get(req.Network); err != nil {
			return failOf(err)
		}
		if err := d.removeWorker(req.Network); err != nil {
			return failOf(err)
		}
		d.invalidateDoc(req.Network)
		// The network's run state (core log, recovery budget) goes with it,
		// and so does a Tailscale identity with its backups.
		_ = os.RemoveAll(filepath.Join(d.opts.StateDir, "run", req.Network))
		if err := d.identity(req.Network).Remove(); err != nil {
			d.opts.Logf("network %s: remove identity: %v", req.Network, err)
		}
		d.dns.Registry().Forget(req.Network)
		if d.opts.OnIntent != nil {
			d.opts.OnIntent()
		}
		d.removeFusionBackend(req.Network)
		d.notify()
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestNetworkRename:
		if _, err := d.store.Rename(req.Network, req.Name); err != nil {
			return failOf(err)
		}
		// A label that follows the name moves with it.
		d.refreshDNS()
		d.notify()
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestNetworkChanged, localapi.RequestVPNAccess, localapi.RequestNodeIDChanged:
		if d.opts.Host != localapi.HostAndroid {
			return localapi.Fail(localapi.CodeForbidden, "Android only")
		}
		switch req.Type {
		case localapi.RequestVPNAccess:
			if err := d.reconcile(); err != nil {
				return failOf(err)
			}
		case localapi.RequestNodeIDChanged:
			d.refreshNodeID(req.Text)
		default:
			d.refreshLink()
		}
		return localapi.Response{OK: true}
	case localapi.RequestConnect, localapi.RequestDisconnect, localapi.RequestRestore:
		if req.Type == localapi.RequestRestore && d.opts.Host != localapi.HostAndroid {
			return localapi.Fail(localapi.CodeForbidden, "Android only")
		}
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		run := req.Type != localapi.RequestDisconnect
		if run {
			if err := d.checkPrivilege(req.Network); err != nil {
				return failOf(err)
			}
		}
		if _, err := d.store.SetRun(req.Network, run); err != nil {
			return failOf(err)
		}
		if d.opts.OnIntent != nil {
			defer d.opts.OnIntent()
		}
		if err := d.applyIntent(req.Network, req.Type == localapi.RequestConnect); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestSleep:
		if err := d.Sleep(ctx, req.Network); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestWake:
		if err := d.Wake(ctx, req.Network); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestApply:
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		if err := d.apply(ctx, req.Network); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestRetry:
		e, _, fail := d.lookup(req.Network)
		if fail != nil {
			return *fail
		}
		if err := e.w.GrantRetry(ctx); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true}
	case localapi.RequestExitAutoRoute:
		e, _, fail := d.lookup(req.Network)
		if fail != nil {
			return *fail
		}
		if _, err := d.store.SetExitAutoRoute(req.Network, req.AutoRoute); err != nil {
			return failOf(err)
		}
		if err := e.w.SetExitAutoRoute(ctx, req.AutoRoute); err != nil {
			return failOf(err)
		}
		d.notify()
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestExitNodeTest:
		e, p, fail := d.lookup(req.Network)
		if fail != nil {
			return *fail
		}
		st := e.w.Status()
		if !st.Run || st.State == localapi.StateStopped {
			return localapi.Fail("", "network is not connected")
		}
		var res exitroute.ProbeResult
		if d.isFusion() && !d.opts.Privileged && d.opts.Host != localapi.HostAndroid {
			res = exitroute.ProbeInternetWithDial(ctx, func(dctx context.Context, network, addr string) (net.Conn, error) {
				d.fusion.mu.Lock()
				mux := d.fusion.mux
				d.fusion.mu.Unlock()
				if mux == nil {
					return nil, netmux.ErrNoRoute
				}
				c, err := mux.DialBackend(dctx, req.Network, network, addr)
				if err == nil || p.EngineKind() != profiles.EngineEasyTier {
					return c, err
				}
				// EasyTier's socks5_proxy can require literal IPv4 targets; resolve and retry.
				host, port, splitErr := net.SplitHostPort(addr)
				if splitErr != nil || net.ParseIP(host) != nil {
					return nil, err
				}
				ips, dnsErr := net.DefaultResolver.LookupIP(dctx, "ip4", host)
				if dnsErr != nil || len(ips) == 0 {
					return nil, err
				}
				return mux.DialBackend(dctx, req.Network, network, net.JoinHostPort(ips[0].String(), port))
			})
		} else {
			res = exitroute.ProbeInternet(ctx)
		}
		return localapi.Response{
			OK: true,
			ExitTest: &localapi.ExitTestResult{
				OK:        res.OK,
				PublicIP:  res.PublicIP,
				LatencyMS: res.LatencyMS,
				Error:     res.Error,
				TestedAt:  res.TestedAt,
			},
		}
	case localapi.RequestNetworkCore:
		if err := d.pinTailscale(ctx, req.Network, req.Tag); err != nil {
			return failOf(err)
		}
		d.notify()
		return localapi.Response{OK: true, Networks: d.statuses()}
	case localapi.RequestIdentity:
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		return d.exportIdentity(req.Network)
	case localapi.RequestExitList:
		return localapi.Response{OK: true, Exit: d.exitPage()}
	case localapi.RequestExitSet:
		var ch localapi.ExitChoice
		if req.Exit != nil {
			ch = *req.Exit
		}
		page, err := d.setExit(ctx, ch)
		if err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Exit: page, Networks: d.statuses()}
	case localapi.RequestTSLogin:
		return d.tailscaleLogin(ctx, req)
	case localapi.RequestTSLogout:
		return d.tailscaleLogout(ctx, req.Network)
	case localapi.RequestCoreUpdates:
		return localapi.Response{OK: true, Updates: d.coreUpdates(), TailscaleAPI: localapi.TailscaleContract()}
	case localapi.RequestCores, localapi.RequestReleases, localapi.RequestCoreInstall, localapi.RequestCoreRemove:
		if req.Engine == string(profiles.EngineTailscale) {
			return d.handleTailscaleCores(ctx, req)
		}
		return d.handleCores(ctx, req)
	case localapi.RequestSettingsGet:
		d.mu.Lock()
		s := d.settings
		if s.AppBridge == nil {
			s.SetAppBridge(true)
		}
		d.mu.Unlock()
		return localapi.Response{OK: true, Settings: &s}
	case localapi.RequestSettingsSet:
		if req.Settings == nil {
			return localapi.Fail("", "no settings")
		}
		if req.Settings.Background && d.opts.Host != localapi.HostHelper {
			return localapi.Fail(localapi.CodeNeedsHelper, "background mode needs the privileged helper")
		}
		for _, p := range []localapi.CoreUpdatePolicy{req.Settings.EasyTierUpdates, req.Settings.TailscaleUpdates} {
			if p.Hour < 0 || p.Hour > 23 {
				return localapi.Fail("", "update hour %d is not between 0 and 23", p.Hour)
			}
		}
		if req.Settings.EasyTierUpdates.Build {
			return localapi.Fail("", "only Tailscale updates can be built on this computer")
		}
		if (req.Settings.TailscaleUpdates.Build || req.Settings.KeepTailscaleBuild) && !canBuildTailscale() {
			return localapi.Fail("", "building Tailscale on this computer works on macOS and Linux")
		}
		if err := validateModeSettings(d.opts.Host, req.Settings); err != nil {
			return localapi.Fail("", "%s", err)
		}
		if tag := req.Settings.Core; tag != "" && tag != cores.BundledTag {
			if d.opts.Cores == nil {
				return localapi.Fail("", "core management is not available")
			}
			c, ok := d.opts.Cores.Find(tag)
			if !ok {
				return localapi.Fail(localapi.CodeNotFound, "core %q is not installed", tag)
			}
			if c.Kind == cores.KindMini {
				return localapi.Fail("", "EasyTier mini runs only networks made for it")
			}
		}
		d.settingsMu.Lock()
		defer d.settingsMu.Unlock()
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		d.mu.Lock()
		old := d.settings
		stopping := d.opts.Host == localapi.HostHelper && old.Background && !req.Settings.Background && len(d.sessions) == 0
		d.mu.Unlock()
		modeChange := d.opts.Host != localapi.HostAndroid && (old.NetworkMode == localapi.ModeFusion) != (req.Settings.NetworkMode == localapi.ModeFusion)
		adapterChange := req.Settings.FusionAdapter != old.FusionAdapter
		if adapterChange && !d.opts.Privileged {
			return localapi.Fail(localapi.CodeNeedsHelper, "Fusion adapter changes need the privileged helper")
		}
		if modeChange || adapterChange || req.Settings.Core != old.Core {
			if !d.upd.run.TryLock() {
				return localapi.Fail(localapi.CodeBusy, "a core update is running")
			}
			defer d.upd.run.Unlock()
			if err := ctx.Err(); err != nil {
				return failOf(err)
			}
		}
		if modeChange || stopping {
			defer d.reconcileLocked()
			if err := d.stopWorkers(); err != nil {
				return failOf(err)
			}
		}
		oldCore, oldCLI := d.binaries()
		if d.opts.OnBackground != nil && req.Settings.Background != old.Background {
			if err := d.opts.OnBackground(req.Settings.Background); err != nil {
				return failOf(err)
			}
		}
		s := *req.Settings
		if s.AppBridge == nil {
			s.SetAppBridge(true)
		}
		if err := fsutil.WriteJSON(d.settingsPath(), s); err != nil {
			if d.opts.OnBackground != nil && s.Background != old.Background {
				err = errors.Join(err, d.opts.OnBackground(old.Background))
			}
			return failOf(err)
		}
		d.mu.Lock()
		d.settings = s
		d.mu.Unlock()
		if err := d.applyAdapter(old, s); err != nil {
			err = errors.Join(err, fsutil.WriteJSON(d.settingsPath(), old))
			d.mu.Lock()
			d.settings = old
			d.mu.Unlock()
			if d.opts.OnBackground != nil && s.Background != old.Background {
				err = errors.Join(err, d.opts.OnBackground(old.Background))
			}
			return failOf(err)
		}
		if s.Core != old.Core && !modeChange {
			if err := d.switchCore(ctx); err != nil {
				restoreWorkersErr := d.restoreWorkers(ctx, oldCore, oldCLI)
				restoreSettingsErr := fsutil.WriteJSON(d.settingsPath(), old)
				restoreSettingsErr = errors.Join(restoreSettingsErr, d.applyAdapter(s, old))
				d.mu.Lock()
				d.settings = old
				d.mu.Unlock()
				if d.opts.OnBackground != nil && s.Background != old.Background {
					restoreSettingsErr = errors.Join(restoreSettingsErr, d.opts.OnBackground(old.Background))
				}
				return failOf(errors.Join(err, restoreWorkersErr, restoreSettingsErr))
			}
		}
		if old.KeepTailscaleBuild && !s.KeepTailscaleBuild && d.opts.Cores != nil {
			// Waits for a running build, which keeps or removes them as it
			// was started.
			go func() {
				if err := d.opts.Cores.RemoveBuildTools(); err != nil {
					d.opts.Logf("Tailscale build tools: %v", err)
				}
			}()
		}
		var on []profiles.Engine // a policy switched on checks now, not tomorrow
		if s.EasyTierUpdates.Auto && !old.EasyTierUpdates.Auto {
			on = append(on, profiles.EngineEasyTier)
		}
		if s.TailscaleUpdates.Auto && !old.TailscaleUpdates.Auto {
			on = append(on, profiles.EngineTailscale)
		}
		if len(on) > 0 {
			d.kickUpdates(on...)
		}
		d.applyModeSettings(old, s)
		if !modeChange && !stopping {
			if err := d.reconcileLocked(); err != nil {
				return failOf(err)
			}
		}
		if s.NoBalance != old.NoBalance || !slices.Equal(s.NoBalanceComputers, old.NoBalanceComputers) {
			d.wakeSame()
		}
		if s.AppBridgeEnabled() != old.AppBridgeEnabled() || s.AndroidUserspaceHub != old.AndroidUserspaceHub {
			d.syncAppBridge()
			if d.opts.OnAssistantSettings != nil {
				d.opts.OnAssistantSettings(s.AppBridgeEnabled(), s.AndroidUserspaceHub)
			}
			d.notify()
		}
		return localapi.Response{OK: true, Settings: &s}
	case localapi.RequestCoreAdd:
		if d.opts.Cores == nil {
			return localapi.Fail("", "core management is not available")
		}
		if req.Engine == string(profiles.EngineTailscale) {
			return d.handleTailscaleCores(ctx, req)
		}
		if d.opts.Host == localapi.HostHelper {
			// Root must not take a binary from a user's directory without
			// an administrator's approval: `easytier-mygo-svc helper add-core`.
			return localapi.Fail(localapi.CodeNeedsAdmin, "adding a custom core to the helper needs administrator approval")
		}
		if _, err := d.opts.Cores.AddCustom(req.Name, req.Text); err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Cores: d.coreList()}
	case localapi.RequestMiniCopy:
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		p, ids, err := d.miniCopy(req.Network)
		if err != nil {
			return failOf(err)
		}
		return localapi.Response{OK: true, Networks: d.statuses(), Created: p.ID, Removed: ids}
	case localapi.RequestHelperUpdate:
		if d.opts.OnSelfUpdate == nil {
			return localapi.Fail(localapi.CodeNeedsAdmin, "this daemon cannot update itself")
		}
		drained := false
		drain := func() error {
			d.lifecycle.Lock()
			defer d.lifecycle.Unlock()
			if err := d.stopWorkers(); err != nil {
				return errors.Join(err, d.reconcileLocked())
			}
			// Close Desktop Fusion TUN ("EasyTier MyGo" Wintun adapter) and
			// proxy cleanly before SelfUpdate's os.Exit(3) so the kernel PnP
			// adapter is never orphaned during a Windows helper update.
			d.stopFusion()
			d.mu.Lock()
			d.restarting = true
			d.mu.Unlock()
			drained = true
			return nil
		}
		if err := d.opts.OnSelfUpdate(req.Text, drain); err != nil {
			if drained {
				d.mu.Lock()
				d.restarting = false
				d.mu.Unlock()
				d.initFusion()
				err = errors.Join(err, d.reconcile())
			}
			return localapi.Fail(localapi.CodeNeedsAdmin, "%s", supervisor.ScrubDetail(err.Error()))
		}
		return localapi.Response{OK: true}
	case localapi.RequestCertStatus, localapi.RequestCertCAGenerate, localapi.RequestCertCAImport, localapi.RequestCertCAExport,
		localapi.RequestCertJobSet, localapi.RequestCertJobRemove, localapi.RequestCertRenew:
		return d.handleCert(ctx, req)
	case localapi.RequestDNSStatus, localapi.RequestDNSSet, localapi.RequestDNSQuery, localapi.RequestDNSBind, localapi.RequestDNSLabel:
		return d.handleDNS(ctx, req)
	case localapi.RequestSessionWatch:
		caller, isAdmin := callerIdentity(ctx)
		if !d.setWatchFor(req.Session, req.Watch, req.Hidden, caller, isAdmin) {
			return localapi.Fail(localapi.CodeForbidden, "cannot modify another caller's session")
		}
		return localapi.Response{OK: true}
	case localapi.RequestShutdown:
		if d.opts.Host == localapi.HostHelper {
			peer, ok := localapi.PeerFromContext(ctx)
			if !ok || !peer.IsAdmin() {
				return localapi.Fail(localapi.CodeForbidden, "stopping the privileged helper requires administrator rights")
			}
		}
		d.cancel()
		return localapi.Response{OK: true}
	}
	return localapi.Fail("", "unknown request %q", req.Type)
}

// workerBinaries protects actual runner paths independently of a selection or pin.
func (d *Daemon) workerBinaries() map[string]bool {
	d.mu.Lock()
	ws := make([]*supervisor.Worker, 0, len(d.workers))
	for _, e := range d.workers {
		ws = append(ws, e.w)
	}
	d.mu.Unlock()
	inUse := make(map[string]bool, len(ws))
	for _, w := range ws {
		if bin := w.Binary(); bin != "" {
			inUse[bin] = true
		}
	}
	return inUse
}

// coreList reports the installed cores and which one is selected.
func (d *Daemon) coreList() []localapi.CoreInfo {
	if d.opts.Cores == nil {
		return []localapi.CoreInfo{{Tag: cores.BundledTag, Source: string(cores.SourceBundled), Tested: new(true), Selected: true}}
	}
	d.mu.Lock()
	sel := d.settings.Core
	d.mu.Unlock()
	if sel == "" {
		sel = cores.BundledTag
	}
	mini, _ := d.miniCore()
	inUse := d.workerBinaries()
	var out []localapi.CoreInfo
	for _, c := range d.opts.Cores.List() {
		isMini := c.Kind == cores.KindMini
		bin, _ := c.Binaries()
		out = append(out, localapi.CoreInfo{Tag: c.Tag, Source: string(c.Source), Tested: new(c.Tested), Pre: c.Pre,
			Selected: !isMini && c.Tag == sel, Mini: isMini, InUse: inUse[bin] || isMini && c.Tag == mini.Tag})
	}
	return out
}

// switchCore moves every network but the mini ones to the selected core;
// running ones restart on it.
func (d *Daemon) switchCore(ctx context.Context) error {
	core, cli := d.binaries()
	return d.switchWorkers(ctx, false, core, cli, false)
}

// refreshMini moves the mini networks to the newest installed EasyTier
// mini (after one is installed or removed); running ones restart on it.
func (d *Daemon) refreshMini(ctx context.Context) error {
	if c, ok := d.miniCore(); ok {
		core, cli := c.Binaries()
		return d.switchWorkers(ctx, true, core, cli, false)
	}
	return nil
}

// miniRunning reports whether the daemon wants a mini network running.
func (d *Daemon) miniRunning() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.workers {
		if e.mini && e.running {
			return true
		}
	}
	return false
}

// switchWorkers sets the binaries of the mini (or the other) workers.
// Inputs: rollBack returns from a failed core update, which also starts
// the networks that should run but whose process the failed core left
// exited (Worker.RollBackBinaries).
func (d *Daemon) switchWorkers(ctx context.Context, mini bool, core, cli string, rollBack bool) error {
	// A rollback can restore an executable pair before the selected setting changes.
	official := false
	if !mini && d.opts.Cores != nil {
		for _, c := range d.opts.Cores.List() {
			if bin, tool := c.Binaries(); bin == core && tool == cli {
				official = loopbackRelease(c)
				break
			}
		}
	}
	d.mu.Lock()
	var ws []*workerEntry
	for _, e := range d.workers {
		if e.mini == mini && e.engine != profiles.EngineTailscale {
			ws = append(ws, e)
		}
	}
	d.mu.Unlock()
	var failures error
	for _, e := range ws {
		e.loopbackOfficial.Store(false)
		move := e.w.SetBinaries
		if rollBack {
			move = e.w.RollBackBinaries
		}
		if err := move(ctx, core, cli); err != nil {
			d.opts.Logf("switch core: %v", err)
			failures = errors.Join(failures, err)
			if !rollBack {
				break
			}
		} else {
			e.loopbackOfficial.Store(official)
		}
	}
	d.notify()
	return failures
}

// applyIntent makes one network follow its stored intent now.
func (d *Daemon) applyIntent(id string, manual bool) error {
	p, err := d.store.Get(id)
	if err != nil {
		return err
	}
	d.mu.Lock()
	e := d.workers[id]
	want := p.Run && d.allowsRunningLocked()
	if e != nil {
		e.sleeping = false
		e.running = want
	}
	d.mu.Unlock()
	if e == nil {
		return profiles.ErrNotFound
	}
	defer d.notify()
	if want {
		err := d.startWorker(id, e.w, manual)
		d.mu.Lock()
		e.running, e.needsStop = err == nil, err != nil
		d.mu.Unlock()
		return err
	}
	return d.disconnectWorker(e)
}

// apply freezes the saved document and restarts the network with it; a
// stopped network just records it as applied for its next start.
func (d *Daemon) apply(ctx context.Context, id string) error {
	e, p, fail := d.lookup(id)
	if fail != nil {
		return errors.New(fail.Error)
	}
	text, _, err := d.store.Config(id)
	if err != nil {
		return err
	}
	tailscale := p.EngineKind() == profiles.EngineTailscale
	if tailscale {
		if d.isFusion() {
			if err := d.checkTailscaleFusion(id, text); err != nil {
				return err
			}
		} else if err := d.checkTailscale(id, text); err != nil {
			return err
		}
	} else {
		if _, err := configdoc.Parse(text); err != nil {
			return &supervisor.ConfigError{Detail: supervisor.ScrubDetail(err.Error())}
		}
		if d.opts.Host == localapi.HostHelper {
			if err := checkHelperSafety(text); err != nil {
				return &supervisor.ConfigError{Detail: err.Error()}
			}
		}
	}
	path, rev, err := d.store.Freeze(id)
	if err != nil {
		return err
	}
	switch {
	case tailscale:
		// The worker checks the installed tailscaled before it restarts.
		err = supervisor.TailscalePreflight(path)
	case d.opts.EasyTierLib != nil:
		err = supervisor.LibPreflight(d.opts.EasyTierLib, path)
	default:
		// The network's own core judges it: a 2.7 document fails the 2.6 core.
		coreBin, _ := d.binariesFor(p)
		if p.Mini && coreBin == "" {
			return errNoMini
		}
		err = supervisor.Preflight(ctx, coreBin, path, p.Mini)
	}
	if err != nil {
		return err
	}
	d.mu.Lock()
	running := e.running
	d.mu.Unlock()
	if !running {
		_, err := d.store.MarkApplied(id, rev)
		d.notify()
		return err
	}
	// Roll back to what the core runs now, which may not be confirmed (and
	// so not yet recorded as applied) when the user applies again quickly.
	prevRev := e.w.Status().Applied
	if prevRev == "" {
		prevRev = p.Applied
	}
	prevPath := ""
	if prevRev != "" {
		prevPath, _ = d.store.FrozenPath(id, prevRev)
	}
	return e.w.Apply(ctx, path, rev, prevPath, prevRev)
}

// lookup finds a network's worker and metadata.
func (d *Daemon) lookup(id string) (*workerEntry, profiles.Profile, *localapi.Response) {
	p, err := d.store.Get(id)
	if err != nil {
		r := failOf(err)
		return nil, p, &r
	}
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e == nil {
		r := localapi.Fail(localapi.CodeNotFound, "network not found")
		return nil, p, &r
	}
	return e, p, nil
}

// statuses returns every network's status, in store order.
func (d *Daemon) statuses() []localapi.NetworkStatus {
	var out []localapi.NetworkStatus
	for _, p := range d.store.List() {
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		s := e.w.Status()
		d.decorate(&s, p)
		out = append(out, s)
	}
	d.decorateOverlaps(out)
	return out
}

// decorate adds the store's view (name, intent, saved revision, document
// facts) to a worker status.
func (d *Daemon) decorate(s *localapi.NetworkStatus, p profiles.Profile) {
	s.ID, s.Name, s.Run = p.ID, p.Name, p.Run
	tailscale := p.EngineKind() == profiles.EngineTailscale
	s.Engine = string(p.EngineKind())
	s.Mini, s.ExitAutoRoute = p.Mini, !p.ExitAutoRouteOff
	if !tailscale {
		s.CoreRelease = d.coreRelease(p)
	}
	if s.State != localapi.StateStopped && s.State != localapi.StateStandby && d.dnsActive() && (!tailscale || s.Tailscale != nil && s.Tailscale.State == "Running") {
		if label := d.dnsLabel(p.ID); label != "" {
			s.DNSZone = dnsmanager.NetworkZone(label)
		}
	}
	if s.Applied == "" {
		s.Applied = p.Applied
	}
	if sum, ok := d.cachedDoc(p); ok {
		s.Saved = sum.rev
		if tailscale {
			s.CorePin = p.TailscaleCore
			if c, ok := d.workerTailscale(p.ID); ok {
				s.CoreRelease = c.Version
			}
			s.NoTUN = sum.noTUN
		} else {
			s.NetworkName, s.NoTUN, s.MagicDNSZone = sum.networkName, sum.noTUN, sum.magicDNSZone
			s.RelayDisabled = (sum.disableRelayData != nil && *sum.disableRelayData) ||
				(d.opts.Host == localapi.HostAndroid && sum.disableRelayData == nil)
		}
	}
	if d.isFusion() {
		// In Fusion Mode, reachability is determined by Fusion's single managed
		// ingress (Privileged TUN / Android VPN vs Desktop No-Privileges proxy),
		// not the per-network document's no_tun / mode flag.
		s.NoTUN = (!d.opts.Privileged && d.opts.Host != localapi.HostAndroid) || (p.Mini && d.opts.Host != localapi.HostAndroid)
	}
	if p.Run && s.State == localapi.StateStopped && s.Error == "" {
		d.mu.Lock()
		allowed := d.allowsRunningLocked()
		d.mu.Unlock()
		if !allowed {
			s.Error = ""
		} else if err := d.checkPrivilege(p.ID); err != nil {
			s.Error = err.Error()
		}
	}
}

func (d *Daemon) info(access localapi.Access) *localapi.Info {
	return &localapi.Info{
		Version:      d.opts.Version,
		Host:         d.opts.Host,
		Access:       access,
		StartedAt:    d.startedAt,
		Privileged:   d.opts.Privileged,
		NodeID:       d.localNodeID(),
		Fusion:       d.fusionStatus(),
		AppAssistant: d.appAssistantStatus(),
	}
}

// failOf maps store and worker errors to coded responses.
func failOf(err error) localapi.Response {
	var cfgErr *supervisor.ConfigError
	switch {
	case errors.Is(err, profiles.ErrNotFound):
		return localapi.Fail(localapi.CodeNotFound, "%s", err)
	case errors.Is(err, configdoc.ErrConflict):
		return localapi.Fail(localapi.CodeConflict, "%s", err)
	case errors.As(err, &cfgErr), configdoc.IsInvalid(err):
		return localapi.Fail(localapi.CodeInvalidConfig, "%s", supervisor.ScrubDetail(err.Error()))
	case errors.Is(err, errNeedsHelper):
		return localapi.Fail(localapi.CodeNeedsHelper, "%s", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "network_secret") {
		msg = supervisor.ScrubDetail(msg)
	}
	return localapi.Fail("", "%s", msg)
}

// handleCores answers the cores.* requests for EasyTier cores (full and
// mini).
func (d *Daemon) handleCores(ctx context.Context, req localapi.Request) localapi.Response {
	switch req.Type {
	case localapi.RequestCores:
		return localapi.Response{OK: true, Cores: d.coreList()}
	case localapi.RequestReleases:
		if d.opts.Cores == nil {
			return localapi.Fail("", "core management is not available")
		}
		kind, prefix := cores.KindFull, ""
		if req.Mini {
			kind, prefix = cores.KindMini, cores.MiniPrefix
		}
		rels, err := d.opts.Cores.ReleasesOf(ctx, kind, req.Pre)
		if err != nil {
			return failOf(err)
		}
		installed := map[string]bool{}
		for _, c := range d.opts.Cores.List() {
			installed[c.Tag] = true
		}
		man, _ := third_party.EasyTier()
		goos := d.goos()
		if d.opts.Cores.GOOS != "" {
			goos = d.opts.Cores.GOOS
		}
		var out []localapi.ReleaseInfo
		for _, r := range rels {
			isTested := man.IsTested(r.Tag, goos)
			if req.Mini {
				isTested = slices.Contains(man.MiniTested, r.Tag)
			}
			out = append(out, localapi.ReleaseInfo{Tag: r.Tag, Prerelease: r.Prerelease, Published: r.Published,
				Size: r.Size, Installed: installed[prefix+r.Tag], Tested: &isTested, Mini: req.Mini})
		}
		return localapi.Response{OK: true, Releases: out}
	case localapi.RequestCoreInstall:
		if d.opts.Cores == nil {
			return localapi.Fail("", "core management is not available")
		}
		kind := cores.KindFull
		if req.Mini {
			kind = cores.KindMini
		}
		rels, err := d.opts.Cores.ReleasesOf(ctx, kind, true)
		if err != nil {
			return failOf(err)
		}
		i := slices.IndexFunc(rels, func(r cores.Release) bool { return r.Tag == req.Tag })
		if i < 0 {
			return localapi.Fail(localapi.CodeNotFound, "no release %q for this platform", req.Tag)
		}
		if _, err := d.opts.Cores.Install(ctx, rels[i]); err != nil {
			return failOf(err)
		}
		if req.Mini {
			if err := d.refreshMini(ctx); err != nil {
				return failOf(err)
			}
		}
		return localapi.Response{OK: true, Cores: d.coreList()}
	case localapi.RequestCoreRemove:
		if d.opts.Cores == nil {
			return localapi.Fail("", "core management is not available")
		}
		d.mu.Lock()
		selected := d.settings.Core
		d.mu.Unlock()
		if strings.EqualFold(req.Tag, selected) {
			return localapi.Fail(localapi.CodeBusy, "the selected core cannot be removed")
		}
		for _, c := range d.coreList() {
			if strings.EqualFold(c.Tag, req.Tag) && (c.Tag != req.Tag || c.InUse && !c.Mini) {
				return localapi.Fail(localapi.CodeBusy, "choose the exact name of an unused core")
			}
		}
		if mc, ok := d.miniCore(); ok && mc.Tag == req.Tag && d.miniRunning() {
			return localapi.Fail(localapi.CodeBusy, "a network is running on this EasyTier mini; disconnect it first")
		}
		if err := d.opts.Cores.Remove(req.Tag); err != nil {
			return failOf(err)
		}
		if strings.HasPrefix(req.Tag, cores.MiniPrefix) {
			if err := d.refreshMini(ctx); err != nil {
				return failOf(err)
			}
		}
		return localapi.Response{OK: true, Cores: d.coreList()}
	}
	return localapi.Fail("", "unknown request %q", req.Type)
}

// coreLogs returns secret-scrubbed core.log tails (up to 30 lines / 4 KiB per
// network) for all stored networks, or for networkID when non-empty.
func (d *Daemon) coreLogs(networkID string) map[string][]string {
	if d.store == nil || d.opts.StateDir == "" {
		return nil
	}
	var ids []string
	if networkID != "" {
		if _, err := d.store.Get(networkID); err != nil {
			return nil
		}
		ids = []string{networkID}
	} else {
		for _, p := range d.store.List() {
			ids = append(ids, p.ID)
		}
	}
	var out map[string][]string
	for _, id := range ids {
		logPath := filepath.Join(d.opts.StateDir, "run", id, "core.log")
		lines := supervisor.ReadCoreLogTail(logPath, supervisor.DefaultCoreLogTailLines, supervisor.DefaultCoreLogTailBytes)
		if len(lines) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string][]string, len(ids))
		}
		out[id] = lines
	}
	return out
}

// canBuildTailscale reports whether Build here works where the daemon
// runs (macOS and Linux).
func canBuildTailscale() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }
