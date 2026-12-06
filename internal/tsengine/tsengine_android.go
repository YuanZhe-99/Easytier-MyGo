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
	"syscall"
	"time"

	"github.com/tailscale/wireguard-go/tun"
	// Interfaces when Android denies the app netlink (net.Interfaces
	// fails with "netlinkrib: permission denied" on most phones): the
	// addresses the kernel picks for outbound sockets. Inert where
	// net.Interfaces works; its DNS part is off in cgo builds.
	_ "tailscale.com/feature/androidbin"
	"tailscale.com/ipn/store"
	"tailscale.com/tsnet"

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

// Start runs a network's node: its identity at stateFile, its other files
// in dataDir, its packets on a packet socket.
// Returns: a dialer of the node's LocalAPI and the host's end of the
// packet socket (the caller owns it).
func (h *Host) Start(id, stateFile, dataDir string, s tsdoc.Settings) (func(context.Context) (net.Conn, error), int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.nodes[id]; ok {
		return nil, -1, errors.New("this network's node is already running")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, -1, err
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
		return nil, -1, fmt.Errorf("identity: %w", err)
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		return nil, -1, err
	}
	name := s.Hostname
	if name == "" && h.Hostname != nil {
		name = h.Hostname()
	}
	dev := newPairTun(fds[1]) // owns fds[1] from here on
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
	// A failed start closes the server and the device through their own
	// Close: closing fds[1] by number left the device's file to close that
	// number again later, by then another file's (Android aborts the app
	// for that).
	fail := func(err error) (func(context.Context) (net.Conn, error), int, error) {
		srv.Close()
		dev.Close()
		syscall.Close(fds[0])
		return nil, -1, err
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
	return dial, fds[0], nil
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

// pairTun is a tun.Device over one end of a packet socket: one IP packet
// per message, no packet-information header.
type pairTun struct {
	f      *os.File
	events chan tun.Event
	once   sync.Once
}

func newPairTun(fd int) *pairTun {
	_ = syscall.SetNonblock(fd, true) // pollable: Close ends a pending Read
	t := &pairTun{f: os.NewFile(uintptr(fd), "tsnet-tun"), events: make(chan tun.Event, 1)}
	t.events <- tun.EventUp
	return t
}

// Read reads one packet after the spacing the caller reserves.
func (t *pairTun) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	off := tun.ReadPacketSpacing
	n, err := t.f.Read(slab[off : len(slab)-tun.ReadPacketSpacing])
	if err != nil {
		return 0, err
	}
	packets[0] = tun.ReadPacket{Offset: off, Size: n}
	return 1, nil
}

// Write writes each packet as one message.
func (t *pairTun) Write(bufs [][]byte, offset int) (int, error) {
	for i, b := range bufs {
		if _, err := t.f.Write(b[offset:]); err != nil {
			return i, err
		}
	}
	return len(bufs), nil
}

func (t *pairTun) File() *os.File           { return nil }
func (t *pairTun) MTU() (int, error)        { return 1280, nil }
func (t *pairTun) Name() (string, error)    { return "mygo-ts", nil }
func (t *pairTun) Events() <-chan tun.Event { return t.events }
func (t *pairTun) BatchSize() int           { return 1 }

// Close closes the device once.
func (t *pairTun) Close() error {
	t.once.Do(func() { close(t.events); t.f.Close() })
	return nil
}
