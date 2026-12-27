package netmux

import (
	"net/netip"
	"slices"
	"testing"
)

// TestFusionLease verifies stable reuse, bounded exhaustion and manual reservations.
func TestFusionLease(t *testing.T) {
	defaults := DefaultAddresses()
	got, err := SelectAddresses(Addresses{}, "", "", false, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("128.0.0.0/1")})
	if err != nil || got != defaults {
		t.Fatalf("uncontested defaults: %v %v", got, err)
	}
	claims := []netip.Prefix{netip.MustParsePrefix("100.100.100.0/24"), defaults.IPv6}
	a, err := SelectAddresses(got, "", "", true, claims)
	if err != nil || a.IPv4.Bits() != 30 || a.IPv6.Bits() != 126 || !a.IPv4.Contains(a.IPv4.Addr().Next()) || !a.IPv6.Contains(a.IPv6.Addr().Next()) || a.IPv4.Contains(a.DNS) || a.DNS == DNSAddr {
		t.Fatalf("invalid paired selection: %v %v", a, err)
	}
	dir := t.TempDir()
	if err := a.Save(dir); err != nil {
		t.Fatal(err)
	}
	again, err := SelectAddresses(SavedAddresses(dir), "", "", true, nil)
	if err != nil || again != a {
		t.Fatalf("lost cached addresses: %v %v", again, err)
	}
	_, err = SelectAddresses(a, a.IPv4.Addr().String(), a.IPv6.Addr().String(), true, []netip.Prefix{netip.PrefixFrom(a.IPv4.Addr().Next(), 32)})
	if err == nil {
		t.Fatal("accepted a conflict with the stack's second address")
	}
	for _, pair := range [][2]string{{"127.0.0.1", "fd01::1"}, {"8.8.8.8", "fd01::1"}, {"10.0.0.1", ""}, {"10.0.0.1", "fd7a:115c:a1e0::1"}, {"10.0.0.1", "fd01::1%eth0"}, {"10.0.0.2", "fd01::1"}, {"10.0.0.1", "fd01::3"}} {
		if _, err := SelectAddresses(a, pair[0], pair[1], true, nil); err == nil {
			t.Errorf("unsafe pair %v", pair)
		}
	}
	for _, raw := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		claims = append(claims, netip.MustParsePrefix(raw))
	}
	if _, err := SelectAddresses(a, "", "", false, claims); err == nil {
		t.Fatal("assigned a conflicting address after exhaustion")
	}
}

// TestFusionAddressCollision checks conflicts hidden from the initial OS route list and per-mux isolation.
func TestFusionAddressCollision(t *testing.T) {
	m, other := New(Options{}), New(Options{})
	peer := netip.MustParseAddr("10.1.0.1")
	b := BackendSpec{ID: "a", SelfV4: peer, Peers: []netip.Addr{FusionIPv4, FusionIPv6, DNSAddr}}
	m.UpsertBackend(b)
	m.SetExit("a")
	if !m.Config().AddressConflict {
		t.Fatal("hidden peer conflict not published")
	}
	a, err := SelectAddresses(m.Addresses(), "", "", false, m.AddressClaims())
	if err != nil {
		t.Fatal(err)
	}
	c := m.PreviewAddresses(a)
	if c.AddressConflict || m.Addresses() != DefaultAddresses() {
		t.Fatal("preview changed live routes or retained conflict")
	}
	m.SetAddresses(a)
	if !m.Config().Equal(c) || other.Addresses() != DefaultAddresses() {
		t.Fatal("address publication escaped its instance")
	}
	for _, ip := range b.Peers {
		if m.Table().LookupPacket(ip) == nil || !slices.Contains(c.Routes, netip.PrefixFrom(ip, ip.BitLen())) {
			t.Errorf("peer %s is still hidden", ip)
		}
	}
	for _, ip := range []netip.Addr{a.IPv4.Addr(), a.IPv6.Addr(), a.DNS} {
		if m.Table().LookupPacket(ip) != nil || len(m.Table().ResolveCandidates(ip, "a", false)) != 0 {
			t.Errorf("self routing through %s", ip)
		}
	}
}

// TestVPNAddressBoundary verifies both directions of a renumbered VpnService link with checksums.
func TestVPNAddressBoundary(t *testing.T) {
	a, err := SelectAddresses(Addresses{}, "172.29.253.1", "fd42:9ada:7b6c::1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	dev := newMemLink(1)
	link := vpnLink(dev, a)
	defer link.Close()
	peer := netip.MustParseAddr("10.1.0.8")
	dev.inCh <- buildUDP4(a.IPv4.Addr(), peer, 51234, 80, []byte("hello"))
	p := make([]byte, 1500)
	n, err := link.ReadPacket(p)
	if err != nil {
		t.Fatal(err)
	}
	verifyIPv4AndUDPChecksums(t, p[:n])
	if u, ok := parseUDP4(p[:n]); !ok || u.src != FusionIPv4 || u.dst != peer {
		t.Fatal("incorrect internal packet")
	}
	if err := link.WritePacket(buildUDP4(peer, FusionIPv4, 80, 51234, []byte("reply"))); err != nil {
		t.Fatal(err)
	}
	reply := <-dev.outCh
	verifyIPv4AndUDPChecksums(t, reply)
	if u, ok := parseUDP4(reply); !ok || u.src != peer || u.dst != a.IPv4.Addr() {
		t.Fatal("incorrect VPN reply")
	}
	peer6 := netip.MustParseAddr("fd10::20")
	dev.inCh <- buildValidTCP6(a.IPv6.Addr(), peer6, 51000, 443, []byte("hello"))
	n, err = link.ReadPacket(p)
	if err != nil || n < 60 || checksum(p[40:n], pseudoSum6(FusionIPv6, peer6, 6, n-40)) != 0 {
		t.Fatal("invalid outbound TCPv6 checksum")
	}
	if err := link.WritePacket(buildValidTCP6(peer6, FusionIPv6, 443, 51000, []byte("world"))); err != nil {
		t.Fatal(err)
	}
	reply = <-dev.outCh
	if dst, ok := destination(reply); !ok || dst != a.IPv6.Addr() || checksum(reply[40:], pseudoSum6(peer6, dst, 6, len(reply)-40)) != 0 {
		t.Fatal("invalid inbound TCPv6 reply")
	}
}
