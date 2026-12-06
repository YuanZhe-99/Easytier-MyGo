//go:build darwin

package balancer

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"sync"

	"golang.org/x/sys/unix"
)

var (
	adapterIP     = netip.MustParseAddr(adapterAddr)
	findInterface = FindInterface
)

// rawForwarder injects non-balancer-sourced IPv4 packets (such as inbound
// connection replies or explicitly source-bound sockets) onto their source
// interface using SOCK_RAW + IP_HDRINCL + IP_BOUND_IF.
type rawForwarder struct {
	mu     sync.Mutex
	fds    map[int]int
	closed bool
	sendFn func(ifIndex int, dst netip.Addr, raw []byte) error
}

// prepareRawIPv4 converts an IPv4 packet from wire format into the layout
// expected by XNU's IP_HDRINCL raw socket: ip_len and ip_off in host byte
// order and ip_sum zeroed so the kernel computes it.
// Inputs: pkt is a complete IPv4 packet of at least 20 bytes.
// Returns: a cloned slice formatted for XNU SOCK_RAW with IP_HDRINCL.
func prepareRawIPv4(pkt []byte) []byte {
	raw := slices.Clone(pkt)
	if len(raw) < 20 {
		return raw
	}
	binary.NativeEndian.PutUint16(raw[2:4], binary.BigEndian.Uint16(pkt[2:4]))
	binary.NativeEndian.PutUint16(raw[6:8], binary.BigEndian.Uint16(pkt[6:8]))
	raw[10], raw[11] = 0, 0
	return raw
}

// send writes pkt to dst bound to ifIndex via a cached raw socket.
func (r *rawForwarder) send(ifIndex int, dst netip.Addr, pkt []byte) error {
	raw := prepareRawIPv4(pkt)
	if r.sendFn != nil {
		return r.sendFn(ifIndex, dst, raw)
	}
	fd, err := r.socketFor(ifIndex)
	if err != nil {
		return err
	}
	sa := &unix.SockaddrInet4{Addr: dst.As4()}
	err = unix.Sendto(fd, raw, 0, sa)
	if err != nil && (errors.Is(err, unix.ENXIO) || errors.Is(err, unix.ENETDOWN) || errors.Is(err, unix.EBADF)) {
		r.evict(ifIndex, fd)
	}
	return err
}

func (r *rawForwarder) socketFor(ifIndex int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return -1, errors.New("raw forwarder closed")
	}
	if fd, ok := r.fds[ifIndex]; ok {
		return fd, nil
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_RAW)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_HDRINCL, 1); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_BOUND_IF, ifIndex); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if r.fds == nil {
		r.fds = map[int]int{}
	}
	r.fds[ifIndex] = fd
	return fd, nil
}

func (r *rawForwarder) evict(ifIndex, fd int) {
	r.mu.Lock()
	if cur, ok := r.fds[ifIndex]; ok && cur == fd {
		delete(r.fds, ifIndex)
		_ = unix.Close(cur)
	}
	r.mu.Unlock()
}

func (r *rawForwarder) close() {
	r.mu.Lock()
	fds := r.fds
	r.fds = nil
	r.closed = true
	r.mu.Unlock()
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
}

// passthrough intercepts IPv4 packets entering the balancer utun that do
// not originate from the balancer's own address (169.254.83.1), forwarding
// packets sourced from one of this computer's network addresses back out
// that network's interface so inbound replies keep their original path.
// Inputs: pkt is a valid IPv4 packet of at least 20 bytes.
// Returns: true if the packet was handled or dropped and must not enter
// gVisor or answerEcho; false for balanced outbound traffic.
func (b *Balancer) passthrough(pkt []byte) bool {
	src := netip.AddrFrom4([4]byte(pkt[12:16]))
	if src == adapterIP {
		return false
	}
	dst := netip.AddrFrom4([4]byte(pkt[16:20]))
	b.mu.Lock()
	ifIndex := b.ownIfs[src]
	balIdx := b.balIfIndex
	b.mu.Unlock()
	if ifIndex == 0 {
		if idx, _, ok := findInterface(src); ok {
			ifIndex = idx
		}
	}
	if ifIndex == 0 || (balIdx != 0 && ifIndex == balIdx) {
		return true
	}
	if err := b.raw.send(ifIndex, dst, pkt); err != nil && b.logf != nil {
		b.logf("balancer passthrough %s -> %s (if %d): %v", src, dst, ifIndex, err)
	}
	return true
}
