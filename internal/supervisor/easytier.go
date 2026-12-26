package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
)

// easyTier observes one process over pinned RPC or its companion CLI.
type easyTier struct {
	id        string
	core      string
	cli       coreadapter.CLI
	runDir    string
	observer  *coreadapter.Observer
	mini      bool
	extraArgs []string
	// privileged reports whether OS exit routes may be managed;
	// autoRoute is the network's automatic exit-route setting;
	// fusion reports Desktop Fusion Mode where netmux + daemon own exit routes.
	privileged   bool
	autoRoute    bool
	fusion       bool
	fusionExit   func() (routed, ipv6Bypassed bool, errMsg string)
	isGlobalExit func() bool
	exitMgr      *exitroute.Manager
	// underlay is Config.Underlay: other networks' addresses to bypass.
	underlay func() (peerURIs, remoteAddrs []string)
	logf     func(string, ...any)

	// applied is the running revision's summary (zero when stopped).
	applied configdoc.Summary
}

// etRound is one EasyTier round's raw data, kept for Finish.
type etRound struct {
	node    *coreadapter.NodeInfo
	pairs   []coreadapter.PeerRoutePair
	partial bool
}

// newEasyTier builds the EasyTier engine from a worker's configuration.
func newEasyTier(cfg Config) *easyTier {
	return &easyTier{
		id:           cfg.ID,
		core:         cfg.CoreBin,
		runDir:       cfg.Dir,
		cli:          coreadapter.CLI{Bin: cfg.CLIBin, RPC: cfg.RPC},
		mini:         cfg.Mini,
		extraArgs:    cfg.ExtraArgs,
		privileged:   cfg.Privileged,
		autoRoute:    cfg.ExitAutoRoute,
		fusion:       cfg.Fusion,
		fusionExit:   cfg.FusionExitState,
		isGlobalExit: cfg.IsGlobalExit,
		underlay:     cfg.Underlay,
		exitMgr: exitroute.NewManager(exitroute.ManagerConfig{
			NetworkID: cfg.ID,
			Dir:       cfg.Dir,
			Backend:   cfg.ExitBackend,
			Lease:     cfg.ExitLease,
			Now:       cfg.Now,
		}),
		logf: cfg.Logf,
	}
}

// Kind names the engine (EasyTier full and mini alike).
func (e *easyTier) Kind() string { return string(profiles.EngineEasyTier) }

// Binary is easytier-core.
func (e *easyTier) Binary() string { return e.core }

// usesBinaries checks the pair without changing the running adapter.
func (e *easyTier) usesBinaries(core, cli string) bool { return core == e.core && cli == e.cli.Bin }

// SetBinaries switches easytier-core and easytier-cli (another release).
func (e *easyTier) SetBinaries(core, cli string) error {
	e.observer.Close()
	e.observer = nil
	e.core, e.cli.Bin = core, cli
	return nil
}

// Preflight runs Preflight with this engine's core.
func (e *easyTier) Preflight(ctx context.Context, path string) error {
	return Preflight(ctx, e.core, path, e.mini)
}

// Prepare leaves system adapters and shared driver packages untouched.
func (e *easyTier) Prepare(string) error { return nil }

// Args are the core's arguments for a run file: EasyTier mini takes the
// file alone; the full core gets its explicit portal, error-only console
// logging and the extra arguments.
func (e *easyTier) Args(path string) []string {
	if e.mini {
		return []string{"-c", path}
	}
	return append([]string{"-c", path, "--rpc-portal", e.cli.RPC, "--console-log-level", "error"}, e.extraArgs...)
}

// observerRelease recognizes the daemon's bundled pair or a matching official installation.
// PATH lookups, custom overrides and ambiguous metadata keep the CLI collector.
func (e *easyTier) observerRelease() string {
	if !filepath.IsAbs(e.core) || !filepath.IsAbs(e.cli.Bin) {
		return ""
	}
	dir := filepath.Dir(e.core)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	c := cores.Core{Dir: dir, Source: cores.SourceBundled}
	if exe, err := os.Executable(); err != nil || filepath.Dir(exe) != dir {
		run := filepath.Dir(e.runDir)
		if !filepath.IsAbs(run) || filepath.Base(run) != "run" || filepath.Dir(dir) != filepath.Join(filepath.Dir(run), "cores") {
			return ""
		}
		path := filepath.Join(dir, "core.json")
		const limit = 16 << 10
		if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
			return ""
		}
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil || len(data) > limit {
			return ""
		}
		c = cores.Core{}
		if json.Unmarshal(data, &c) != nil || c.Source != cores.SourceOfficial || c.Pre || c.Tag != filepath.Base(dir) {
			return ""
		}
		c.Dir = dir
		tag := c.Release()
		if c.Kind == cores.KindMini {
			tag = cores.MiniPrefix + tag
		}
		if tag != c.Tag {
			return ""
		}
	}
	if c.Kind != cores.KindFull && c.Kind != cores.KindMini || e.mini != (c.Kind == cores.KindMini) {
		return ""
	}
	core, cli := c.Binaries()
	if !e.usesBinaries(core, cli) {
		return ""
	}
	for _, path := range []string{core, cli} {
		if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
			return ""
		}
	}
	return c.Release()
}

// Started records the summary of what the core runs (exit nodes as the
// computer's choice projected them, no_tun).
func (e *easyTier) Started(path string) {
	e.observer.Close()
	e.observer = coreadapter.NewObserver(e.cli.RPC, e.observerRelease(), e.mini)
	e.applied = configdoc.Summary{}
	if text, err := os.ReadFile(path); err == nil {
		if sum, err := configdoc.Parse(string(text)); err == nil {
			e.applied = sum
		}
	}
}

// Stopped withdraws exit routes and forgets the revision.
func (e *easyTier) Stopped() {
	e.observer.Close()
	e.observer = nil
	_ = e.exitMgr.Clear()
	e.applied = configdoc.Summary{}
}

// Withdraw drops the process connection and removes managed exit routes.
func (e *easyTier) Withdraw() {
	e.observer.Close()
	_ = e.exitMgr.Clear()
}

// SetExitAutoRoute updates whether OS exit routes are managed when
// exit_nodes are configured.
func (e *easyTier) SetExitAutoRoute(on bool) { e.autoRoute = on }

// Observe collects the node and verbose peer projection for one round.
// Notes: the node's raw TOML (with the network secret) is dropped at once.
func (e *easyTier) Observe(ctx context.Context, starting bool) Round {
	return e.observe(ctx, starting, true)
}

// collect falls back only on a confirmed version mismatch, once per process lifetime.
// Transport and decoding errors never spawn additional CLI probes.
func (e *easyTier) collect(ctx context.Context) (*coreadapter.NodeInfo, []coreadapter.PeerRoutePair, error, error) {
	if e.observer != nil {
		node, pairs, err, perr := e.observer.Observe(ctx)
		if !errors.Is(err, coreadapter.ErrRPCVersion) {
			return node, pairs, err, perr
		}
		e.observer.Close()
		e.observer = nil
	}
	node, err := e.cli.Node(ctx)
	if err != nil {
		return nil, nil, err, nil
	}
	node.Config = ""
	pairs, perr := e.cli.PeersVerbose(ctx)
	return node, pairs, nil, perr
}

// observe keeps health and routes current without building unused chart samples.
func (e *easyTier) observe(ctx context.Context, starting, traffic bool) Round {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	node, pairs, err, perr := e.collect(qctx)
	cancel()
	return e.observation(node, pairs, err, perr, starting, traffic)
}

// observation separates an answered node query from a complete network sample.
func (e *easyTier) observation(node *coreadapter.NodeInfo, pairs []coreadapter.PeerRoutePair, err, perr error, starting, traffic bool) Round {
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning},
	}
	// The CLI can also report that the original instance is no longer unique or present.
	switch coreadapter.KindOf(perr) {
	case coreadapter.ErrNoInstances, coreadapter.ErrMultiInstance:
		node, pairs, err, perr = nil, nil, perr, nil
	}
	if node != nil && (perr != nil || pairs == nil) {
		if perr != nil && e.logf != nil {
			e.logf("network %s: peer query: %s", e.id, coreadapter.KindOf(perr).String())
		}
		// A follow-up timeout does not establish that the answering core is unresponsive.
		r.Core.Level, r.Core.Cause, r.Core.Reason = health.LevelUnknown, health.CauseCollector, "collector-peers"
		r.Instance = r.Core
		r.Answered = true
		r.data = etRound{node: node, partial: true}
		return r
	}
	observeCore(&r.Core, &r.Instance, node, pairs, err, starting)
	r.Answered = node != nil
	r.Counted = traffic && node != nil && pairs != nil
	if r.Counted {
		r.Conns = connSamples(pairs)
	}
	r.data = etRound{node: node, pairs: pairs}
	return r
}

// Finish publishes current facts and syncs exit routes only with a complete peer sample.
func (e *easyTier) Finish(r *Round, run, alive bool) {
	if !run || !alive {
		_ = e.exitMgr.Clear()
		return
	}
	d, _ := r.data.(etRound)
	if d.node != nil {
		var exitSt *localapi.ExitNodeStatus
		var activeIP string
		if !d.partial {
			exitSt, activeIP = e.evaluateExitNode(d.node, d.pairs, run)
		} else if !e.autoRoute || e.isGlobalExit != nil && !e.isGlobalExit() {
			// Explicit policy changes still withdraw routes without peer evidence.
			_ = e.exitMgr.Clear()
		}
		r.Facts = Facts{
			Hostname:    d.node.Hostname,
			VirtualIPv4: d.node.IPv4Addr,
			CoreVersion: d.node.Version,
			NATType:     d.node.STUNInfo.UDPNATType.String(),
			PeerCount:   remotePeers(d.node, d.pairs),
			Exit:        exitSt,
		}
		r.Detail = detailOf(d.node, d.pairs, activeIP)
	}
}

// observeCore maps one query round to the core and instance observations.
// Inputs: starting is true inside the startup window, where an unreachable
// portal means "starting", not a fault.
func observeCore(coreObs, instObs *health.Observation, node *coreadapter.NodeInfo, pairs []coreadapter.PeerRoutePair, err error, starting bool) {
	if err != nil {
		kind := coreadapter.KindOf(err)
		if starting && kind != coreadapter.ErrUnavailable && kind != coreadapter.ErrParse && kind != coreadapter.ErrTimeout {
			// A core that just started answers nothing useful yet.
			coreObs.Lifecycle, coreObs.Level, coreObs.Cause, coreObs.Reason = health.LifecycleStarting, health.LevelDegraded, health.CauseAwaiting, "starting"
			instObs.Level, instObs.Reason = health.LevelUnknown, "core-starting"
			return
		}
		switch kind {
		case coreadapter.ErrTimeout:
			coreObs.Level, coreObs.Cause, coreObs.Reason = health.LevelFailed, health.CauseUnresponsive, "rpc-timeout"
		case coreadapter.ErrRPCUnreachable, coreadapter.ErrNoInstances:
			reason := "rpc-unreachable"
			if coreadapter.KindOf(err) == coreadapter.ErrNoInstances {
				reason = "no-instances"
			}
			if starting {
				coreObs.Lifecycle, coreObs.Level, coreObs.Cause, coreObs.Reason = health.LifecycleStarting, health.LevelDegraded, health.CauseAwaiting, "starting"
			} else {
				coreObs.Level, coreObs.Cause, coreObs.Reason = health.LevelFailed, health.CauseLocalFault, reason
			}
		default:
			coreObs.Level, coreObs.Cause, coreObs.Reason = health.LevelUnknown, health.CauseCollector, "collector-"+coreadapter.KindOf(err).String()
		}
		coreObs.Detail = ScrubDetail(err.Error())
		instObs.Level, instObs.Reason = health.LevelUnknown, "core-not-answering"
		return
	}
	coreObs.Level = health.LevelHealthy
	switch {
	case node.IPv4Addr == "":
		instObs.Level, instObs.Cause, instObs.Reason = health.LevelDegraded, health.CauseAwaiting, "awaiting-address"
	case remotePeers(node, pairs) == 0:
		instObs.Level, instObs.Cause, instObs.Reason = health.LevelDegraded, health.CauseAwaiting, "no-peers"
	default:
		instObs.Level = health.LevelHealthy
	}
}

// Preflight checks a configuration without starting a network: the values
// the core refuses without a reason (configdoc.Parse), then
// `easytier-core --check-config -c path`, which EasyTier mini (mini) does
// not have: a mini network that fails to load stops at start instead, and
// the confirmation window returns it to its previous revision.
// Returns: a *ConfigError when either rejects it.
func Preflight(ctx context.Context, coreBin, path string, mini bool) error {
	if text, err := os.ReadFile(path); err == nil {
		if _, err := configdoc.Parse(string(text)); err != nil {
			return &ConfigError{Detail: ScrubDetail(err.Error())}
		}
	}
	if mini {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, coreBin, "--check-config", "-c", path).CombinedOutput()
	if err != nil {
		detail := firstLine(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return &ConfigError{Detail: ScrubDetail(detail)}
	}
	return nil
}

// ConfigError reports a revision the core refuses.
type ConfigError struct{ Detail string }

func (e *ConfigError) Error() string { return "the core rejected the configuration: " + e.Detail }

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	return s
}

// evaluateExitNode matches configured exit_nodes against online peers,
// synchronizes managed split default routes when permitted, and returns
// the resulting ExitNodeStatus and active exit peer IPv4.
func (e *easyTier) evaluateExitNode(node *coreadapter.NodeInfo, pairs []coreadapter.PeerRoutePair, run bool) (*localapi.ExitNodeStatus, string) {
	cfgExits := e.applied.ExitNodes
	if e.isGlobalExit != nil && !e.isGlobalExit() {
		// Exit nodes projected solely for custom DNS must never install global
		// OS exit routes or display global exit badges.
		cfgExits = nil
	}
	acting := e.applied.EnableExitNode && !e.mini
	if len(cfgExits) == 0 {
		if err := e.exitMgr.Clear(); err != nil {
			return &localapi.ExitNodeStatus{ActingAsExit: acting, State: localapi.ExitNodeRouteFailed, Error: ScrubDetail(err.Error())}, ""
		}
		if acting {
			return &localapi.ExitNodeStatus{ActingAsExit: true, AutoRoute: e.fusion && e.privileged || !e.fusion && e.autoRoute}, ""
		}
		return nil, ""
	}
	noTUN := e.applied.NoTun

	var activePeer *coreadapter.PeerRoutePair
	var activeIP string
	for _, want := range cfgExits {
		for i := range pairs {
			p := &pairs[i]
			if p.Route.PeerID == node.PeerID || p.Route.IPv4Addr == nil {
				continue
			}
			ip := p.Route.IPv4Addr.IPv4().String()
			if ip == want {
				activePeer = p
				activeIP = ip
				break
			}
		}
		if activePeer != nil {
			break
		}
	}

	var syncOut exitroute.SyncOutput
	if e.fusion {
		// In Desktop Fusion Mode, EasyTier runs in userspace (no_tun) behind
		// EasyTier-MyGo's Fusion TUN / proxy; the daemon manages split defaults.
		if err := e.exitMgr.Clear(); err != nil {
			syncOut.Error = err.Error()
		} else if e.privileged && e.fusionExit != nil {
			syncOut.SystemRouted, syncOut.IPv6Bypassed, syncOut.Error = e.fusionExit()
		}
	} else {
		var remoteAddrs []string
		for _, p := range pairs {
			for _, c := range p.Peer.Conns {
				if c.IsClosed {
					continue
				}
				if c.Tunnel.ResolvedRemoteAddr != nil && c.Tunnel.ResolvedRemoteAddr.URL != "" {
					remoteAddrs = append(remoteAddrs, c.Tunnel.ResolvedRemoteAddr.URL)
				} else if c.Tunnel.RemoteAddr != nil && c.Tunnel.RemoteAddr.URL != "" {
					remoteAddrs = append(remoteAddrs, c.Tunnel.RemoteAddr.URL)
				}
			}
		}

		peerURIs := e.applied.PeerURIs
		if e.underlay != nil && len(cfgExits) > 0 && e.autoRoute && e.privileged {
			uris, addrs := e.underlay()
			peerURIs = append(slices.Clone(peerURIs), uris...)
			remoteAddrs = append(remoteAddrs, addrs...)
		}

		tunPfx, _ := netip.ParsePrefix(node.IPv4Addr)
		syncOut = e.exitMgr.Sync(exitroute.SyncInput{
			Active:          run && !e.mini && !noTUN && len(cfgExits) > 0,
			Mini:            e.mini,
			NoTUN:           noTUN,
			Privileged:      e.privileged,
			AutoRoute:       e.autoRoute,
			TUNPrefix:       tunPfx,
			ConfiguredExits: cfgExits,
			ExitPeerOnline:  activePeer != nil,
			PeerURIs:        peerURIs,
			RemoteAddrs:     remoteAddrs,
		})
	}

	autoRoute := e.autoRoute
	if e.fusion {
		autoRoute = e.privileged
	}
	st := &localapi.ExitNodeStatus{
		Configured:   slices.Clone(cfgExits),
		ActingAsExit: acting,
		AutoRoute:    autoRoute,
		SystemRouted: syncOut.SystemRouted,
		IPv6Bypassed: syncOut.IPv6Bypassed,
		Error:        ScrubDetail(syncOut.Error),
	}
	if activePeer != nil {
		st.ActiveIP = activeIP
		st.ActiveHostname = activePeer.Route.Hostname
		for _, pub := range activePeer.Route.STUNInfo.PublicIP {
			if addr, err := netip.ParseAddr(pub); err == nil && addr.Is4() {
				st.ActivePublicIP = addr.String()
				break
			}
		}
		if st.ActivePublicIP == "" && len(activePeer.Route.STUNInfo.PublicIP) > 0 {
			st.ActivePublicIP = activePeer.Route.STUNInfo.PublicIP[0]
		}
	}
	switch {
	case e.mini:
		st.State = localapi.ExitNodeMini
	case !e.fusion && noTUN:
		st.State = localapi.ExitNodeNoTUN
	case activePeer == nil:
		st.State = localapi.ExitNodePeerOffline
	case e.fusion && !e.privileged:
		// Desktop No-Privileges Fusion Mode routes exit traffic through the
		// Fusion SOCKS5/HTTP proxy rather than OS split routes.
		st.State = localapi.ExitNodeActive
	case syncOut.SystemRouted:
		st.State = localapi.ExitNodeActive
	case syncOut.Conflict:
		st.State = localapi.ExitNodeConflict
	case syncOut.Error != "":
		st.State = localapi.ExitNodeRouteFailed
	default:
		st.State = localapi.ExitNodeNoRoute
	}
	return st, activeIP
}

// remotePeers counts the addressable remote nodes in the network, excluding
// the local node and synthetic addressless overlay routing peers (v2.7.2 DERP).
func remotePeers(node *coreadapter.NodeInfo, pairs []coreadapter.PeerRoutePair) int {
	n := 0
	for _, p := range pairs {
		if p.Route.PeerID != node.PeerID && !p.Route.FeatureFlag.IsOverlay() {
			n++
		}
	}
	return n
}

// detailOf builds the peer list (local node first) from one round; the
// worker stamps its sample time.
func detailOf(node *coreadapter.NodeInfo, pairs []coreadapter.PeerRoutePair, activeExitIP string) localapi.NetworkDetail {
	d := localapi.NetworkDetail{
		Listeners:  node.Listeners,
		ProxyCIDRs: node.ProxyCIDRs,
		PublicIPs:  node.STUNInfo.PublicIP,
	}
	d.Peers = append(d.Peers, localapi.PeerInfo{Hostname: node.Hostname, IPv4: node.IPv4Addr, Local: true,
		NATType: node.STUNInfo.UDPNATType.String(), Version: node.Version, Subnets: node.ProxyCIDRs})
	for _, p := range pairs {
		if p.Route.PeerID == node.PeerID || p.Route.FeatureFlag.IsOverlay() {
			continue
		}
		pi := localapi.PeerInfo{
			Hostname: p.Route.Hostname,
			Cost:     int(p.Route.Cost),
			Direct:   len(p.Peer.Conns) > 0,
			NATType:  p.Route.STUNInfo.UDPNATType.String(),
			Version:  p.Route.Version,
			Subnets:  p.Route.ProxyCIDRs,

			PublicServer: p.Route.FeatureFlag.Bool("is_public_server"),
		}
		if p.Route.IPv6Addr != nil {
			if ad := p.Route.IPv6Addr.IPv6(); !ad.IsUnspecified() {
				pi.IPv6 = ad.String()
			}
		}
		if p.Route.IPv4Addr != nil {
			pi.IPv4 = p.Route.IPv4Addr.String()
			if activeExitIP != "" && p.Route.IPv4Addr.IPv4().String() == activeExitIP {
				pi.ExitNode = true
			}
		}
		var lat, loss float64
		open := 0
		for _, c := range p.Peer.Conns {
			if c.IsClosed {
				continue
			}
			open++
			ci := localapi.ConnInfo{Tunnel: c.Tunnel.TunnelType, LatencyMS: float64(c.Stats.LatencyUS) / 1000,
				LossRate: c.LossRate, RxBytes: uint64(c.Stats.RxBytes), TxBytes: uint64(c.Stats.TxBytes)}
			if c.Tunnel.LocalAddr != nil {
				ci.Local = c.Tunnel.LocalAddr.URL
			}
			if c.Tunnel.ResolvedRemoteAddr != nil && c.Tunnel.ResolvedRemoteAddr.URL != "" {
				ci.Remote = c.Tunnel.ResolvedRemoteAddr.URL
			} else if c.Tunnel.RemoteAddr != nil {
				ci.Remote = c.Tunnel.RemoteAddr.URL
			}
			pi.Conns = append(pi.Conns, ci)
			pi.RxBytes += uint64(c.Stats.RxBytes)
			pi.TxBytes += uint64(c.Stats.TxBytes)
			lat += ci.LatencyMS
			loss += c.LossRate
			if pi.Tunnel == "" {
				pi.Tunnel = c.Tunnel.TunnelType
			}
		}
		if open > 0 {
			pi.LatencyMS, pi.LossRate = lat/float64(open), loss/float64(open)
		} else {
			pi.LatencyMS = float64(p.Route.PathLatency)
		}
		d.Peers = append(d.Peers, pi)
	}
	return d
}

// connSamples are the traffic counters of the peers' open connections.
func connSamples(pairs []coreadapter.PeerRoutePair) []telemetry.ConnSample {
	var out []telemetry.ConnSample
	for _, p := range pairs {
		for _, c := range p.Peer.Conns {
			if c.IsClosed {
				continue
			}
			out = append(out, telemetry.ConnSample{ConnID: c.ConnID, PeerID: c.PeerID,
				RxBytes: uint64(c.Stats.RxBytes), TxBytes: uint64(c.Stats.TxBytes), RxPackets: uint64(c.Stats.RxPackets), TxPackets: uint64(c.Stats.TxPackets)})
		}
	}
	return out
}
