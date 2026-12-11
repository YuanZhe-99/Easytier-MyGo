package localapi

// Authorization for the local API.
//
// The socket's filesystem permissions decide who may connect at all; the
// kernel-reported peer identity decides what they may do. Two tiers are
// enough for the first release:
//
//   - AccessWrite: the authorized group (and the socket owner). Everything
//     the daemon exposes.
//   - AccessRead: any other user who can reach the socket. Snapshots,
//     node/route lists and health events, but never persisted config text
//     (it carries the network secret).
//
// A private (per-user) socket is owned by the user and only that user can
// reach it, so its connections are always AccessWrite. A system socket is
// root-owned with a group; the group is the write set and everyone else
// with read/execute on the socket is read-only.
//
// A connection whose identity cannot be read is refused outright: an
// unknown caller is never assumed to be authorized.

import (
	"context"
	"fmt"
	"slices"
)

// Access is what a connection is allowed to do.
type Access string

const (
	// AccessDenied means the connection is closed without answering.
	AccessDenied Access = "denied"
	// AccessRead allows snapshots, node/route lists, health events and
	// policy display.
	AccessRead Access = "read"
	// AccessWrite allows every operator command, including config text and
	// lifecycle changes.
	AccessWrite Access = "write"
)

// IntegrityMedium is Windows SECURITY_MANDATORY_MEDIUM_RID (0x2000).
// Sandboxed processes (Low/Untrusted integrity) run below this level and
// are always denied by Authorizer even if they share the operator's SID.
const IntegrityMedium uint32 = 0x2000

// Peer is the identity of a connected client, as reported by the kernel.
type Peer struct {
	UID uint32
	GID uint32
	PID uint32
	// Groups are the peer's supplementary groups (Linux: verified from /proc,
	// macOS: from LOCAL_PEERCRED); membership in any of them counts.
	Groups []uint32
	// SID and Admin identify the caller on Windows (its token's user and
	// elevated membership of Administrators); uids are unused there.
	SID   string
	Admin bool
	// Elevated reports a root (UID 0), SYSTEM (S-1-5-18), or UAC-elevated
	// Administrator caller. ElevationChecked marks peers whose Windows token
	// elevation state was explicitly queried.
	Elevated         bool
	ElevationChecked bool
	// Restricted marks a Windows restricted token, AppContainer process, or
	// below-Medium integrity level token; Authorizer always denies these.
	Restricted bool
	// IntegrityLevel is the Windows token mandatory integrity RID (0 when
	// not applicable or unset in synthetic unit tests).
	IntegrityLevel uint32
	// Known is false when the platform could not report an identity.
	Known bool
}

// IsAdmin reports whether the peer holds root, SYSTEM, or elevated
// Administrator privileges.
func (p Peer) IsAdmin() bool {
	if !p.Known || p.Restricted {
		return false
	}
	if p.SID != "" {
		if p.IntegrityLevel > 0 && p.IntegrityLevel < IntegrityMedium {
			return false
		}
		if p.SID == "S-1-5-18" {
			return true
		}
		return p.Admin && (p.Elevated || !p.ElevationChecked)
	}
	return p.UID == 0
}

// CallerKey returns a stable identifier for the peer's OS account so
// per-session ownership checks can bind a session to its creating account.
func (p Peer) CallerKey() string {
	if !p.Known {
		return ""
	}
	if p.SID != "" {
		return "sid:" + p.SID
	}
	return fmt.Sprintf("uid:%d", p.UID)
}

type peerContextKey struct{}

// WithPeer returns a context carrying the authenticated kernel peer identity.
func WithPeer(ctx context.Context, p Peer) context.Context {
	return context.WithValue(ctx, peerContextKey{}, p)
}

// PeerFromContext extracts the authenticated kernel peer identity attached
// by ServeWith, or ok=false when invoked outside a socket connection.
func PeerFromContext(ctx context.Context) (Peer, bool) {
	p, ok := ctx.Value(peerContextKey{}).(Peer)
	return p, ok
}

// Authorizer decides the access tier of a connection. It is consulted
// once per accepted connection.
type Authorizer struct {
	// OwnerUID is the socket's owner: its own connections are always
	// writable. On a per-user socket this is the user; on a system socket
	// it is root.
	OwnerUID uint32
	// WriteUIDs are users granted write access explicitly (normally empty
	// on a per-user socket).
	WriteUIDs []uint32
	// WriteGIDs are groups granted write access (the service's group on a
	// system socket).
	WriteGIDs []uint32
	// ReadUIDs and ReadGIDs grant read-only access. On a per-user socket
	// they are empty; on a system socket a read group can be added when
	// the socket mode allows it.
	ReadUIDs []uint32
	ReadGIDs []uint32
	// AllowOthersRead makes any local user who can reach a non-private
	// socket read-only. When false, only the owner, the write set and the
	// read set are allowed; anyone else is denied.
	AllowOthersRead bool
	// Private marks a socket that only its owner can reach, so its
	// connections are always writable and group lists are not consulted.
	Private bool
	// Windows: OwnerSID is the daemon's own user; WriteSIDs are granted
	// write access (the operator); AdminsWrite grants it to elevated Administrators.
	OwnerSID    string
	WriteSIDs   []string
	AdminsWrite bool
}

// Access reports the tier for one peer, or AccessDenied. It never fails
// open: an unknown identity, a restricted/sandboxed/low-integrity Windows
// token, or a private socket reached by someone else is denied.
func (a Authorizer) Access(p Peer) Access {
	if !p.Known || p.Restricted {
		return AccessDenied
	}
	if p.SID != "" {
		if p.IntegrityLevel > 0 && p.IntegrityLevel < IntegrityMedium {
			return AccessDenied
		}
		adminOK := a.AdminsWrite && p.Admin && (p.Elevated || !p.ElevationChecked)
		switch {
		case p.SID == a.OwnerSID, slices.Contains(a.WriteSIDs, p.SID), adminOK:
			return AccessWrite
		}
		return AccessDenied
	}
	if p.UID == a.OwnerUID {
		return AccessWrite
	}
	if a.Private {
		// Someone else reached a socket only the owner should be able to
		// reach: the filesystem should have stopped this, so treat it as
		// a configuration problem and refuse.
		return AccessDenied
	}
	if slices.Contains(a.WriteUIDs, p.UID) || p.inAny(a.WriteGIDs) {
		return AccessWrite
	}
	if slices.Contains(a.ReadUIDs, p.UID) || p.inAny(a.ReadGIDs) {
		return AccessRead
	}
	if a.AllowOthersRead {
		return AccessRead
	}
	// A system socket's mode lets the group in; anyone else who reaches
	// it (a misconfigured mode) is refused rather than silently downgraded.
	return AccessDenied
}

// inAny reports whether the peer's primary or any supplementary group is
// in gids.
func (p Peer) inAny(gids []uint32) bool {
	if slices.Contains(gids, p.GID) {
		return true
	}
	for _, g := range p.Groups {
		if slices.Contains(gids, g) {
			return true
		}
	}
	return false
}

// requestScope is the minimum access tier required for a known RequestType.
// Any RequestType absent from requestScopes is denied by default.
type requestScope uint8

const (
	scopeDenied requestScope = iota
	scopeRead
	scopeWrite
)

// requestScopes is the explicit default-deny permission table for every
// known local API operation. Adding a new RequestType requires adding an
// explicit entry here; unlisted operations are refused for all tiers.
var requestScopes = map[RequestType]requestScope{
	// Read-only snapshots and non-secret metadata.
	RequestInfo:        scopeRead,
	RequestNetworks:    scopeRead,
	RequestDetail:      scopeRead,
	RequestTraffic:     scopeRead,
	RequestEvents:      scopeRead,
	RequestExitList:    scopeRead,
	RequestSettingsGet: scopeRead,
	RequestCores:       scopeRead,
	RequestCoreUpdates: scopeRead,
	RequestComputers:   scopeRead,

	// Write tier: state mutations, secret reads, and privileged daemon operations.
	RequestConfigGet:      scopeWrite, // returns raw TOML carrying network_secret
	RequestConfigSave:     scopeWrite,
	RequestNetworkCreate:  scopeWrite,
	RequestNetworkDelete:  scopeWrite,
	RequestNetworkRename:  scopeWrite,
	RequestMiniCopy:       scopeWrite,
	RequestConnect:        scopeWrite,
	RequestDisconnect:     scopeWrite,
	RequestSleep:          scopeWrite,
	RequestWake:           scopeWrite,
	RequestApply:          scopeWrite,
	RequestRetry:          scopeWrite,
	RequestExitAutoRoute:  scopeWrite,
	RequestExitNodeTest:   scopeWrite,
	RequestNetworkCore:    scopeWrite,
	RequestIdentity:       scopeWrite, // returns node private keys
	RequestTSLogin:        scopeWrite, // carries auth key, returns sign-in URL
	RequestTSLogout:       scopeWrite,
	RequestExitSet:        scopeWrite,
	RequestSettingsSet:    scopeWrite,
	RequestSessionAttach:  scopeWrite, // ending a session can stop networks
	RequestSessionWatch:   scopeWrite,
	RequestCoreInstall:    scopeWrite,
	RequestCoreRemove:     scopeWrite,
	RequestCoreAdd:        scopeWrite, // helper refuses with CodeNeedsAdmin
	RequestHelperUpdate:   scopeWrite, // verified signed bundle only
	RequestReleases:       scopeWrite, // reaches network on daemon's behalf
	RequestShutdown:       scopeWrite, // helper requires admin peer
	RequestCertStatus:     scopeWrite, // carries paths & hook output
	RequestCertCAGenerate: scopeWrite,
	RequestCertCAImport:   scopeWrite,
	RequestCertCAExport:   scopeWrite, // may carry CA private key
	RequestCertJobSet:     scopeWrite, // helper checks administrator approval
	RequestCertJobRemove:  scopeWrite,
	RequestCertRenew:      scopeWrite, // helper restricts force on hooked jobs
	RequestDNSStatus:      scopeWrite, // query log stays with operator
	RequestDNSSet:         scopeWrite,
	RequestDNSQuery:       scopeWrite,
	RequestDNSBind:        scopeWrite,
	RequestDNSLabel:       scopeWrite,
}

// IsKnownRequest reports whether req is registered in the default-deny
// request permission table.
func IsKnownRequest(req RequestType) bool {
	_, ok := requestScopes[req]
	return ok
}

// allows reports whether tier permits req under the default-deny policy.
// Unknown or unregistered request types are always refused.
func (t Access) allows(req RequestType) bool {
	scope, ok := requestScopes[req]
	if !ok || scope == scopeDenied {
		return false
	}
	switch t {
	case AccessWrite:
		return scope == scopeRead || scope == scopeWrite
	case AccessRead:
		return scope == scopeRead
	default:
		return false
	}
}

// Allows is shared by transport and handlers so internal dispatch cannot bypass
// the socket's default-deny permission table.
func (t Access) Allows(req RequestType) bool { return t.allows(req) }

// ErrForbidden is returned when a request exceeds the connection's tier.
type ErrForbidden struct {
	Tier Access
	Type RequestType
}

func (e ErrForbidden) Error() string {
	return fmt.Sprintf("permission denied: %s access cannot run %q", e.Tier, e.Type)
}
