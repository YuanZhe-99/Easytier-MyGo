//go:build linux

// Package vpnmux is the dispatcher behind Android's one VPN interface
// (doc/en-us/android.md, "One VPN, two engines"): it reads the interface's
// packets and sends each to the network whose range holds its destination,
// writes the networks' packets back to the interface, and answers DNS
// queries to MyGo DNS's address through the in-process resolver.
//
// Networks attach one end of a packet socket each (one IP packet per
// message). The interface's configuration (addresses, routes, DNS) follows
// the attached networks; OnChange asks the VPN module to rebuild it.
package vpnmux

import (
	"context"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Config is the VPN interface the attached networks need.
type Config struct {
	// Addresses are the networks' own addresses, each with its network's
	// prefix length so the system picks the right source address.
	Addresses []netip.Prefix
	// Routes are the ranges sent into the VPN.
	Routes []netip.Prefix
	// DNS is the resolver's address (invalid: the system's DNS stays).
	DNS netip.Addr
	// Search are the networks' DNS suffixes.
	Search []string
}

// Equal reports whether two configurations build the same interface.
func (c Config) Equal(o Config) bool {
	return slices.Equal(c.Addresses, o.Addresses) && slices.Equal(c.Routes, o.Routes) && c.DNS == o.DNS && slices.Equal(c.Search, o.Search)
}

// Empty reports whether no network needs the interface.
func (c Config) Empty() bool { return len(c.Addresses) == 0 }

// Counters are the dispatcher's packet counts.
type Counters struct {
	In, Out, DNS, Dropped uint64
}

// network is one attached network.
type network struct {
	id     string
	f      *os.File
	addrs  []netip.Prefix
	routes []netip.Prefix
}

// route is one routing entry.
type route struct {
	p  netip.Prefix
	to *network
}

// Mux is the dispatcher. Safe for concurrent use.
type Mux struct {
	logf func(string, ...any)

	mu       sync.Mutex
	vpn      *os.File
	nets     map[string]*network
	table    []route
	dnsTo    string // MyGo DNS's server ("ip:port"), "" when it is off
	search   []string
	onChange func(Config)
	last     Config

	in, out, dns, dropped atomic.Uint64
}

// New makes a dispatcher with no interface and no networks.
func New(logf func(string, ...any)) *Mux {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Mux{logf: logf, nets: map[string]*network{}}
}

// OnChange sets the function told about each new interface configuration
// (outside the lock).
func (m *Mux) OnChange(f func(Config)) {
	m.mu.Lock()
	m.onChange = f
	m.mu.Unlock()
}

// Counters returns the packet counts so far.
func (m *Mux) Counters() Counters {
	return Counters{In: m.in.Load(), Out: m.out.Load(), DNS: m.dns.Load(), Dropped: m.dropped.Load()}
}

// Attach takes over fd, a network's end of its packet socket, and starts
// copying its packets to the interface.
// Side effects: an earlier socket of the same network is closed.
func (m *Mux) Attach(id string, fd int) {
	_ = syscall.SetNonblock(fd, true) // pollable: Close ends a pending Read
	f := os.NewFile(uintptr(fd), "net-"+id)
	n := &network{id: id, f: f}
	m.mu.Lock()
	old := m.nets[id]
	m.nets[id] = n
	m.rebuildLocked()
	m.mu.Unlock()
	if old != nil {
		old.f.Close()
	}
	go m.fromNetwork(n)
}

// SetRanges sets a network's own addresses and routed ranges.
func (m *Mux) SetRanges(id string, addrs, routes []netip.Prefix) {
	m.mu.Lock()
	n := m.nets[id]
	if n == nil || slices.Equal(n.addrs, addrs) && slices.Equal(n.routes, routes) {
		m.mu.Unlock()
		return
	}
	n.addrs, n.routes = slices.Clone(addrs), slices.Clone(routes)
	m.rebuildLocked()
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// Detach closes a network's socket and withdraws its ranges.
func (m *Mux) Detach(id string) {
	m.mu.Lock()
	n := m.nets[id]
	delete(m.nets, id)
	m.rebuildLocked()
	f, c := m.changedLocked()
	m.mu.Unlock()
	if n != nil {
		n.f.Close()
	}
	if f != nil {
		f(c)
	}
}

// SetDNS points the interface's DNS at MyGo DNS's server (server is its
// "ip:port"; "" turns the VPN's DNS off) with the networks' suffixes.
func (m *Mux) SetDNS(server string, search []string) {
	m.mu.Lock()
	m.dnsTo, m.search = server, slices.Clone(search)
	f, c := m.changedLocked()
	m.mu.Unlock()
	if f != nil {
		f(c)
	}
}

// Config is the interface the attached networks need now.
func (m *Mux) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.configLocked()
}

func (m *Mux) configLocked() Config {
	var c Config
	ids := make([]string, 0, len(m.nets))
	for id := range m.nets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		n := m.nets[id]
		c.Addresses = append(c.Addresses, n.addrs...)
		c.Routes = append(c.Routes, n.routes...)
	}
	if len(c.Addresses) > 0 && m.dnsTo != "" {
		c.DNS = DNSAddr
		c.Routes = append(c.Routes, netip.PrefixFrom(DNSAddr, 32))
		c.Search = m.search
	}
	return c
}

// changedLocked returns the change function and the new configuration
// when it differs from the last one reported.
func (m *Mux) changedLocked() (func(Config), Config) {
	c := m.configLocked()
	if c.Equal(m.last) {
		return nil, c
	}
	m.last = c
	return m.onChange, c
}

// rebuildLocked rebuilds the routing table, longest prefix first.
func (m *Mux) rebuildLocked() {
	m.table = m.table[:0]
	for _, n := range m.nets {
		for _, p := range n.routes {
			m.table = append(m.table, route{p: p.Masked(), to: n})
		}
	}
	slices.SortStableFunc(m.table, func(a, b route) int { return b.p.Bits() - a.p.Bits() })
}

// lookup finds the network for a destination.
func (m *Mux) lookup(dst netip.Addr) *network {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.table {
		if r.p.Contains(dst) {
			return r.to
		}
	}
	return nil
}

// SetVPN takes over fd, a new interface from the VPN module, and starts
// reading it; the previous interface is closed after the switch, so no
// packet is lost to a gap.
func (m *Mux) SetVPN(fd int) {
	f := os.NewFile(uintptr(fd), "vpn-"+strconv.Itoa(fd))
	m.mu.Lock()
	old := m.vpn
	m.vpn = f
	m.mu.Unlock()
	go m.fromVPN(f)
	if old != nil {
		old.Close()
	}
}

// CloseVPN closes the interface (the networks stay attached).
func (m *Mux) CloseVPN() {
	m.mu.Lock()
	old := m.vpn
	m.vpn = nil
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

// HasVPN reports whether an interface is attached.
func (m *Mux) HasVPN() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.vpn != nil
}

// toVPN writes one packet to the interface.
func (m *Mux) toVPN(p []byte) {
	m.mu.Lock()
	v := m.vpn
	m.mu.Unlock()
	if v == nil {
		m.dropped.Add(1)
		return
	}
	if _, err := v.Write(p); err != nil {
		m.dropped.Add(1)
		return
	}
	m.in.Add(1)
}

// fromNetwork copies a network's packets to the interface until its
// socket closes.
func (m *Mux) fromNetwork(n *network) {
	buf := make([]byte, 65536)
	for {
		k, err := n.f.Read(buf)
		if err != nil {
			return
		}
		m.toVPN(buf[:k])
	}
}

// fromVPN reads the interface until it is closed and dispatches each
// packet.
func (m *Mux) fromVPN(f *os.File) {
	buf := make([]byte, 65536)
	for {
		k, err := f.Read(buf)
		if err != nil {
			return
		}
		m.dispatch(buf[:k])
	}
}

// dispatch sends one packet from the interface to its network, or to
// MyGo DNS.
func (m *Mux) dispatch(p []byte) {
	dst, ok := destination(p)
	if !ok {
		m.dropped.Add(1)
		return
	}
	if dst == DNSAddr {
		if q, ok := parseUDP4(p); ok && q.dstPort == 53 {
			m.dns.Add(1)
			go m.answer(q)
			return
		}
	}
	n := m.lookup(dst)
	if n == nil {
		m.dropped.Add(1)
		return
	}
	if _, err := n.f.Write(p); err != nil {
		m.dropped.Add(1)
		return
	}
	m.out.Add(1)
}

// answer relays one DNS query to MyGo DNS's server and writes its reply
// to the interface.
func (m *Mux) answer(q udp4) {
	m.mu.Lock()
	to := m.dnsTo
	m.mu.Unlock()
	if to == "" {
		return
	}
	c, err := net.Dial("udp", to)
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(q.payload); err != nil {
		return
	}
	buf := make([]byte, 65535-28)
	k, err := c.Read(buf)
	if err != nil {
		return
	}
	m.toVPN(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, buf[:k]))
}

// Run keeps nothing of its own: it closes the interface and every
// network's socket when ctx ends.
func (m *Mux) Run(ctx context.Context) {
	<-ctx.Done()
	m.CloseVPN()
	m.mu.Lock()
	nets := m.nets
	m.nets = map[string]*network{}
	m.table = nil
	m.mu.Unlock()
	for _, n := range nets {
		n.f.Close()
	}
}
