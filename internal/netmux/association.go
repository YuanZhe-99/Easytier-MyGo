package netmux

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/MyGo-Network/netaddr"
)

// associationCache is confined to the receiver of one UDP association. Never share
// a name or a negative response with another connection or routing generation.
type associationCache struct {
	proxy   *Proxy
	table   *RouteTable
	dnsView uint64
	entries map[string]associationAnswer
}

// associationAnswer stores the selected route hint together with the address.
type associationAnswer struct {
	ip      netip.Addr
	network string
	until   time.Time
}

// newAssociationCache creates a bounded, lazy cache without expiry timers.
func newAssociationCache(p *Proxy) *associationCache {
	return &associationCache{proxy: p, entries: make(map[string]associationAnswer)}
}

// lookup coalesces identical datagrams within the flow's current route table.
func (c *associationCache) lookup(ctx context.Context, raw string) (netip.Addr, string) {
	p := c.proxy
	if p.DNSGeneration != nil {
		if view := p.DNSGeneration(); view != c.dnsView {
			clear(c.entries)
			c.dnsView = view
		}
	}
	if p.Mux != nil {
		if t := p.Mux.Table(); t != c.table {
			clear(c.entries)
			c.table = t
		}
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	now := time.Now()
	if a, ok := c.entries[host]; ok && now.Before(a.until) {
		return a.ip, a.network
	}
	if len(c.entries) >= 64 {
		clear(c.entries)
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var a associationAnswer
	var handled bool
	var addrs []netip.Addr
	if p.Resolve != nil {
		addrs, a.network, handled = p.Resolve(qctx, host)
	}
	if p.scope != nil && (!handled || a.network != p.scope.ID) {
		addrs = nil
	}
	if p.scope == nil && !handled && !dnsmanager.BlocksFallback(host) {
		ips, _ := netaddr.LookupSystemIP(qctx, host)
		for _, ip := range ips {
			if addr, ok := netip.AddrFromSlice(ip); ok {
				addrs = append(addrs, addr)
			}
		}
	}
	for _, ip := range addrs {
		if p.scope != nil {
			if _, ok := p.scopedTarget(ip, a.network, true); !ok {
				continue
			}
		}
		if ip.IsValid() && !netaddr.IsInvalidProxyOrReservedIP(ip.AsSlice()) {
			a.ip = ip.Unmap()
			break
		}
	}
	if a.ip.IsValid() {
		a.until = now.Add(5 * time.Second)
	} else {
		a.until = time.Now().Add(time.Second)
	}
	if ctx.Err() != nil || p.DNSGeneration != nil && p.DNSGeneration() != c.dnsView || p.Mux != nil && p.Mux.Table() != c.table {
		return netip.Addr{}, ""
	}
	c.entries[host] = a
	return a.ip, a.network
}
