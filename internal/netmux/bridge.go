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
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	bridgeDialTimeout       = 10 * time.Second
	bridgeFailoverTimeout   = 5 * time.Second
	bridgeUDPIdle           = 60 * time.Second
	bridgeDNSUDPIdle        = 15 * time.Second
	tunReadOffset           = 16
	bridgeMaxUDPFlows       = 512
	bridgeMaxUDPPerDst      = 32
	bridgeMaxTCPDialsPerDst = 64
)

// flowLimiter enforces bounded global and per-destination concurrency so a
// misbehaving or looping destination cannot exhaust sockets, ephemeral ports,
// or gVisor forwarder slots for healthy peers.
type flowLimiter struct {
	mu       sync.Mutex
	total    int
	maxTotal int // 0 disables the global cap
	maxPer   int
	perDst   map[netip.AddrPort]int
}

func (l *flowLimiter) acquire(dst netip.AddrPort) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.maxTotal > 0 && l.total >= l.maxTotal {
		return false
	}
	if l.maxPer > 0 && l.perDst[dst] >= l.maxPer {
		return false
	}
	if l.perDst == nil {
		l.perDst = map[netip.AddrPort]int{}
	}
	l.total++
	l.perDst[dst]++
	return true
}

func (l *flowLimiter) release(dst netip.AddrPort) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total > 0 {
		l.total--
	}
	if n := l.perDst[dst]; n <= 1 {
		delete(l.perDst, dst)
	} else {
		l.perDst[dst] = n - 1
	}
}

// bridgeDevice exchanges one batch of IP packets with optional headroom.
type bridgeDevice interface {
	Name() (string, error)
	BatchSize() int
	Read([][]byte, []int, int) (int, error)
	Write([][]byte, int) (int, error)
	Close() error
}

// TUNBridge terminates L3 IPv4/IPv6 packets from the desktop adapter and
// forwards each flow through Mux's RouteTable to the winning backend's
// userspace SOCKS5 bridge (supporting Same Computer spreading, same-subnet
// merging, priority resolution, and Fusion exit nodes).
type TUNBridge struct {
	mux         *Mux
	dev         bridgeDevice
	stackCloser io.Closer
	addresses   Addresses
	name        string
	sys         tunSystem
	stack       *stack.Stack
	ep          *channel.Endpoint
	logf        func(string, ...any)
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	udpFlows    flowLimiter
	tcpDials    flowLimiter

	routeMu sync.Mutex
	routed  map[netip.Prefix]bool
	closing bool
	lastLog atomic.Int64
}

// StartTUNBridge starts the default native adapter and gVisor bridge.
// Inputs: mux holds the live RouteTable; logf receives non-secret diagnostics.
// Returns: the running TUNBridge or an error when TUN creation/bring-up fails.
// Side effects: creates a single virtual TUN interface (etmygo0 / utun / EasyTier MyGo).
func StartTUNBridge(mux *Mux, logf func(string, ...any)) (*TUNBridge, error) {
	return StartAdapter(mux, "native", "gvisor", logf)
}

// StartAdapter opens one desktop device using MyGo-owned addresses, routes and DNS.
func StartAdapter(mux *Mux, backend, protocol string, logf func(string, ...any)) (*TUNBridge, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	sys := newTUNSystem()
	if sys == nil {
		return nil, ErrTUNUnsupported
	}
	if err := ValidateAdapter(backend, protocol); err != nil {
		return nil, err
	}
	sys.cleanup()
	a := mux.Addresses()
	var dev bridgeDevice
	var err error
	if backend == "sing-tun" {
		dev, err = openSingDevice(sys.adapterName(), a)
	} else {
		dev, err = tun.CreateTUN(sys.adapterName(), MTU)
	}
	if err != nil {
		return nil, fmt.Errorf("create Fusion TUN: %w", err)
	}
	name, err := dev.Name()
	if err != nil || name == "" {
		_ = dev.Close()
		return nil, fmt.Errorf("identify Fusion adapter: %v", err)
	}
	if err := sys.up(name, a); err != nil {
		_ = dev.Close()
		return nil, fmt.Errorf("bring up Fusion TUN %s: %w", name, err)
	}
	var b *TUNBridge
	if s, ok := dev.(*singDevice); ok {
		if err = s.Start(); err == nil && protocol != "" && protocol != "gvisor" {
			b, err = startSingStack(mux, s, name, sys, protocol, logf)
		}
	}
	if err == nil && b == nil {
		b, err = newTUNBridgeWithDevice(mux, dev, name, sys, logf)
	}
	if err != nil {
		_ = dev.Close()
		return nil, err
	}
	return b, nil
}

// newBridge shares lifetime, route tracking and resource limits across protocol stacks.
func newBridge(mux *Mux, dev bridgeDevice, name string, sys tunSystem, logf func(string, ...any)) *TUNBridge {
	ctx, cancel := context.WithCancel(context.Background())
	return &TUNBridge{mux: mux, dev: dev, name: name, sys: sys, addresses: mux.Addresses(), logf: logf, ctx: ctx, cancel: cancel,
		udpFlows: flowLimiter{maxTotal: bridgeMaxUDPFlows, maxPer: bridgeMaxUDPPerDst}, tcpDials: flowLimiter{maxPer: bridgeMaxTCPDialsPerDst}, routed: map[netip.Prefix]bool{}}
}

// newTUNBridgeWithDevice wires a gVisor IPv4/IPv6 stack to an open adapter.
func newTUNBridgeWithDevice(mux *Mux, dev bridgeDevice, name string, sys tunSystem, logf func(string, ...any)) (*TUNBridge, error) {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4, icmp.NewProtocol6},
	})
	ep := channel.New(512, MTU, "")
	if e := s.CreateNIC(1, ep); e != nil {
		return nil, fmt.Errorf("gvisor CreateNIC: %v", e)
	}
	_ = s.SetPromiscuousMode(1, true)
	_ = s.SetSpoofing(1, true)
	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: 1},
		{Destination: header.IPv6EmptySubnet, NIC: 1},
	})
	b := newBridge(mux, dev, name, sys, logf)
	b.stack, b.ep = s, ep
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 2048, b.handleTCP).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, b.handleUDP).HandlePacket)

	b.wg.Add(2)
	go func() { defer b.wg.Done(); b.readTUN() }()
	go func() { defer b.wg.Done(); b.writeTUN() }()
	return b, nil
}

// Name returns the OS interface name of the Fusion TUN device.
func (b *TUNBridge) Name() string { return b.name }

// SyncRoutes reconciles non-default OS routes on the Fusion TUN interface.
// Default routes (0.0.0.0/0, ::/0) are ignored here because exit-node default
// routing is managed via internal/exitroute split defaults (0.0.0.0/1 + 128.0.0.0/1).
func (b *TUNBridge) SyncRoutes(prefixes []netip.Prefix) error {
	b.routeMu.Lock()
	defer b.routeMu.Unlock()
	if b.sys == nil {
		return nil
	}
	want := map[netip.Prefix]bool{}
	for _, p := range prefixes {
		if !p.IsValid() || p.Bits() == 0 {
			continue
		}
		pm := p.Masked()
		// Never install a TUN route for MyGo DNS's loopback/virtual address on Desktop
		// (Desktop MyGo DNS listens on its own system-DNS address, not inside TUN).
		if pm.IsSingleIP() && b.addresses.Contains(pm.Addr()) {
			continue
		}
		want[pm] = true
	}

	if b.closing {
		return nil
	}
	var toAdd, toDel []netip.Prefix
	for p := range want {
		if !b.routed[p] {
			toAdd = append(toAdd, p)
		}
	}
	for p := range b.routed {
		if !want[p] {
			toDel = append(toDel, p)
		}
	}
	slices.SortFunc(toAdd, comparePrefix)
	slices.SortFunc(toDel, comparePrefix)

	var firstErr error
	for _, p := range toDel {
		if err := b.sys.delRoute(b.name, p); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		delete(b.routed, p)
	}
	for _, p := range toAdd {
		if err := b.sys.addRoute(b.name, p); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		b.routed[p] = true
	}
	return firstErr
}

// Close removes managed routes, closes the device and selected stack, and drains bridge workers.
func (b *TUNBridge) Close() error {
	b.routeMu.Lock()
	defer b.routeMu.Unlock()
	if b.closing {
		return nil
	}
	b.closing = true
	var toDel []netip.Prefix
	for p := range b.routed {
		toDel = append(toDel, p)
	}
	b.routed = map[netip.Prefix]bool{}
	if b.sys != nil {
		for _, p := range toDel {
			_ = b.sys.delRoute(b.name, p)
		}
	}
	b.cancel()
	if b.ep != nil {
		b.ep.Close()
	}
	err := b.dev.Close()
	if b.stackCloser != nil {
		err = errors.Join(err, b.stackCloser.Close())
	}
	if b.stack != nil {
		b.stack.Close()
	}
	b.wg.Wait()
	return err
}

func (b *TUNBridge) readTUN() {
	batch := b.dev.BatchSize()
	if batch <= 0 {
		batch = 1
	}
	bufs := make([][]byte, batch)
	sizes := make([]int, batch)
	for i := range bufs {
		bufs[i] = make([]byte, tunReadOffset+65536)
	}
	for {
		n, err := b.dev.Read(bufs, sizes, tunReadOffset)
		if err != nil {
			if b.ctx.Err() == nil {
				b.logf("fusion TUN %s read stopped: %v", b.name, err)
			}
			return
		}
		for i := 0; i < n; i++ {
			pkt := bufs[i][tunReadOffset : tunReadOffset+sizes[i]]
			if len(pkt) < 1 {
				continue
			}
			var proto tcpip.NetworkProtocolNumber
			switch pkt[0] >> 4 {
			case 4:
				proto = ipv4.ProtocolNumber
			case 6:
				proto = ipv6.ProtocolNumber
			default:
				continue
			}
			pb := stack.NewPacketBuffer(stack.PacketBufferOptions{
				Payload: buffer.MakeWithData(pkt),
			})
			b.ep.InjectInbound(proto, pb)
			pb.DecRef()
		}
	}
}

func (b *TUNBridge) writeTUN() {
	out := make([]byte, tunReadOffset+65536)
	bufs := [][]byte{out}
	for {
		pb := b.ep.ReadContext(b.ctx)
		if pb == nil {
			return
		}
		view := pb.ToView()
		n := copy(out[tunReadOffset:], view.AsSlice())
		view.Release()
		pb.DecRef()
		if n == 0 {
			continue
		}
		bufs[0] = out[:tunReadOffset+n]
		_, _ = b.dev.Write(bufs, tunReadOffset)
	}
}

// dialTCP applies route priority, connection spreading and bounded failover to every stack.
func (b *TUNBridge) dialTCP(dstKey netip.AddrPort) (net.Conn, RouteTarget) {
	candidates := b.mux.Table().ResolveCandidates(dstKey.Addr(), "", false)
	if len(candidates) == 0 {
		return nil, RouteTarget{}
	}
	if !b.tcpDials.acquire(dstKey) {
		b.logDialErr("fusion TUN tcp %s: too many concurrent connection attempts", dstKey)
		return nil, RouteTarget{}
	}

	overallCtx, overallCancel := context.WithTimeout(b.ctx, bridgeDialTimeout)
	var upstream net.Conn
	var chosen RouteTarget
	var lastErr error
	for i, cand := range candidates {
		attemptTimeout := bridgeDialTimeout
		if len(candidates) > 1 && i < len(candidates)-1 {
			attemptTimeout = bridgeFailoverTimeout
		}
		ctx, cancel := context.WithTimeout(overallCtx, attemptTimeout)
		c, err := DialBackend(ctx, cand.Backend, "tcp", cand.DialIP.String(), dstKey.Port())
		cancel()
		if err == nil {
			upstream, chosen = c, cand
			break
		}
		lastErr = err
		if b.ctx.Err() != nil {
			break
		}
	}
	overallCancel()
	b.tcpDials.release(dstKey)
	if upstream == nil {
		first := candidates[0]
		b.logDialErr("fusion TUN tcp %s:%d via %s: %v", first.DialIP, dstKey.Port(), first.Backend.ID, lastErr)
	}
	return upstream, chosen
}

// handleTCP acknowledges a gVisor connection only after a backend accepted it.
func (b *TUNBridge) handleTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	dstIP, ok := tcpipAddrToNetip(id.LocalAddress)
	if !ok {
		r.Complete(true)
		return
	}
	upstream, chosen := b.dialTCP(netip.AddrPortFrom(dstIP, id.LocalPort))
	if upstream == nil {
		r.Complete(true)
		return
	}

	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		b.logDialErr("fusion TUN tcp endpoint %s:%d: %v", chosen.DialIP, id.LocalPort, tcperr)
		_ = upstream.Close()
		r.Complete(true)
		return
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	kaIdle := tcpip.KeepaliveIdleOption(60 * time.Second)
	kaIntv := tcpip.KeepaliveIntervalOption(15 * time.Second)
	_ = ep.SetSockOpt(&kaIdle)
	_ = ep.SetSockOpt(&kaIntv)
	_ = ep.SetSockOptInt(tcpip.KeepaliveCountOption, 4)
	client := gonet.NewTCPConn(&wq, ep)

	go func() {
		stop := context.AfterFunc(b.ctx, func() {
			_ = client.Close()
			_ = upstream.Close()
		})
		defer stop()
		defer client.Close()
		defer upstream.Close()
		relayTCP(client, client, upstream)
	}()
}

func (b *TUNBridge) handleUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	dstIP, ok := tcpipAddrToNetip(id.LocalAddress)
	if !ok {
		return false
	}
	candidates := b.mux.Table().ResolveCandidates(dstIP, "", true)
	if len(candidates) == 0 {
		return false
	}
	if id.LocalPort != 53 {
		hasUDP := false
		for _, cand := range candidates {
			if supportsUDP(cand.Backend) {
				hasUDP = true
				break
			}
		}
		if !hasUDP {
			return false
		}
	}
	dstKey := netip.AddrPortFrom(dstIP, id.LocalPort)
	if !b.udpFlows.acquire(dstKey) {
		b.logDialErr("fusion TUN udp %s: active flow limit reached", dstKey)
		return false
	}
	// gVisor's udp.Forwarder invokes handleUDP synchronously inside readTUN.
	// Create the endpoint synchronously and return immediately so upstream
	// dialing never blocks packet reads from the TUN device.
	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		b.udpFlows.release(dstKey)
		b.logDialErr("fusion TUN udp endpoint %s:%d: %v", candidates[0].DialIP, id.LocalPort, tcperr)
		return false
	}
	client := gonet.NewUDPConn(&wq, ep)
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer b.udpFlows.release(dstKey)
		b.serveUDP(candidates, id.LocalPort, client)
	}()
	return true
}

func (b *TUNBridge) serveUDP(candidates []RouteTarget, dstPort uint16, client net.Conn) {
	defer client.Close()
	stopClient := context.AfterFunc(b.ctx, func() { _ = client.Close() })
	defer stopClient()

	var upstream net.Conn
	var lastErr error
	var dnsFallback *RouteTarget
	for i, cand := range candidates {
		if !supportsUDP(cand.Backend) {
			if dstPort == 53 && dnsFallback == nil {
				c := cand
				dnsFallback = &c
			}
			continue
		}
		attemptTimeout := bridgeDialTimeout
		if len(candidates) > 1 && i < len(candidates)-1 {
			attemptTimeout = bridgeFailoverTimeout
		}
		ctx, cancel := context.WithTimeout(b.ctx, attemptTimeout)
		u, err := DialBackend(ctx, cand.Backend, "udp", cand.DialIP.String(), dstPort)
		cancel()
		if err == nil {
			upstream = u
			break
		}
		if errors.Is(err, ErrUDPNotSupported) && dstPort == 53 && dnsFallback == nil {
			c := cand
			dnsFallback = &c
		}
		lastErr = err
		if b.ctx.Err() != nil {
			return
		}
	}
	if upstream == nil {
		if dnsFallback != nil {
			b.serveUDPDNSOverTCP(dnsFallback.Backend, dnsFallback.DialIP, client)
			return
		}
		if lastErr != nil && b.ctx.Err() == nil {
			first := candidates[0]
			b.logDialErr("fusion TUN udp %s:%d via %s: %v", first.DialIP, dstPort, first.Backend.ID, lastErr)
		}
		return
	}
	stopUp := context.AfterFunc(b.ctx, func() { _ = upstream.Close() })
	defer stopUp()
	defer upstream.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65535)
		for {
			_ = upstream.SetReadDeadline(time.Now().Add(bridgeUDPIdle))
			n, err := upstream.Read(buf)
			if err != nil {
				return
			}
			if _, err := client.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 65535)
	for {
		_ = client.SetReadDeadline(time.Now().Add(bridgeUDPIdle))
		n, err := client.Read(buf)
		if err != nil {
			break
		}
		if _, err := upstream.Write(buf[:n]); err != nil {
			break
		}
	}
	_ = upstream.Close()
	<-done
}

// serveUDPDNSOverTCP transparently bridges UDP port-53 DNS queries over RFC
// 1035 TCP DNS (2-byte length prefix) when the chosen backend's SOCKS5 bridge
// only supports TCP CONNECT (such as EasyTier exit nodes).
func (b *TUNBridge) serveUDPDNSOverTCP(backend *BackendRef, dialIP netip.Addr, client net.Conn) {
	buf := make([]byte, 4096)
	for {
		_ = client.SetReadDeadline(time.Now().Add(bridgeDNSUDPIdle))
		n, err := client.Read(buf)
		if err != nil {
			return
		}
		if n < 12 || n > 65535 {
			continue
		}
		query := slices.Clone(buf[:n])
		ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
		upstream, err := DialBackend(ctx, backend, "tcp", dialIP.String(), 53)
		cancel()
		if err != nil {
			if b.ctx.Err() == nil {
				b.logDialErr("fusion TUN dns-over-tcp %s:53 via %s: %v", dialIP, backend.ID, err)
			}
			continue
		}
		_ = upstream.SetDeadline(time.Now().Add(5 * time.Second))
		frame := make([]byte, 2+len(query))
		binary.BigEndian.PutUint16(frame[:2], uint16(len(query)))
		copy(frame[2:], query)
		if _, err := upstream.Write(frame); err != nil {
			_ = upstream.Close()
			continue
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(upstream, lenBuf[:]); err != nil {
			_ = upstream.Close()
			continue
		}
		respLen := int(binary.BigEndian.Uint16(lenBuf[:]))
		if respLen == 0 || respLen > 65535 {
			_ = upstream.Close()
			continue
		}
		resp := make([]byte, respLen)
		if _, err := io.ReadFull(upstream, resp); err != nil {
			_ = upstream.Close()
			continue
		}
		_ = upstream.Close()
		_, _ = client.Write(resp)
	}
}

func (b *TUNBridge) logDialErr(format string, args ...any) {
	now := time.Now().UnixNano()
	prev := b.lastLog.Load()
	if now-prev < int64(2*time.Second) {
		return
	}
	if b.lastLog.CompareAndSwap(prev, now) {
		b.logf(format, args...)
	}
}
