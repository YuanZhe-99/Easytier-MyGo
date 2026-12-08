package tsengine

import (
	"errors"
	"io"
	"os"
	"sync"

	"github.com/tailscale/wireguard-go/tun"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

const memTunQueueSize = 256

var (
	errMemTunClosed = errors.New("memtun closed")
	errMemTunFull   = errors.New("memtun queue full")
)

// MemTun is a zero-syscall in-memory packet bridge connecting an in-process
// Tailscale tsnet engine (wireguard-go/tun.Device) directly to EasyTier-MyGo's
// netmux.Mux (netmux.PacketLink) without kernel AF_UNIX socketpairs.
type MemTun struct {
	name       string
	mtu        int
	toEngine   chan []byte
	fromEngine chan []byte
	events     chan tun.Event
	done       chan struct{}
	closeOnce  sync.Once
}

var (
	_ tun.Device        = (*MemTun)(nil)
	_ netmux.PacketLink = (*MemTun)(nil)
)

// NewMemTun creates a bidirectional in-memory packet tunnel with bounded queues.
// Inputs: name labels the virtual TUN device; mtu sets the reported MTU (0 defaults to netmux.MTU).
func NewMemTun(name string, mtu int) *MemTun {
	if name == "" {
		name = "mygo-ts"
	}
	if mtu <= 0 {
		mtu = netmux.MTU
	}
	t := &MemTun{
		name:       name,
		mtu:        mtu,
		toEngine:   make(chan []byte, memTunQueueSize),
		fromEngine: make(chan []byte, memTunQueueSize),
		events:     make(chan tun.Event, 1),
		done:       make(chan struct{}),
	}
	t.events <- tun.EventUp
	return t
}

// Read delivers one outbound IP packet from netmux into wireguard-go's slab
// buffer at tun.ReadPacketSpacing (implements tun.Device).
func (t *MemTun) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	select {
	case <-t.done:
		return 0, io.EOF
	case pkt := <-t.toEngine:
		off := tun.ReadPacketSpacing
		maxLen := len(slab) - 2*tun.ReadPacketSpacing
		if maxLen <= 0 {
			return 0, io.ErrShortBuffer
		}
		if len(pkt) > maxLen {
			pkt = pkt[:maxLen]
		}
		n := copy(slab[off:], pkt)
		packets[0] = tun.ReadPacket{Offset: off, Size: n}
		return 1, nil
	}
}

// Write hands inbound IP packets from wireguard-go to netmux (implements tun.Device).
// Notes: non-blocking drop on queue overflow prevents a stalled reader from
// wedging wireguard-go's decryption loop.
func (t *MemTun) Write(bufs [][]byte, offset int) (int, error) {
	select {
	case <-t.done:
		return 0, errMemTunClosed
	default:
	}
	written := 0
	for _, b := range bufs {
		if offset >= len(b) {
			continue
		}
		payload := b[offset:]
		cp := make([]byte, len(payload))
		copy(cp, payload)
		select {
		case <-t.done:
			return written, errMemTunClosed
		case t.fromEngine <- cp:
			written++
		default:
			// Queue full: drop packet to stay non-blocking.
		}
	}
	return written, nil
}

// File returns nil because MemTun has no kernel file descriptor.
func (t *MemTun) File() *os.File { return nil }

// MTU returns the virtual tunnel MTU.
func (t *MemTun) MTU() (int, error) { return t.mtu, nil }

// Name returns the virtual tunnel name.
func (t *MemTun) Name() (string, error) { return t.name, nil }

// Events returns the TUN lifecycle event channel.
func (t *MemTun) Events() <-chan tun.Event { return t.events }

// BatchSize returns 1 (single-packet delivery).
func (t *MemTun) BatchSize() int { return 1 }

// ReadPacket reads one inbound IP packet produced by the Tailscale engine into
// buf (implements netmux.PacketLink).
func (t *MemTun) ReadPacket(buf []byte) (int, error) {
	select {
	case <-t.done:
		return 0, io.EOF
	case pkt := <-t.fromEngine:
		return copy(buf, pkt), nil
	}
}

// WritePacket delivers one outbound IP packet from netmux into the Tailscale
// engine without blocking (implements netmux.PacketLink).
func (t *MemTun) WritePacket(pkt []byte) error {
	select {
	case <-t.done:
		return errMemTunClosed
	default:
	}
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	select {
	case <-t.done:
		return errMemTunClosed
	case t.toEngine <- cp:
		return nil
	default:
		return errMemTunFull
	}
}

// Close shuts down MemTun once, unblocking any concurrent Read or ReadPacket.
func (t *MemTun) Close() error {
	t.closeOnce.Do(func() {
		close(t.done)
		close(t.events)
	})
	return nil
}
