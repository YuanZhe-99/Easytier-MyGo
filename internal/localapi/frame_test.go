package localapi

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkNetworkList measures a small control round trip including both socket endpoints.
func BenchmarkNetworkList(b *testing.B) {
	dir, err := os.MkdirTemp("", "ipc-")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "ctl.sock")
	ln, err := Listen(path)
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(b.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, &stubHandler{}) }()
	b.Cleanup(func() { cancel(); <-done })
	c := NewClient(path)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Do(ctx, Request{Type: RequestNetworks}); err != nil {
			b.Fatal(err)
		}
	}
}

// TestFrameBoundaries covers fragmentation, the exact limit and buffered follow-up frames.
func TestFrameBoundaries(t *testing.T) {
	for _, size := range []int{1, 15, 16, 17, 30, 31, 32, 33, 64, 65, 512} {
		line := strings.Repeat("x", size-1) + "\n"
		r := bufio.NewReaderSize(strings.NewReader(line+"ok\n"), 16)
		got, err := readFrame(r, 64)
		if size > 64 {
			if !errors.Is(err, bufio.ErrBufferFull) || got != nil {
				t.Fatalf("accepted %d bytes", size)
			}
			continue
		}
		if err != nil || string(got) != line {
			t.Fatalf("size %d: %q, %v", size, got, err)
		}
		if next, err := readFrame(r, 64); err != nil || string(next) != "ok\n" {
			t.Fatalf("lost next frame after %d bytes", size)
		}
	}
	if _, err := readFrame(bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 40)), 16), 64); err != io.EOF {
		t.Fatalf("partial frame: %v", err)
	}
}

// TestOversizeResponse rejects even a syntactically valid oversized line.
func TestOversizeResponse(t *testing.T) {
	line := strings.Repeat(" ", maxResponseSize) + `{"version":2,"ok":true}` + "\n"
	if _, err := readResponse(bufio.NewReader(strings.NewReader(line))); !errors.Is(err, bufio.ErrBufferFull) {
		t.Fatalf("oversized response: %v", err)
	}
}
