package dnsmanager

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dnsQueryRequest matches DNS_QUERY_REQUEST version 1. The options field
// starts at an eight-byte boundary on both 32-bit and 64-bit Windows.
type dnsQueryRequest struct {
	version         uint32
	name            *uint16
	typ             uint16
	_               [6]byte
	options         uint64
	servers         uintptr
	index           uint32
	callback, token uintptr
}

// dnsQueryResult matches DNS_QUERY_RESULT version 1.
type dnsQueryResult struct {
	version, status uint32
	options         uint64
	records         *windows.DNSRecord
	reserved        uintptr
}

var (
	dnsAPI         = windows.NewLazySystemDLL("dnsapi.dll")
	queryEx        = dnsAPI.NewProc("DnsQueryEx")
	cancelQuery    = dnsAPI.NewProc("DnsCancelQuery")
	probeSequence  atomic.Uintptr
	probeCallbacks sync.Map
	probeCallback  = windows.NewCallback(func(token, _ uintptr) uintptr {
		if done, ok := probeCallbacks.LoadAndDelete(token); ok {
			close(done.(chan struct{}))
		}
		return 0
	})
)

// Probe asks the Windows DNS Client to exercise the installed policy. Keep
// native buffers and the manager's slot until completion, even after cancel.
func (n *nrpt) Probe(ctx context.Context, name string) {
	if ctx.Err() != nil {
		return
	}
	if queryEx.Find() != nil || cancelQuery.Find() != nil {
		var records *windows.DNSRecord
		_ = windows.DnsQuery(name, windows.DNS_TYPE_A, dnsProbeQueryOptions, nil, &records, nil)
		if records != nil {
			windows.DnsRecordListFree(records, dnsFreeRecordList)
		}
		return
	}
	queryWindows(ctx, name, dnsProbeQueryOptions, submitWindowsQuery, abortWindowsQuery)
}

// dnsQueryCancel stores the opaque 32-byte DNS_QUERY_CANCEL handle.
type dnsQueryCancel [4]uint64

const dnsRequestPending = 9506

// submitWindowsQuery passes pinned buffers to the native asynchronous resolver.
func submitWindowsQuery(req *dnsQueryRequest, result *dnsQueryResult, cancel *dnsQueryCancel) uintptr {
	status, _, _ := queryEx.Call(uintptr(unsafe.Pointer(req)), uintptr(unsafe.Pointer(result)), uintptr(unsafe.Pointer(cancel)))
	return status
}

// abortWindowsQuery requests cancellation without transferring ownership of native buffers.
func abortWindowsQuery(cancel *dnsQueryCancel) { cancelQuery.Call(uintptr(unsafe.Pointer(cancel))) }

// queryWindows retains every native argument until synchronous return or final callback.
func queryWindows(ctx context.Context, name string, options uint64, submit func(*dnsQueryRequest, *dnsQueryResult, *dnsQueryCancel) uintptr, abort func(*dnsQueryCancel)) {
	result := &dnsQueryResult{version: 1}
	defer func() {
		if result.records != nil {
			windows.DnsRecordListFree(result.records, dnsFreeRecordList)
		}
	}()
	host, err := windows.UTF16PtrFromString(name + ".")
	if err != nil {
		return
	}
	req := &dnsQueryRequest{version: 1, name: host, typ: windows.DNS_TYPE_A, options: options, callback: probeCallback, token: probeSequence.Add(1)}
	cancel := new(dnsQueryCancel)
	var pins runtime.Pinner
	defer pins.Unpin()
	pins.Pin(host)
	pins.Pin(req)
	pins.Pin(result)
	pins.Pin(cancel)
	done := make(chan struct{})
	probeCallbacks.Store(req.token, done)
	defer probeCallbacks.Delete(req.token)
	if ctx.Err() != nil || submit(req, result, cancel) != dnsRequestPending {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
		abort(cancel)
		<-done
	}
}
