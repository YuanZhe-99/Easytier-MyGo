package tailscaleadapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listenPipe creates one instance of a pipe with an SDDL access list and
// answers its first client with "pong".
func listenPipe(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	name, _ := windows.UTF16PtrFromString(path)
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, sa)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(h), path)
	t.Cleanup(func() { f.Close() })
	go func() {
		if err := windows.ConnectNamedPipe(h, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			return
		}
		_, _ = f.Write([]byte("pong"))
	}()
}

func mySID(t *testing.T) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid.String()
}

// Only a pipe this account owns and alone may serve is used: tailscaled's
// --windows-mode=dev pipe, never one another user could have created.
func TestDialPipe(t *testing.T) {
	me := mySID(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok := fmt.Sprintf(`%setm-test-%d-ok`, PipePrefix, os.Getpid())
	listenPipe(t, ok, "D:P(A;;GA;;;"+me+")")
	c, err := dialSocket(ctx, ok)
	if err != nil {
		t.Fatalf("owner-only pipe: %v", err)
	}
	buf := make([]byte, 4)
	if n, err := c.Read(buf); err != nil || string(buf[:n]) != "pong" {
		t.Fatalf("read: %q, %v", buf[:n], err)
	}
	c.Close()

	open := fmt.Sprintf(`%setm-test-%d-open`, PipePrefix, os.Getpid())
	listenPipe(t, open, "D:P(A;;GA;;;"+me+")(A;;GRGW;;;BU)")
	if _, err := dialSocket(ctx, open); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("a pipe other users may serve must be refused, got %v", err)
	}

	_, err = dialSocket(ctx, fmt.Sprintf(`%setm-test-%d-none`, PipePrefix, os.Getpid()))
	if !errors.Is(err, fs.ErrNotExist) || transportKind(ctx, err) != ErrUnavailable {
		t.Fatalf("missing pipe: %v", err)
	}
}

// A pipe's owner is trusted only when it is this account, its default
// owner, or the Administrators group while this process is a full
// administrator (CI runners run tests that way); another group never is.
func TestOwnerTrusted(t *testing.T) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := u.User.Sid
	sid := func(k windows.WELL_KNOWN_SID_TYPE) *windows.SID {
		s, err := windows.CreateWellKnownSid(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	admins := sid(windows.WinBuiltinAdministratorsSid)
	isAdmin, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		owner *windows.SID
		want  bool
	}{
		{"this account", me, true},
		{"Users group", sid(windows.WinBuiltinUsersSid), false},
		{"Everyone", sid(windows.WinWorldSid), false},
		{"Administrators", admins, isAdmin},
	} {
		if got := ownerTrusted(tok, c.owner, me); got != c.want {
			t.Errorf("%s: trusted = %v, want %v", c.name, got, c.want)
		}
	}
}
