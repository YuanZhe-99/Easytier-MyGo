package netmux

import (
	"errors"
	"math/rand/v2"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Addresses holds local host prefixes and the virtual DNS endpoint for one Fusion instance.
// System and Mixed also need a second usable address in each prefix.
type Addresses struct {
	IPv4 netip.Prefix `json:"ipv4"`
	IPv6 netip.Prefix `json:"ipv6"`
	DNS  netip.Addr   `json:"dns"`
}

// DefaultAddresses preserves the original Fusion addresses on an uncontested host.
func DefaultAddresses() Addresses {
	return Addresses{netip.PrefixFrom(FusionIPv4, 32), netip.PrefixFrom(FusionIPv6, 128), DNSAddr}
}

// Contains excludes the local interface, protocol-stack endpoints and resolver from forwarding.
func (a Addresses) Contains(ip netip.Addr) bool {
	return ip == a.DNS || a.IPv4.Contains(ip) || a.IPv6.Contains(ip)
}

// AddressClaims returns unfiltered claims, including peers hidden by our current local addresses.
// Only accepted subnets participate. A default exit does not occupy every address.
func (m *Mux) AddressClaims() []netip.Prefix {
	t := m.Table()
	var out []netip.Prefix
	for _, b := range t.byID {
		for _, ip := range []netip.Addr{b.SelfV4, b.SelfV6} {
			if ip.IsValid() {
				out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			}
		}
		for _, p := range b.Routes {
			if p.Bits() > 1 && !isOwnMeshPrefix(p.Masked(), b.Addrs) {
				out = append(out, p)
			}
		}
	}
	for ip := range t.hosts {
		out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
	}
	for ip := range t.sameHost {
		out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
	}
	return out
}

// Addresses returns the active immutable routing snapshot's local addresses.
func (m *Mux) Addresses() Addresses { return m.Table().addresses }

// SetAddresses publishes local exclusions and routes together. The ingress owner
// coordinates device replacement and reconciles Config after this call.
func (m *Mux) SetAddresses(a Addresses) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a == m.addresses {
		return
	}
	m.addresses = a
	m.rebuildLocked()
	m.lastCfg = m.configLocked()
}

// addressedLink translates only the OS-facing VPN boundary. Internal sockets and
// backend NAT keep their original addresses when Android replaces tun0.
type addressedLink struct {
	PacketLink
	nat *natTable
}

// vpnLink keeps the uncontested fast path unchanged and scopes translation to one descriptor.
func vpnLink(link PacketLink, a Addresses) PacketLink {
	if a.IPv4.Addr() == FusionIPv4 && a.IPv6.Addr() == FusionIPv6 {
		return link
	}
	t := newNATTable()
	t.host4, t.host6 = a.IPv4.Addr(), a.IPv6.Addr()
	return &addressedLink{link, t}
}

// ReadPacket projects the selected host source onto the private userspace stack.
func (l *addressedLink) ReadPacket(p []byte) (int, error) {
	n, err := l.PacketLink.ReadPacket(p)
	if err == nil {
		l.nat.Outbound(p[:n], FusionIPv4, FusionIPv6, time.Now())
	}
	return n, err
}

// WritePacket restores the address belonging to this descriptor on inbound packets.
func (l *addressedLink) WritePacket(p []byte) error {
	l.nat.Inbound(p, FusionIPv4, FusionIPv6, true, time.Now())
	return l.PacketLink.WritePacket(p)
}

// SavedAddresses reads a hint only. SelectAddresses revalidates all candidates including cached data.
func SavedAddresses(dir string) Addresses {
	var a Addresses
	if dir != "" {
		if _, err := fsutil.ReadJSON(filepath.Join(dir, "fusion-addresses.json"), &a); err != nil {
			return Addresses{}
		}
	}
	return a
}

// Save persists only changed successful automatic selections.
func (a Addresses) Save(dir string) error {
	if dir == "" || SavedAddresses(dir) == a {
		return nil
	}
	return fsutil.WriteJSON(filepath.Join(dir, "fusion-addresses.json"), a)
}

// SelectAddresses keeps a working choice per family and rejects unsafe manual input.
// The bounded search samples independent RFC 1918 ranges and locally assigned ULAs.
func SelectAddresses(last Addresses, v4, v6 string, paired bool, claims []netip.Prefix) (Addresses, error) {
	if (v4 == "") != (v6 == "") {
		return Addresses{}, errors.New("specify both IPv4 and IPv6 addresses or leave both blank")
	}
	available := func(p netip.Prefix) bool {
		for _, other := range claims {
			if other.Bits() > 1 && p.Overlaps(other) {
				return false
			}
		}
		return true
	}
	choose := func(ip netip.Addr, ipv4 bool) netip.Prefix {
		if !ip.IsValid() || ip.Is4() != ipv4 || ip.Is4In6() || ip.Zone() != "" {
			return netip.Prefix{}
		}
		if ipv4 {
			if !ip.IsPrivate() && ip != FusionIPv4 {
				return netip.Prefix{}
			}
		} else if ip.As16()[0] != 0xfd || tsRangeV6.Contains(ip) {
			return netip.Prefix{}
		}
		bits := ip.BitLen()
		if paired {
			if ip.As16()[15]&3 != 1 {
				return netip.Prefix{}
			}
			bits -= 2
		}
		p := netip.PrefixFrom(ip, bits)
		if !available(p) {
			return netip.Prefix{}
		}
		return p
	}
	var a Addresses
	if v4 != "" {
		ip4, _ := netip.ParseAddr(v4)
		ip6, _ := netip.ParseAddr(v6)
		a.IPv4, a.IPv6 = choose(ip4, true), choose(ip6, false)
		if !a.IPv4.IsValid() || !a.IPv6.IsValid() {
			return Addresses{}, errors.New("invalid or occupied Fusion addresses")
		}
	} else {
		for _, prev := range []Addresses{last, DefaultAddresses()} {
			if !a.IPv4.IsValid() {
				a.IPv4 = choose(prev.IPv4.Addr(), true)
			}
			if !a.IPv6.IsValid() {
				a.IPv6 = choose(prev.IPv6.Addr(), false)
			}
		}
		for i := 0; i < 96 && (!a.IPv4.IsValid() || !a.IPv6.IsValid()); i++ {
			if !a.IPv4.IsValid() {
				a.IPv4 = choose(privateCandidate(i), true)
			}
			if !a.IPv6.IsValid() {
				ip := [16]byte{0xfd, 15: 1}
				for j := 1; j < 6; j++ {
					ip[j] = byte(rand.Uint32())
				}
				a.IPv6 = choose(netip.AddrFrom16(ip), false)
			}
		}
		if !a.IPv4.IsValid() || !a.IPv6.IsValid() {
			return Addresses{}, errors.New("no available Fusion address pair")
		}
	}
	for i := -2; i < 96; i++ {
		var ip netip.Addr
		switch i {
		case -2:
			ip = last.DNS
		case -1:
			ip = DNSAddr
		default:
			ip = privateCandidate(i)
		}
		if ip.Is4() && (ip == DNSAddr || ip.IsPrivate()) && !a.IPv4.Contains(ip) && available(netip.PrefixFrom(ip, 32)) {
			a.DNS = ip
			return a, nil
		}
	}
	return Addresses{}, errors.New("no available Fusion DNS address")
}

// privateCandidate rotates across private ranges and leaves space for the stack's second host.
func privateCandidate(i int) netip.Addr {
	r := rand.Uint32()
	ip := [4]byte{172, 16 + (byte(r>>16) & 15), byte(r >> 8), byte(r)&252 | 1}
	switch i % 3 {
	case 1:
		ip[0], ip[1] = 10, byte(r>>16)
	case 2:
		ip[0], ip[1] = 192, 168
	}
	return netip.AddrFrom4(ip)
}
