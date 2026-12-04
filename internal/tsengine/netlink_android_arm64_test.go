//go:build android && arm64

package tsengine

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// TestStartWithoutNetlink starts a node in a process denied netlink
// sockets, as most phones deny apps (net.Interfaces fails with
// "netlinkrib: permission denied"): the node starts all the same. It
// failed to start, so a new network never offered its sign-in.
// With MYGO_LIVE_TS=1 the node also asks Tailscale's control server for a
// sign-in link, which must come back (needs the internet; no device is
// added until someone opens the link).
// Notes: the denial stays for the rest of the test binary; run this test
// on its own (-test.run).
func TestStartWithoutNetlink(t *testing.T) {
	denyNetlink(t)
	if _, err := net.Interfaces(); err == nil {
		t.Fatal("net.Interfaces works: netlink is not denied")
	}
	dir := t.TempDir()
	h := New(func() string { return "mygo-test" }, t.Logf)
	dial, fd, err := h.Start("n1", filepath.Join(dir, "state"), filepath.Join(dir, "data"), tsdoc.Settings{})
	if err != nil {
		t.Fatalf("start without netlink: %v", err)
	}
	defer h.Stop("n1")
	defer syscall.Close(fd)
	if os.Getenv("MYGO_LIVE_TS") != "1" {
		return
	}
	c := &ts.Client{}
	c.SetDial(dial)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := c.SignIn(ctx, ts.SignInOptions{Wait: 45 * time.Second})
	if err != nil {
		t.Fatalf("sign in without netlink: %v", err)
	}
	if res.AuthURL == "" {
		t.Fatalf("no sign-in link (state %v)", res.State)
	}
	t.Logf("sign-in link offered (state %v)", res.State)
}

// denyNetlink makes every thread of the process fail socket(AF_NETLINK)
// with EACCES (a seccomp filter; arm64 syscall numbers).
func denyNetlink(t *testing.T) {
	t.Helper()
	const (
		sysSocket  = 198
		sysSeccomp = 277
		ldAbs      = 0x20 // BPF_LD|BPF_W|BPF_ABS
		jeq        = 0x15 // BPF_JMP|BPF_JEQ|BPF_K
		ret        = 0x06 // BPF_RET|BPF_K
		allow      = 0x7fff0000
		errno      = 0x00050000 | uint32(syscall.EACCES)
	)
	type sockFilter struct {
		code   uint16
		jt, jf uint8
		k      uint32
	}
	prog := []sockFilter{
		{ldAbs, 0, 0, 0},       // syscall number
		{jeq, 0, 3, sysSocket}, // socket? else allow
		{ldAbs, 0, 0, 16},      // first argument (domain)
		{jeq, 0, 1, 16},        // AF_NETLINK? else allow
		{ret, 0, 0, errno},
		{ret, 0, 0, allow},
	}
	fprog := struct {
		n      uint16
		_      [6]byte
		filter *sockFilter
	}{n: uint16(len(prog)), filter: &prog[0]}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 38 /* PR_SET_NO_NEW_PRIVS */, 1, 0, 0, 0, 0); e != 0 {
		t.Fatalf("no_new_privs: %v", e)
	}
	// SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC: every thread.
	if _, _, e := syscall.RawSyscall(sysSeccomp, 1, 1, uintptr(unsafe.Pointer(&fprog))); e != 0 {
		t.Fatalf("seccomp: %v", e)
	}
	runtime.KeepAlive(prog)
}
