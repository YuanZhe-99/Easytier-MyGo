// Package appbridge implements EasyTier-MyGo's "App Network Assistant"
// (mygo-netbridge/v1) server for sibling MyGo applications across Desktop
// (bridge.sock) and Android (Binder Os.socketpair FDs).
//
// Security boundary: appbridge is strictly isolated from ctl.sock. It exposes
// only read-only network/peer snapshots (using non-reversible PublicNetID),
// local service registration, standby keep-awake leases, hijacked SOCKS5
// TCP+UDP streams, and inbound virtual stream forwarding. It never exposes
// network_secret, raw TOML configs, tailscaled.state, private keys, or NetKey
// HMAC material, and never allows configuration or daemon mutations.
package appbridge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

const (
	watchCoalesceInterval  = 500 * time.Millisecond
	resolveRefreshCooldown = 10 * time.Second
	maxServicesPerConn     = 16
	maxWaitersPerPort      = 16
)

// NetworkSnapshot is a strictly secret-free summary of one hub overlay network.
// MagicDNSDomain and ScopedDomain carry this node's complete connectable host
// FQDNs (for example "workstation.tail12345.ts.net", "workstation.et.net", or
// "workstation.home.mygo.internal"), or "" when unavailable — never bare zone
// suffixes.
type NetworkSnapshot struct {
	ID             string
	Kind           string
	Name           string
	PublicNetID    string
	Connected      bool
	SelfIPv4       string
	SelfIPv6       string
	MagicDNSDomain string
	ScopedDomain   string
	PeerCount      int
}

// PeerSnapshot is a secret-free summary of one overlay peer visible across
// active networks.
type PeerSnapshot struct {
	NodeID           string
	ComputerID       string
	DisplayName      string
	Hostname         string
	Platform         string
	SameHostVerified bool
	IPv4s            []string
	IPv6s            []string
	ScopedDomain     string
	NetworkIDs       []string
	PublicNetIDs     []string
	RTTMs            int
	Services         []localapi.PeerService
}

// RuntimeState describes the daemon's current identity, mode, and dataplane.
type RuntimeState struct {
	Enabled                bool
	NodeID                 string
	HelperEnabled          bool
	NetworkMode            string
	Dataplane              localapi.AppDataplane
	AndroidUserspaceHub    bool
	VPNRevokedFallback     bool
	PowerTier              localapi.PowerTier
	SupportsInboundForward bool
	Socks5Addr             string
	DNSAddr                string
}

// Provider supplies secret-free daemon state and dataplane hooks to Hub.
type Provider interface {
	RuntimeState() RuntimeState
	Networks() []NetworkSnapshot
	Peers() []PeerSnapshot
	CallerRouted(caller bridge.Caller) bool
	ServeSOCKS5(ctx context.Context, caller bridge.Caller, conn net.Conn) error
	BindInboundTCP(port uint16, fn func(conn net.Conn, remote netip.AddrPort)) error
	OnStateChanged()
}

// PeerRefresher is an optional Provider extension supporting bounded on-demand
// active samehost (TCP 25880) discovery sweeps during Resolve.
type PeerRefresher interface {
	RefreshPeers(ctx context.Context, force bool)
}

// registeredService records one active service registration together with a
// monotonic registration sequence so newer sessions supersede stale ports for
// the same (AppID, Service).
type registeredService struct {
	reg bridge.ServiceRegistration
	seq uint64
}

// connState tracks the services and standby lease owned by one bridge connection.
type connState struct {
	id          string
	caller      bridge.Caller
	appID       string
	appName     string
	connectedAt time.Time
	services    []registeredService
	lease       *bridge.LeaseRequest
}

// acceptWaiter represents one pending OpListenAccept connection waiting for an
// inbound virtual TCP stream on a registered port.
type acceptWaiter struct {
	connID  string
	req     bridge.ListenRequest
	conn    net.Conn
	deliver chan inboundDelivery
}

// inboundDelivery hands an accepted virtual TCP connection from UserspaceStack
// to a waiting HandleListenAccept goroutine and tracks splice completion.
type inboundDelivery struct {
	remoteConn net.Conn
	remoteAddr netip.AddrPort
	done       chan struct{}
}

// Hub implements bridge.Handler and manages desktop bridge.sock lifecycle,
// Android FD connections, service registrations, standby leases, watch streams,
// and inbound virtual stream forwarding.
type Hub struct {
	provider Provider
	logf     func(string, ...any)

	enabled atomic.Bool

	mu         sync.Mutex
	server     *bridge.Server
	ln         net.Listener
	lnCancel   context.CancelFunc
	lnDone     chan struct{}
	socketPath string
	listenErr  string

	conns     map[string]*connState
	acceptors map[uint16][]*acceptWaiter
	boundPort map[uint16]bool
	watchers  map[uint64]chan struct{}
	watchSeq  uint64
	regSeq    uint64

	lastForceRefresh time.Time
	resolveCooldown  time.Duration // optional test override; 0 uses resolveRefreshCooldown
	watchCoalesce    time.Duration // optional test override; 0 uses watchCoalesceInterval
}

// New constructs a Hub backed by provider and peer authorization perms.
// Inputs: provider supplies secret-free runtime snapshots and dataplane hooks;
// perms configures desktop AF_UNIX peer checks; logf receives non-secret logs.
// Returns: a ready Hub (initially enabled).
func New(provider Provider, perms localipc.Permissions, logf func(string, ...any)) *Hub {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	h := &Hub{
		provider:  provider,
		logf:      logf,
		conns:     map[string]*connState{},
		acceptors: map[uint16][]*acceptWaiter{},
		boundPort: map[uint16]bool{},
		watchers:  map[uint64]chan struct{}{},
	}
	h.enabled.Store(true)
	h.server = bridge.NewServer(h, perms)
	return h
}

// SetEnabled enables or disables serving bridge requests. Disabling does not
// destroy the Hub instance; callers should pair with StopListener / StartListener
// on desktop.
func (h *Hub) SetEnabled(on bool) {
	if h.enabled.Swap(on) != on {
		h.Notify()
	}
}

// Enabled reports whether the App Network Assistant is currently enabled.
func (h *Hub) Enabled() bool { return h.enabled.Load() }

// StartListener opens opts.Path (desktop bridge.sock) and begins serving
// authenticated connections until StopListener or ctx cancellation.
// Side effects: creates and secures opts.Path via MyGo-Helper/localipc.
func (h *Hub) StartListener(ctx context.Context, opts bridge.ListenOptions) error {
	h.mu.Lock()
	if h.ln != nil {
		h.mu.Unlock()
		return nil
	}
	h.socketPath = opts.Path
	h.mu.Unlock()

	ln, err := bridge.Listen(opts)
	if err != nil {
		h.mu.Lock()
		h.listenErr = err.Error()
		h.mu.Unlock()
		h.Notify()
		return err
	}

	lctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	h.mu.Lock()
	h.ln = ln
	h.lnCancel = cancel
	h.lnDone = done
	h.socketPath = opts.Path
	h.listenErr = ""
	srv := h.server
	h.mu.Unlock()

	go func() {
		defer close(done)
		if err := srv.Serve(lctx, ln); err != nil && lctx.Err() == nil {
			h.logf("appbridge: serve stopped: %v", err)
		}
	}()
	h.Notify()
	return nil
}

// StopListener closes the active desktop bridge.sock listener, waits for its
// serve loop to exit, and removes the socket file cleanly.
func (h *Hub) StopListener() {
	h.mu.Lock()
	ln := h.ln
	cancel := h.lnCancel
	done := h.lnDone
	sock := h.socketPath
	h.ln = nil
	h.lnCancel = nil
	h.lnDone = nil
	h.listenErr = ""
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if done != nil {
		<-done
	}
	if sock != "" {
		_ = os.Remove(sock)
	}
	h.Notify()
}

// ServeConn serves a single pre-authenticated bridge connection (used by
// Android Binder Os.socketpair FDs and in-process tests).
func (h *Hub) ServeConn(ctx context.Context, conn net.Conn, caller bridge.Caller) {
	h.mu.Lock()
	srv := h.server
	h.mu.Unlock()
	srv.ServeConn(ctx, conn, caller)
}

// Notify wakes all active bridge.watch streams (coalesced).
func (h *Hub) Notify() {
	h.mu.Lock()
	for _, ch := range h.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.mu.Unlock()
}

// HasActiveLeases reports whether at least one sibling application currently
// holds a standby keep-awake lease (prevents Android StateStandby sleep).
func (h *Hub) HasActiveLeases() bool {
	return h.ActiveLeaseCount() > 0
}

// HasRegisteredServices reports whether at least one sibling application
// currently advertises a registered local service (used for Android Tier-2
// PassiveInbound mode).
func (h *Hub) HasRegisteredServices() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled.Load() {
		return false
	}
	for _, cs := range h.conns {
		if len(cs.services) > 0 {
			return true
		}
	}
	return false
}

// HasWatchers reports whether at least one sibling application currently holds
// an active OpWatch stream.
func (h *Hub) HasWatchers() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.watchers) > 0
}

// ServiceProxyPorts returns the currently registered dynamic TCP service ports
// mapped to whether Android Mode A (tun0 active) should also tap that port
// through UserspaceStack (true when the owning caller is not routed by tun0).
func (h *Hub) ServiceProxyPorts() map[uint16]bool {
	h.mu.Lock()
	if !h.enabled.Load() || len(h.conns) == 0 {
		h.mu.Unlock()
		return nil
	}
	type svcKey struct {
		appID   string
		service string
	}
	type latestEntry struct {
		reg    bridge.ServiceRegistration
		caller bridge.Caller
		seq    uint64
	}
	latest := map[svcKey]latestEntry{}
	for _, cs := range h.conns {
		for _, rs := range cs.services {
			k := svcKey{appID: rs.reg.AppID, service: rs.reg.Service}
			if prev, ok := latest[k]; !ok || rs.seq > prev.seq {
				latest[k] = latestEntry{reg: rs.reg, caller: cs.caller, seq: rs.seq}
			}
		}
	}
	h.mu.Unlock()

	var out map[uint16]bool
	for _, ent := range latest {
		if ent.reg.Port == 0 || ent.reg.Port == samehost.Port || !serviceUsesTCP(ent.reg.Protos) {
			continue
		}
		tapModeA := !h.provider.CallerRouted(ent.caller)
		if out == nil {
			out = map[uint16]bool{}
		}
		if prev, exists := out[ent.reg.Port]; !exists || tapModeA {
			out[ent.reg.Port] = prev || tapModeA
		}
	}
	return out
}

// serviceUsesTCP reports whether protos includes TCP (empty defaults to TCP).
func serviceUsesTCP(protos []string) bool {
	if len(protos) == 0 {
		return true
	}
	for _, p := range protos {
		if strings.EqualFold(strings.TrimSpace(p), "tcp") {
			return true
		}
	}
	return false
}

// ActiveLeaseCount returns the number of active standby keep-awake leases.
func (h *Hub) ActiveLeaseCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, cs := range h.conns {
		if cs.lease != nil {
			n++
		}
	}
	return n
}

// RegisteredServices returns a deduplicated snapshot of local sibling app
// services for advertisement over port 25880 (samehost). When multiple
// sessions register the same (AppID, Service), the newest registration wins.
func (h *Hub) RegisteredServices() []samehost.ServiceInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled.Load() || len(h.conns) == 0 {
		return nil
	}
	type svcKey struct {
		appID   string
		service string
	}
	latest := map[svcKey]registeredService{}
	for _, cs := range h.conns {
		for _, rs := range cs.services {
			k := svcKey{appID: rs.reg.AppID, service: rs.reg.Service}
			if prev, ok := latest[k]; !ok || rs.seq > prev.seq {
				latest[k] = rs
			}
		}
	}
	out := make([]samehost.ServiceInfo, 0, len(latest))
	for _, rs := range latest {
		reg := rs.reg
		out = append(out, samehost.ServiceInfo{
			AppID:   reg.AppID,
			AppName: reg.AppName,
			Service: reg.Service,
			Port:    reg.Port,
			Protos:  slices.Clone(reg.Protos),
			Meta:    maps.Clone(reg.Meta),
		})
	}
	slices.SortFunc(out, func(a, b samehost.ServiceInfo) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// AssistantStatus builds the localapi.AppAssistantStatus snapshot for Desktop,
// Tray, Android UI, and easytier-mygo-ctl.
func (h *Hub) AssistantStatus() localapi.AppAssistantStatus {
	rt := h.provider.RuntimeState()
	enabled := h.enabled.Load() && rt.Enabled

	h.mu.Lock()
	sockPath := h.socketPath
	listenErr := h.listenErr
	hasListener := h.ln != nil
	apps, leases := h.connectedAppsLocked()
	h.mu.Unlock()

	if !enabled {
		return localapi.AppAssistantStatus{
			Enabled:             false,
			Ready:               false,
			Dataplane:           localapi.DataplaneOff,
			AndroidUserspaceHub: rt.AndroidUserspaceHub,
		}
	}

	ready := listenErr == "" && (hasListener || rt.Dataplane == localapi.DataplaneAndroidVPN || rt.Dataplane == localapi.DataplaneAndroidUserspace || rt.Dataplane == localapi.DataplaneStandby || sockPath == "")
	localApps := make([]localapi.ConnectedApp, 0, len(apps))
	for _, app := range apps {
		svcs := make([]localapi.PeerService, 0, len(app.Services))
		for _, s := range app.Services {
			svcs = append(svcs, localapi.PeerService{
				AppID:   s.AppID,
				AppName: s.AppName,
				Service: s.Service,
				Port:    s.Port,
				Protos:  slices.Clone(s.Protos),
				Meta:    maps.Clone(s.Meta),
			})
		}
		var ts time.Time
		if app.ConnectedAt > 0 {
			ts = time.Unix(app.ConnectedAt, 0)
		}
		localApps = append(localApps, localapi.ConnectedApp{
			AppID:       app.AppID,
			AppName:     app.AppName,
			PID:         int(app.PID),
			UID:         app.UID,
			Services:    svcs,
			ActiveLease: app.ActiveLease,
			LeaseReason: app.LeaseReason,
			ConnectedAt: ts,
		})
	}
	return localapi.AppAssistantStatus{
		Enabled:             true,
		Ready:               ready,
		Dataplane:           rt.Dataplane,
		AndroidUserspaceHub: rt.AndroidUserspaceHub,
		VPNRevokedFallback:  rt.VPNRevokedFallback,
		PowerTier:           rt.PowerTier,
		SocketPath:          sockPath,
		Error:               listenErr,
		ConnectedCount:      len(localApps),
		ActiveLeases:        leases,
		Apps:                localApps,
	}
}

// connectedAppsLocked groups active connections by (AppID, PID, UID) into
// deterministic ConnectedApp summaries. Caller holds h.mu.
func (h *Hub) connectedAppsLocked() ([]bridge.ConnectedApp, int) {
	type appKey struct {
		appID string
		pid   uint32
		uid   uint32
	}
	type appEntry struct {
		app    *bridge.ConnectedApp
		latest map[string]registeredService
	}
	grouped := map[appKey]*appEntry{}
	leases := 0
	for _, cs := range h.conns {
		if cs.lease != nil {
			leases++
		}
		if cs.appID == "" && len(cs.services) == 0 && cs.lease == nil {
			continue
		}
		k := appKey{appID: cs.appID, pid: cs.caller.PID, uid: cs.caller.UID}
		ent := grouped[k]
		if ent == nil {
			ent = &appEntry{
				app: &bridge.ConnectedApp{
					AppID:       cs.appID,
					AppName:     cs.appName,
					PID:         cs.caller.PID,
					UID:         cs.caller.UID,
					ConnectedAt: cs.connectedAt.Unix(),
				},
				latest: map[string]registeredService{},
			}
			grouped[k] = ent
		}
		app := ent.app
		if app.AppName == "" && cs.appName != "" {
			app.AppName = cs.appName
		}
		if cs.connectedAt.Unix() > 0 && (app.ConnectedAt == 0 || cs.connectedAt.Unix() < app.ConnectedAt) {
			app.ConnectedAt = cs.connectedAt.Unix()
		}
		for _, rs := range cs.services {
			if prev, ok := ent.latest[rs.reg.Service]; !ok || rs.seq > prev.seq {
				ent.latest[rs.reg.Service] = rs
			}
		}
		if cs.lease != nil {
			app.ActiveLease = true
			if app.LeaseReason == "" {
				app.LeaseReason = cs.lease.Reason
			}
		}
	}
	out := make([]bridge.ConnectedApp, 0, len(grouped))
	for _, ent := range grouped {
		app := ent.app
		for _, rs := range ent.latest {
			app.Services = append(app.Services, cloneBridgeService(rs.reg))
		}
		slices.SortFunc(app.Services, func(a, b bridge.ServiceRegistration) int {
			if c := cmp.Compare(a.Service, b.Service); c != 0 {
				return c
			}
			return cmp.Compare(a.Port, b.Port)
		})
		out = append(out, *app)
	}
	slices.SortFunc(out, func(a, b bridge.ConnectedApp) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.UID, b.UID); c != 0 {
			return c
		}
		return cmp.Compare(a.PID, b.PID)
	})
	return out, leases
}

// requireEnabled returns CodeDisabled when the App Network Assistant is turned off.
func (h *Hub) requireEnabled() error {
	if !h.enabled.Load() || !h.provider.RuntimeState().Enabled {
		return &bridge.APIError{Code: bridge.CodeDisabled, Message: "App Network Assistant is disabled"}
	}
	return nil
}

// Status implements bridge.Handler.
func (h *Hub) Status(_ context.Context, caller bridge.Caller) (bridge.Status, error) {
	if err := h.requireEnabled(); err != nil {
		return bridge.Status{}, err
	}
	rt := h.provider.RuntimeState()
	nid, _ := nodeid.Parse(rt.NodeID)

	h.mu.Lock()
	apps, _ := h.connectedAppsLocked()
	h.mu.Unlock()

	rawNets := h.provider.Networks()
	nets := make([]bridge.NetworkStatus, 0, len(rawNets))
	for _, n := range rawNets {
		nets = append(nets, bridge.NetworkStatus{
			ID:             n.ID,
			Kind:           n.Kind,
			Name:           n.Name,
			PublicNetID:    n.PublicNetID,
			Connected:      n.Connected,
			SelfIPv4:       n.SelfIPv4,
			SelfIPv6:       n.SelfIPv6,
			MagicDNSDomain: n.MagicDNSDomain,
			ScopedDomain:   n.ScopedDomain,
			PeerCount:      n.PeerCount,
		})
	}
	caps := []string{
		string(bridge.OpStatus),
		string(bridge.OpPeers),
		string(bridge.OpResolve),
		string(bridge.OpWatch),
		string(bridge.OpServiceRegister),
		string(bridge.OpLeaseAcquire),
		string(bridge.OpProxySOCKS5),
		"udp_stream",
	}
	if rt.SupportsInboundForward {
		caps = append(caps, string(bridge.OpListenAccept), string(bridge.OpForward))
	}
	return bridge.Status{
		Protocol:        bridge.Protocol,
		NodeID:          nid,
		NodeIDFormatted: nid.Format(),
		HelperEnabled:   rt.HelperEnabled,
		NetworkMode:     rt.NetworkMode,
		Dataplane:       bridge.Dataplane(rt.Dataplane),
		Socks5Addr:      rt.Socks5Addr,
		DNSAddr:         rt.DNSAddr,
		CallerRouted:    h.provider.CallerRouted(caller),
		ConnectedApps:   apps,
		Networks:        nets,
		Capabilities:    caps,
	}, nil
}

// Peers implements bridge.Handler.
func (h *Hub) Peers(_ context.Context, _ bridge.Caller) ([]bridge.PeerRecord, error) {
	if err := h.requireEnabled(); err != nil {
		return nil, err
	}
	return h.buildPeerRecords(), nil
}

// Resolve implements bridge.Handler.
func (h *Hub) Resolve(ctx context.Context, _ bridge.Caller, q bridge.ResolveQuery) ([]bridge.PeerRecord, error) {
	if err := h.requireEnabled(); err != nil {
		return nil, err
	}
	filter := func() []bridge.PeerRecord {
		all := h.buildPeerRecords()
		var out []bridge.PeerRecord
		for _, p := range all {
			if !matchResolveQuery(p, q) {
				continue
			}
			out = append(out, p)
		}
		return out
	}
	if refresher, ok := h.provider.(PeerRefresher); ok && q.Refresh {
		now := time.Now()
		h.mu.Lock()
		cooldown := h.resolveCooldown
		if cooldown <= 0 {
			cooldown = resolveRefreshCooldown
		}
		allow := h.lastForceRefresh.IsZero() || now.Sub(h.lastForceRefresh) >= cooldown
		if allow {
			h.lastForceRefresh = now
		}
		h.mu.Unlock()
		if allow {
			refresher.RefreshPeers(ctx, true)
		}
		return filter(), nil
	}
	out := filter()
	if refresher, ok := h.provider.(PeerRefresher); ok {
		needSweep := len(out) == 0 && (!q.NodeID.IsZero() || strings.TrimSpace(q.Service) != "")
		if needSweep {
			refresher.RefreshPeers(ctx, false)
			out = filter()
		}
	}
	return out, nil
}

// ResolveRefresh implements bridge.RefreshResolver by running an immediate
// bounded on-demand samehost sweep before applying ResolveQuery filters.
func (h *Hub) ResolveRefresh(ctx context.Context, caller bridge.Caller, q bridge.ResolveQuery) ([]bridge.PeerRecord, error) {
	q.Refresh = true
	return h.Resolve(ctx, caller, q)
}

var _ bridge.RefreshResolver = (*Hub)(nil)

// buildPeerRecords converts provider peer snapshots into bridge.PeerRecord entries.
func (h *Hub) buildPeerRecords() []bridge.PeerRecord {
	raw := h.provider.Peers()
	out := make([]bridge.PeerRecord, 0, len(raw))
	for _, p := range raw {
		nid, _ := nodeid.Parse(p.NodeID)
		svcs := make([]bridge.ServiceRegistration, 0, len(p.Services))
		for _, s := range p.Services {
			svcs = append(svcs, bridge.ServiceRegistration{
				AppID:   s.AppID,
				AppName: s.AppName,
				Service: s.Service,
				Port:    s.Port,
				Protos:  slices.Clone(s.Protos),
				Meta:    maps.Clone(s.Meta),
			})
		}
		out = append(out, bridge.PeerRecord{
			NodeID:           nid,
			NodeIDFormatted:  nid.Format(),
			ComputerID:       p.ComputerID,
			DisplayName:      p.DisplayName,
			Hostname:         p.Hostname,
			Platform:         p.Platform,
			SameHostVerified: p.SameHostVerified,
			IPv4s:            slices.Clone(p.IPv4s),
			IPv6s:            slices.Clone(p.IPv6s),
			ScopedDomain:     p.ScopedDomain,
			NetworkIDs:       slices.Clone(p.NetworkIDs),
			PublicNetIDs:     slices.Clone(p.PublicNetIDs),
			RTTMs:            p.RTTMs,
			Services:         svcs,
		})
	}
	return out
}

// matchResolveQuery reports whether peer record p satisfies every non-empty filter in q.
func matchResolveQuery(p bridge.PeerRecord, q bridge.ResolveQuery) bool {
	if !q.NodeID.IsZero() && p.NodeID != q.NodeID {
		return false
	}
	if pub := strings.TrimSpace(q.PublicNetID); pub != "" {
		if !slices.ContainsFunc(p.PublicNetIDs, func(s string) bool { return strings.EqualFold(s, pub) }) {
			return false
		}
	}
	if svc := strings.TrimSpace(q.Service); svc != "" {
		matched := false
		for _, s := range p.Services {
			if strings.EqualFold(s.Service, svc) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if mk := strings.TrimSpace(q.MetaKey); mk != "" {
		mv := strings.TrimSpace(q.MetaValue)
		matched := false
		for _, s := range p.Services {
			if val, ok := s.Meta[mk]; ok && (mv == "" || val == mv) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(q.Host)), "."); host != "" {
		matched := strings.EqualFold(p.DisplayName, host) ||
			strings.EqualFold(p.Hostname, host) ||
			strings.EqualFold(strings.TrimSuffix(p.ScopedDomain, "."), host) ||
			slices.Contains(p.IPv4s, host) ||
			slices.Contains(p.IPv6s, host)
		if !matched {
			return false
		}
	}
	return true
}

// Watch implements bridge.Handler, streaming coalesced status and peer updates.
func (h *Hub) Watch(ctx context.Context, caller bridge.Caller, send func(bridge.WatchEvent) error) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.watchSeq++
	id := h.watchSeq
	wasEmpty := len(h.watchers) == 0
	h.watchers[id] = ch
	h.mu.Unlock()
	if wasEmpty {
		h.provider.OnStateChanged()
	}
	defer func() {
		h.mu.Lock()
		delete(h.watchers, id)
		nowEmpty := len(h.watchers) == 0
		h.mu.Unlock()
		if nowEmpty {
			h.provider.OnStateChanged()
		}
	}()

	var lastDigest string
	push := func(kind string, dedup bool) error {
		st, err := h.Status(ctx, caller)
		if err != nil {
			return err
		}
		peers := h.buildPeerRecords()
		dig := watchDigest(st, peers)
		if dedup && dig == lastDigest {
			return nil
		}
		if err := send(bridge.WatchEvent{Kind: kind, Status: &st, Peers: peers}); err != nil {
			return err
		}
		lastDigest = dig
		return nil
	}
	if err := push("snapshot", false); err != nil {
		return err
	}

	h.mu.Lock()
	coalesce := h.watchCoalesce
	h.mu.Unlock()
	if coalesce <= 0 {
		coalesce = watchCoalesceInterval
	}

	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	defer stopTimer()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
			// Coalesce rapid updates over watchCoalesceInterval.
			if timer == nil {
				timer = time.NewTimer(coalesce)
			} else {
				stopTimer()
				timer.Reset(coalesce)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
			// Drain any notification queued during the coalesce window.
			select {
			case <-ch:
			default:
			}
			if err := push("update", true); err != nil {
				return err
			}
		}
	}
}

// digestWriter appends length-prefixed canonical values to a hash writer.
type digestWriter struct {
	w io.Writer
}

func (d digestWriter) str(s string) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	_, _ = d.w.Write(n[:])
	_, _ = io.WriteString(d.w, s)
}

func (d digestWriter) bool(v bool) {
	if v {
		_, _ = d.w.Write([]byte{1})
	} else {
		_, _ = d.w.Write([]byte{0})
	}
}

func (d digestWriter) int(v int) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(v))
	_, _ = d.w.Write(n[:])
}

func (d digestWriter) u16(v uint16) {
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], v)
	_, _ = d.w.Write(n[:])
}

func (d digestWriter) u32(v uint32) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], v)
	_, _ = d.w.Write(n[:])
}

func (d digestWriter) sortedStrs(in []string) {
	cp := slices.Clone(in)
	slices.Sort(cp)
	d.int(len(cp))
	for _, s := range cp {
		d.str(s)
	}
}

func (d digestWriter) services(in []bridge.ServiceRegistration) {
	cp := slices.Clone(in)
	slices.SortFunc(cp, func(a, b bridge.ServiceRegistration) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return cmp.Compare(a.Port, b.Port)
	})
	d.int(len(cp))
	for _, s := range cp {
		d.str(s.AppID)
		d.str(s.AppName)
		d.str(s.Service)
		d.u16(s.Port)
		d.sortedStrs(s.Protos)
		keys := make([]string, 0, len(s.Meta))
		for k := range s.Meta {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		d.int(len(keys))
		for _, k := range keys {
			d.str(k)
			d.str(s.Meta[k])
		}
	}
}

// watchDigest computes a deterministic topological digest of st and peers for
// OpWatch deduplication, explicitly excluding volatile jitter such as peer
// RTTMs and ConnectedApp timestamps so periodic traffic/RTT polls do not emit
// redundant WatchEvents.
func watchDigest(st bridge.Status, peers []bridge.PeerRecord) string {
	h := sha256.New()
	d := digestWriter{w: h}
	d.str(st.Protocol)
	d.str(st.NodeID.Hex())
	d.bool(st.HelperEnabled)
	d.str(st.NetworkMode)
	d.str(string(st.Dataplane))
	d.str(st.Socks5Addr)
	d.str(st.DNSAddr)
	d.bool(st.CallerRouted)
	d.sortedStrs(st.Capabilities)

	nets := slices.Clone(st.Networks)
	slices.SortFunc(nets, func(a, b bridge.NetworkStatus) int {
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	d.int(len(nets))
	for _, n := range nets {
		d.str(n.ID)
		d.str(n.Kind)
		d.str(n.Name)
		d.str(n.PublicNetID)
		d.bool(n.Connected)
		d.str(n.SelfIPv4)
		d.str(n.SelfIPv6)
		d.str(n.MagicDNSDomain)
		d.str(n.ScopedDomain)
		d.int(n.PeerCount)
	}

	apps := slices.Clone(st.ConnectedApps)
	slices.SortFunc(apps, func(a, b bridge.ConnectedApp) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.UID, b.UID); c != 0 {
			return c
		}
		return cmp.Compare(a.PID, b.PID)
	})
	d.int(len(apps))
	for _, app := range apps {
		d.str(app.AppID)
		d.str(app.AppName)
		d.u32(app.PID)
		d.u32(app.UID)
		d.bool(app.ActiveLease)
		d.str(app.LeaseReason)
		d.services(app.Services)
	}

	ps := slices.Clone(peers)
	slices.SortFunc(ps, func(a, b bridge.PeerRecord) int {
		if c := cmp.Compare(a.NodeID.Hex(), b.NodeID.Hex()); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ComputerID, b.ComputerID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.DisplayName, b.DisplayName); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Hostname, b.Hostname); c != 0 {
			return c
		}
		return cmp.Compare(a.ScopedDomain, b.ScopedDomain)
	})
	d.int(len(ps))
	for _, p := range ps {
		d.str(p.NodeID.Hex())
		d.str(p.ComputerID)
		d.str(p.DisplayName)
		d.str(p.Hostname)
		d.str(p.Platform)
		d.bool(p.SameHostVerified)
		d.sortedStrs(p.IPv4s)
		d.sortedStrs(p.IPv6s)
		d.str(p.ScopedDomain)
		d.sortedStrs(p.NetworkIDs)
		d.sortedStrs(p.PublicNetIDs)
		d.services(p.Services)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RegisterService implements bridge.Handler.
func (h *Hub) RegisterService(_ context.Context, caller bridge.Caller, connID string, reg bridge.ServiceRegistration) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if reg.Port == samehost.Port {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: fmt.Sprintf("port %d is reserved by EasyTier-MyGo", samehost.Port)}
	}
	if caller.TrustedAndroid && caller.AppID != "" && reg.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}

	h.mu.Lock()
	cs := h.ensureConnLocked(connID, caller, reg.AppID, reg.AppName)
	h.regSeq++
	entry := registeredService{reg: cloneBridgeService(reg), seq: h.regSeq}
	updated := false
	for i, ex := range cs.services {
		if ex.reg.AppID == reg.AppID && ex.reg.Service == reg.Service {
			cs.services[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		if len(cs.services) >= maxServicesPerConn {
			h.mu.Unlock()
			return &bridge.APIError{Code: bridge.CodeInvalid, Message: "too many services registered on one connection"}
		}
		cs.services = append(cs.services, entry)
	}
	h.mu.Unlock()

	h.Notify()
	h.provider.OnStateChanged()
	return nil
}

// UnregisterService implements bridge.Handler.
func (h *Hub) UnregisterService(_ context.Context, _ bridge.Caller, connID string, reg bridge.ServiceRegistration) error {
	h.mu.Lock()
	cs := h.conns[connID]
	changed := false
	if cs != nil {
		before := len(cs.services)
		cs.services = slices.DeleteFunc(cs.services, func(s registeredService) bool {
			return s.reg.Service == reg.Service && (reg.Port == 0 || s.reg.Port == reg.Port)
		})
		changed = len(cs.services) != before
	}
	h.mu.Unlock()
	if changed {
		h.Notify()
		h.provider.OnStateChanged()
	}
	return nil
}

// AcquireLease implements bridge.Handler.
func (h *Hub) AcquireLease(_ context.Context, caller bridge.Caller, connID string, req bridge.LeaseRequest) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if caller.TrustedAndroid && caller.AppID != "" && req.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}
	cp := req
	h.mu.Lock()
	cs := h.ensureConnLocked(connID, caller, req.AppID, req.AppName)
	cs.lease = &cp
	h.mu.Unlock()

	h.Notify()
	h.provider.OnStateChanged()
	return nil
}

// ReleaseLease implements bridge.Handler.
func (h *Hub) ReleaseLease(_ context.Context, _ bridge.Caller, connID string, _ string) error {
	h.mu.Lock()
	cs := h.conns[connID]
	changed := false
	if cs != nil && cs.lease != nil {
		cs.lease = nil
		changed = true
	}
	h.mu.Unlock()
	if changed {
		h.Notify()
		h.provider.OnStateChanged()
	}
	return nil
}

// HandleSOCKS5 implements bridge.Handler.
func (h *Hub) HandleSOCKS5(ctx context.Context, caller bridge.Caller, conn net.Conn) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	return h.provider.ServeSOCKS5(ctx, caller, conn)
}

// HandleListenAccept implements bridge.Handler, blocking until one inbound
// virtual stream arrives for req.Port, announcing it via bridge.WriteForwardAck,
// and splicing raw stream data until EOF or ctx cancellation.
func (h *Hub) HandleListenAccept(ctx context.Context, caller bridge.Caller, connID string, req bridge.ListenRequest, conn net.Conn) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if req.Port == samehost.Port {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: fmt.Sprintf("port %d is reserved by EasyTier-MyGo", samehost.Port)}
	}
	if caller.TrustedAndroid && caller.AppID != "" && req.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}
	if req.Proto != "" && req.Proto != "tcp" {
		return &bridge.APIError{Code: bridge.CodeUnsupported, Message: "listen.accept currently supports tcp streams"}
	}

	waiter := &acceptWaiter{
		connID:  connID,
		req:     req,
		conn:    conn,
		deliver: make(chan inboundDelivery, 1),
	}

	h.mu.Lock()
	if len(h.acceptors[req.Port]) >= maxWaitersPerPort {
		h.mu.Unlock()
		return &bridge.APIError{Code: bridge.CodeInvalid, Message: "too many pending accept waiters on port"}
	}
	needBind := !h.boundPort[req.Port]
	h.acceptors[req.Port] = append(h.acceptors[req.Port], waiter)
	if needBind {
		h.boundPort[req.Port] = true
	}
	h.mu.Unlock()

	if needBind {
		port := req.Port
		if err := h.provider.BindInboundTCP(port, func(rc net.Conn, remote netip.AddrPort) {
			h.dispatchInboundTCP(port, rc, remote)
		}); err != nil {
			h.removeWaiter(req.Port, waiter)
			return err
		}
	}

	select {
	case <-ctx.Done():
		h.removeWaiter(req.Port, waiter)
		return ctx.Err()
	case del := <-waiter.deliver:
		defer close(del.done)
		defer del.remoteConn.Close()
		hdr := bridge.ForwardHeader{
			Service:      req.Service,
			Proto:        "tcp",
			LocalPort:    req.Port,
			RemoteAddr:   del.remoteAddr.String(),
			RemoteNodeID: h.lookupPeerNodeID(del.remoteAddr.Addr()),
		}
		if err := bridge.WriteForwardAck(conn, hdr); err != nil {
			return err
		}
		spliceBidirectional(ctx, conn, del.remoteConn)
		return nil
	}
}

// HandleForward implements bridge.Handler.
func (h *Hub) HandleForward(_ context.Context, _ bridge.Caller, _ bridge.ForwardHeader, _ net.Conn) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	return &bridge.APIError{Code: bridge.CodeUnsupported, Message: "explicit client-initiated forward not supported; use listen.accept or proxy.socks5"}
}

// OnDisconnect implements bridge.Handler, releasing all services, leases, and
// pending inbound acceptors owned by connID.
func (h *Hub) OnDisconnect(connID string) {
	h.mu.Lock()
	cs, existed := h.conns[connID]
	delete(h.conns, connID)
	hadState := existed && (len(cs.services) > 0 || cs.lease != nil)
	var unbindPorts []uint16
	for port, list := range h.acceptors {
		filtered := list[:0]
		for _, w := range list {
			if w.connID != connID {
				filtered = append(filtered, w)
			}
		}
		if len(filtered) == 0 {
			delete(h.acceptors, port)
			if h.boundPort[port] {
				delete(h.boundPort, port)
				unbindPorts = append(unbindPorts, port)
			}
		} else {
			h.acceptors[port] = filtered
		}
	}
	h.mu.Unlock()

	for _, port := range unbindPorts {
		_ = h.provider.BindInboundTCP(port, nil)
	}
	if hadState {
		h.Notify()
		h.provider.OnStateChanged()
	}
}

// ensureConnLocked returns or initializes the per-connection state entry for connID.
func (h *Hub) ensureConnLocked(connID string, caller bridge.Caller, appID, appName string) *connState {
	cs := h.conns[connID]
	if cs == nil {
		cs = &connState{
			id:          connID,
			caller:      caller,
			appID:       appID,
			appName:     appName,
			connectedAt: time.Now(),
		}
		h.conns[connID] = cs
	} else {
		if cs.appID == "" {
			cs.appID = appID
		}
		if cs.appName == "" && appName != "" {
			cs.appName = appName
		}
	}
	return cs
}

// removeWaiter detaches target from port's acceptor queue and unbinds port when empty.
func (h *Hub) removeWaiter(port uint16, target *acceptWaiter) {
	h.mu.Lock()
	list := h.acceptors[port]
	filtered := list[:0]
	for _, w := range list {
		if w != target {
			filtered = append(filtered, w)
		}
	}
	unbind := false
	if len(filtered) == 0 {
		delete(h.acceptors, port)
		if h.boundPort[port] {
			delete(h.boundPort, port)
			unbind = true
		}
	} else {
		h.acceptors[port] = filtered
	}
	h.mu.Unlock()
	if unbind {
		_ = h.provider.BindInboundTCP(port, nil)
	}
}

// dispatchInboundTCP pairs an incoming virtual TCP stream on port with the oldest
// queued HandleListenAccept waiter, closing remoteConn if none is waiting.
func (h *Hub) dispatchInboundTCP(port uint16, remoteConn net.Conn, remoteAddr netip.AddrPort) {
	h.mu.Lock()
	list := h.acceptors[port]
	if len(list) == 0 {
		h.mu.Unlock()
		_ = remoteConn.Close()
		return
	}
	waiter := list[0]
	rest := list[1:]
	unbind := false
	if len(rest) == 0 {
		delete(h.acceptors, port)
		if h.boundPort[port] {
			delete(h.boundPort, port)
			unbind = true
		}
	} else {
		h.acceptors[port] = rest
	}
	h.mu.Unlock()
	if unbind {
		_ = h.provider.BindInboundTCP(port, nil)
	}

	done := make(chan struct{})
	select {
	case waiter.deliver <- inboundDelivery{remoteConn: remoteConn, remoteAddr: remoteAddr, done: done}:
		<-done
	default:
		_ = remoteConn.Close()
	}
}

// lookupPeerNodeID resolves the verified NodeID associated with virtual IP ip, if known.
func (h *Hub) lookupPeerNodeID(ip netip.Addr) nodeid.NodeID {
	if !ip.IsValid() {
		return nodeid.NodeID{}
	}
	want := ip.Unmap().String()
	for _, p := range h.provider.Peers() {
		if slices.Contains(p.IPv4s, want) || slices.Contains(p.IPv6s, want) {
			if nid, err := nodeid.Parse(p.NodeID); err == nil {
				return nid
			}
		}
	}
	return nodeid.NodeID{}
}

// cloneBridgeService returns a deep copy of a bridge.ServiceRegistration.
func cloneBridgeService(s bridge.ServiceRegistration) bridge.ServiceRegistration {
	return bridge.ServiceRegistration{
		AppID:   s.AppID,
		AppName: s.AppName,
		Service: s.Service,
		Port:    s.Port,
		Protos:  slices.Clone(s.Protos),
		Meta:    maps.Clone(s.Meta),
	}
}

// spliceBidirectional copies data in both directions between a and b until both sides finish or ctx ends.
func spliceBidirectional(ctx context.Context, a, b net.Conn) {
	stop := context.AfterFunc(ctx, func() {
		_ = a.Close()
		_ = b.Close()
	})
	defer stop()

	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	_ = b.SetDeadline(time.Now().Add(2 * time.Second))
	<-done
}

// ServeFD wraps a raw Unix socketpair file descriptor (handed over by Android
// BridgeService after Binder signing-certificate verification) into a net.Conn
// and serves mygo-netbridge/v1 on it until closed.
// Side effects: takes ownership of fd and closes it when done.
func (h *Hub) ServeFD(ctx context.Context, fd int, appID string, uid uint32) error {
	if fd < 0 {
		return errors.New("appbridge: invalid file descriptor")
	}
	f := os.NewFile(uintptr(fd), fmt.Sprintf("mygo-bridge-fd-%d", fd))
	if f == nil {
		return errors.New("appbridge: cannot wrap file descriptor")
	}
	conn, err := net.FileConn(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("appbridge: FileConn: %w", err)
	}
	h.ServeConn(ctx, conn, bridge.Caller{
		UID:            uid,
		AppID:          appID,
		TrustedAndroid: true,
	})
	return nil
}
