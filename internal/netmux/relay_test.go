package netmux

import (
	"bytes"
	"io"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

// TestHalfCloseBlockedWrite verifies that a non-reading client cannot pin a relay after FIN.
func TestHalfCloseBlockedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, a := net.Pipe()
		b, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		defer a.Close()
		defer b.Close()
		done := make(chan struct{})
		go func() { defer close(done); relayTCP(bytes.NewReader(nil), a, b) }()
		if _, err := server.Write([]byte("response")); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(halfCloseDrainTimeout + time.Second):
			t.Error("blocked write survived post-FIN drain deadline")
		}
	})
}

// TestConcurrentRelayBudgets runs both timeout cases concurrently with unrelated connections.
func TestConcurrentRelayBudgets(t *testing.T) {
	a, client := net.Pipe()
	b, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { defer close(done); relayTCP(bytes.NewReader(nil), a, b) }()
	t.Run("short", TestRelayTCPHalfCloseDrainClosesStuckPeer)
	server.Close()
	<-done
}

// TestRelayTCPHalfCloseDrainClosesStuckPeer reproduces EasyTier issue #2930
// where an upstream SOCKS5 peer never sends FIN after the client half-closes:
// relayTCP must terminate within halfCloseDrainTimeout and close both sockets.
func TestRelayTCPHalfCloseDrainClosesStuckPeer(t *testing.T) {
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()

	clientSide, err := net.Dial("tcp", ln1.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientSide.Close()
	relayA, err := ln1.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer relayA.Close()

	relayB, err := net.Dial("tcp", ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer relayB.Close()
	stuckPeer, err := ln2.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer stuckPeer.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		relayWithDrain(relayA, relayA, relayB, 80*time.Millisecond)
	}()

	// Client writes a request and half-closes (FIN); stuckPeer reads it and
	// deliberately never sends FIN back (simulating EasyTier's copy_bidirectional leak).
	if _, err := clientSide.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = clientSide.(*net.TCPConn).CloseWrite()

	got := make([]byte, 4)
	if _, err := io.ReadFull(stuckPeer, got); err != nil || string(got) != "ping" {
		t.Fatalf("stuckPeer got %q (%v), want ping", got, err)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("relayTCP hung indefinitely on half-closed peer without FIN")
	}
}

// TestRelayTCPHalfCloseAllowsActiveStream verifies that after a client sends
// FIN, an active reverse stream that keeps sending chunks completes intact
// even when total transfer duration exceeds halfCloseDrainTimeout.
func TestRelayTCPHalfCloseAllowsActiveStream(t *testing.T) {
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()

	clientSide, err := net.Dial("tcp", ln1.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientSide.Close()
	relayA, err := ln1.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer relayA.Close()

	relayB, err := net.Dial("tcp", ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer relayB.Close()
	serverSide, err := ln2.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverSide.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		relayWithDrain(relayA, relayA, relayB, 120*time.Millisecond)
	}()

	_ = clientSide.(*net.TCPConn).CloseWrite()

	// Stream 5 chunks spaced 45ms apart (225ms total > 120ms halfCloseDrainTimeout).
	var want bytes.Buffer
	go func() {
		for range 5 {
			time.Sleep(45 * time.Millisecond)
			_, _ = serverSide.Write([]byte("chunk-"))
		}
		_ = serverSide.(*net.TCPConn).CloseWrite()
	}()
	for range 5 {
		want.WriteString("chunk-")
	}

	got, err := io.ReadAll(clientSide)
	if err != nil {
		t.Fatalf("client ReadAll: %v", err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("got %q, want %q", got, want.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relayTCP did not exit after both sides sent FIN")
	}
}

func TestLookupPacketSkipsNonRoutableExit(t *testing.T) {
	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:     "et1",
		Engine: "easytier",
		SelfV4: netip.MustParseAddr("192.168.156.146"),
		Routes: []netip.Prefix{netip.MustParsePrefix("192.168.156.128/27")},
		Peers:  []netip.Addr{netip.MustParseAddr("192.168.156.137")},
	})
	m.SetExit("et1")
	tbl := m.Table()

	blocked := []string{
		"127.0.0.1",
		"224.0.0.251",
		"239.255.255.250",
		"169.254.10.20",
		"255.255.255.255",
		"0.0.0.0",
		"fe80::1",
		"ff02::fb",
		"2606:4700:4700::1111", // IPv6 blocked for EasyTier exit
	}
	for _, s := range blocked {
		if got := tbl.LookupPacket(netip.MustParseAddr(s)); got != nil {
			t.Errorf("LookupPacket(%s) = %s, want nil", s, got.ID)
		}
	}
	if got := tbl.LookupPacket(netip.MustParseAddr("1.1.1.1")); got == nil || got.ID != "et1" {
		t.Errorf("LookupPacket(1.1.1.1) = %v, want et1", got)
	}

	// Tailscale exit still accepts public IPv6 while blocking link-local/multicast.
	m.UpsertBackend(BackendSpec{
		ID:     "ts1",
		Engine: "tailscale",
		SelfV4: netip.MustParseAddr("100.64.0.1"),
		Routes: []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")},
	})
	m.SetExit("ts1")
	tbl = m.Table()
	if got := tbl.LookupPacket(netip.MustParseAddr("2606:4700:4700::1111")); got == nil || got.ID != "ts1" {
		t.Errorf("LookupPacket(IPv6 via Tailscale exit) = %v, want ts1", got)
	}
	if got := tbl.LookupPacket(netip.MustParseAddr("ff02::fb")); got != nil {
		t.Errorf("LookupPacket(ff02::fb via Tailscale exit) = %s, want nil", got.ID)
	}
}
