//go:build android

package phonehost

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/daemon"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/etffi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsengine"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
)

type wakeReq struct {
	id     string
	reason string
	target string
}

// host ties the daemon to the VPN.
type host struct {
	vpn      androidvpn.VPN
	mux      *netmux.Mux
	ts       *tsengine.Host
	sock     string
	state    string
	logf     func(string, ...any)
	kick     chan struct{}
	idleKick chan struct{}
	wakeCh   chan wakeReq
	watch    io.Closer
	// pmu serializes the policy file; paused is whether the phone holds a
	// network off by itself.
	pmu    sync.Mutex
	paused atomic.Bool

	screenMu    sync.Mutex
	screenOff   bool
	screenOffAt time.Time
	doze        bool

	wakeMu sync.Mutex
	waking map[string]bool
}

var (
	once    sync.Once
	theHost *host
	sock    string
	errOut  error
)

// Start runs the daemon in this process once and returns its socket.
// Side effects: opens EasyTier's library, starts the daemon, the
// dispatcher and the VPN's event watch; later calls return the same.
func Start(logf func(string, ...any)) (string, error) {
	once.Do(func() { sock, errOut = start(logf) })
	return sock, errOut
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
	ts := tsengine.New(v.DeviceName, logf)
	h := &host{
		vpn:      v,
		mux:      netmux.New(netmux.Options{TrackActivity: true, Logf: logf}),
		ts:       ts,
		sock:     filepath.Join(home, "ctl.sock"),
		state:    filepath.Join(home, "state"),
		logf:     logf,
		kick:     make(chan struct{}, 1),
		idleKick: make(chan struct{}, 1),
		wakeCh:   make(chan wakeReq, 8),
		waking:   map[string]bool{},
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
	opts := daemon.Options{
		Host:       localapi.HostAndroid,
		Version:    version.Version,
		StateDir:   h.state,
		SocketPath: h.sock,
		Authorizer: localapi.Authorizer{OwnerUID: uint32(os.Getuid()), Private: true},
		Policy:     health.DefaultPolicy(),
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
	go h.applyLoop()
	go h.wakeLoop()
	go h.idleLoop()
	h.watch = v.Watch(h.event)
	go func() {
		if h.waitDaemon() {
			h.evaluate()
			h.pokeIdle()
		}
	}()
	return h.sock, nil
}

// poke asks the apply loop to rebuild the interface.
func (h *host) poke() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

func (h *host) pokeIdle() {
	select {
	case h.idleKick <- struct{}{}:
	default:
	}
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
	return ok
}

// applyLoop keeps the VPN interface what the dispatcher needs: built
// while a network has addresses, gone when none has. Coalesces bursts of
// changes and updates notification status in place when the interface
// configuration itself did not change.
func (h *host) applyLoop() {
	var (
		lastKey    string
		lastStatus string
	)
	const debounce = 150 * time.Millisecond
	for range h.kick {
		time.Sleep(debounce)
		for {
			select {
			case <-h.kick:
			default:
				goto apply
			}
		}
	apply:
		c := h.mux.Config()
		cfg := androidvpn.Config{Session: Session, MTU: netmux.MTU, Search: c.Search, Status: h.status()}
		if c.Empty() {
			// Under Always-on VPN Android restarts a VPN that stops, so
			// the service stays with an interface that carries nothing.
			if !h.vpn.AlwaysOn().On {
				if h.mux.HasVPN() {
					h.mux.CloseVPN()
				}
				h.vpn.Stop()
				lastKey, lastStatus = "", ""
				continue
			}
			cfg.Addresses = []string{netip.PrefixFrom(netmux.DNSAddr, 32).String()}
			cfg.Status = ""
		}
		for _, a := range c.Addresses {
			cfg.Addresses = append(cfg.Addresses, a.String())
		}
		for _, r := range c.Routes {
			cfg.Routes = append(cfg.Routes, r.String())
		}
		if c.DNS.IsValid() {
			cfg.DNS = []string{c.DNS.String()}
		}
		h.pmu.Lock()
		p := h.loadPolicy()
		h.pmu.Unlock()
		if len(p.Inside) > 0 {
			cfg.Allowed = p.Inside
		} else {
			cfg.Disallowed = p.Outside
		}
		key := configKey(cfg)
		if key == lastKey && h.mux.HasVPN() {
			if cfg.Status != lastStatus {
				h.vpn.UpdateStatus(cfg.Status)
				lastStatus = cfg.Status
			}
			continue
		}
		fd, err := h.vpn.Establish(cfg)
		if err != nil {
			h.logf("vpn: %v", err)
			continue
		}
		lastKey, lastStatus = key, cfg.Status
		h.mux.SetVPN(int(fd))
	}
}

func configKey(cfg androidvpn.Config) string {
	var b strings.Builder
	for _, list := range [][]string{cfg.Addresses, cfg.Routes, cfg.DNS, cfg.Search, cfg.Allowed, cfg.Disallowed} {
		b.WriteByte('\n')
		for _, s := range list {
			b.WriteString(s)
			b.WriteByte(',')
		}
	}
	return b.String()
}

// status names the active and standby networks, for the notification.
func (h *host) status() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return ""
	}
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
	return statusText(active, standby)
}

// event handles the VPN service's events.
func (h *host) event(e androidvpn.Event) {
	switch e.Kind {
	case "stop", "revoke":
		// The user disconnected from the notification or the tile, or
		// Android gave the VPN to another app: every network stops, and
		// the tile can bring them back.
		h.logf("vpn %s (%s): disconnecting", e.Kind, e.Detail)
		off := h.disconnectAll()
		h.pmu.Lock()
		p := h.loadPolicy()
		p.Resume = append(off, p.Paused...)
		p.Paused = nil
		h.savePolicy(p)
		h.pmu.Unlock()
		h.paused.Store(false)
		if e.Kind == "stop" && h.vpn.AlwaysOn().On {
			// Android would restart a VPN that stops: keep the interface
			// that carries nothing (applyLoop).
			h.poke()
			return
		}
		h.mux.CloseVPN()
		h.vpn.Stop()
	case "start":
		// Always-on VPN or the tile started the service: the daemon starts
		// the networks the user left connected. The tile also brings back
		// those the last Disconnect turned off. With none running, there
		// is no VPN to keep.
		h.logf("vpn started by %s", e.Detail)
		go func() {
			if !h.waitDaemon() || h.anyRunning() {
				return
			}
			if e.Detail == "tile" {
				h.resume()
			}
			time.Sleep(15 * time.Second)
			if !h.anyRunning() {
				h.poke()
			}
		}()
	case "network":
		// Notify Tailscale's NetMon immediately and re-evaluate phone policy.
		go func() {
			if h.ts != nil {
				h.ts.NetworkChanged()
			}
			h.evaluate()
		}()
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
	}
}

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
// event-driven deadline timer so zero background polling runs at rest.
func (h *host) idleLoop() {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-h.idleKick:
		case <-timer.C:
		}
		now := time.Now()
		h.pmu.Lock()
		p := h.loadPolicy()
		h.pmu.Unlock()
		h.screenMu.Lock()
		screenOff, screenOffAt, doze := h.screenOff, h.screenOffAt, h.doze
		h.screenMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c := localapi.NewClient(h.sock)
		resp, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
		var nextDue time.Time
		if err == nil {
			timeout := p.IdleTimeout()
			for _, n := range resp.Networks {
				if !n.Run || n.State == localapi.StateStopped || n.State == localapi.StateStandby {
					continue
				}
				hasExit := n.ExitNode != nil && (n.ExitNode.State == localapi.ExitNodeActive || n.ExitNode.ActingAsExit)
				if n.State != localapi.StateConnected {
					if p.ShouldSleep(hasExit) {
						due := now.Add(15 * time.Second)
						if nextDue.IsZero() || due.Before(nextDue) {
							nextDue = due
						}
					}
					continue
				}
				if !p.ShouldSleep(hasExit) || !h.mux.HasRoutes(n.ID) {
					continue
				}
				if h.mux.Waking(n.ID) {
					due := now.Add(15 * time.Second)
					if nextDue.IsZero() || due.Before(nextDue) {
						nextDue = due
					}
					continue
				}
				lastAct := h.mux.LastActivity(n.ID)
				if n.StartedAt.After(lastAct) {
					lastAct = n.StartedAt
				}
				if lastAct.IsZero() {
					lastAct = now
				}
				effTimeout := timeout
				sinceBase := lastAct
				if doze {
					effTimeout = 0
				} else if screenOff && effTimeout > 30*time.Second {
					effTimeout = 30 * time.Second
					if screenOffAt.After(sinceBase) {
						sinceBase = screenOffAt
					}
				}
				due := sinceBase.Add(effTimeout)
				if !now.Before(due) {
					h.logf("phone: putting idle network %s into standby", n.ID)
					if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSleep, Network: n.ID}); err != nil {
						h.logf("phone: sleep %s: %v", n.ID, err)
					} else {
						h.poke()
					}
				} else if nextDue.IsZero() || due.Before(nextDue) {
					nextDue = due
				}
			}
		}
		cancel()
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

// disconnectAll turns every network's run intent off.
// Returns: the networks it turned off.
func (h *host) disconnectAll() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	resp, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		h.logf("vpn: list networks: %v", err)
		return nil
	}
	var off []string
	for _, n := range resp.Networks {
		if n.Run {
			if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: n.ID}); err != nil {
				h.logf("vpn: disconnect %s: %v", n.ID, err)
				continue
			}
			off = append(off, n.ID)
		}
	}
	return off
}

// resume connects the networks the last Disconnect turned off, once.
func (h *host) resume() {
	h.pmu.Lock()
	p := h.loadPolicy()
	ids := p.Resume
	p.Resume = nil
	if len(ids) > 0 {
		h.savePolicy(p)
	}
	h.pmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	for _, id := range ids {
		h.logf("phone: %s back on", id)
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestConnect, Network: id}); err != nil {
			h.logf("phone: connect %s: %v", id, err)
		}
	}
}

// anyRunning reports whether a network is meant to run.
func (h *host) anyRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := localapi.NewClient(h.sock).Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return true
	}
	for _, n := range resp.Networks {
		if n.Run {
			return true
		}
	}
	return false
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

// policyPath is the phone's settings file.
func (h *host) policyPath() string { return filepath.Join(h.state, "phone.json") }

// loadPolicy reads the phone's settings (zero when none are saved).
func (h *host) loadPolicy() Policy {
	var p Policy
	if _, err := fsutil.ReadJSON(h.policyPath(), &p); err != nil {
		h.logf("phone settings: %v", err)
	}
	return p
}

// savePolicy writes the phone's settings.
func (h *host) savePolicy(p Policy) {
	if err := fsutil.WriteJSON(h.policyPath(), p); err != nil {
		h.logf("phone settings: %v", err)
	}
}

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
// Notes: the paused and resume lists are the host's own and are kept.
func SetPolicy(p Policy) {
	h := theHost
	if h == nil {
		return
	}
	h.pmu.Lock()
	old := h.loadPolicy()
	p.Paused, p.Resume = old.Paused, old.Resume
	h.savePolicy(p)
	h.pmu.Unlock()
	go h.evaluate()
	h.poke() // the apps outside may have changed
	h.pokeIdle()
}

// Unpause forgets that the phone turned a network off itself, and what the
// last Disconnect turned off: the user turned a network on or off by hand.
func Unpause(id string) {
	h := theHost
	if h == nil {
		return
	}
	h.pmu.Lock()
	p := h.loadPolicy()
	if slices.Contains(p.Paused, id) || len(p.Resume) > 0 {
		p.Unpause(id)
		p.Resume = nil
		h.savePolicy(p)
	}
	h.pmu.Unlock()
}

// evaluate applies the policy to the phone's current connection: networks
// held by it are turned off and remembered, those no longer held come back.
func (h *host) evaluate() {
	u := h.vpn.Underlying()
	l := Link{Connected: u.Connected, WiFi: u.WiFi, SSID: u.SSID}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := localapi.NewClient(h.sock)
	resp, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return
	}
	var running []string
	for _, n := range resp.Networks {
		if n.Run {
			running = append(running, n.ID)
		}
	}
	h.pmu.Lock()
	p := h.loadPolicy()
	stop, start, paused := p.Decide(l, running)
	changed := !slices.Equal(paused, p.Paused)
	if changed {
		p.Paused = paused
		h.savePolicy(p)
	}
	h.pmu.Unlock()
	h.paused.Store(len(paused) > 0)
	for _, id := range stop {
		h.logf("phone: %s off on this connection", id)
		_, _ = c.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: id})
	}
	for _, id := range start {
		h.logf("phone: %s back on", id)
		_, _ = c.Do(ctx, localapi.Request{Type: localapi.RequestConnect, Network: id})
	}
	if changed || len(stop) > 0 || len(start) > 0 {
		h.poke()
	}
	h.pokeIdle()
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

// OpenSettings opens Android's VPN settings (Always-on, lockdown).
func OpenSettings() {
	if theHost != nil {
		theHost.vpn.OpenSettings()
	}
}

// AlwaysOn reports Android's Always-on VPN setting for this app.
func AlwaysOn() (on, lockdown bool) {
	if theHost == nil {
		return false, false
	}
	a := theHost.vpn.AlwaysOn()
	return a.On, a.Lockdown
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
