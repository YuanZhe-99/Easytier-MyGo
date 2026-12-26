package daemon

import (
	"context"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/pelletier/go-toml/v2"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"
)

// sameDial returns the samehost.DialFunc appropriate for network n across
// Desktop Fusion, Desktop Independent (TUN or SOCKS5 userspace), and Android.
func (d *Daemon) sameDial(n sameNet) samehost.DialFunc {
	if d.opts.Host == localapi.HostAndroid {
		us := d.opts.UserspaceStack
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			if us == nil {
				return nil, samehost.ErrNotMyGo
			}
			return us.DialTCP(ctx, addr)
		}
	}
	if d.isFusion() {
		return d.fusionDial(n.id)
	}
	if n.tun {
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 3 * time.Second}
			return dialer.DialContext(ctx, "tcp", addr.String())
		}
	}
	if n.socks5.IsValid() {
		proxy := n.socks5
		return func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			return netmux.DialSOCKS5TCP(ctx, proxy, addr.Addr().String(), addr.Port())
		}
	}
	return func(context.Context, netip.AddrPort) (net.Conn, error) {
		return nil, samehost.ErrNotMyGo
	}
}

// sameNets returns the active (non-standby, non-stopped) networks with this
// device's virtual IPv4 on each.
func (d *Daemon) sameNets() []sameNet {
	d.mu.Lock()
	ids := make([]string, 0, len(d.workers))
	entries := map[string]*workerEntry{}
	for id, e := range d.workers {
		ids = append(ids, id)
		entries[id] = e
	}
	d.mu.Unlock()
	slices.Sort(ids)
	fusion := d.isFusion()
	var out []sameNet
	for _, id := range ids {
		e := entries[id]
		st := e.w.Status()
		switch st.State {
		case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
		default:
			// StateStopped, StateStandby, StateStarting, StateFailed: skip so
			// Android StateStandby never triggers probes or wakes engines.
			continue
		}
		p, err := d.store.Get(id)
		if err != nil {
			continue
		}
		rdoc := d.routeDocOf(p, st.Applied)
		n := sameNet{
			worker: e, started: st.StartedAt, revision: st.Applied,
			id:     id,
			name:   p.Name,
			mini:   p.Mini,
			tun:    !fusion && rdoc.tun,
			socks5: rdoc.socks5,
		}
		detail := e.w.Detail()
		for _, peer := range detail.Peers {
			if peer.Local {
				if a, ok := peerIPv4(peer); ok {
					n.own = a
				}
			}
		}
		if !n.own.IsValid() {
			if a, ok := parsePeerAddr(st.VirtualIPv4); ok && a.Is4() {
				n.own = a
			}
		}
		if !n.own.IsValid() {
			continue
		}
		n.peers = detail.Peers
		if p.EngineKind() == profiles.EngineTailscale {
			if st.Tailscale != nil && st.Tailscale.State == "Running" && st.Tailscale.Tailnet != "" {
				n.key, n.keyOK = samehost.TailscaleKey(st.Tailscale.Tailnet), true
			}
		} else {
			n.key, n.keyOK = d.easyTierKey(p, st.Applied)
		}
		if n.keyOK {
			n.publicID = n.key.PublicID()
		}
		out = append(out, n)
	}
	return out
}

// peerIPv4 extracts a peer's virtual IPv4 address.
func peerIPv4(p localapi.PeerInfo) (netip.Addr, bool) {
	if pfx, err := netip.ParsePrefix(p.IPv4); err == nil && pfx.Addr().Is4() {
		return pfx.Addr(), true
	}
	if a, err := netip.ParseAddr(p.IPv4); err == nil && a.Is4() {
		return a, true
	}
	return netip.Addr{}, false
}

// easyTierKey derives the network key of the running EasyTier revision from
// its network name and secret (read here, never stored or logged).
func (d *Daemon) easyTierKey(p profiles.Profile, rev string) (samehost.NetKey, bool) {
	s := &d.same
	s.mu.Lock()
	if s.keys == nil {
		s.keys = map[string]sameKeyCache{}
	}
	if rev != "" {
		if c, ok := s.keys[p.ID]; ok && c.rev == rev && c.ok {
			s.mu.Unlock()
			return c.key, c.ok
		}
	}
	s.mu.Unlock()
	var text string
	if path, ok := d.store.FrozenPath(p.ID, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(p.ID)
	}
	var doc struct {
		Identity struct {
			Name   string `toml:"network_name"`
			Secret string `toml:"network_secret"`
		} `toml:"network_identity"`
	}
	c := sameKeyCache{rev: rev}
	if text != "" && toml.Unmarshal([]byte(text), &doc) == nil {
		c.key, c.ok = samehost.EasyTierKey(doc.Identity.Name, doc.Identity.Secret), true
	}
	if rev != "" && c.ok {
		s.mu.Lock()
		s.keys[p.ID] = c
		s.mu.Unlock()
	}
	return c.key, c.ok
}
