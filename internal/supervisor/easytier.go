package supervisor

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
)

// easyTier is the EasyTier engine: easytier-core checked through
// easytier-cli, with OS exit routes for exit_nodes.
type easyTier struct {
	id        string
	dir       string
	core      string
	cli       coreadapter.CLI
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
	// lastHealSize and lastHealMod prevent stale core.log Wintun errors from
	// repeatedly triggering DriverStore cleanup across unrelated restarts.
	lastHealSize int64
	lastHealMod  time.Time
}

// etRound is one EasyTier round's raw data, kept for Finish.
type etRound struct {
	node  *coreadapter.NodeInfo
	pairs []coreadapter.PeerRoutePair
}

// newEasyTier builds the EasyTier engine from a worker's configuration.
func newEasyTier(cfg Config) *easyTier {
	return &easyTier{
		id:           cfg.ID,
		dir:          cfg.Dir,
		core:         cfg.CoreBin,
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
	e.core, e.cli.Bin = core, cli
	return nil
}

// Preflight runs Preflight with this engine's core.
func (e *easyTier) Preflight(ctx context.Context, path string) error {
	return Preflight(ctx, e.core, path, e.mini)
}

// Prepare cleans up broken Windows Wintun PnP device nodes (and stale
// DriverStore wintun.inf packages when a fresh core.log shows a Wintun
// adapter setup failure) right before starting a privileged non-Fusion TUN core.
func (e *easyTier) Prepare(path string) error {
	if !e.privileged || e.fusion {
		return nil
	}
	noTUN := false
	if text, err := os.ReadFile(path); err == nil {
		if sum, err := configdoc.Parse(string(text)); err == nil {
			noTUN = sum.NoTun
		}
	}
	if noTUN {
		return nil
	}
	forceDriverStore := false
	if e.dir != "" {
		logPath := filepath.Join(e.dir, "core.log")
		if fi, err := os.Stat(logPath); err == nil && fi.Size() > 0 && time.Since(fi.ModTime()) < 5*time.Minute {
			if fi.Size() != e.lastHealSize || !fi.ModTime().Equal(e.lastHealMod) {
				lines := ReadCoreLogTail(logPath, DefaultCoreLogTailLines, DefaultCoreLogTailBytes)
				if IsWintunSetupError(strings.Join(lines, "\n")) {
					forceDriverStore = true
					e.lastHealSize = fi.Size()
					e.lastHealMod = fi.ModTime()
				}
			}
		}
	}
	HealBrokenWintun(e.privileged, forceDriverStore, e.logf)
	return nil
}

// Args are the core's arguments for a run file: EasyTier mini takes the
// file alone; the full core gets its explicit portal, error-only console
// logging and the extra arguments.
func (e *easyTier) Args(path string) []string {
	if e.mini {
		return []string{"-c", path}
	}
	return append([]string{"-c", path, "--rpc-portal", e.cli.RPC, "--console-log-level", "error"}, e.extraArgs...)
}

// Started records the summary of what the core runs (exit nodes as the
// computer's choice projected them, no_tun).
func (e *easyTier) Started(path string) {
	e.applied = configdoc.Summary{}
	if text, err := os.ReadFile(path); err == nil {
		if sum, err := configdoc.Parse(string(text)); err == nil {
			e.applied = sum
		}
	}
}

// Stopped withdraws exit routes and forgets the revision.
func (e *easyTier) Stopped() {
	_ = e.exitMgr.Clear()
	e.applied = configdoc.Summary{}
}

// Withdraw removes managed exit routes.
func (e *easyTier) Withdraw() { _ = e.exitMgr.Clear() }

// SetExitAutoRoute updates whether OS exit routes are managed when
// exit_nodes are configured.
func (e *easyTier) SetExitAutoRoute(on bool) { e.autoRoute = on }

// Observe runs one `node` and one `-v peer` query.
// Notes: the node's raw TOML (with the network secret) is dropped at once.
func (e *easyTier) Observe(ctx context.Context, starting bool) Round {
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning},
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	node, err := e.cli.Node(qctx)
	var pairs []coreadapter.PeerRoutePair
	if err == nil {
		node.Config = "" // raw TOML with the network secret: never kept
		var perr error
		if pairs, perr = e.cli.PeersVerbose(qctx); perr != nil {
			// The core answered; only the peer list is unreadable, which
			// is a collector problem and never a core fault.
			pairs = nil
			e.logf("network %s: peer query: %v", e.id, perr)
		}
	}
	cancel()
	observeCore(&r.Core, &r.Instance, node, pairs, err, starting)
	r.Answered = node != nil
	r.Counted = node != nil && pairs != nil
	r.Conns = connSamples(pairs)
	r.data = etRound{node: node, pairs: pairs}
	return r
}

// Finish syncs exit routes for an answered round and fills its facts and
// peer list; a network that stopped or whose core is gone loses its routes.
func (e *easyTier) Finish(r *Round, run, alive bool) {
	d, _ := r.data.(etRound)
	if run && d.node != nil {
		exitSt, activeIP := e.evaluateExitNode(d.node, d.pairs, run)
		r.Facts = Facts{
			Hostname:    d.node.Hostname,
			VirtualIPv4: d.node.IPv4Addr,
			CoreVersion: d.node.Version,
			NATType:     d.node.STUNInfo.UDPNATType.String(),
			PeerCount:   remotePeers(d.node, d.pairs),
			Exit:        exitSt,
		}
		r.Detail = detailOf(d.node, d.pairs, activeIP)
	} else if !run || !alive {
		_ = e.exitMgr.Clear()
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
		_ = e.exitMgr.Clear()
		if e.privileged && e.fusionExit != nil {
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

	if len(cfgExits) == 0 && !acting {
		return nil, ""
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
	case len(cfgExits) == 0:
		st.State = localapi.ExitNodeNone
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
