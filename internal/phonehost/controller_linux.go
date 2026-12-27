//go:build linux

package phonehost

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// wakeReq describes one packet or DNS request that can wake an idle network.
type wakeReq struct {
	id     string
	reason string
	target string
}

// host ties the daemon to the VPN.
type host struct {
	vpn         androidvpn.VPN
	mux         *netmux.Mux
	userspace   *netmux.UserspaceStack
	linkChanged func()
	sock        string
	state       string
	logf        func(string, ...any)
	kick        chan struct{}
	idleKick    chan struct{}
	idleList    idleRetry
	idlePending map[string]idleWait
	wakeCh      chan wakeReq
	watch       io.Closer
	bridgeWatch io.Closer
	// pmu serializes the policy file and its transitions. Callbacks only enqueue.
	pmu          sync.Mutex
	manualMu     sync.RWMutex // A stop waits for already dispatched actions before listing networks.
	ready        atomic.Bool
	eventMu      sync.Mutex
	accessEpoch  uint64 // guarded by eventMu, invalidates in-flight Establish calls
	events       []androidvpn.Event
	pendingStops int
	recheckStart string // eventLoop only, cleared by a stop or revoke
	eventKick    chan struct{}
	linkTimer    *time.Timer
	lastAlwaysOn atomic.Bool

	bridgeMu         sync.RWMutex
	bridgeHub        *appbridge.Hub
	appBridgeEnabled atomic.Bool
	userspaceHub     atomic.Bool
	revokedFallback  atomic.Bool

	screenMu    sync.Mutex
	screenOff   bool
	screenOffAt time.Time
	doze        bool
	charging    bool

	linkCbMu sync.RWMutex
	linkCb   func(Link)

	polCacheMu sync.RWMutex
	cachedPol  Policy
	polCached  bool

	netStateRunning atomic.Bool
	netStateStandby atomic.Bool
	netStateExit    atomic.Bool

	wakeMu sync.Mutex
	waking map[string]bool

	nodeIDMu       sync.RWMutex
	liveNodeID     string
	onNodeIDUpdate func(nodeid.NodeID)
}

// currentNodeID returns the latest live converged Android 16-hex NodeID, if any.
func (h *host) currentNodeID() string {
	h.nodeIDMu.RLock()
	defer h.nodeIDMu.RUnlock()
	return h.liveNodeID
}

// seedNodeID records the initial resolved Android NodeID if none is set yet.
func (h *host) seedNodeID(hex string) {
	h.nodeIDMu.Lock()
	if h.liveNodeID == "" {
		h.liveNodeID = hex
	}
	h.nodeIDMu.Unlock()
}

// applyConvergedNodeID updates the live Android NodeID across nodeid, daemon,
// appbridge, and the Android UI when sibling consensus converges to an earlier
// NodeID without restarting the app.
func (h *host) applyConvergedNodeID(raw string) {
	nid, err := nodeid.Parse(raw)
	if err != nil || nid.IsZero() {
		return
	}
	hex := nid.Hex()
	h.nodeIDMu.Lock()
	prev := h.liveNodeID
	h.liveNodeID = hex
	h.nodeIDMu.Unlock()
	if prev == hex {
		return
	}
	if h.onNodeIDUpdate != nil {
		h.onNodeIDUpdate(nid)
	}
	h.logf("phone: NodeID converged to %s", nid.Format())
	h.notifyBridge()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{
		Type: localapi.RequestNodeIDChanged,
		Text: hex,
	}); err != nil {
		h.logf("phone: notify nodeid change: %v", err)
	}
}

// effectiveUserspaceMode reports whether Android currently operates in Mode B
// (pure userspace hub without VpnService tun0), either because the user enabled
// Settings.AndroidUserspaceHub or because another VPN revoked VpnService while
// App Network Assistant is enabled.
func (h *host) effectiveUserspaceMode() bool {
	return h.userspaceHub.Load() || (h.revokedFallback.Load() && h.appBridgeEnabled.Load())
}

// setBridgeHub attaches the daemon's live appbridge.Hub to host.
func (h *host) setBridgeHub(hub *appbridge.Hub) {
	h.bridgeMu.Lock()
	h.bridgeHub = hub
	h.bridgeMu.Unlock()
}

// hasActiveLeases reports whether any sibling MyGo app currently holds a
// standby keep-awake lease preventing Android idle sleep.
func (h *host) hasActiveLeases() bool {
	h.bridgeMu.RLock()
	hub := h.bridgeHub
	h.bridgeMu.RUnlock()
	return hub != nil && hub.HasActiveLeases()
}

// hasRegisteredServices reports whether any sibling MyGo app currently has a
// registered inbound service (Android Tier-2 PassiveInbound mode: keep the
// overlay socket alive for unsolicited PC->Phone TCP SYNs while periodic
// polling timers stay disarmed).
func (h *host) hasRegisteredServices() bool {
	h.bridgeMu.RLock()
	hub := h.bridgeHub
	h.bridgeMu.RUnlock()
	return hub != nil && hub.HasRegisteredServices()
}

// notifyBridge wakes bridge.watch subscribers after a dataplane change.
func (h *host) notifyBridge() {
	h.bridgeMu.RLock()
	hub := h.bridgeHub
	h.bridgeMu.RUnlock()
	if hub != nil {
		hub.Notify()
	}
}

// dataplane reports the live Android AppDataplane and whether Mode B is an
// automatic fallback caused by third-party VPN revocation.
func (h *host) dataplane() (localapi.AppDataplane, bool) {
	if !h.appBridgeEnabled.Load() {
		return localapi.DataplaneOff, false
	}
	if h.effectiveUserspaceMode() {
		return localapi.DataplaneAndroidUserspace, h.revokedFallback.Load() && !h.userspaceHub.Load()
	}
	if !h.mux.HasVPN() && h.mux.HasSleeping() {
		return localapi.DataplaneStandby, false
	}
	return localapi.DataplaneAndroidVPN, false
}

// callerRouted reports whether Android sibling package pkg currently traverses
// VpnService tun0 (always false in Mode B userspace hub or when tun0 is down).
func (h *host) callerRouted(pkg string) bool {
	if h.effectiveUserspaceMode() || !h.mux.HasVPN() {
		return false
	}
	h.pmu.Lock()
	p := h.loadPolicy()
	h.pmu.Unlock()
	return p.CallerRouted(pkg)
}

// onAssistantSettings reconciles Mode A vs Mode B whenever Settings.AppBridge
// or Settings.AndroidUserspaceHub changes.
func (h *host) onAssistantSettings(appBridgeOn, userspaceOn bool) {
	h.appBridgeEnabled.Store(appBridgeOn)
	h.userspaceHub.Store(userspaceOn)
	if !appBridgeOn {
		h.revokedFallback.Store(false)
	}
	h.event(androidvpn.Event{Kind: "mode"})
}

// activateUserspaceHub transitions netmux to Mode B (no VpnService tun0,
// keeping the singleton UserspaceStack attached via SetLocalStack so it is
// never closed across Mode B <-> Mode A transitions) and keeps daemon workers
// running uninterrupted.
func (h *host) activateUserspaceHub() {
	h.eventMu.Lock()
	h.accessEpoch++
	h.ready.Store(true)
	h.eventMu.Unlock()

	if h.userspace != nil && h.mux.LocalStack() != h.userspace {
		h.mux.SetLocalStack(h.userspace)
	}
	h.mux.CloseVPN()
	h.vpn.Stop()
	h.syncAccess()
	h.notifyBridge()
	h.poke()
	h.pokeIdle()
}

// currentLink returns the phone's current underlying link and charging state.
func (h *host) currentLink() Link {
	u := h.vpn.Underlying()
	h.screenMu.Lock()
	charging := h.charging
	h.screenMu.Unlock()
	return Link{Connected: u.Connected, WiFi: u.WiFi, Charging: charging, SSID: u.SSID}
}

// setLinkListener registers an optional UI listener invoked whenever link or
// charging state changes (non-blocking, replaces any prior listener).
func (h *host) setLinkListener(fn func(Link)) {
	h.linkCbMu.Lock()
	h.linkCb = fn
	h.linkCbMu.Unlock()
}

func (h *host) notifyLinkListener() {
	h.linkCbMu.RLock()
	fn := h.linkCb
	h.linkCbMu.RUnlock()
	if fn != nil {
		fn(h.currentLink())
	}
}

// recordNetworkStates caches lightweight network running/standby/exit flags
// from a RequestNetworks snapshot so powerTier() answers without blocking RPC.
func (h *host) recordNetworkStates(nets []localapi.NetworkStatus) {
	var running, standby, hasExit bool
	for _, n := range nets {
		if !n.Run || n.State == localapi.StateStopped {
			continue
		}
		if n.State == localapi.StateStandby {
			standby = true
			continue
		}
		running = true
		if n.ExitNode != nil && (n.ExitNode.State == localapi.ExitNodeActive || n.ExitNode.ActingAsExit) {
			hasExit = true
		}
	}
	h.netStateRunning.Store(running)
	h.netStateStandby.Store(standby)
	h.netStateExit.Store(hasExit)
}

// powerTier evaluates the live Android 3-tier power state without blocking on
// localapi or disk I/O.
func (h *host) powerTier() localapi.PowerTier {
	h.polCacheMu.RLock()
	p, cached := h.cachedPol, h.polCached
	h.polCacheMu.RUnlock()
	if !cached {
		h.pmu.Lock()
		p = h.loadPolicy()
		h.pmu.Unlock()
	}
	st := EvaluatePowerTier(PowerTierInput{
		Policy:                p,
		Link:                  h.currentLink(),
		HasRunning:            h.netStateRunning.Load(),
		HasStandby:            h.netStateStandby.Load(),
		HasExitRoute:          h.netStateExit.Load(),
		HasActiveLeases:       h.hasActiveLeases(),
		HasRegisteredServices: h.hasRegisteredServices(),
	})
	return st.Tier
}

// idleLoop owns the idle state and arms one timer for the earliest pending deadline.
// Events can recheck eligibility immediately without postponing an armed deadline.
func (h *host) idleLoop(ctx context.Context, reconcile func(time.Time) time.Time) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.idleKick:
		case <-timer.C:
		}
		if due := reconcile(time.Now()); due.IsZero() {
			timer.Stop()
		} else {
			timer.Reset(time.Until(due))
		}
	}
}

// idleWait belongs to one network and only survives while the same condition holds.
type idleWait struct {
	kind idleWaitKind
	idleRetry
}

// idleWaitKind separates failed mutations from readiness observations.
type idleWaitKind uint8

const (
	waitSleep idleWaitKind = iota + 1
	waitWake
	waitRoutes
	waitConnected
	waitSettled
)

// reconcileIdle runs one pass of on-demand standby evaluation:
//   - If any sibling MyGo app holds an active standby lease, or has a
//     registered inbound service permitted under Policy.InboundPower on the
//     current link/charging state, wakes any desired network in StateStandby
//     (except networks intentionally slept on Trusted Wi-Fi) and prevents
//     active networks from entering standby.
//   - Otherwise puts idle connected networks into StateStandby once their
//     inactivity deadline passes.
//
// Returns: the next earliest wake/sleep deadline, or the zero time when no
// background timer is needed.
func (h *host) reconcileIdle(now time.Time) time.Time {
	return h.reconcileIdleWith(now, localapi.NewClient(h.sock).Do)
}

// reconcileIdleWith uses the pass clock for policy and elapsed IPC time for cooldowns.
// Client.Do reports both transport failures and negative daemon replies as errors.
func (h *host) reconcileIdleWith(now time.Time, do func(context.Context, localapi.Request) (*localapi.Response, error)) time.Time {
	if now.Before(h.idleList.due) {
		return h.idleList.due
	}
	started := time.Now()
	completed := func() time.Time { return now.Add(time.Since(started)) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	listDue := h.idleList.next(completed(), time.Time{}, err != nil)
	if err != nil {
		return listDue
	}
	h.recordNetworkStates(resp.Networks)
	h.pmu.Lock()
	p := h.loadPolicy()
	h.pmu.Unlock()
	h.screenMu.Lock()
	screenOff, screenOffAt, doze := h.screenOff, h.screenOffAt, h.doze
	h.screenMu.Unlock()
	link := h.currentLink()

	timeout := p.IdleTimeout()
	activeLease := h.hasActiveLeases()
	passiveInbound := h.hasRegisteredServices()
	allowPassive := passiveInbound && p.AllowsPassiveInbound(link)
	keepOnline := activeLease || allowPassive
	var nextDue time.Time
	// Rebuild from current intent so removal, success and changed policy cancel stale work.
	pending := make(map[string]idleWait)
	waitFor := func(id string, kind idleWaitKind) idleWait {
		if old := h.idlePending[id]; old.kind == kind {
			return old
		}
		return idleWait{kind: kind}
	}
	observe := func(id string, kind idleWaitKind, initial, limit time.Duration) {
		w := waitFor(id, kind)
		nextDue = earlierIdle(nextDue, w.deferUntilReady(now, initial, limit))
		pending[id] = w
	}
	mutated := false
	transition := func(n *localapi.NetworkStatus, kind idleWaitKind) {
		w := waitFor(n.ID, kind)
		if now.Before(w.due) {
			nextDue = earlierIdle(nextDue, w.due)
			pending[n.ID] = w
			return
		}
		op, state := localapi.RequestSleep, localapi.StateStandby
		if kind == waitWake {
			op, state = localapi.RequestWake, localapi.StateConnected
		}
		// A previous timeout can exhaust the pass budget. Retry unattempted
		// operations on a fresh snapshot without escalating their failure count.
		if ctx.Err() != nil {
			nextDue = earlierIdle(nextDue, completed())
			pending[n.ID] = w
			return
		}
		if _, err := do(ctx, localapi.Request{Type: op, Network: n.ID}); err != nil {
			nextDue = w.next(completed(), nextDue, true)
			pending[n.ID] = w
			h.logf("phone: idle %s failed", op)
			return
		}
		n.State = state
		mutated = true
		h.poke()
	}
	for i := range resp.Networks {
		n := &resp.Networks[i]
		if !n.Run || n.State == localapi.StateStopped {
			continue
		}
		if n.State == localapi.StateStandby {
			// Never auto-wake networks intentionally put into dormant standby
			// on a Trusted Wi-Fi under Always-on VPN.
			if slices.Contains(p.Slept, n.ID) || p.Trusted(link) {
				continue
			}
			if keepOnline {
				transition(n, waitWake)
			}
			continue
		}
		hasExit := n.ExitNode != nil && (n.ExitNode.State == localapi.ExitNodeActive || n.ExitNode.ActingAsExit)
		if !p.ShouldSleepForLink(hasExit, activeLease, passiveInbound, link) {
			continue
		}
		// A route is needed for packet wake. Mux changes normally poke us, but
		// overlapping networks can change routes without changing aggregate VPN config.
		if !h.mux.HasRoutes(n.ID) {
			observe(n.ID, waitRoutes, time.Minute, 5*time.Minute)
			continue
		}
		if h.mux.Waking(n.ID) {
			observe(n.ID, waitSettled, 5*time.Second, time.Minute)
			continue
		}
		if n.State != localapi.StateConnected {
			observe(n.ID, waitConnected, 15*time.Second, time.Minute)
			continue
		}
		due := idleSleepDeadline(now, h.mux.LastActivity(n.ID), n.StartedAt, timeout, screenOff, screenOffAt, doze)
		if !now.Before(due) {
			transition(n, waitSleep)
		} else {
			nextDue = earlierIdle(nextDue, due)
		}
	}
	if mutated {
		h.recordNetworkStates(resp.Networks)
		h.notifyBridge()
	}
	h.idlePending = pending
	return nextDue
}

// enterUserspaceFallback keeps connected networks alive in Mode B when another
// VPN (such as Clash or Sing-box) revokes Android's VpnService slot while App
// Network Assistant is enabled.
func (h *host) enterUserspaceFallback() {
	h.logf("phone: VPN revoked while App Network Assistant is enabled; falling back to android_userspace mode")
	h.revokedFallback.Store(true)
	h.activateUserspaceHub()
}

// poke asks the apply loop to rebuild the interface.
func (h *host) poke() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// pokeIdle coalesces requests to recalculate standby deadlines.
func (h *host) pokeIdle() {
	select {
	case h.idleKick <- struct{}{}:
	default:
	}
}

// networkSummary separates intent, active count and availability of daemon evidence.
func (h *host) networkSummary() (int, bool, bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return 0, false, false, ""
	}
	h.recordNetworkStates(resp.Networks)
	var active, standby []string
	for _, n := range resp.Networks {
		if !n.Run {
			continue
		}
		if n.State == localapi.StateStandby {
			standby = append(standby, n.Name)
		} else {
			active = append(active, n.Name)
		}
	}
	return len(active), len(active)+len(standby) > 0, true, statusText(active, standby)
}

// event accepts callbacks without blocking Android's main thread on daemon I/O.
func (h *host) event(e androidvpn.Event) {
	h.eventMu.Lock()
	defer h.eventMu.Unlock()
	if e.Kind == "stop" {
		h.pendingStops++
		h.accessEpoch++
		h.ready.Store(false)
	} else if e.Kind == "revoke" {
		h.accessEpoch++
		if !h.appBridgeEnabled.Load() {
			h.pendingStops++
			h.ready.Store(false)
		}
	}
	if n := len(h.events); n > 0 && e.Kind == "network" && h.events[n-1].Kind == e.Kind {
		return
	}
	h.events = append(h.events, e)
	select {
	case h.eventKick <- struct{}{}:
	default:
	}
}

// eventLoop serializes lifecycle changes after the daemon has opened its socket.
func (h *host) eventLoop() {
	if !h.waitDaemon() {
		h.logf("VPN daemon unavailable")
		h.vpn.Stop()
		return
	}
	initialized := false
	for range h.eventKick {
		h.eventMu.Lock()
		events := h.events
		h.events = nil
		h.eventMu.Unlock()
		for _, e := range events {
			if e.Kind == "stop" || (e.Kind == "revoke" && !h.appBridgeEnabled.Load()) {
				h.eventMu.Lock()
				if h.pendingStops > 0 {
					h.pendingStops--
				}
				h.eventMu.Unlock()
			}
			switch e.Kind {
			case "initial":
				if initialized {
					continue
				}
				e = androidvpn.Event{Kind: "start", Detail: "system"}
			case "start", "stop", "revoke":
				initialized = true
			}
			h.handleEvent(e)
		}
	}
}

// handleEvent applies service events in order. Each link burst schedules one fresh observation.
func (h *host) handleEvent(e androidvpn.Event) {
	switch e.Kind {
	case "stop":
		h.revokedFallback.Store(false)
		h.suspend("stop")
	case "revoke":
		if h.appBridgeEnabled.Load() {
			h.enterUserspaceFallback()
			return
		}
		h.suspend("revoke")
	case "mode":
		if h.effectiveUserspaceMode() {
			h.activateUserspaceHub()
			return
		}
		// Leaving Mode B -> Mode A: UserspaceStack stays alive as LocalStack;
		// re-evaluate VPN consent and rebuild tun0 when permitted.
		if h.userspace != nil && h.mux.LocalStack() != h.userspace {
			h.mux.SetLocalStack(h.userspace)
		}
		if h.vpn.Prepared() {
			h.startNetworks("consent")
		} else if h.appBridgeEnabled.Load() {
			h.enterUserspaceFallback()
		} else {
			h.suspend("revoke")
		}
	case "start":
		if e.Detail == "consent" {
			h.revokedFallback.Store(false)
		}
		h.startNetworks(e.Detail)
	case "network":
		if h.linkChanged != nil {
			h.linkChanged()
		}
		if h.linkTimer != nil {
			h.linkTimer.Stop()
		}
		h.linkTimer = time.AfterFunc(750*time.Millisecond, func() { h.event(androidvpn.Event{Kind: "settled"}) })
	case "settled", "policy":
		if e.Kind == "settled" {
			h.poke()
			h.notifyLinkListener()
			h.notifyBridge()
		}
		if !h.ready.Load() {
			if h.recheckStart != "" {
				h.startNetworks(h.recheckStart)
			}
			return
		}
		if !h.effectiveUserspaceMode() && !h.vpn.Prepared() {
			if h.appBridgeEnabled.Load() {
				h.enterUserspaceFallback()
				return
			}
			h.suspend("revoke")
			return
		}
		if !h.resume("system") || !h.evaluate() {
			h.deferStart("system")
			return
		}
		if e.Kind == "settled" && h.vpn.Underlying().Connected {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if _, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestNetworkChanged}); err != nil {
				h.logf("link check: %v", err)
			}
		}
	case "power":
		h.screenMu.Lock()
		h.charging = e.Detail == "charging"
		h.screenMu.Unlock()
		h.pokeIdle()
		h.notifyLinkListener()
		h.notifyBridge()
	case "screen":
		h.screenMu.Lock()
		h.screenOff = e.Detail == "off"
		if h.screenOff {
			h.screenOffAt = time.Now()
		} else {
			// Clear Doze defensively on screen-on so a missed or delayed
			// Doze-exit broadcast never re-sleeps freshly woken networks.
			h.doze = false
		}
		h.screenMu.Unlock()
		h.pokeIdle()
	case "doze":
		h.screenMu.Lock()
		h.doze = e.Detail == "on"
		h.screenMu.Unlock()
		h.pokeIdle()
	case "nodeid":
		h.applyConvergedNodeID(e.Detail)
	}
}

// allowAccess orders the final grant against incoming Android callbacks, including queued batches.
func (h *host) allowAccess() bool {
	h.eventMu.Lock()
	defer h.eventMu.Unlock()
	if h.pendingStops != 0 {
		return false
	}
	h.ready.Store(true)
	return true
}

// closeAccess invalidates in-flight descriptors before releasing the current tunnel.
func (h *host) closeAccess() bool {
	h.eventMu.Lock()
	h.accessEpoch++
	wasOpen := h.ready.Swap(false)
	h.eventMu.Unlock()
	h.mux.CloseVPN()
	return wasOpen
}

// deferStart withdraws access until the next link, policy or startup event can retry safely.
func (h *host) deferStart(source string) {
	h.recheckStart = source
	if h.closeAccess() {
		h.syncAccess()
	}
}

// startNetworks finishes interrupted stops and applies policy before allowing workers to run.
func (h *host) startNetworks(source string) {
	h.logf("vpn start: %s", source)
	h.recheckStart = ""
	h.pmu.Lock()
	p, ok := h.readPolicy()
	h.pmu.Unlock()
	if !ok {
		h.deferStart(source)
		return
	}
	if p.StopPending {
		h.closeAccess()
		if !h.recordStop("stop") {
			h.deferStart(source)
			return
		}
		p = Policy{} // Only an explicit tile start may restore the stopped IDs.
	}
	if source != "consent" && source != "tile" && !h.vpn.AlwaysOn().On && len(p.AwaitConsent)+len(p.Paused)+len(p.Slept) == 0 {
		_, desired, known, _ := h.networkSummary()
		if !known {
			h.deferStart(source)
			return
		}
		if !desired {
			h.vpn.SetAutoStart(false)
			h.vpn.Stop()
			return
		}
	}
	if h.effectiveUserspaceMode() {
		if !h.resume(source) || !h.evaluate() {
			h.deferStart(source)
			return
		}
		h.activateUserspaceHub()
		return
	}
	if !h.vpn.Prepared() {
		if h.appBridgeEnabled.Load() {
			h.enterUserspaceFallback()
			return
		}
		h.suspend("revoke")
		return
	}
	if !h.resume(source) || !h.evaluate() {
		h.deferStart(source)
		return
	}
	if !h.allowAccess() {
		return
	}
	if !h.syncAccess() {
		h.deferStart(source)
		return
	}
	h.poke()
}

// syncAccess makes the daemon honor the process-local consent gate, including existing sessions.
func (h *host) syncAccess() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestVPNAccess}); err != nil {
		h.logf("VPN access: %v", err)
		return false
	}
	return true
}

// suspend records a manual or permission stop before changing persisted run bits.
func (h *host) suspend(reason string) {
	h.recheckStart = ""
	h.closeAccess()
	complete := h.recordStop(reason)
	if reason == "stop" && complete && h.vpn.AlwaysOn().On && h.vpn.Prepared() {
		h.allowAccess() // Keep the zero-route Always-on shell only after every stop succeeded.
	} else {
		h.vpn.Stop()
	}
	h.poke()
}

// recordStop journals manual intent before contacting the daemon. A revoke cannot promote
// a failed Disconnect to an automatic restore when consent returns.
func (h *host) recordStop(reason string) bool {
	h.manualMu.Lock()
	defer h.manualMu.Unlock()
	h.pmu.Lock()
	defer h.pmu.Unlock()
	p, readable := h.readPolicy()
	if p.StopPending {
		reason = "stop"
	}
	if reason == "stop" {
		h.vpn.SetAutoStart(false)
	}
	if reason == "stop" && readable && !p.StopPending {
		p.StopPending = true
		h.savePolicy(p) // Still attempt the profile writes if this first write failed.
	}
	closed := h.syncAccess()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	resp, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		h.logf("vpn: list networks: %v", err)
		return false
	}
	var off []string
	for _, n := range resp.Networks {
		if n.Run {
			off = append(off, n.ID)
		}
	}
	p.rememberStop(reason, off)
	saved := readable && h.savePolicy(p)
	if !saved && reason == "revoke" {
		return false // Keep the run flags until consent is restored.
	}
	complete := true
	for _, id := range off {
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: id}); err != nil && localapi.CodeOf(err) != localapi.CodeNotFound {
			h.logf("disconnect %s: %v", id, err)
			complete = false
		}
	}
	h.vpn.SetAutoStart(len(p.AwaitConsent) > 0)
	if readable && p.StopPending && complete {
		p.StopPending = false
		saved = h.savePolicy(p)
	}
	return complete && closed && saved
}

// resume consumes successful IDs individually and defers policy-held networks to evaluate.
func (h *host) resume(source string) bool {
	h.pmu.Lock()
	defer h.pmu.Unlock()
	p, ok := h.readPolicy()
	if !ok || p.StopPending {
		return false
	}
	ids := p.resumeAfter(source, true)
	if len(ids) == 0 {
		return true
	}
	l := h.currentLink()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	for _, id := range ids {
		h.eventMu.Lock()
		stopping := h.pendingStops > 0
		h.eventMu.Unlock()
		if stopping {
			return false
		}
		if !l.Connected || p.held(id, l) {
			p.Unpause(id)
			if !p.TrustedStayOff || !p.Trusted(l) {
				p.Paused = uniqueIDs(p.Paused, []string{id})
			}
			continue
		}
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestRestore, Network: id}); err != nil && localapi.CodeOf(err) != localapi.CodeNotFound {
			h.logf("phone: connect %s: %v", id, err)
			continue
		}
		p.Unpause(id)
	}
	return h.savePolicy(p)
}

// manualRequest captures a user action before any Android consent prompt.
func (h *host) manualRequest() ManualRequest {
	h.eventMu.Lock()
	epoch, stopping := h.accessEpoch, h.pendingStops > 0
	h.eventMu.Unlock()
	return func(ctx context.Context, c *localapi.Client, r localapi.Request) error {
		h.manualMu.RLock()
		defer h.manualMu.RUnlock()
		h.eventMu.Lock()
		stale := stopping || h.pendingStops > 0 || h.accessEpoch != epoch
		h.eventMu.Unlock()
		if stale || ctx.Err() != nil {
			return context.Canceled
		}
		saved := h.unpause(r.Network)
		if !saved && r.Type != localapi.RequestDisconnect {
			return ErrPolicySave
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, err := c.Do(ctx, r)
		if err == nil && !saved {
			return ErrPolicySave
		}
		return err
	}
}

// unpause removes a hold before a manual action.
func (h *host) unpause(id string) bool {
	h.pmu.Lock()
	defer h.pmu.Unlock()
	p, ok := h.readPolicy()
	if !ok || p.StopPending {
		return false
	}
	if slices.Contains(p.Paused, id) || slices.Contains(p.Slept, id) || slices.Contains(p.Resume, id) || slices.Contains(p.AwaitConsent, id) {
		p.Unpause(id)
		return h.savePolicy(p)
	}
	return true
}

// policyPath is the phone's settings file.
func (h *host) policyPath() string { return filepath.Join(h.state, "phone.json") }

// loadPolicy supplies a conservative display fallback if the saved policy is unreadable.
func (h *host) loadPolicy() Policy {
	p, _ := h.readPolicy()
	return p
}

// readPolicy distinguishes a fresh install from invalid or unreadable settings.
func (h *host) readPolicy() (Policy, bool) {
	var p Policy
	if _, err := fsutil.ReadJSON(h.policyPath(), &p); err != nil {
		h.logf("phone settings: %v", err)
		return Policy{HideStatusNotification: true}, false
	}
	h.polCacheMu.Lock()
	h.cachedPol = p
	h.polCached = true
	h.polCacheMu.Unlock()
	return p, true
}

// savePolicy writes the phone's settings.
func (h *host) savePolicy(p Policy) bool {
	if err := fsutil.WriteJSON(h.policyPath(), p); err != nil {
		h.logf("phone settings: %v", err)
		return false
	}
	h.polCacheMu.Lock()
	h.cachedPol = p
	h.polCached = true
	h.polCacheMu.Unlock()
	return true
}

// setPolicy merges a settings edit with the latest lifecycle records under the policy lock.
// Side effects: notify Android and the worker loops only after the write succeeds.
func (h *host) setPolicy(p Policy) bool {
	h.pmu.Lock()
	old, ok := h.readPolicy()
	if !ok {
		h.pmu.Unlock()
		return false
	}
	p.Paused, p.Slept, p.Resume = old.Paused, old.Slept, old.Resume
	p.AwaitConsent, p.StopPending = old.AwaitConsent, old.StopPending
	saved := h.savePolicy(p)
	if saved && (!slices.Equal(p.Inside, old.Inside) || (len(p.Inside) == 0 && !slices.Equal(p.Outside, old.Outside))) {
		// Keep consent but withdraw the old routing scope, even if the next build fails.
		h.eventMu.Lock()
		h.accessEpoch++
		h.eventMu.Unlock()
		h.mux.CloseVPN()
	}
	h.pmu.Unlock()
	if !saved {
		return false
	}
	h.vpn.SetStatusNotification(!p.HideStatusNotification)
	h.event(androidvpn.Event{Kind: "policy"})
	h.poke()
	h.pokeIdle()
	h.notifyBridge()
	return true
}

// evaluate applies the policy to the phone's current connection: without
// Always-on VPN, networks held by a trusted Wi-Fi (or Wi-Fi-only on mobile)
// are disconnected; with Always-on VPN on a trusted Wi-Fi, active networks
// enter zero-overhead standby while the system VPN stays open as a dormant
// shell. Leaving brings remembered networks back.
func (h *host) evaluate() bool {
	h.pmu.Lock()
	defer h.pmu.Unlock()
	p, ok := h.readPolicy()
	if !ok || p.StopPending {
		return false
	}
	l := h.currentLink()
	alwaysOn := h.vpn.AlwaysOn().On
	h.lastAlwaysOn.Store(alwaysOn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	resp, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		h.logf("policy networks: %v", err)
		return false
	}
	var active, standby []string
	for _, n := range resp.Networks {
		if !n.Run {
			continue
		}
		if n.State == localapi.StateStandby {
			standby = append(standby, n.ID)
		} else {
			active = append(active, n.ID)
		}
	}
	d := p.DecideFor(l, active, standby, alwaysOn)
	// Write the union before disconnecting. A crash between requests leaves the
	// original intent available to the next evaluation.
	before := p
	before.Paused, before.Slept = uniqueIDs(p.Paused, d.Paused), uniqueIDs(p.Slept, d.Slept)
	if !slices.Equal(before.Paused, p.Paused) || !slices.Equal(before.Slept, p.Slept) {
		if !h.savePolicy(before) {
			return false
		}
	}
	for _, id := range d.Stop {
		h.logf("phone: %s off on this connection", id)
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: id}); err != nil {
			h.logf("policy disconnect: %v", err)
			return false
		}
	}
	for _, id := range d.Sleep {
		h.logf("phone: %s sleeping on trusted Wi-Fi (Always-on VPN)", id)
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSleep, Network: id}); err != nil {
			h.logf("policy sleep: %v", err)
			return false
		}
	}
	for _, id := range d.Start {
		h.logf("phone: %s back on", id)
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestRestore, Network: id}); err != nil && localapi.CodeOf(err) != localapi.CodeNotFound {
			d.Paused = uniqueIDs(d.Paused, []string{id})
			h.logf("policy restore: %v", err)
		}
	}
	for _, id := range d.Wake {
		h.logf("phone: %s waking after trusted Wi-Fi", id)
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestWake, Network: id}); err != nil && localapi.CodeOf(err) != localapi.CodeNotFound {
			d.Slept = uniqueIDs(d.Slept, []string{id})
			h.logf("policy wake: %v", err)
		}
	}
	if !slices.Equal(d.Paused, before.Paused) || !slices.Equal(d.Slept, before.Slept) {
		p.Paused, p.Slept = d.Paused, d.Slept
		if !h.savePolicy(p) {
			return false
		}
	}
	// Always poke applyLoop (debounced and no-op when configKey/status match)
	// so entering or leaving a dormant Always-on trusted Wi-Fi updates tun0
	// even if every network was already in standby.
	h.poke()
	h.pokeIdle()
	return true
}

// waitDaemon waits up to about 2 minutes until the daemon answers.
// Returns: whether it does.
func (h *host) waitDaemon() bool {
	for i := 0; i < 100; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		cancel()
		if err == nil {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// stopEmptyService decides whether an empty interface also releases the service.
func (p Policy) stopEmptyService(alwaysOn, known, desired bool) bool {
	return stopEmptyVPN(alwaysOn, known, desired || len(p.Paused)+len(p.Slept)+len(p.AwaitConsent) > 0)
}
