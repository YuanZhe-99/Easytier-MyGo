package supervisor

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// TailscaleHost runs Tailscale's engine inside this process (Android's
// tsnet, internal/tsengine): one node per network, on the network's own
// identity, its packets on a packet socket.
type TailscaleHost interface {
	// Start runs a node.
	// Inputs: id names the network; stateFile is its tailscaled.state and
	// dataDir its other files; s the document's settings.
	// Returns: a dialer of the node's LocalAPI and the host's end of the
	// node's packet socket.
	Start(id, stateFile, dataDir string, s tsdoc.Settings) (dial func(context.Context) (net.Conn, error), fd int, err error)
	// Stop stops the node; its identity stays.
	Stop(id string)
}

// LinkTailscaleHost extends TailscaleHost with zero-syscall in-memory
// PacketLink startup (used by Android tsengine MemTun).
type LinkTailscaleHost interface {
	StartLink(id, stateFile, dataDir string, s tsdoc.Settings) (dial func(context.Context) (net.Conn, error), link netmux.PacketLink, err error)
}

// Tailscale's own ranges: every node's address lies in them.
var (
	tsRangeV4 = netip.MustParsePrefix("100.64.0.0/10")
	tsRangeV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// tsRanges are the VPN's addresses and routes for an in-process node: its
// own addresses with Tailscale's prefix lengths (so the system picks them
// as the source for the tailnet), Tailscale's ranges, the subnets peers
// serve when the document accepts routes, and the default route while an
// exit node is used.
func tsRanges(st *ts.Status, acceptRoutes bool) (addrs, routes []netip.Prefix) {
	return tsRangesFor(st, acceptRoutes, true)
}

func tsRangesFor(st *ts.Status, acceptRoutes, globalExit bool) (addrs, routes []netip.Prefix) {
	if st == nil || st.Self == nil {
		return nil, nil
	}
	for _, a := range st.Self.TailscaleIPs {
		if a.Is4() {
			addrs = append(addrs, netip.PrefixFrom(a, tsRangeV4.Bits()))
		} else {
			addrs = append(addrs, netip.PrefixFrom(a, tsRangeV6.Bits()))
		}
	}
	if len(addrs) == 0 {
		return nil, nil
	}
	routes = []netip.Prefix{tsRangeV4, tsRangeV6}
	if acceptRoutes {
		for _, p := range st.Peer {
			if p == nil {
				continue
			}
			for _, r := range p.PrimaryRoutes {
				if r.Bits() > 0 {
					routes = append(routes, r.Masked())
				}
			}
		}
	}
	if globalExit && st.ExitNodeStatus != nil && st.ExitNodeStatus.Online {
		routes = append(routes, netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0"))
	}
	return sortPrefixes(addrs), sortPrefixes(routes)
}

// tsPeers returns all online remote peer Tailscale IPv4/IPv6 addresses for
// Tier-1 exact host routing across concurrent tailnets in Fusion mode.
func tsPeers(st *ts.Status) []netip.Addr {
	if st == nil {
		return nil
	}
	var out []netip.Addr
	for _, p := range st.Peer {
		if p == nil || !p.Online {
			continue
		}
		for _, a := range p.TailscaleIPs {
			if a = a.Unmap(); a.IsValid() {
				out = append(out, a)
			}
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return slices.Compact(out)
}

// tsRunner runs a network's node in the TailscaleHost.
type tsRunner struct {
	e *tailscale

	mu        sync.Mutex
	running   bool
	why       string
	startedAt time.Time
	exited    chan struct{}
}

// newRunner is the in-process runner when the network runs in a
// TailscaleHost (nil: tailscaled runs as a child process).
func (e *tailscale) newRunner(string) runner {
	if e.host == nil {
		return nil
	}
	return &tsRunner{e: e, exited: make(chan struct{}, 1)}
}

// Start runs the node on the network's identity and attaches its packets.
func (r *tsRunner) Start([]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return errors.New("core already running")
	}
	e := r.e
	if lh, ok := e.host.(LinkTailscaleHost); ok {
		if lt, ok := e.tun.(LinkTunHost); ok {
			dial, link, err := lh.StartLink(e.id, e.ident.StateFile(), e.ident.DataDir(), e.next)
			if err != nil {
				return err
			}
			e.client.SetDial(dial)
			lt.AttachLink(e.id, link)
			r.running, r.why, r.startedAt = true, "", time.Now()
			return nil
		}
	}
	dial, fd, err := e.host.Start(e.id, e.ident.StateFile(), e.ident.DataDir(), e.next)
	if err != nil {
		return err
	}
	e.client.SetDial(dial)
	if e.tun != nil {
		e.tun.Attach(e.id, fd)
	} else {
		closeFD(fd)
	}
	r.running, r.why, r.startedAt = true, "", time.Now()
	return nil
}

// Stop stops the node and withdraws its packets.
func (r *tsRunner) Stop(time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	e := r.e
	if e.tun != nil {
		e.tun.Detach(e.id)
	}
	e.host.Stop(e.id)
	r.running, r.why = false, "stopped"
	return nil
}

// Sleep stops the node while keeping its VPN routes in standby for wake.
func (r *tsRunner) Sleep(time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	e := r.e
	if e.tun != nil {
		if st, ok := e.tun.(StandbyTunHost); ok {
			st.Sleep(e.id)
		} else {
			e.tun.Detach(e.id)
		}
	}
	e.host.Stop(e.id)
	r.running, r.why = false, "standby"
	return nil
}

// Alive reports whether the node runs.
func (r *tsRunner) Alive() (bool, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return true, ""
	}
	if r.why == "" {
		return false, "not started"
	}
	return false, r.why
}

// StartedAt is when the node started (zero when none).
func (r *tsRunner) StartedAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return time.Time{}
	}
	return r.startedAt
}

// Exited never fires: a node in this process stops only when asked.
func (r *tsRunner) Exited() <-chan struct{} { return r.exited }
