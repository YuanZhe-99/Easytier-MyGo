package balancer

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi        = windows.NewLazySystemDLL("iphlpapi.dll")
	icmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	icmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	icmpSendEcho2Ex = iphlpapi.NewProc("IcmpSendEcho2Ex")
)

// ping sends one echo request from path p's own address (Windows sends it
// through the interface holding that address) and waits for the reply.
// Notes: Windows picks the request's identifier itself; the reply written
// back to the application carries the application's own.
func ping(ctx context.Context, p Path, data []byte) error {
	h, _, err := icmpCreateFile.Call()
	if windows.Handle(h) == windows.InvalidHandle {
		return err
	}
	defer icmpCloseHandle.Call(h)
	timeout := 3 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = time.Until(dl)
	}
	if timeout <= 0 {
		return context.DeadlineExceeded
	}
	src, dst := p.Src.As4(), p.Dst.As4()
	reply := make([]byte, 64+len(data)+8+16)
	req := data
	if len(req) == 0 {
		req = []byte{0}
	}
	n, _, _ := icmpSendEcho2Ex.Call(h, 0, 0, 0,
		uintptr(*(*uint32)(unsafe.Pointer(&src[0]))), uintptr(*(*uint32)(unsafe.Pointer(&dst[0]))),
		uintptr(unsafe.Pointer(&req[0])), uintptr(len(data)), 0,
		uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)), uintptr(timeout.Milliseconds()))
	if n == 0 {
		return errors.New("no reply")
	}
	if status := *(*uint32)(unsafe.Pointer(&reply[4])); status != 0 {
		return errors.New("no reply")
	}
	return nil
}
