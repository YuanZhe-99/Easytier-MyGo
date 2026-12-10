package dnsmanager

import (
	"net/netip"
	"syscall"
	"testing"
)

// TestDNSServerAddr: a router's link-local IPv6 DNS server keeps its
// interface (without it the forwarder cannot reach it, and with "handle
// all DNS" every forwarded name failed); the obsolete site-local
// placeholders are skipped.
func TestDNSServerAddr(t *testing.T) {
	v6 := func(s string, zone uint32) *syscall.SockaddrInet6 {
		return &syscall.SockaddrInet6{Addr: netip.MustParseAddr(s).As16(), ZoneId: zone}
	}
	for _, tc := range []struct {
		sa   syscall.Sockaddr
		want string
	}{
		{&syscall.SockaddrInet4{Addr: [4]byte{192, 168, 1, 1}}, "192.168.1.1"},
		{v6("fe80::1", 12), "fe80::1%12"},
		{v6("2001:db8::53", 12), "2001:db8::53"},
		{v6("fe80::1", 0), "fe80::1"},
		{v6("fec0:0:0:ffff::1", 3), ""},
	} {
		got, ok := dnsServerAddr(tc.sa)
		if tc.want == "" {
			if ok {
				t.Errorf("%+v: kept %v", tc.sa, got)
			}
			continue
		}
		if !ok || got.String() != tc.want {
			t.Errorf("%+v: %v %v, want %s", tc.sa, got, ok, tc.want)
		}
	}
}
