package localapi

import (
	"fmt"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sioAFUnixGetPeerPID is SIO_AF_UNIX_GETPEERPID: the PID of the process on
// the other end of an AF_UNIX socket (Windows 10 1803 and later).
const sioAFUnixGetPeerPID = 0x58000100

// peerCredentials identifies the caller by its process token: the user's
// SID, and whether the token belongs to the Administrators group.
func peerCredentials(conn net.Conn) (Peer, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return Peer{}, fmt.Errorf("not a unix connection: %T", conn)
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return Peer{}, err
	}
	var pid uint32
	var ioErr error
	if err := raw.Control(func(fd uintptr) {
		var ret uint32
		ioErr = windows.WSAIoctl(windows.Handle(fd), sioAFUnixGetPeerPID, nil, 0,
			(*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &ret, nil, 0)
	}); err != nil {
		return Peer{}, err
	}
	if ioErr != nil || pid == 0 {
		return Peer{}, fmt.Errorf("peer process unknown: %v", ioErr)
	}
	return processIdentity(pid)
}

// tokenIsAppContainer is WinNT TOKEN_INFORMATION_CLASS::TokenIsAppContainer (29).
const tokenIsAppContainer uint32 = 29

// processIdentity reads a process's user SID, elevated Administrators
// membership, mandatory integrity level, and sandbox/restriction flags.
// Notes: restricted tokens, AppContainer tokens, and tokens below Medium
// integrity (0x2000) are flagged Restricted so Authorizer refuses them even
// if they run under the operator's SID.
func processIdentity(pid uint32) (Peer, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return Peer{}, err
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return Peer{}, err
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return Peer{}, err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return Peer{}, err
	}
	isAdmin := tokenHasEnabledGroup(tok, admins)
	elevated := tok.IsElevated()
	sid := user.User.Sid.String()
	if sid == "S-1-5-18" {
		elevated = true
		isAdmin = true
	}
	restricted, rErr := tok.IsRestricted()
	if rErr != nil {
		restricted = true // fail closed if restriction state cannot be read
	}
	if appContainer, acErr := tokenAppContainer(tok); acErr != nil || appContainer {
		restricted = true
	}
	il, ilErr := tokenIntegrityRID(tok)
	if ilErr != nil || il < IntegrityMedium {
		restricted = true
	}
	return Peer{
		PID:              pid,
		SID:              sid,
		Admin:            isAdmin && elevated,
		Elevated:         elevated,
		ElevationChecked: true,
		Restricted:       restricted,
		IntegrityLevel:   il,
		Known:            true,
	}, nil
}

// tokenAppContainer reports whether tok belongs to an AppContainer sandbox.
func tokenAppContainer(tok windows.Token) (bool, error) {
	var isAC uint32
	var n uint32
	err := windows.GetTokenInformation(tok, tokenIsAppContainer, (*byte)(unsafe.Pointer(&isAC)), uint32(unsafe.Sizeof(isAC)), &n)
	if err != nil {
		return false, err
	}
	return isAC != 0, nil
}

// tokenIntegrityRID returns the token's mandatory integrity level RID
// (e.g. 0x1000 Low, 0x2000 Medium, 0x3000 High, 0x4000 System).
func tokenIntegrityRID(tok windows.Token) (uint32, error) {
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &n)
	if n == 0 {
		return 0, fmt.Errorf("missing token integrity level")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], n, &n); err != nil {
		return 0, err
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil {
		return 0, fmt.Errorf("nil integrity SID")
	}
	cnt := tml.Label.Sid.SubAuthorityCount()
	if cnt == 0 {
		return 0, fmt.Errorf("empty integrity SID")
	}
	return tml.Label.Sid.SubAuthority(uint32(cnt - 1)), nil
}

// tokenHasEnabledGroup reports whether sid is an enabled (non-deny-only) group
// on primary token tok. Uses GetTokenGroups rather than CheckTokenMembership
// (tok.IsMember) because CheckTokenMembership rejects primary tokens returned
// by OpenProcessToken with ERROR_NO_IMPERSONATION_TOKEN.
func tokenHasEnabledGroup(tok windows.Token, sid *windows.SID) bool {
	groups, err := tok.GetTokenGroups()
	if err != nil {
		return false
	}
	for _, g := range groups.AllGroups() {
		if g.Sid == nil || !g.Sid.Equals(sid) {
			continue
		}
		if g.Attributes&windows.SE_GROUP_ENABLED != 0 && g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			return true
		}
	}
	return false
}

// CurrentSID is this process's user SID (the owner of a user daemon).
func CurrentSID() string {
	p, err := processIdentity(windows.GetCurrentProcessId())
	if err != nil {
		return ""
	}
	return p.SID
}
