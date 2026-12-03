package tailscaleadapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dialPipe connects to a managed tailscaled's named pipe and makes sure
// only this account can be on the other end.
// Returns: an error wrapping fs.ErrNotExist when no pipe has that name.
// Notes: the handle is opened for overlapped I/O, so the os.File it
// becomes honours deadlines and a cancelled request never blocks a
// thread. The identification impersonation level lets tailscaled read who
// is calling, as its own client does.
func dialPipe(ctx context.Context, path string) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		switch {
		case err == nil:
			if err := pipeExclusiveToMe(h); err != nil {
				windows.CloseHandle(h)
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			f := os.NewFile(uintptr(h), path)
			if f == nil {
				windows.CloseHandle(h)
				return nil, errors.New("pipe handle not usable")
			}
			if dl, ok := ctx.Deadline(); ok {
				_ = f.SetDeadline(dl)
			}
			return &pipeConn{File: f, addr: pipeAddr(path)}, nil
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
			return nil, fmt.Errorf("tailscaled pipe: %w", fs.ErrNotExist)
		case errors.Is(err, windows.ERROR_PIPE_BUSY):
			// Every instance is serving another client; wait a moment.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		default:
			return nil, err
		}
	}
}

// pipeExclusiveToMe refuses a pipe that another account created or may
// serve. A pipe's name is shared by all its instances and the first
// instance's security descriptor governs the rest, so the server is ours
// only when we own the pipe and its DACL lets no one else in (tailscaled
// --windows-mode=dev creates exactly that). Without this check another
// local user could create the pipe name first and receive our requests,
// sign-in keys included.
func pipeExclusiveToMe(h windows.Handle) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return err
	}
	me := user.User.Sid
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("reading the pipe's security descriptor: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !ownerTrusted(tok, owner, me) {
		return fmt.Errorf("the pipe belongs to %v, not to this account; refusing to use it", owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("the pipe has no access list, so anyone may serve it; refusing to use it")
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue // a deny entry lets no one in
		}
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !sid.Equals(me) {
			return fmt.Errorf("the pipe also admits %v; refusing to use it", sid)
		}
	}
	return nil
}

// ownerTrusted reports whether a pipe owned by owner can only have been
// created by this account or by someone who already controls it: the
// account itself, the token's default owner, or the Administrators group
// while this process runs as a full administrator (elevated, or with UAC
// off, as on CI runners). Administrators can already take over such a
// process, so trusting their pipe lets no one new in; a process with a
// limited token never accepts it.
func ownerTrusted(tok windows.Token, owner, me *windows.SID) bool {
	if owner.Equals(me) {
		return true
	}
	if do := defaultOwner(tok); do != nil && owner.Equals(do) {
		return true
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || !owner.Equals(admins) {
		return false
	}
	// A zero token checks the calling thread's own token; the
	// Administrators group counts only while it is enabled, never when
	// UAC left it deny-only.
	member, err := windows.Token(0).IsMember(admins)
	return err == nil && member
}

// defaultOwner is the owner the token gives the objects it creates: the
// account itself, or the Administrators group for an elevated process
// (which is how tailscaled started by an elevated daemon owns its pipe).
// Only that account or an administrator can create an object with this
// owner, so accepting it lets no other user in.
// Returns: nil when the token does not tell.
func defaultOwner(tok windows.Token) *windows.SID {
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenOwner, nil, 0, &n)
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenOwner, &buf[0], n, &n); err != nil {
		return nil
	}
	return (*tokenOwner)(unsafe.Pointer(&buf[0])).Owner
}

// pipeConn is a connected pipe as a net.Conn.
type pipeConn struct {
	*os.File
	addr pipeAddr
}

func (c *pipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *pipeConn) RemoteAddr() net.Addr { return c.addr }

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

// tokenOwner is TOKEN_OWNER, which golang.org/x/sys/windows does not define.
type tokenOwner struct {
	Owner *windows.SID
}
