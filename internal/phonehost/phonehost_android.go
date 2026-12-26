//go:build android

package phonehost

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/daemon"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/etffi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsengine"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

var (
	startMu sync.Mutex
	theHost *host
)

// Start runs the daemon in this process once and returns its socket.
// Side effects: opens EasyTier's library, starts the daemon, the
// dispatcher and the VPN's event watch; later calls return the same.
func Start(logf func(string, ...any)) (string, error) {
	startMu.Lock()
	defer startMu.Unlock()
	if theHost != nil {
		return theHost.sock, nil
	}
	return start(logf)
}

// start builds the host and runs the daemon (Start's body).
func start(logf func(string, ...any)) (string, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	home, err := os.UserHomeDir() // the app's files folder (MyGo sets HOME)
	if err != nil {
		return "", err
	}
	v, err := androidvpn.NewVPN()
	if err != nil {
		return "", err
	}
	us, err := netmux.NewUserspaceStack(logf)
	if err != nil {
		logf("userspace stack: %v", err)
	}
	ts := tsengine.New(v.DeviceName, logf)
	h := &host{
		vpn:         v,
		mux:         netmux.New(netmux.Options{TrackActivity: true, Logf: logf}),
		userspace:   us,
		linkChanged: ts.NetworkChanged,
		sock:        controlSocket(home),
		state:       filepath.Join(home, "state"),
		logf:        logf,
		kick:        make(chan struct{}, 1),
		eventKick:   make(chan struct{}, 1),
		idleKick:    make(chan struct{}, 1),
		wakeCh:      make(chan wakeReq, 8),
		waking:      map[string]bool{},
	}
	// Register Android's Earliest-Timestamp-Wins NodeID consensus provider
	// before daemon startup so Info.NodeID, samehost, and appbridge share the
	// exact consensus NodeID immediately and hot-update when convergence emits
	// an earlier NodeID.
	registerNodeIDProvider := func() {
		nodeid.RegisterAndroidProvider(func() (nodeid.NodeID, error) {
			if cur := h.currentNodeID(); cur != "" {
				if nid, err := nodeid.Parse(cur); err == nil && !nid.IsZero() {
					return nid, nil
				}
			}
			raw, err := v.ResolveNodeID()
			if err != nil {
				return nodeid.NodeID{}, err
			}
			nid, err := nodeid.Parse(raw)
			if err != nil {
				return nodeid.NodeID{}, err
			}
			h.seedNodeID(nid.Hex())
			return nid, nil
		})
	}
	registerNodeIDProvider()
	h.onNodeIDUpdate = func(nodeid.NodeID) {
		// Re-registering invalidates MyGo-Network/nodeid's cached LocalNodeID.
		registerNodeIDProvider()
	}
	h.appBridgeEnabled.Store(true)
	if us != nil {
		h.mux.SetLocalStack(us)
	}
	h.mux.OnChange(func(netmux.Config) {
		h.poke()
		h.pokeIdle()
	})
	h.mux.OnWake(func(id, reason, target string) {
		select {
		case h.wakeCh <- wakeReq{id: id, reason: reason, target: target}:
		default:
		}
	})
	bridgeReady := make(chan struct{})
	var bridgeOnce sync.Once
	opts := daemon.Options{
		Host:         localapi.HostAndroid,
		AndroidReady: h.ready.Load,
		OnIntent: func() {
			h.poke()
			h.pokeIdle()
		},
		UserspaceStack:      us,
		AndroidDataplane:    h.dataplane,
		AndroidCallerRouted: h.callerRouted,
		AndroidNodeID:       h.currentNodeID,
		AndroidPowerTier:    h.powerTier,
		OnBridgeReady: func(hub *appbridge.Hub) {
			h.setBridgeHub(hub)
			bridgeOnce.Do(func() { close(bridgeReady) })
		},
		OnAssistantSettings: h.onAssistantSettings,
		Version:             version.Version,
		StateDir:            h.state,
		SocketPath:          h.sock,
		Authorizer:          localapi.Authorizer{OwnerUID: uint32(os.Getuid()), Private: true},
		Policy:              health.DefaultPolicy(),
		Worker: supervisor.Config{
			SlowInterval:      60 * time.Second,
			StartPollInterval: 200 * time.Millisecond,
		},
		Logf:          logf,
		Tun:           h.mux,
		DNSSystem:     &netmux.DNS{Mux: h.mux, Servers: h.servers},
		TailscaleHost: ts,
	}
	opts.Policy.RecoveryEnabled = true
	if lib, err := etffi.Open(etffi.LibName); err == nil {
		opts.EasyTierLib = lib
	} else {
		logf("easytier library: %v", err)
		opts.EasyTierLib = brokenLib{err}
	}
	go func() {
		if err := daemon.Run(context.Background(), opts); err != nil {
			logf("daemon: %v", err)
		}
	}()
	theHost = h
	h.pmu.Lock()
	initPol := h.loadPolicy()
	h.pmu.Unlock()
	v.SetStatusNotification(!initPol.HideStatusNotification)
	go h.applyLoop()
	go h.wakeLoop()
	go h.idleLoop()
	h.watch = v.Watch(h.event)
	h.bridgeWatch = v.WatchBridge(func(ch androidvpn.BridgeChannel) {
		go func(ch androidvpn.BridgeChannel) {
			select {
			case <-bridgeReady:
			case <-time.After(15 * time.Second):
				_ = os.NewFile(uintptr(ch.FD), "expired-bridge-fd").Close()
				return
			}
			h.bridgeMu.RLock()
			hub := h.bridgeHub
			h.bridgeMu.RUnlock()
			if hub == nil {
				_ = os.NewFile(uintptr(ch.FD), "nil-bridge-fd").Close()
				return
			}
			if err := hub.ServeFD(context.Background(), ch.FD, ch.Package, uint32(ch.UID)); err != nil {
				logf("android bridge fd (%s): %v", ch.Package, err)
			}
		}(ch)
	})
	h.event(androidvpn.Event{Kind: "initial"})
	go h.eventLoop()
	return h.sock, nil
}

// Retry rebuilds the interface (after the user allowed the VPN).
func Retry() {
	if theHost != nil {
		theHost.poke()
	}
}

// Consent asks Android for the VPN consent when it needs it.
// Returns: whether the app may build its VPN.
func Consent(ctx context.Context) bool {
	if theHost == nil {
		return false
	}
	ok, err := theHost.vpn.Consent(ctx)
	if err != nil {
		theHost.logf("vpn consent: %v", err)
	}
	if ok {
		theHost.event(androidvpn.Event{Kind: "start", Detail: "consent"})
	}
	return ok
}

// wakeLoop dispatches at most one wake request per network at a time.
func (h *host) wakeLoop() {
	for req := range h.wakeCh {
		h.wakeMu.Lock()
		if h.waking[req.id] {
			h.wakeMu.Unlock()
			continue
		}
		h.waking[req.id] = true
		h.wakeMu.Unlock()
		go func(req wakeReq) {
			defer func() {
				h.wakeMu.Lock()
				delete(h.waking, req.id)
				h.wakeMu.Unlock()
			}()
			h.logf("phone: waking %s (%s %s)", req.id, req.reason, req.target)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestWake, Network: req.id})
			cancel()
			if err != nil {
				h.logf("phone: wake %s: %v", req.id, err)
			}
			h.poke()
			h.pokeIdle()
		}(req)
	}
}

// idleLoop sleeps idle connected networks into on-demand standby on a single
// event-driven deadline timer so zero background polling runs at rest, and
// immediately wakes standby networks whenever a sibling app acquires a lease.
func (h *host) idleLoop() {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-h.idleKick:
		case <-timer.C:
		}
		nextDue := h.reconcileIdle(time.Now())
		if !nextDue.IsZero() {
			timer.Reset(max(nextDue.Sub(time.Now()), time.Second))
		} else if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

// servers are the phone's own DNS servers (MyGo DNS's upstreams).
func (h *host) servers() []netip.AddrPort {
	var out []netip.AddrPort
	for _, s := range h.vpn.Underlying().DNS {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, netip.AddrPortFrom(a.Unmap().WithZone(""), 53))
		}
	}
	return out
}

// brokenLib stands for EasyTier's library when it did not load: every
// EasyTier network reports why it cannot start.
type brokenLib struct{ err error }

func (b brokenLib) Parse(string) error                  { return b.err }
func (b brokenLib) Run(string) error                    { return b.err }
func (b brokenLib) Retain(...string) error              { return nil }
func (b brokenLib) SetTunFD(string, int) error          { return b.err }
func (b brokenLib) Collect() (map[string]string, error) { return nil, errors.Join(b.err) }

// GetPolicy returns the phone's settings.
func GetPolicy() Policy {
	if theHost == nil {
		return Policy{}
	}
	theHost.pmu.Lock()
	defer theHost.pmu.Unlock()
	return theHost.loadPolicy()
}

// SetPolicy saves the phone's settings and applies them now.
// Notes: all pending lifecycle changes are owned by the host and preserved.
func SetPolicy(p Policy) bool {
	return theHost != nil && theHost.setPolicy(p)
}

// StopAll queues the same durable stop as the foreground notification, including policy holds.
func StopAll() {
	if theHost != nil {
		theHost.event(androidvpn.Event{Kind: "stop"})
	}
}

// BeginManual binds a connect, disconnect or wake to the current VPN session.
func BeginManual() ManualRequest {
	if theHost == nil {
		return func(context.Context, *localapi.Client, localapi.Request) error { return ErrPolicySave }
	}
	return theHost.manualRequest()
}

// OpenSettings opens Android's VPN settings (Always-on, lockdown).
func OpenSettings() {
	if theHost != nil {
		theHost.vpn.OpenSettings()
	}
}

// AlwaysOn reports Android's Always-on VPN setting for this app.
// Side effects: re-evaluates phone policy when Android's Always-on setting
// changes (for example after returning from Android's VPN settings).
func AlwaysOn() (on, lockdown bool) {
	if theHost == nil {
		return false, false
	}
	a := theHost.vpn.AlwaysOn()
	if theHost.lastAlwaysOn.Swap(a.On) != a.On {
		theHost.event(androidvpn.Event{Kind: "policy"})
	}
	return a.On, a.Lockdown
}

// CurrentLink returns the phone's current underlying link and charging state.
func CurrentLink() Link {
	if theHost == nil {
		return Link{}
	}
	return theHost.currentLink()
}

// SetLinkListener registers a callback invoked whenever the phone's link or
// charging state changes (nil clears it).
func SetLinkListener(fn func(Link)) {
	if theHost != nil {
		theHost.setLinkListener(fn)
	}
}

// CurrentWiFi is the Wi-Fi the phone uses ("" when none or its name is
// unknown).
func CurrentWiFi() string {
	if theHost == nil {
		return ""
	}
	u := theHost.vpn.Underlying()
	if !u.WiFi {
		return ""
	}
	return u.SSID
}

// AskLocation asks for the permission reading the Wi-Fi's name needs.
func AskLocation(ctx context.Context) bool {
	if theHost == nil {
		return false
	}
	ok, _ := theHost.vpn.AskLocation(ctx)
	return ok
}

// LocationAccess reports whether location permission covers none, foreground, or background.
func LocationAccess() string {
	if theHost == nil {
		return ""
	}
	return theHost.vpn.LocationAccess()
}

// AskBackgroundLocation asks for background location access so Trusted Wi-Fi can
// read the SSID while Always-on VPN runs in the background.
func AskBackgroundLocation(ctx context.Context) string {
	if theHost == nil {
		return ""
	}
	acc, _ := theHost.vpn.AskBackgroundLocation(ctx)
	return acc
}

// Apps lists the phone's launchable apps.
func Apps() []App {
	if theHost == nil {
		return nil
	}
	var out []App
	for _, a := range theHost.vpn.Apps() {
		out = append(out, App{Package: a.Package, Label: a.Label})
	}
	return out
}

// BatteryOptimizationIgnored reports whether Android is currently ignoring
// battery optimizations (Unrestricted background usage) for this app.
func BatteryOptimizationIgnored() bool {
	if theHost == nil {
		return false
	}
	return theHost.vpn.BatteryOptimizationIgnored()
}

// RequestIgnoreBatteryOptimizations opens Android's battery optimization
// exemption dialog or settings page (with OEM ROM fallbacks).
func RequestIgnoreBatteryOptimizations() {
	if theHost != nil {
		theHost.vpn.RequestIgnoreBatteryOptimizations()
	}
}
