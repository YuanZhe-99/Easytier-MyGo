//go:build !android

package netmux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"syscall"

	sing "github.com/sagernet/sing-tun"
	singbuf "github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

// SingStacks lists the stacks that can run without changing the host firewall.
// Upstream System.start adds an unrestricted Windows inbound rule even under external configuration.
func SingStacks() []string {
	stacks := []string{"gvisor"}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		stacks = append(stacks, "system")
		if sing.WithGVisor {
			stacks = append(stacks, "mixed")
		}
	}
	return stacks
}

// ValidateAdapter rejects unsupported settings before opening a privileged device.
func ValidateAdapter(backend, stack string) error {
	switch backend {
	case "", "native":
		if stack == "" || stack == "gvisor" {
			return nil
		}
	case "sing-tun":
		if stack == "" || slices.Contains(SingStacks(), stack) {
			return nil
		}
	}
	return errors.New("unsupported Fusion adapter or stack")
}

// singDevice translates byte counts and macOS address-family headers to IP packet batches.
type singDevice struct {
	sing.Tun
	opts sing.Options
}

// openSingDevice leaves address, DNS, routing and firewall ownership with MyGo.
// Windows must use the helper's on-disk wintun.dll. A second in-memory copy
// cannot open the same process-private namespace after the first backend runs.
func openSingDevice(name string, a Addresses) (*singDevice, error) {
	if runtime.GOOS == "darwin" {
		name = sing.CalculateInterfaceName(name)
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, nic := range ifs {
		if strings.EqualFold(nic.Name, name) {
			return nil, fmt.Errorf("adapter %s already exists", name)
		}
	}
	opts := sing.Options{Name: name, MTU: MTU, Inet4Address: []netip.Prefix{a.IPv4}, Inet6Address: []netip.Prefix{a.IPv6},
		EXP_ExternalConfiguration: true, EXP_DisableDNSHijack: true, DNSMode: sing.DNSModeDisabled, Logger: logger.NOP()}
	dev, err := sing.New(opts)
	if err != nil {
		return nil, err
	}
	return &singDevice{dev, opts}, nil
}

// BatchSize requests one packet per read with offloads disabled.
func (*singDevice) BatchSize() int { return 1 }

// Read strips the native header without allocating another packet buffer.
func (s *singDevice) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	n, err := s.Tun.Read(bufs[0][offset-sing.PacketOffset:])
	if n <= sing.PacketOffset {
		return 0, err
	}
	sizes[0] = n - sing.PacketOffset
	return 1, err
}

// Write fills the utun header in the bridge's reserved headroom on macOS.
func (s *singDevice) Write(bufs [][]byte, offset int) (int, error) {
	for i, buf := range bufs {
		if sing.PacketOffset != 0 {
			family := uint32(syscall.AF_INET)
			if buf[offset]>>4 == 6 {
				family = syscall.AF_INET6
			}
			binary.BigEndian.PutUint32(buf[offset-4:offset], family)
		}
		p := buf[offset-sing.PacketOffset:]
		n, err := s.Tun.Write(p)
		if err != nil {
			return i, err
		}
		if n != len(p) {
			return i, io.ErrShortWrite
		}
	}
	return len(bufs), nil
}

// startSingStack uses the selected TCP/UDP transport with the same per-network dial policy.
func startSingStack(m *Mux, dev *singDevice, name string, sys tunSystem, protocol string, logf func(string, ...any)) (*TUNBridge, error) {
	b := newBridge(m, dev, name, sys, logf)
	stack, err := sing.NewStack(protocol, sing.StackOptions{Context: b.ctx, Tun: dev.Tun, TunOptions: dev.opts, Handler: singHandler{b}, Logger: logger.NOP(),
		UDPTimeout: bridgeUDPIdle, ICMPTimeout: bridgeDNSUDPIdle, UDPNATMax: bridgeMaxUDPFlows,
		UDPMapping: sing.NATMappingAddressAndPortDependent, UDPFiltering: sing.NATFilteringAddressAndPortDependent})
	if err != nil {
		b.cancel()
		return nil, err
	}
	if err = stack.Start(); err != nil {
		b.cancel()
		closeFailedStack(stack)
		return nil, err
	}
	b.stackCloser = stack
	return b, nil
}

// singHandler converts accepted connections into the existing Fusion relay paths.
type singHandler struct{ *TUNBridge }

// JudgeFlow limits transport handling to routable TCP and UDP. DNS stays on the normal UDP path.
func (h singHandler) JudgeFlow(proto uint8, _, dst netip.AddrPort, _ []byte) sing.FlowVerdict {
	if (proto == 6 || proto == 17) && h.ctx.Err() == nil {
		t := h.mux.Table()
		if !t.addresses.Contains(dst.Addr()) && (t.LookupPacket(dst.Addr()) != nil || t.sameHost[dst.Addr()] != nil) {
			return sing.FlowVerdict{Action: sing.ActionAccept}
		}
	}
	return sing.FlowVerdict{Action: sing.ActionDrop}
}

// NewDNSPacket is unreachable because JudgeFlow never requests DNS interception.
func (singHandler) NewDNSPacket([]byte, M.Socksaddr, M.Socksaddr, N.PacketWriter) {}

// NewConnectionEx pins one accepted stream to the first working backend.
func (h singHandler) NewConnectionEx(_ context.Context, client net.Conn, _, dst M.Socksaddr, done N.CloseHandlerFunc) {
	if done != nil {
		defer done(nil)
	}
	defer client.Close()
	if h.ctx.Err() != nil {
		return
	}
	// System accepts on an OS listener. Only its translated peer may enter the relay.
	if remote, ok := client.RemoteAddr().(*net.TCPAddr); ok {
		ip := remote.AddrPort().Addr().Unmap()
		if ip != h.addresses.IPv4.Addr().Next() && ip != h.addresses.IPv6.Addr().Next() {
			return
		}
	}
	up, _ := h.dialTCP(dst.AddrPort())
	if up == nil {
		return
	}
	defer up.Close()
	stop := context.AfterFunc(h.ctx, func() { client.Close(); up.Close() })
	defer stop()
	relayTCP(client, client, up)
}

// NewPacketConnectionEx binds the association to one destination, including DNS over TCP fallback.
func (h singHandler) NewPacketConnectionEx(_ context.Context, conn N.PacketConn, _, dst M.Socksaddr, done N.CloseHandlerFunc) {
	if done != nil {
		defer done(nil)
	}
	targets := h.mux.Table().ResolveCandidates(dst.Addr, "", true)
	if h.ctx.Err() != nil || len(targets) == 0 || !h.udpFlows.acquire(dst.AddrPort()) {
		conn.Close()
		return
	}
	defer h.udpFlows.release(dst.AddrPort())
	h.serveUDP(targets, dst.Port, singbuf.NewBindPacketConn(singbuf.NewNetPacketConn(conn), dst.UDPAddr()))
}
