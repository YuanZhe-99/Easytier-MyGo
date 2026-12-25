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

// TestAuthenticatedNodeIDAndServices verifies that signed NodeID and Services
// are disclosed only when the requester proves NetKey membership, remain
// backward-compatible with legacy mygo-same/1 clients/servers, and fail closed
// if NodeID or Services are tampered with.
func TestAuthenticatedNodeIDAndServices(t *testing.T) {
	home := EasyTierKey("home", "secret-1")
	other := EasyTierKey("other", "secret-2")
	addr := netip.MustParseAddr("10.126.126.2")
	wantNodeID := "e4a91c087b3d2f10"
	wantSvcs := []ServiceInfo{
		{
			AppID:   "com.yuanzhe.kyokai",
			AppName: "Kyokai",
			Service: "kyokai",
			Port:    47310,
			Protos:  []string{"tcp", "udp"},
			Meta:    map[string]string{"kyokai_legacy_id": "482916735"},
		},
	}

	id := NewIdentity()
	id.NodeID = wantNodeID
	srv := NewServer(id, func() string { return "workstation" })
	srv.SetOwn([]Own{{Addr: addr, Key: home}})
	srv.SetServices(func() []ServiceInfo { return wantSvcs })

	// 1. Authenticated Ask over ServeConn (net.Pipe) returns signed NodeID & Services.
	pipeDial := func(_ context.Context, _ netip.AddrPort) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go srv.ServeConn(c2)
		return c1, nil
	}
	got, err := Ask(context.Background(), pipeDial, addr, home)
	if err != nil {
		t.Fatalf("authenticated Ask failed: %v", err)
	}
	if got.ID != id.ID || got.NodeID != wantNodeID || got.Name != "workstation" {
		t.Fatalf("unexpected Found: %+v", got)
	}
	if len(got.Services) != 1 || got.Services[0].Service != "kyokai" || got.Services[0].Port != 47310 || got.Services[0].Meta["kyokai_legacy_id"] != "482916735" {
		t.Fatalf("unexpected Services: %+v", got.Services)
	}

	// 2. Unauthenticated request (legacy mygo-same/1 client without Auth) still gets
	// a valid mygo-same/1 proof, but ZERO NodeID and ZERO Services are disclosed.
	nonce := make([]byte, 32)
	legacyAns := srv.answer(request{Proto: proto, Nonce: nonce, Addr: addr.String()})
	if legacyAns.NodeID != "" || len(legacyAns.Services) != 0 {
		t.Fatalf("unauthenticated request leaked metadata: node_id=%q services=%+v", legacyAns.NodeID, legacyAns.Services)
	}
	if len(legacyAns.Proofs) != 1 || len(legacyAns.Proofs[0].ExtSig) != 0 {
		t.Fatalf("unauthenticated proof unexpectedly carried ExtSig: %+v", legacyAns.Proofs)
	}
	legacyVerified, err := verify(legacyAns, nonce, addr, home)
	if err != nil || legacyVerified.ID != id.ID || legacyVerified.NodeID != "" || len(legacyVerified.Services) != 0 {
		t.Fatalf("legacy verify failed: (%+v, %v)", legacyVerified, err)
	}

	// 3. Wrong NetKey Auth discloses ZERO metadata and fails verification.
	wrongAns := srv.answer(request{Proto: proto, Nonce: nonce, Addr: addr.String(), Auth: reqAuth(other, nonce, addr)})
	if wrongAns.NodeID != "" || len(wrongAns.Services) != 0 {
		t.Fatalf("wrong-key request leaked metadata: node_id=%q services=%+v", wrongAns.NodeID, wrongAns.Services)
	}
	if _, err := verify(wrongAns, nonce, addr, other); !errors.Is(err, ErrNoProof) {
		t.Fatalf("wrong-key verify = %v, want ErrNoProof", err)
	}

	// 4. Tampering with NodeID or Services invalidates ExtSig (fail closed).
	authedAns := srv.answer(request{Proto: proto, Nonce: nonce, Addr: addr.String(), Auth: reqAuth(home, nonce, addr)})
	tamperedNode := authedAns
	tamperedNode.NodeID = "1111222233334444"
	if _, err := verify(tamperedNode, nonce, addr, home); !errors.Is(err, ErrNoProof) {
		t.Fatalf("tampered NodeID verify = %v, want ErrNoProof", err)
	}
	tamperedSvc := authedAns
	tamperedSvc.Services = []ServiceInfo{{Service: "evil", Port: 9999}}
	if _, err := verify(tamperedSvc, nonce, addr, home); !errors.Is(err, ErrNoProof) {
		t.Fatalf("tampered Services verify = %v, want ErrNoProof", err)
	}

	// 5. Unsigned NodeID/Services attached to a legacy answer without ExtSig are ignored.
	spoofedLegacy := legacyAns
	spoofedLegacy.NodeID = "deadbeefcafebabe"
	spoofedLegacy.Services = []ServiceInfo{{Service: "spoof", Port: 1234}}
	verified, err := verify(spoofedLegacy, nonce, addr, home)
	if err != nil {
		t.Fatalf("legacy answer verify failed: %v", err)
	}
	if verified.NodeID != "" || len(verified.Services) != 0 {
		t.Fatalf("unsigned fields were trusted: %+v", verified)
	}
}
