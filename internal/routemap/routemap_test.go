package routemap

import (
	"net"
	"net/netip"
	"testing"
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

// Overlaps with local networks and between networks are reported for each
// network concerned; one network's own ranges and default routes are not.
func TestFind(t *testing.T) {
	lans := []LAN{{pfx("192.168.1.0/24"), "Wi-Fi"}, {pfx("10.0.0.0/8"), "Corp"}}
	cases := []struct {
		name string
		nets []Network
		want []Overlap
	}{
		{"none", []Network{{ID: "a", Name: "A", Claims: []Claim{{Prefix: pfx("172.16.5.0/24")}}}}, nil},
		{"shared subnet is the LAN",
			[]Network{{ID: "a", Name: "A", Claims: []Claim{{Prefix: pfx("192.168.1.0/24"), Node: "nas"}}}},
			[]Overlap{{Network: "a", Claim: Claim{pfx("192.168.1.0/24"), "nas"}, Kind: KindLAN, With: pfx("192.168.1.0/24"), Other: "Wi-Fi"}}},
		{"own range inside a wider LAN",
			[]Network{{ID: "a", Name: "A", Claims: []Claim{{Prefix: pfx("10.144.144.0/24")}}}},
			[]Overlap{{Network: "a", Claim: Claim{Prefix: pfx("10.144.144.0/24")}, Kind: KindLAN, With: pfx("10.0.0.0/8"), Other: "Corp"}}},
		{"EasyTier range inside the tailnet's",
			[]Network{
				{ID: "e", Name: "Home", Claims: []Claim{{Prefix: pfx("100.100.0.0/24")}}},
				{ID: "t", Name: "Tailnet", Claims: []Claim{{Prefix: TailscaleIPv4}, {Prefix: TailscaleIPv6}}},
			},
			[]Overlap{
				{Network: "e", Claim: Claim{Prefix: pfx("100.100.0.0/24")}, Kind: KindNetwork, With: TailscaleIPv4, Other: "Tailnet"},
				{Network: "t", Claim: Claim{Prefix: TailscaleIPv4}, Kind: KindNetwork, With: pfx("100.100.0.0/24"), Other: "Home"},
			}},
		{"one network's own ranges and default routes",
			[]Network{{ID: "a", Name: "A", Claims: []Claim{
				{Prefix: pfx("172.16.0.0/24"), Node: "x"}, {Prefix: pfx("172.16.0.0/24"), Node: "y"}, {Prefix: pfx("0.0.0.0/0"), Node: "exit"}}}},
			nil},
	}
	for _, c := range cases {
		got := Find(lans, c.nets)
		if len(got) != len(c.want) {
			t.Errorf("%s: %+v", c.name, got)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: [%d] %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}
}

// An interface that carries a network's own address is that network's
// device, not a local network; link-local addresses are no network.
func TestLansOf(t *testing.T) {
	ipn := func(s string) net.Addr {
		ip, n, _ := net.ParseCIDR(s)
		n.IP = ip
		return n
	}
	own := []netip.Addr{netip.MustParseAddr("10.144.144.1")}
	if l, mine := lansOf("tun0", []net.Addr{ipn("10.144.144.1/24"), ipn("fe80::1/64")}, own); !mine || l != nil {
		t.Errorf("own device: %v %v", l, mine)
	}
	l, mine := lansOf("eth0", []net.Addr{ipn("192.168.1.20/24"), ipn("fe80::1/64")}, own)
	if mine || len(l) != 1 || l[0].Prefix != pfx("192.168.1.0/24") || l[0].Interface != "eth0" {
		t.Errorf("eth0: %v %v", l, mine)
	}
}
