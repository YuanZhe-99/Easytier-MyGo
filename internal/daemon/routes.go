package daemon

import (
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/routemap"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// lanTTL is how long the computer's local networks are reused between
// status requests (reading interfaces is not free on Windows).
const lanTTL = 10 * time.Second

// routeState caches what the overlap check reads: the running revisions'
// routing facts and the computer's local networks.
type routeState struct {
	mu   sync.Mutex
	docs map[string]routeDoc
	lans []routemap.LAN
	at   time.Time
	own  []netip.Addr // the addresses lans was read with
}

// routeDoc is what a running revision says about its routes.
type routeDoc struct {
	rev string
	// tun is a network with a virtual device (EasyTier without no_tun, a
	// Tailscale TUN instance): only those install system routes.
	tun bool
	// acceptRoutes is a Tailscale network's accept_routes.
	acceptRoutes bool
	// peerURIs are an EasyTier network's configured peers.
	peerURIs []string
}

// routeDocOf reads the routing facts of the revision a network runs
// (cached per revision).
func (d *Daemon) routeDocOf(p profiles.Profile, rev string) routeDoc {
	d.routes.mu.Lock()
	if doc, ok := d.routes.docs[p.ID]; ok && doc.rev == rev {
		d.routes.mu.Unlock()
		return doc
	}
	d.routes.mu.Unlock()
	var text string
	if path, ok := d.store.FrozenPath(p.ID, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(p.ID)
	}
	doc := routeDoc{rev: rev}
	if p.EngineKind() == profiles.EngineTailscale {
		if s, err := tsdoc.Parse(text); err == nil {
			doc.tun, doc.acceptRoutes = s.Mode == tsdoc.ModeTUN, s.AcceptRoutes
		}
	} else if sum, err := configdoc.Parse(text); err == nil {
		doc.tun, doc.peerURIs = !sum.NoTun, sum.PeerURIs
	}
	d.routes.mu.Lock()
	if d.routes.docs == nil {
		d.routes.docs = map[string]routeDoc{}
	}
	d.routes.docs[p.ID] = doc
	d.routes.mu.Unlock()
	return doc
}

// routeNetwork is the ranges one running network routes into this
// computer, and its own addresses here.
// Returns: ok false for a network that installs no system routes.
// Notes: an EasyTier network routes its own range and the subnets its
// remote nodes share (mini shares none); a Tailscale TUN instance routes
// Tailscale's ranges once signed in, and the subnets other nodes share
// only with accept_routes.
func (d *Daemon) routeNetwork(p profiles.Profile, st localapi.NetworkStatus, detail localapi.NetworkDetail) (n routemap.Network, own []netip.Addr, ok bool) {
	switch st.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
	default:
		return n, nil, false
	}
	for _, peer := range detail.Peers {
		if !peer.Local {
			continue
		}
		for _, s := range []string{peer.IPv4, peer.IPv6} {
			if a, err := netip.ParseAddr(s); err == nil {
				own = append(own, a)
			} else if pfx, err := netip.ParsePrefix(s); err == nil {
				own = append(own, pfx.Addr())
			}
		}
	}
	doc := d.routeDocOf(p, st.Applied)
	routed := doc.tun
	if d.isFusion() {
		routed = d.opts.Privileged && !p.Mini
	}
	if !routed {
		return n, own, false
	}
	n = routemap.Network{ID: p.ID, Name: p.Name}
	tailscale := p.EngineKind() == profiles.EngineTailscale
	if tailscale && (st.Tailscale == nil || st.Tailscale.State != "Running") {
		return n, own, false
	}
	if d.isFusion() {
		// Desktop Privileged Fusion Mode installs exact online peer host routes
		// (/32 and /128) plus accepted shared subnets rather than blanket mesh
		// ranges, so overlap detection reflects the routes actually installed.
		for _, peer := range detail.Peers {
			if peer.Local || peer.PublicServer || peer.Offline {
				continue
			}
			if a, ok := parsePeerAddr(peer.IPv4); ok {
				n.Claims = append(n.Claims, routemap.Claim{Prefix: netip.PrefixFrom(a, 32), Node: peer.Hostname})
			}
			if a, ok := parsePeerAddr(peer.IPv6); ok {
				n.Claims = append(n.Claims, routemap.Claim{Prefix: netip.PrefixFrom(a, 128), Node: peer.Hostname})
			}
		}
	} else if tailscale {
		n.Claims = append(n.Claims, routemap.Claim{Prefix: routemap.TailscaleIPv4}, routemap.Claim{Prefix: routemap.TailscaleIPv6})
	} else if pfx, err := netip.ParsePrefix(st.VirtualIPv4); err == nil {
		n.Claims = append(n.Claims, routemap.Claim{Prefix: pfx.Masked()})
	}
	if (tailscale && !doc.acceptRoutes) || (!tailscale && p.Mini) {
		return n, own, true
	}
	for _, peer := range detail.Peers {
		if peer.Local || peer.Offline {
			continue
		}
		for _, s := range peer.Subnets {
			if pfx, err := netip.ParsePrefix(s); err == nil && pfx.Bits() > 0 {
				n.Claims = append(n.Claims, routemap.Claim{Prefix: pfx.Masked(), Node: peer.Hostname})
			}
		}
	}
	return n, own, true
}

// localNetworks returns the computer's local networks, reread when the
// cache is older than lanTTL or the networks' own addresses changed.
func (d *Daemon) localNetworks(own []netip.Addr) []routemap.LAN {
	d.routes.mu.Lock()
	defer d.routes.mu.Unlock()
	if time.Since(d.routes.at) < lanTTL && sameAddrs(d.routes.own, own) {
		return d.routes.lans
	}
	d.routes.lans, d.routes.at, d.routes.own = routemap.LocalNetworks(own), time.Now(), own
	return d.routes.lans
}

func sameAddrs(a, b []netip.Addr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// decorateOverlaps sets each status's Overlaps from the running networks'
// ranges and the computer's local networks.
// Inputs: statuses as statuses() builds them, decorated.
func (d *Daemon) decorateOverlaps(statuses []localapi.NetworkStatus) {
	if d.opts.Host == localapi.HostAndroid {
		return
	}
	fusion := d.isFusion()
	if fusion && !d.opts.Privileged {
		return
	}
	var nets []routemap.Network
	var own []netip.Addr
	if fusion {
		own = append(own, netmux.FusionIPv4, netmux.FusionIPv6)
	}
	for _, st := range statuses {
		p, err := d.store.Get(st.ID)
		if err != nil {
			continue
		}
		d.mu.Lock()
		e := d.workers[st.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		n, addrs, ok := d.routeNetwork(p, st, e.w.Detail())
		own = append(own, addrs...)
		if ok {
			nets = append(nets, n)
		}
	}
	if len(nets) == 0 {
		return
	}
	byID := map[string][]localapi.RouteOverlap{}
	for _, o := range routemap.Find(d.localNetworks(own), nets) {
		if fusion && o.Kind == routemap.KindNetwork {
			// Fusion Mode merges same-subnet networks cleanly and reports
			// exact address/CIDR priority conflicts via FusionStatus.Conflicts.
			continue
		}
		byID[o.Network] = append(byID[o.Network], localapi.RouteOverlap{
			Range: o.Claim.Prefix.String(), Node: o.Claim.Node, Kind: string(o.Kind), With: o.With.String(), Other: o.Other,
		})
	}
	for i := range statuses {
		statuses[i].Overlaps = byID[statuses[i].ID]
	}
}

// underlayFor returns the underlay addresses of every running network but
// one (supervisor.Config.Underlay): an EasyTier network's configured peers
// and the remote ends of its open connections, a Tailscale network's
// direct peer endpoints. The exit network keeps them on the physical path.
// Returns: URIs to resolve and literal addresses, both sorted and unique.
// Notes: a Tailscale network's DERP relays are not known here and go
// through the exit node like other traffic.
func (d *Daemon) underlayFor(id string) (peerURIs, remoteAddrs []string) {
	for _, p := range d.store.List() {
		if p.ID == id {
			continue
		}
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if !st.Run || st.State == localapi.StateStopped || st.State == localapi.StateStandby {
			continue
		}
		if p.EngineKind() != profiles.EngineTailscale {
			peerURIs = append(peerURIs, d.routeDocOf(p, st.Applied).peerURIs...)
		}
		for _, peer := range e.w.Detail().Peers {
			for _, c := range peer.Conns {
				if c.Remote != "" {
					remoteAddrs = append(remoteAddrs, c.Remote)
				}
			}
		}
	}
	slices.Sort(peerURIs)
	slices.Sort(remoteAddrs)
	return slices.Compact(peerURIs), slices.Compact(remoteAddrs)
}
