package netmux

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

// TestAssociationResolution limits name lookups and revokes results on table replacement.
func TestAssociationResolution(t *testing.T) {
	calls := 0
	p := &Proxy{Mux: New(Options{}), Resolve: func(ctx context.Context, host string) ([]netip.Addr, string, bool) {
		calls++
		return []netip.Addr{netip.MustParseAddr("10.1.0.1")}, "scope", true
	}}
	cache := newAssociationCache(p)
	for range 20 {
		ip, id := cache.lookup(t.Context(), "box.mesh.test")
		if ip.String() != "10.1.0.1" || id != "scope" {
			t.Fatal(ip, id)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	p.Mux.UpsertBackend(BackendSpec{ID: "scope"})
	cache.lookup(t.Context(), "box.mesh.test")
	if calls != 2 {
		t.Fatal("stale view")
	}
}

// TestAssociationDNSChange invalidates both signs of a cached answer without rebuilding routes.
func TestAssociationDNSChange(t *testing.T) {
	var version uint64
	calls := 0
	p := &Proxy{Mux: New(Options{}), DNSGeneration: func() uint64 { return version }, Resolve: func(context.Context, string) ([]netip.Addr, string, bool) {
		calls++
		if version == 1 {
			return nil, "", true
		}
		if version == 3 {
			version++
		}
		return []netip.Addr{netip.MustParseAddr("10.1.0.1")}, "scope", true
	}}
	c := newAssociationCache(p)
	for i, want := range []bool{true, false, true, false, true} {
		version = uint64(i)
		ip, _ := c.lookup(t.Context(), "box.mesh.test")
		if ip.IsValid() != want {
			t.Fatalf("wrong resolution in view %d", i)
		}
	}
	if calls != 5 {
		t.Fatal(calls)
	}
}

// TestProxyLocalPolicy prevents a failed local lookup from reaching direct TCP or UDP underlay DNS.
func TestProxyLocalPolicy(t *testing.T) {
	p := &Proxy{Mux: New(Options{}), DirectDial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("direct fallback")
		return nil, ErrNoRoute
	}}
	cache := newAssociationCache(p)
	for _, name := range []string{"LOCAL.", "Printer.Local.", "mygo.internal", "x.mygo.internal.", "7.0.16.172.in-addr.arpa.", "c.f.ip6.arpa."} {
		if _, err := p.dialTarget(t.Context(), "tcp", name, 443); err != ErrNoRoute {
			t.Fatalf("%s TCP: %v", name, err)
		}
		if ip, _ := cache.lookup(t.Context(), name); ip.IsValid() {
			t.Fatalf("%s UDP: %v", name, ip)
		}
	}
}

// TestMissingNetworkNeverFallsBack checks a withdrawn scoped route cannot reach the default network.
func TestMissingNetworkNeverFallsBack(t *testing.T) {
	p := &Proxy{Mux: New(Options{}), Resolve: func(context.Context, string) ([]netip.Addr, string, bool) {
		return []netip.Addr{netip.MustParseAddr("10.1.0.1")}, "gone", true
	}, DirectDial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("direct dial of scoped address")
		return nil, ErrNoRoute
	}}
	if _, err := p.dialTarget(t.Context(), "tcp", "box.mesh.test", 443); err == nil {
		t.Fatal("missing network accepted")
	}
}
