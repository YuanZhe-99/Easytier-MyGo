//go:build linux

package vpnmux

import (
	"net/netip"
	"slices"
)

// DNS routes MyGo DNS through the VPN: Android's dnsmanager.System. While
// a network runs, the interface's DNS server is DNSAddr, whose queries the
// Mux relays to MyGo DNS's server on the loopback; names outside the
// networks go to the underlying network's own servers.
type DNS struct {
	Mux *Mux
	// Servers returns the underlying network's DNS servers (nil: none known).
	Servers func() []netip.AddrPort
}

// Name names the mechanism.
func (d *DNS) Name() string { return "Android VPN" }

// Supported is always nil: the VPN carries the DNS.
func (d *DNS) Supported() error { return nil }

// Prepare has the server listen on a free loopback port and wires the fallback DNS source.
func (d *DNS) Prepare() (string, error) {
	if d.Mux != nil && d.Servers != nil {
		d.Mux.SetFallbackDNS(d.Upstreams)
	}
	return "127.0.0.1:0", nil
}

// Route points the VPN's DNS at the server; every name goes to it on
// Android, the zones become the interface's search suffixes.
func (d *DNS) Route(addr string, zones []string, _ bool) error {
	if d.Mux != nil && d.Servers != nil {
		d.Mux.SetFallbackDNS(d.Upstreams)
	}
	d.Mux.SetDNS(addr, slices.Clone(zones))
	return nil
}

// Clear turns the VPN's DNS off.
func (d *DNS) Clear() error {
	d.Mux.SetDNS("", nil)
	return nil
}

// Upstreams are the underlying network's servers.
func (d *DNS) Upstreams() []netip.AddrPort {
	if d.Servers == nil {
		return nil
	}
	return d.Servers()
}
