package dnsmanager

import (
	"context"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// TestWindowsProbeNativeCancel races cancellation against cache-only completion.
// Both successful cancellation and completion before DnsCancelQuery are legal.
func TestWindowsProbeNativeCancel(t *testing.T) {
	if queryEx.Find() != nil || cancelQuery.Find() != nil {
		t.Skip("asynchronous DNS unavailable")
	}
	const noWire = 0x10
	pending, aborts, canceled := 0, 0, 0
	for range 32 {
		ctx, cancel := context.WithCancel(t.Context())
		var token uintptr
		var result *dnsQueryResult
		queryWindows(ctx, "fixture.invalid", noWire|dnsQueryNoMulticast|dnsQueryNoNetBT, func(req *dnsQueryRequest, r *dnsQueryResult, c *dnsQueryCancel) uintptr {
			token, result = req.token, r
			status := submitWindowsQuery(req, r, c)
			if status == dnsRequestPending {
				pending++
				cancel()
			}
			return status
		}, func(c *dnsQueryCancel) { aborts++; abortWindowsQuery(c) })
		cancel()
		if _, ok := probeCallbacks.Load(token); ok || token == 0 || result.status == 87 {
			t.Fatal("invalid or retained query")
		}
		if result.status == uint32(syscall.ERROR_OPERATION_ABORTED) || result.status == 1223 {
			canceled++
		}
	}
	t.Logf("pending=%d cancel calls=%d canceled completions=%d", pending, aborts, canceled)
	if aborts == 0 {
		t.Skip("all cache lookups completed before cancellation")
	}
}

// TestWindowsProbeCompletion exercises the actual Windows callback trampoline with a delayed completion.
func TestWindowsProbeCompletion(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan *dnsQueryRequest, 1)
	aborted := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		queryWindows(ctx, "fixture.invalid", dnsProbeQueryOptions, func(req *dnsQueryRequest, _ *dnsQueryResult, _ *dnsQueryCancel) uintptr {
			started <- req
			return dnsRequestPending
		}, func(*dnsQueryCancel) { close(aborted) })
	}()
	req := <-started
	cancel()
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatal("missing native cancellation")
	}
	select {
	case <-finished:
		t.Fatal("released cancellation buffers before completion")
	default:
	}
	if _, found := probeCallbacks.Load(req.token); !found {
		t.Fatal("callback detached before completion")
	}
	syscall.SyscallN(req.callback, req.token, 0)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("completion failed to release the probe")
	}
	if _, found := probeCallbacks.Load(req.token); found {
		t.Fatal("completed probe retained")
	}
}

// TestWindowsProbeCacheOnly checks the native request layout without network traffic or policy changes.
func TestWindowsProbeCacheOnly(t *testing.T) {
	if queryEx.Find() != nil || cancelQuery.Find() != nil {
		t.Skip("asynchronous DNS unavailable")
	}
	if unsafe.Sizeof(uintptr(0)) == 8 && (unsafe.Sizeof(dnsQueryRequest{}) != 64 || unsafe.Sizeof(dnsQueryResult{}) != 32 || unsafe.Sizeof(dnsQueryCancel{}) != 32) {
		t.Fatal("unexpected Windows DNS layout")
	}
	const noWire = 0x10
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var token uintptr
	queryWindows(ctx, "fixture.invalid", noWire|dnsQueryNoMulticast|dnsQueryNoNetBT, func(req *dnsQueryRequest, r *dnsQueryResult, c *dnsQueryCancel) uintptr {
		token = req.token
		status := submitWindowsQuery(req, r, c)
		if status == 87 {
			t.Error("Windows refused request layout")
		}
		return status
	}, abortWindowsQuery)
	if token == 0 || ctx.Err() != nil {
		t.Fatal("local DNS completion timed out")
	}
	if _, ok := probeCallbacks.Load(token); ok {
		t.Fatal("native callback retained")
	}
}
