//go:build android

package tsengine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	// Interfaces when Android denies the app netlink (net.Interfaces
	// fails with "netlinkrib: permission denied" on most phones): the
	// addresses the kernel picks for outbound sockets. Inert where
	// net.Interfaces works; its DNS part is off in cgo builds.
	_ "tailscale.com/feature/androidbin"
	"tailscale.com/ipn/store"
	"tailscale.com/tsnet"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// Host runs the nodes. Safe for concurrent use.
type Host struct {
	// Hostname is the node's name when the document sets none (the
	// phone's name).
	Hostname func() string
	Logf     func(string, ...any)

	mu    sync.Mutex
	nodes map[string]node
}

// startServer starts a node's server (tests replace it to make a start
// fail).
var startServer = (*tsnet.Server).Start

// node is one running network's server and its log file.
type node struct {
	srv *tsnet.Server
	log *os.File
}

// New makes a host. Tailscale's log upload is off for every node, as for
// the desktop's (no logs, no support).
func New(hostname func() string, logf func(string, ...any)) *Host {
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Host{Hostname: hostname, Logf: logf, nodes: map[string]node{}}
}

// Start satisfies supervisor.TailscaleHost for callers that still expect a
// file descriptor; Android Fusion mode uses StartLink for zero-syscall MemTun.
func (h *Host) Start(id, stateFile, dataDir string, s tsdoc.Settings) (func(context.Context) (net.Conn, error), int, error) {
	dial, link, err := h.StartLink(id, stateFile, dataDir, s)
	if err != nil {
		return nil, -1, err
	}
	_ = link.Close()
	return dial, -1, nil
}

// StartLink runs a network's tsnet node in-process connected directly via a
// zero-syscall MemTun PacketLink.
// Returns: a LocalAPI dialer and the netmux.PacketLink end (owned by the caller).
func (h *Host) StartLink(id, stateFile, dataDir string, s tsdoc.Settings) (func(context.Context) (net.Conn, error), netmux.PacketLink, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.nodes[id]; ok {
		return nil, nil, errors.New("this network's node is already running")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, nil, err
	}
	logf := func(string, ...any) {}
	f, err := os.OpenFile(filepath.Join(dataDir, "tsnet.log"), os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err == nil {
		const maxTSLogBytes = 256 * 1024
		var (
			mu      sync.Mutex
			written int64
		)
		logf = func(format string, a ...any) {
			if strings.HasPrefix(format, "[v1]") || strings.HasPrefix(format, "[v2]") {
				return
			}
			line := fmt.Sprintf(time.Now().Format("15:04:05.000 ")+format+"\n", a...)
			mu.Lock()
			if written >= maxTSLogBytes {
				_ = f.Truncate(0)
				_, _ = f.Seek(0, 0)
				written = 0
			}
			n, _ := f.WriteString(line)
			written += int64(n)
			mu.Unlock()
		}
	}
	ok := false
	defer func() {
		if !ok && f != nil {
			f.Close()
		}
	}()
	st, err := store.New(logf, stateFile)
	if err != nil {
		return nil, nil, fmt.Errorf("identity: %w", err)
	}
	name := s.Hostname
	if name == "" && h.Hostname != nil {
		name = h.Hostname()
	}
	dev := NewMemTun("mygo-ts-"+id, netmux.MTU)
	srv := &tsnet.Server{
		Dir:        dataDir,
		Store:      st,
		Hostname:   name,
		ControlURL: s.ControlURL,
		Port:       s.Port,
		Tun:        dev,
		Logf:       logf,
		UserLogf:   logf,
	}
	fail := func(err error) (func(context.Context) (net.Conn, error), netmux.PacketLink, error) {
		srv.Close()
		dev.Close()
		return nil, nil, err
	}
	if err := startServer(srv); err != nil {
		return fail(err)
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return fail(err)
	}
	h.nodes[id] = node{srv: srv, log: f}
	ok = true
	dial := func(ctx context.Context) (net.Conn, error) { return lc.Dial(ctx, "tcp", "local-tailscaled.sock:80") }
	return dial, dev, nil
}

// Stop stops a network's node; its identity stays.
func (h *Host) Stop(id string) {
	h.mu.Lock()
	n, found := h.nodes[id]
	delete(h.nodes, id)
	h.mu.Unlock()
	if !found {
		return
	}
	if err := n.srv.Close(); err != nil {
		h.Logf("tailscale %s: stop: %v", id, err)
	}
	if n.log != nil {
		n.log.Close()
	}
}

// Dial opens a TCP or UDP connection through network id's running tsnet node
// (used by MyGo DNS for independent per-DNS Tailscale exit routing on Android).
func (h *Host) Dial(ctx context.Context, id, network, addr string) (net.Conn, error) {
	h.mu.Lock()
	n, found := h.nodes[id]
	h.mu.Unlock()
	if !found || n.srv == nil {
		return nil, fmt.Errorf("tailscale network %s is not running", id)
	}
	return n.srv.Dial(ctx, network, addr)
}

// NetworkChanged notifies every running node's NetMon so Tailscale probes
// reachability immediately after Android switches connectivity (Wi-Fi/cellular).
func (h *Host) NetworkChanged() {
	h.mu.Lock()
	srvs := make([]*tsnet.Server, 0, len(h.nodes))
	for _, n := range h.nodes {
		if n.srv != nil {
			srvs = append(srvs, n.srv)
		}
	}
	h.mu.Unlock()
	for _, s := range srvs {
		if sys := s.Sys(); sys != nil && sys.NetMon.Get() != nil {
			sys.NetMon.Get().InjectEvent()
		}
	}
}
