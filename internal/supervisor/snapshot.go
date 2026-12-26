package supervisor

import (
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// cloneStatus separates mutable engine facts from API callers.
func cloneStatus(s localapi.NetworkStatus) localapi.NetworkStatus {
	s.Overlaps = slices.Clone(s.Overlaps)
	if s.ExitNode != nil {
		e := *s.ExitNode
		e.Configured = slices.Clone(e.Configured)
		s.ExitNode = &e
	}
	if s.Tailscale != nil {
		a := *s.Tailscale
		if a.KeyExpiry != nil {
			expiry := *a.KeyExpiry
			a.KeyExpiry = &expiry
		}
		s.Tailscale = &a
	}
	return s
}

// cloneDetail gives each consumer its own peers, annotations and DNS tables.
func cloneDetail(d localapi.NetworkDetail) localapi.NetworkDetail {
	d.Status = cloneStatus(d.Status)
	d.Listeners = slices.Clone(d.Listeners)
	d.ProxyCIDRs = slices.Clone(d.ProxyCIDRs)
	d.PublicIPs = slices.Clone(d.PublicIPs)
	d.Peers = slices.Clone(d.Peers)
	for i := range d.Peers {
		p := &d.Peers[i]
		p.Subnets = slices.Clone(p.Subnets)
		p.Conns = slices.Clone(p.Conns)
		if p.Computer != nil {
			c := *p.Computer
			c.Others = slices.Clone(c.Others)
			c.Services = slices.Clone(c.Services)
			for j := range c.Services {
				s := &c.Services[j]
				s.Protos = slices.Clone(s.Protos)
				s.Meta = maps.Clone(s.Meta)
			}
			p.Computer = &c
		}
	}
	if d.Tailnet != nil {
		dns := *d.Tailnet
		dns.Domains = slices.Clone(dns.Domains)
		dns.Resolvers = slices.Clone(dns.Resolvers)
		dns.ExtraRecords = slices.Clone(dns.ExtraRecords)
		dns.ExitDNS = slices.Clone(dns.ExitDNS)
		dns.Routes = slices.Clone(dns.Routes)
		for i := range dns.Routes {
			dns.Routes[i].Servers = slices.Clone(dns.Routes[i].Servers)
		}
		d.Tailnet = &dns
	}
	return d
}

// Changes identifies derived projections affected by a publication. Every publication
// also updates visible control sessions, including a health-only transition.
type Changes struct{ DNS, Routes, Recognition, Bridge bool }

// publicationChanges runs only when a non-telemetry fact changed. Worker generations,
// connectivity transitions and configuration replacements invalidate all projections.
func publicationChanges(a, b snapshot) Changes {
	x, y := a.status, b.status
	if a.generation != b.generation || x.State != y.State || x.Run != y.Run || x.Applied != y.Applied || x.VirtualIPv4 != y.VirtualIPv4 || x.NoTUN != y.NoTUN || !x.StartedAt.Equal(y.StartedAt) || !reflect.DeepEqual(x.Tailscale, y.Tailscale) {
		return Changes{DNS: true, Routes: true, Recognition: true, Bridge: true}
	}
	ap, bp := a.detail.Peers, b.detail.Peers
	type address struct {
		v4, v6        string
		local, public bool
	}
	base := func(p localapi.PeerInfo) address { return address{p.IPv4, p.IPv6, p.Local, p.PublicServer} }
	type name struct {
		address
		host, node, dns string
	}
	names := func(p localapi.PeerInfo) name { return name{base(p), p.Hostname, p.NodeName, p.DNSName} }
	type path struct {
		name
		id              string
		offline, direct bool
	}
	paths := func(p localapi.PeerInfo) path { return path{names(p), p.NodeID, p.Offline, p.Direct} }
	type route struct {
		address
		offline, exit bool
	}
	routes := func(p localapi.PeerInfo) route { return route{base(p), p.Offline, p.ExitNode} }
	c := Changes{
		DNS:         x.MagicDNSZone != y.MagicDNSZone || !reflect.DeepEqual(a.detail.Tailnet, b.detail.Tailnet) || !sameMembers(ap, bp, names),
		Recognition: !sameMembers(ap, bp, paths),
		Routes:      !reflect.DeepEqual(x.ExitNode, y.ExitNode) || !sameMembers(ap, bp, routes) || !sameMembers(a.detail.ProxyCIDRs, b.detail.ProxyCIDRs, stringKey),
	}
	if !c.Routes {
		for i, p := range ap {
			if !sameMembers(p.Subnets, bp[i].Subnets, stringKey) {
				c.Routes = true
				break
			}
		}
	}
	c.Bridge = c.DNS || c.Routes || c.Recognition || x.Hostname != y.Hostname || x.NetworkName != y.NetworkName
	if !c.Bridge {
		for i, p := range ap {
			if p.OS != bp[i].OS || !reflect.DeepEqual(p.Computer, bp[i].Computer) {
				c.Bridge = true
				break
			}
		}
	}
	return c
}

// sameNetwork compares published network facts independently of sample timing.
func sameNetwork(a, b snapshot) bool {
	if a.generation != b.generation {
		return false
	}
	for _, s := range []*localapi.NetworkStatus{&a.status, &b.status} {
		s.CheckedAt = time.Time{}
		s.RxRate, s.TxRate, s.LastSeq = 0, 0, 0
	}
	x, y := a.detail, b.detail
	return reflect.DeepEqual(a.status, b.status) &&
		sameMembers(x.Listeners, y.Listeners, stringKey) && sameMembers(x.ProxyCIDRs, y.ProxyCIDRs, stringKey) &&
		sameMembers(x.PublicIPs, y.PublicIPs, stringKey) && reflect.DeepEqual(x.Tailnet, y.Tailnet) && samePeers(x.Peers, y.Peers)
}

// stringKey preserves addresses and names verbatim when comparing membership.
func stringKey(s string) string { return s }

// sameMembers compares two multisets without allocating for stable enumeration.
func sameMembers[T any, K comparable](a, b []T, key func(T) K) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if key(a[i]) == key(b[i]) {
			continue
		}
		counts := make(map[K]int, len(a)-i)
		for _, v := range a[i:] {
			counts[key(v)]++
		}
		for _, v := range b[i:] {
			k := key(v)
			if counts[k] == 0 {
				return false
			}
			counts[k]--
		}
		return true
	}
	return true
}

// samePeers handles unordered engine results without changing API display order.
func samePeers(a, b []localapi.PeerInfo) bool {
	if len(a) != len(b) {
		return false
	}
	if slices.EqualFunc(a, b, samePeer) {
		return true
	}
	key := func(p localapi.PeerInfo) [4]string { return [4]string{p.NodeID, p.Hostname, p.IPv4, p.IPv6} }
	if len(a) < 2 {
		return false
	}
	groups := make(map[[4]string][]int, len(b))
	for i, p := range b {
		k := key(p)
		groups[k] = append(groups[k], i)
	}
	for _, p := range a {
		k := key(p)
		indices := groups[k]
		j := slices.IndexFunc(indices, func(i int) bool { return samePeer(p, b[i]) })
		if j < 0 {
			return false
		}
		groups[k] = slices.Delete(indices, j, j+1)
	}
	return true
}

// samePeer includes path identity and route costs but excludes link measurements.
func samePeer(a, b localapi.PeerInfo) bool {
	return a.Hostname == b.Hostname && a.IPv4 == b.IPv4 && a.IPv6 == b.IPv6 && a.DNSName == b.DNSName &&
		a.Local == b.Local && a.Direct == b.Direct && a.Cost == b.Cost && a.Tunnel == b.Tunnel &&
		a.NATType == b.NATType && a.Version == b.Version && a.PublicServer == b.PublicServer &&
		a.ExitNode == b.ExitNode && a.Offline == b.Offline && a.NodeName == b.NodeName &&
		a.NodeID == b.NodeID && a.ExitOption == b.ExitOption && a.OS == b.OS &&
		sameMembers(a.Subnets, b.Subnets, stringKey) && reflect.DeepEqual(a.Computer, b.Computer) &&
		sameMembers(a.Conns, b.Conns, func(c localapi.ConnInfo) [3]string { return [3]string{c.Tunnel, c.Local, c.Remote} })
}
