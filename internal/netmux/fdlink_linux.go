//go:build linux

package netmux

import (
	"os"
	"strconv"
	"syscall"
)

// FDLink wraps a pollable file descriptor (such as an Android VpnService TUN
// fd or a socketpair end handed to libeasytier_ffi) as a PacketLink.
type FDLink struct {
	f          *os.File
	nonBlockTx bool
}

// NewFDLink takes ownership of fd as a PacketLink.
// Inputs: fd is the OS file descriptor; name labels the os.File; nonBlockTx
// uses MSG_DONTWAIT sends (for backend socketpairs so a full engine never
// stalls the VPN read loop).
func NewFDLink(fd int, name string, nonBlockTx bool) *FDLink {
	if nonBlockTx {
		_ = syscall.SetNonblock(fd, true)
	}
	return &FDLink{
		f:          os.NewFile(uintptr(fd), name),
		nonBlockTx: nonBlockTx,
	}
}

// ReadPacket reads one raw IP packet into buf.
func (l *FDLink) ReadPacket(buf []byte) (int, error) {
	return l.f.Read(buf)
}

// WritePacket writes one raw IP packet (non-blocking when nonBlockTx is set).
func (l *FDLink) WritePacket(pkt []byte) error {
	if !l.nonBlockTx {
		_, err := l.f.Write(pkt)
		return err
	}
	rc, err := l.f.SyscallConn()
	if err != nil {
		_, err = l.f.Write(pkt)
		return err
	}
	var werr error
	if err := rc.Write(func(fd uintptr) bool {
		werr = syscall.Sendto(int(fd), pkt, syscall.MSG_DONTWAIT, nil)
		return true
	}); err != nil {
		return err
	}
	return werr
}

// Close closes the underlying file descriptor.
func (l *FDLink) Close() error {
	return l.f.Close()
}

// Attach wraps a Linux/Android packet socket fd (e.g. libeasytier_ffi's
// socketpair) as a non-blocking FDLink and attaches it to backend id.
func (m *Mux) Attach(id string, fd int) {
	m.AttachLink(id, NewFDLink(fd, "net-"+id, true))
}

// SetVPN wraps an Android VpnService TUN descriptor as the host ingress link.
func (m *Mux) SetVPN(fd int) {
	m.SetIngress(vpnLink(NewFDLink(fd, "vpn-"+strconv.Itoa(fd), false), m.Addresses()))
}
