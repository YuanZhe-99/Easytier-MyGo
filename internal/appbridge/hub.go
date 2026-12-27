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
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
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
	CapabilitiesKnown bool
	ScopedSOCKS5      bool
	InboundTCP        bool
	LoopbackTCPPorts  string
	ID                string
	Kind              string
	Name              string
	PublicNetID       string
	Connected         bool
	SelfIPv4          string
	SelfIPv6          string
	MagicDNSDomain    string
	ScopedDomain      string
	PeerCount         int
}

// PeerSnapshot is a secret-free summary of one overlay peer visible across
// active networks.
type PeerSnapshot struct {
	Paths            []bridge.PeerPath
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
	TrustedWiFi            bool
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

// Hub implements bridge.Handler and manages desktop bridge.sock lifecycle,
// Android FD connections, service registrations, standby leases, watch streams,
// and inbound virtual stream forwarding.
type Hub struct {
	perms    localipc.Permissions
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

	conns    map[string]*connState
	ports    map[uint16]*acceptPort
	view     *watchView
	passive  map[uint64]chan struct{}
	watchers map[uint64]chan struct{}
	watchSeq uint64
	regSeq   uint64

	refreshes       map[bridge.ResolveQuery]*refreshFlight
	resolveCooldown time.Duration // optional test override; 0 uses resolveRefreshCooldown
	watchCoalesce   time.Duration // optional test override; 0 uses watchCoalesceInterval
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
		perms:     perms,
		provider:  provider,
		logf:      logf,
		conns:     map[string]*connState{},
		ports:     map[uint16]*acceptPort{},
		refreshes: map[bridge.ResolveQuery]*refreshFlight{},
		passive:   map[uint64]chan struct{}{},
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

// requireEnabled returns CodeDisabled when the App Network Assistant is turned off.
func (h *Hub) requireEnabled() error {
	if !h.enabled.Load() || !h.provider.RuntimeState().Enabled {
		return &bridge.APIError{Code: bridge.CodeDisabled, Message: "App Network Assistant is disabled"}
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

// HandleForward implements bridge.Handler.
func (h *Hub) HandleForward(_ context.Context, _ bridge.Caller, _ bridge.ForwardHeader, _ net.Conn) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	return &bridge.APIError{Code: bridge.CodeUnsupported, Message: "explicit client-initiated forward not supported; use listen.accept or proxy.socks5"}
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
