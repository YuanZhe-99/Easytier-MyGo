package tsengine

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/tailscale/wireguard-go/tun"
)

// TestMemTunRoundTripAndClose verifies bidirectional zero-syscall packet
// transfer, non-blocking backpressure when full, and clean unblock on Close.
func TestMemTunRoundTripAndClose(t *testing.T) {
	mt := NewMemTun("ts-test", 1280)
	if ev := <-mt.Events(); ev != tun.EventUp {
		t.Fatalf("initial event = %v, want EventUp", ev)
	}

	// Outbound: netmux -> MemTun.WritePacket -> wireguard-go Read.
	wantOut := []byte{0x45, 0x00, 0x00, 0x1c, 1, 2, 3, 4}
	if err := mt.WritePacket(wantOut); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}
	slab := make([]byte, 2048)
	pkts := make([]tun.ReadPacket, 1)
	n, err := mt.Read(slab, pkts)
	if err != nil || n != 1 {
		t.Fatalf("Read = (%d, %v), want (1, nil)", n, err)
	}
	gotOut := slab[pkts[0].Offset : pkts[0].Offset+pkts[0].Size]
	if !bytes.Equal(gotOut, wantOut) {
		t.Fatalf("outbound mismatch: got %x, want %x", gotOut, wantOut)
	}

	// Inbound: wireguard-go Write -> MemTun.ReadPacket -> netmux.
	wantIn := []byte{0x45, 0x00, 0x00, 0x20, 9, 8, 7, 6}
	prefixed := append(make([]byte, 16), wantIn...)
	if w, err := mt.Write([][]byte{prefixed}, 16); err != nil || w != 1 {
		t.Fatalf("Write = (%d, %v), want (1, nil)", w, err)
	}
	buf := make([]byte, 2048)
	k, err := mt.ReadPacket(buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if !bytes.Equal(buf[:k], wantIn) {
		t.Fatalf("inbound mismatch: got %x, want %x", buf[:k], wantIn)
	}

	// Non-blocking backpressure when queue fills.
	for i := 0; i < memTunQueueSize; i++ {
		if err := mt.WritePacket(wantOut); err != nil {
			t.Fatalf("queue fill %d: %v", i, err)
		}
	}
	if err := mt.WritePacket(wantOut); !errors.Is(err, errMemTunFull) {
		t.Fatalf("overflow WritePacket = %v, want errMemTunFull", err)
	}

	// Close unblocks blocked ReadPacket cleanly.
	unblocked := make(chan error, 1)
	go func() {
		_, err := mt.ReadPacket(buf)
		unblocked <- err
	}()
	time.Sleep(10 * time.Millisecond)
	if err := mt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent double close.
	if err := mt.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	select {
	case err := <-unblocked:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("unblocked ReadPacket err = %v, want io.EOF", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ReadPacket did not unblock on Close")
	}
}
