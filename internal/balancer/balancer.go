// Package balancer spreads this computer's connections to another MyGo
// computer over every network the two share. Traffic to the computer's
// addresses is routed into a virtual adapter of MyGo's own; each new
// connection is opened again over one of the computer's working paths,
// chosen by weight, and the two are joined (doc/en-us/same-computer.md).
//
// Notes: IPv4 only; Linux, Windows and macOS. Only new connections this
// computer opens are taken: replies to connections that came in over a
// network still leave over it. One connection stays on the path it was
// opened on; a UDP flow stays on its own address's network while that one
// works. Nothing is forwarded between networks and no other system setting
// changes. Routes live on the adapter, which disappears with the process;
// the Linux policy rules and macOS host/scoped routes are removed on Close
// and (for Linux) at the next Start.
package balancer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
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
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// Path is one way to reach a computer: its address on one network, and
// this computer's own address and interface on that network.
type Path struct {
	Network string
	Dst     netip.Addr
	Src     netip.Addr
	IfIndex int
	IfName  string
	// Weight is the share of new connections; 0 is a path that is down.
	Weight float64
}

// Target is one computer reached over several networks.
type Target struct {
	ID    string
	Paths []Path
}

// Stats counts connections per path (Network/Dst).
type Stats map[string]uint64

// mtu of the adapter; connections are opened again outside it, so this
// only bounds what applications send to it.
const mtu = 1280

const (
	dialTimeout = 5 * time.Second
	udpIdle     = 60 * time.Second
)

// scopedKey identifies one interface-scoped host route (macOS -ifscope).
type scopedKey struct {
	dst    netip.Addr
	ifName string
}

// Balancer is the running adapter and its connection table.
type Balancer struct {
	dev        tun.Device
	name       string
	balIfIndex int
	stack      *stack.Stack
	ep         *channel.Endpoint
	sys        system
	raw        rawForwarder
	logf       func(string, ...any)
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup

	mu      sync.Mutex
	byAddr  map[netip.Addr]*Target // every captured address → its computer
	routed  map[netip.Addr]bool
	scoped  map[scopedKey]bool
	ownIfs  map[netip.Addr]int
	counts  map[string]uint64
	closing bool
	active  atomic.Int64
}

// ErrUnsupported is a system the balancer does not run on.
var ErrUnsupported = errors.New("connection balancing is not available on this system")

// Cleanup removes the rules and routes a balancer that did not close
// (a crashed helper) left behind; a system without the balancer has none.
// Side effects: deletes the balancer's own policy rules and route table.
func Cleanup() {
	if sys := newSystem(); sys != nil {
		sys.cleanup()
	}
}

// Start creates the adapter and its stack.
// Inputs: logf receives diagnostics (no secrets pass through here).
// Returns: the balancer, or an error when the adapter cannot be created.
// Side effects: creates the virtual adapter (and on Linux its policy rule).
func Start(logf func(string, ...any)) (*Balancer, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	sys := newSystem()
	if sys == nil {
		return nil, ErrUnsupported
	}
	sys.cleanup()
	dev, err := tun.CreateTUN(adapterName, mtu)
	if err != nil {
		return nil, fmt.Errorf("create adapter: %w", err)
	}
	name, _ := dev.Name()
	if err := sys.up(name); err != nil {
		dev.Close()
		sys.cleanup()
		return nil, err
	}
	balIfIndex := 0
	if ifc, err := net.InterfaceByName(name); err == nil {
		balIfIndex = ifc.Index
	}
	s := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	ep := channel.New(512, mtu, "")
	if e := s.CreateNIC(1, ep); e != nil {
		dev.Close()
		sys.cleanup()
		return nil, fmt.Errorf("stack: %v", e)
	}
	s.SetPromiscuousMode(1, true)
	s.SetSpoofing(1, true)
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	ctx, cancel := context.WithCancel(context.Background())
	b := &Balancer{dev: dev, name: name, balIfIndex: balIfIndex, stack: s, ep: ep, sys: sys, logf: logf, ctx: ctx, cancel: cancel,
		byAddr: map[netip.Addr]*Target{}, routed: map[netip.Addr]bool{}, scoped: map[scopedKey]bool{},
		ownIfs: map[netip.Addr]int{}, counts: map[string]uint64{}}
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 1024, b.handleTCP).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, b.handleUDP).HandlePacket)
	b.wg.Add(2)
	go func() { defer b.wg.Done(); b.readAdapter() }()
	go func() { defer b.wg.Done(); b.writeAdapter() }()
	return b, nil
}

// Name is the adapter's name.
func (b *Balancer) Name() string { return b.name }

// Routable reports a computer whose addresses are routed into the
// adapter: it has two or more paths and at least one of them is up. With
// one path down, connections to that path's address go over the others.
func Routable(t Target) bool {
	up := false
	for _, p := range t.Paths {
		if p.Weight > 0 {
			up = true
		}
	}
	return up && len(t.Paths) >= 2
}

// Set replaces the computers balanced (see Routable); the traffic of
// others goes the usual way.
// Returns: the first route change that failed (the rest still apply).
// Side effects: adds and removes host routes on the adapter.
func (b *Balancer) Set(targets []Target) error {
	want := map[netip.Addr]*Target{}
	ownIfs := map[netip.Addr]int{}
	wantScoped := map[scopedKey]bool{}
	for i := range targets {
		t := &targets[i]
		if !Routable(*t) {
			continue
		}
		for _, p := range t.Paths {
			if p.Dst.Is4() {
				want[p.Dst] = t
				if p.IfName != "" {
					wantScoped[scopedKey{dst: p.Dst, ifName: p.IfName}] = true
				}
			}
			if p.Src.Is4() && p.IfIndex > 0 && p.IfIndex != b.balIfIndex {
				ownIfs[p.Src] = p.IfIndex
			}
		}
	}
	b.mu.Lock()
	b.byAddr = want
	b.ownIfs = ownIfs
	var addScoped, delScoped []scopedKey
	for k := range wantScoped {
		if !b.scoped[k] {
			addScoped = append(addScoped, k)
		}
	}
	for k := range b.scoped {
		if !wantScoped[k] {
			delScoped = append(delScoped, k)
		}
	}
	var add, del []netip.Addr
	for a := range want {
		if !b.routed[a] {
			add = append(add, a)
		}
	}
	for a := range b.routed {
		if want[a] == nil {
			del = append(del, a)
		}
	}
	b.mu.Unlock()
	slices.SortFunc(addScoped, compareScopedKey)
	slices.SortFunc(delScoped, compareScopedKey)
	slices.SortFunc(add, netip.Addr.Compare)
	slices.SortFunc(del, netip.Addr.Compare)
	var first error
	for _, k := range addScoped {
		if err := b.sys.scoped(true, k.dst, k.ifName); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		b.mu.Lock()
		if b.scoped == nil {
			b.scoped = map[scopedKey]bool{}
		}
		b.scoped[k] = true
		b.mu.Unlock()
	}
	for _, a := range del {
		if err := b.sys.route(false, b.name, a); err != nil && first == nil {
			first = err
		}
		b.mu.Lock()
		delete(b.routed, a)
		b.mu.Unlock()
	}
	for _, a := range add {
		if err := b.sys.route(true, b.name, a); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		b.mu.Lock()
		b.routed[a] = true
		b.mu.Unlock()
	}
	for _, k := range delScoped {
		if err := b.sys.scoped(false, k.dst, k.ifName); err != nil && first == nil {
			first = err
		}
		b.mu.Lock()
		delete(b.scoped, k)
		b.mu.Unlock()
	}
	return first
}

func compareScopedKey(a, b scopedKey) int {
	if c := a.dst.Compare(b.dst); c != 0 {
		return c
	}
	return cmp.Compare(a.ifName, b.ifName)
}

// Routed is the addresses currently routed into the adapter.
func (b *Balancer) Routed() []netip.Addr {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []netip.Addr
	for a := range b.routed {
		out = append(out, a)
	}
	slices.SortFunc(out, func(x, y netip.Addr) int { return x.Compare(y) })
	return out
}

// Counts is how many connections each path (network ID) carried since
// Start, and how many are open now.
func (b *Balancer) Counts() (Stats, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := Stats{}
	for k, v := range b.counts {
		out[k] = v
	}
	return out, b.active.Load()
}

// Close removes the adapter, its routes and the policy rule; connections
// through it end.
func (b *Balancer) Close() {
	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return
	}
	b.closing = true
	var delRoutes []netip.Addr
	for a := range b.routed {
		delRoutes = append(delRoutes, a)
	}
	b.routed = map[netip.Addr]bool{}
	var delScoped []scopedKey
	for k := range b.scoped {
		delScoped = append(delScoped, k)
	}
	b.scoped = map[scopedKey]bool{}
	b.mu.Unlock()
	for _, a := range delRoutes {
		_ = b.sys.route(false, b.name, a)
	}
	for _, k := range delScoped {
		_ = b.sys.scoped(false, k.dst, k.ifName)
	}
	b.cancel()
	b.dev.Close()
	b.ep.Close()
	b.stack.Close()
	b.sys.cleanup()
	b.wg.Wait()
	b.raw.close()
}

// choose orders a captured address's paths for a new connection: one up
// path picked by weight first, then the other up paths by weight, then
// the address's own path (tried even when it looked down).
func (b *Balancer) choose(dst netip.Addr) []Path {
	b.mu.Lock()
	t := b.byAddr[dst]
	b.mu.Unlock()
	if t == nil {
		return nil
	}
	var up []Path
	var own *Path
	total := 0.0
	for i, p := range t.Paths {
		if p.Dst == dst {
			own = &t.Paths[i]
		}
		if p.Weight > 0 && p.Dst.Is4() {
			up = append(up, p)
			total += p.Weight
		}
	}
	var out []Path
	if total > 0 {
		r := rand.Float64() * total
		for i, p := range up {
			if r < p.Weight || i == len(up)-1 {
				out = append(out, p)
				up = slices.Delete(up, i, i+1)
				break
			}
			r -= p.Weight
		}
		slices.SortStableFunc(up, func(x, y Path) int {
			switch {
			case x.Weight > y.Weight:
				return -1
			case x.Weight < y.Weight:
				return 1
			}
			return 0
		})
		out = append(out, up...)
	}
	if own != nil && !slices.ContainsFunc(out, func(p Path) bool { return p.Dst == own.Dst }) {
		out = append(out, *own)
	}
	return out
}

func (b *Balancer) count(p Path) {
	b.mu.Lock()
	b.counts[p.Network]++
	b.mu.Unlock()
}

// handleTCP opens the connection again over a chosen path, then accepts
// the application's side and joins the two; a connection no path takes is
// reset.
func (b *Balancer) handleTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	dst, ok := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	if !ok {
		r.Complete(true)
		return
	}
	go func() {
		out, p, err := b.dial(dst, func(ctx context.Context, p Path) (net.Conn, error) {
			d := BoundDialer("tcp", p.Src, p.IfIndex, p.IfName)
			d.Timeout = dialTimeout
			return d.DialContext(ctx, "tcp", netip.AddrPortFrom(p.Dst, id.LocalPort).String())
		})
		if err != nil {
			r.Complete(true)
			return
		}
		var wq waiter.Queue
		ep, terr := r.CreateEndpoint(&wq)
		if terr != nil {
			r.Complete(true)
			out.Close()
			return
		}
		r.Complete(false)
		in := gonet.NewTCPConn(&wq, ep)
		b.count(p)
		b.active.Add(1)
		defer b.active.Add(-1)
		join(in, out.(*net.TCPConn))
	}()
}

// join copies both ways until both sides are done.
func join(in *gonet.TCPConn, out *net.TCPConn) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(out, in); out.CloseWrite(); done <- struct{}{} }()
	go func() { io.Copy(in, out); in.CloseWrite(); done <- struct{}{} }()
	<-done
	<-done
	in.Close()
	out.Close()
}

// dial tries the chosen paths in order; a refused connection (a service
// listening on one of the computer's addresses only) moves on to the next.
func (b *Balancer) dial(dst netip.Addr, open func(context.Context, Path) (net.Conn, error)) (net.Conn, Path, error) {
	return b.dialPaths(b.choose(dst), open)
}

func (b *Balancer) dialPaths(paths []Path, open func(context.Context, Path) (net.Conn, error)) (net.Conn, Path, error) {
	if len(paths) == 0 {
		return nil, Path{}, errors.New("no path")
	}
	var last error = errors.New("no path")
	for _, p := range paths {
		if !p.Src.IsValid() || p.IfIndex == 0 {
			continue // its network does not run here: no way out over it
		}
		c, err := open(b.ctx, p)
		if err == nil {
			return c, p, nil
		}
		last = err
		if b.ctx.Err() != nil {
			break
		}
	}
	return nil, Path{}, last
}

// dialOwnFirst is dial for flows with no refusal to fall back on (UDP):
// the destination's own path while it is up, else the chosen order.
func (b *Balancer) dialOwnFirst(dst netip.Addr, open func(context.Context, Path) (net.Conn, error)) (net.Conn, Path, error) {
	paths := b.choose(dst)
	for i, p := range paths {
		if p.Dst == dst && p.Weight > 0 {
			paths = append([]Path{p}, slices.Delete(paths, i, i+1)...)
			break
		}
	}
	return b.dialPaths(paths, open)
}

// handleUDP relays one UDP flow over a path until it is idle: its own
// address's network while that one works (a UDP service may listen on one
// address only, and nothing would say so), another one otherwise.
func (b *Balancer) handleUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	dst, ok := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	if !ok {
		return false
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		return false
	}
	in := gonet.NewUDPConn(&wq, ep)
	go func() {
		defer in.Close()
		out, p, err := b.dialOwnFirst(dst, func(ctx context.Context, p Path) (net.Conn, error) {
			d := BoundDialer("udp", p.Src, p.IfIndex, p.IfName)
			return d.DialContext(ctx, "udp", netip.AddrPortFrom(p.Dst, id.LocalPort).String())
		})
		if err != nil {
			return
		}
		defer out.Close()
		b.count(p)
		b.active.Add(1)
		defer b.active.Add(-1)
		relayUDP(in, out)
	}()
	return true
}

// relayUDP copies datagrams both ways until neither side sent for udpIdle.
func relayUDP(in, out net.Conn) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	pump := func(dst, src net.Conn) {
		buf := make([]byte, 65535)
		for {
			src.SetReadDeadline(time.Now().Add(udpIdle))
			n, err := src.Read(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < udpIdle {
					continue
				}
				dst.Close()
				src.Close()
				return
			}
			last.Store(time.Now().UnixNano())
			dst.Write(buf[:n])
		}
	}
	go pump(out, in)
	pump(in, out)
}

// readAdapter passes packets from the adapter into the stack; ICMP echo
// requests are answered by a real echo over a chosen path.
func (b *Balancer) readAdapter() {
	const off = 16
	bufs := make([][]byte, b.dev.BatchSize())
	for i := range bufs {
		bufs[i] = make([]byte, 65535+off)
	}
	sizes := make([]int, len(bufs))
	for {
		n, err := b.dev.Read(bufs, sizes, off)
		if err != nil {
			if b.ctx.Err() == nil && !errors.Is(err, tun.ErrTooManySegments) {
				b.logf("balancer: read adapter: %v", err)
				if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
					return
				}
			}
			if b.ctx.Err() != nil {
				return
			}
			continue
		}
		for i := 0; i < n; i++ {
			pkt := bufs[i][off : off+sizes[i]]
			if len(pkt) < header.IPv4MinimumSize || pkt[0]>>4 != 4 {
				continue
			}
			if b.passthrough(pkt) {
				continue
			}
			if echo, ok := parseEcho(pkt); ok {
				go b.answerEcho(echo)
				continue
			}
			pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(slices.Clone(pkt))})
			b.ep.InjectInbound(header.IPv4ProtocolNumber, pb)
			pb.DecRef()
		}
	}
}

// writeAdapter passes the stack's packets to the adapter.
func (b *Balancer) writeAdapter() {
	const off = 16
	for {
		pb := b.ep.ReadContext(b.ctx)
		if pb == nil {
			return
		}
		pkt := make([]byte, off, off+pb.Size())
		for _, s := range pb.AsSlices() {
			pkt = append(pkt, s...)
		}
		pb.DecRef()
		if _, err := b.dev.Write([][]byte{pkt}, off); err != nil && b.ctx.Err() == nil {
			b.logf("balancer: write adapter: %v", err)
		}
	}
}

// answerEcho pings the computer over a chosen path and, when it answers,
// writes the echo reply back to the application.
func (b *Balancer) answerEcho(e echo) {
	ctx, cancel := context.WithTimeout(b.ctx, 3*time.Second)
	defer cancel()
	for _, p := range b.choose(e.dst) {
		if err := ping(ctx, p, e.data); err == nil {
			b.dev.Write([][]byte{append(make([]byte, 16), e.reply()...)}, 16)
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}
