package dnsmanager

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// TestCachedUpstreamsTTLAndInvalidation verifies that OS upstream lookups are
// reused within systemUpstreamsTTL, return isolated clones, expire naturally,
// and refresh immediately on invalidate().
func TestCachedUpstreamsTTLAndInvalidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cache := cachedUpstreams{now: func() time.Time { return now }}
	calls := 0
	current := []netip.AddrPort{netip.MustParseAddrPort("1.1.1.1:53")}
	fetch := func() []netip.AddrPort {
		calls++
		return current
	}

	got1 := cache.get(fetch)
	if calls != 1 || !slices.Equal(got1, current) {
		t.Fatalf("first get = (%v, calls=%d), want (%v, 1)", got1, calls, current)
	}
	// Mutating the caller's slice must not corrupt the cache.
	got1[0] = netip.MustParseAddrPort("9.9.9.9:53")

	now = now.Add(systemUpstreamsTTL / 2)
	got2 := cache.get(fetch)
	if calls != 1 || !slices.Equal(got2, current) {
		t.Fatalf("cached get = (%v, calls=%d), want (%v, 1)", got2, calls, current)
	}

	// Advancing past TTL triggers a fresh scan.
	current = []netip.AddrPort{netip.MustParseAddrPort("8.8.8.8:53")}
	now = now.Add(systemUpstreamsTTL)
	got3 := cache.get(fetch)
	if calls != 2 || !slices.Equal(got3, current) {
		t.Fatalf("expired get = (%v, calls=%d), want (%v, 2)", got3, calls, current)
	}

	// Explicit invalidation forces an immediate refresh even within TTL.
	current = []netip.AddrPort{netip.MustParseAddrPort("192.168.1.1:53")}
	cache.invalidate()
	got4 := cache.get(fetch)
	if calls != 3 || !slices.Equal(got4, current) {
		t.Fatalf("invalidated get = (%v, calls=%d), want (%v, 3)", got4, calls, current)
	}
}

// TestServerTCPConnectionLimit verifies that Server enforces maxTCPConns
// without panicking or hanging Close() when clients exceed the limit.
func TestServerTCPConnectionLimit(t *testing.T) {
	srv := &Server{
		Resolve: func(_ context.Context, q dnsmessage.Message) Result {
			return Result{Msg: reply(q, dnsmessage.RCodeSuccess)}
		},
	}
	addr, err := srv.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]net.Conn, 0, maxTCPConns+10)
	for range maxTCPConns + 10 {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			continue
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		_ = c.Close()
	}
	done := make(chan struct{})
	go func() {
		srv.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Server.Close hung after TCP connection burst")
	}
}
