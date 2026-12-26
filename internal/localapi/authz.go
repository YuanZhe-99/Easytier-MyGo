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

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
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
const IntegrityMedium = localipc.IntegrityMedium

// Peer carries kernel evidence for one socket connection.
type Peer = localipc.Peer

// peerContextKey keeps verified peer evidence separate from request fields.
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

// Authorizer maps kernel credentials to the two existing application tiers.
type Authorizer localipc.Permissions

// Access permits operators and configured writers to use the write tier.
func (a Authorizer) Access(p Peer) Access {
	switch localipc.Permissions(a).Grant(p) {
	case localipc.Owner, localipc.Write:
		return AccessWrite
	case localipc.Read:
		return AccessRead
	default:
		return AccessDenied
	}
}

const (
	scopeRead  = localipc.Read
	scopeWrite = localipc.Write
)

// requestScopes is the explicit default-deny permission table for every
// known local API operation. Adding a new RequestType requires adding an
// explicit entry here; unlisted operations are refused for all tiers.
var requestScopes = localipc.ScopeTable[RequestType]{
	// Read-only snapshots and non-secret metadata.
	RequestInfo:         scopeRead,
	RequestNetworks:     scopeRead,
	RequestDetail:       scopeRead,
	RequestTraffic:      scopeRead,
	RequestEvents:       scopeRead,
	RequestExitList:     scopeRead,
	RequestSettingsGet:  scopeRead,
	RequestCores:        scopeRead,
	RequestCoreUpdates:  scopeRead,
	RequestComputers:    scopeRead,
	RequestAppAssistant: scopeRead,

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
	RequestNetworkChanged: scopeWrite,
	RequestVPNAccess:      scopeWrite,
	RequestNodeIDChanged:  scopeWrite,
	RequestRestore:        scopeWrite,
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
	RequestCoreLogs:       scopeWrite, // redacted core.log tails stay with operator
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
	switch t {
	case AccessWrite:
		return requestScopes.Allows(req, scopeWrite)
	case AccessRead:
		return requestScopes.Allows(req, scopeRead)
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

// Error describes the rejected request without its payload.
func (e ErrForbidden) Error() string {
	return fmt.Sprintf("permission denied: %s access cannot run %q", e.Tier, e.Type)
}
