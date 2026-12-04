package samehost

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

// listen starts s on a loopback port and returns a dialer that reaches it
// whatever address is asked (the address is what the statement binds).
func listen(t *testing.T, s *Server) DialFunc {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go s.accept(l)
	return func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", l.Addr().String())
	}
}

// A statement holds only for the computer's own address on the network it
// was asked on: a peer relaying another computer's statement for its own
// address, or for the same address on another network, is refused.
func TestStatements(t *testing.T) {
	home, office := EasyTierKey("home", "s1"), EasyTierKey("home", "other-secret")
	tailnet := TailscaleKey("example.ts.net")
	x, y := netip.MustParseAddr("10.126.126.2"), netip.MustParseAddr("100.64.0.2")
	a := NewIdentity()
	sa := NewServer(a, func() string { return "nas\x07" })
	sa.SetOwn([]Own{{Addr: x, Key: home}, {Addr: y, Key: tailnet}})
	dialA := listen(t, sa)
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		addr netip.Addr
		key  NetKey
		err  error
	}{
		{"own EasyTier address", x, home, nil},
		{"own Tailscale address", y, tailnet, nil},
		{"same name, another secret", x, office, ErrNoProof},
		{"address on another network", y, home, ErrNoProof},
		{"an address that is not A's (relayed)", netip.MustParseAddr("10.126.126.9"), home, ErrNoProof},
	} {
		got, err := Ask(ctx, dialA, tc.addr, tc.key)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err %v, want %v", tc.name, err, tc.err)
			continue
		}
		if err == nil && (got.ID != a.ID || got.Name != "nas") {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
	if _, err := Probe(ctx, dialA, x); err != nil {
		t.Fatalf("probe: %v", err)
	}
	refused := func(context.Context, netip.AddrPort) (net.Conn, error) { return nil, errors.New("refused") }
	if _, err := Ask(ctx, refused, x, home); !errors.Is(err, ErrNotMyGo) {
		t.Fatalf("nothing listening: %v", err)
	}
}

// A changed machine ID makes a new key; the same one keeps it.
func TestIdentityMachine(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := LoadIdentity(dir)
	if a.ID != b.ID {
		t.Fatal("the key changed on the same computer")
	}
	if machineHash() == "" {
		t.Skip("no machine ID on this system")
	}
	if err := writeMachine(dir, "another"); err != nil {
		t.Fatal(err)
	}
	c, _ := LoadIdentity(dir)
	if c.ID == a.ID {
		t.Fatal("a cloned state kept its key")
	}
}
