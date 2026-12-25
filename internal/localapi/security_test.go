package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDefaultDenyRequestPermissions verifies that unknown or unmapped request
// types are denied by default for every tier, and every known request type has
// an explicit permission entry.
func TestDefaultDenyRequestPermissions(t *testing.T) {
	allKnown := []RequestType{
		RequestInfo, RequestNetworks, RequestDetail, RequestTraffic, RequestEvents,
		RequestConfigGet, RequestConfigSave, RequestNetworkCreate, RequestNetworkDelete,
		RequestNetworkRename, RequestMiniCopy, RequestConnect, RequestDisconnect,
		RequestSleep, RequestWake, RequestApply, RequestRetry, RequestExitAutoRoute,
		RequestNetworkChanged, RequestVPNAccess, RequestRestore,
		RequestExitNodeTest, RequestNetworkCore, RequestIdentity, RequestTSLogin,
		RequestTSLogout, RequestExitList, RequestExitSet, RequestSettingsGet,
		RequestSettingsSet, RequestSessionAttach, RequestSessionWatch, RequestCores,
		RequestReleases, RequestCoreInstall, RequestCoreRemove, RequestCoreUpdates,
		RequestCoreAdd, RequestShutdown, RequestHelperUpdate,
		RequestCertStatus, RequestCertCAGenerate, RequestCertCAImport, RequestCertCAExport,
		RequestCertJobSet, RequestCertJobRemove, RequestCertRenew,
		RequestDNSStatus, RequestDNSSet, RequestDNSQuery, RequestDNSBind, RequestDNSLabel,
		RequestComputers, RequestAppAssistant,
	}
	for _, rt := range allKnown {
		if !IsKnownRequest(rt) {
			t.Errorf("known request %q missing from requestScopes table", rt)
		}
		if !AccessWrite.Allows(rt) {
			t.Errorf("AccessWrite must allow known request %q", rt)
		}
	}
	for _, unknown := range []RequestType{"", "evil.exec", "helper.shell", "debug.dump"} {
		if IsKnownRequest(unknown) {
			t.Errorf("unknown request %q unexpectedly marked known", unknown)
		}
		for _, tier := range []Access{AccessDenied, AccessRead, AccessWrite, Access("other")} {
			if tier.Allows(unknown) {
				t.Errorf("tier %q allowed unknown request %q (violates default-deny)", tier, unknown)
			}
		}
	}
	// Sensitive/mutating operations must never be permitted for AccessRead.
	for _, writeOnly := range []RequestType{
		RequestConfigGet, RequestConfigSave, RequestNetworkCreate, RequestNetworkDelete,
		RequestConnect, RequestApply, RequestIdentity, RequestTSLogin, RequestSettingsSet,
		RequestCoreInstall, RequestCoreAdd, RequestHelperUpdate, RequestShutdown,
		RequestCertStatus, RequestCertCAExport, RequestCertJobSet, RequestCertRenew,
		RequestDNSStatus, RequestDNSSet,
	} {
		if AccessRead.Allows(writeOnly) {
			t.Errorf("AccessRead unexpectedly allowed %q", writeOnly)
		}
	}
}

// TestAuthorizerBlocksSandboxedAndUnelevatedWindowsPeers verifies that Windows
// restricted tokens, AppContainer processes, below-Medium integrity tokens, and
// unelevated Administrators are denied even when sharing the operator's SID.
func TestAuthorizerBlocksSandboxedAndUnelevatedWindowsPeers(t *testing.T) {
	opSID := "S-1-5-21-1-1000"
	otherAdminSID := "S-1-5-21-1-1001"
	authz := Authorizer{OwnerSID: "S-1-5-18", WriteSIDs: []string{opSID}, AdminsWrite: true}

	cases := []struct {
		name      string
		peer      Peer
		want      Access
		wantAdmin bool
	}{
		{
			name:      "normal medium-IL operator",
			peer:      Peer{SID: opSID, IntegrityLevel: IntegrityMedium, ElevationChecked: true, Known: true},
			want:      AccessWrite,
			wantAdmin: false,
		},
		{
			name:      "low-IL sandboxed same-user process denied",
			peer:      Peer{SID: opSID, IntegrityLevel: 0x1000, ElevationChecked: true, Known: true},
			want:      AccessDenied,
			wantAdmin: false,
		},
		{
			name:      "untrusted-IL same-user process denied",
			peer:      Peer{SID: opSID, IntegrityLevel: 0x0000, Restricted: true, ElevationChecked: true, Known: true},
			want:      AccessDenied,
			wantAdmin: false,
		},
		{
			name:      "restricted/AppContainer same-user process denied",
			peer:      Peer{SID: opSID, IntegrityLevel: IntegrityMedium, Restricted: true, ElevationChecked: true, Known: true},
			want:      AccessDenied,
			wantAdmin: false,
		},
		{
			name:      "unelevated admin (split UAC token) without WriteSIDs denied",
			peer:      Peer{SID: otherAdminSID, Admin: true, Elevated: false, ElevationChecked: true, IntegrityLevel: IntegrityMedium, Known: true},
			want:      AccessDenied,
			wantAdmin: false,
		},
		{
			name:      "elevated admin allowed and IsAdmin true",
			peer:      Peer{SID: otherAdminSID, Admin: true, Elevated: true, ElevationChecked: true, IntegrityLevel: 0x3000, Known: true},
			want:      AccessWrite,
			wantAdmin: true,
		},
		{
			name:      "SYSTEM allowed and IsAdmin true",
			peer:      Peer{SID: "S-1-5-18", Elevated: true, ElevationChecked: true, IntegrityLevel: 0x4000, Known: true},
			want:      AccessWrite,
			wantAdmin: true,
		},
		{
			name:      "restricted token claiming admin is never IsAdmin",
			peer:      Peer{SID: otherAdminSID, Admin: true, Elevated: true, Restricted: true, ElevationChecked: true, Known: true},
			want:      AccessDenied,
			wantAdmin: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := authz.Access(tc.peer); got != tc.want {
				t.Errorf("Access = %v, want %v", got, tc.want)
			}
			if got := tc.peer.IsAdmin(); got != tc.wantAdmin {
				t.Errorf("IsAdmin = %v, want %v", got, tc.wantAdmin)
			}
		})
	}
}

type stubHandler struct {
	called atomic.Int32
	fn     func(ctx context.Context, req Request, access Access) Response
}

func (h *stubHandler) Handle(ctx context.Context, req Request, access Access) Response {
	h.called.Add(1)
	if h.fn != nil {
		return h.fn(ctx, req, access)
	}
	return Response{OK: true}
}

func (h *stubHandler) Stream(context.Context, Request, Access, func(Response) error) {}

// shortSocketDir returns a temporary directory whose path stays well below
// macOS's 103-byte sun_path limit (t.TempDir() under /var/folders combined with
// long test names exceeds 103 bytes on Darwin).
func shortSocketDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "etm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestServeWithEnforcesDefaultDenyAndPeerContext tests real AF_UNIX IPC
// enforcement across Windows, Linux, and macOS: unauthorized peers get zero
// response, unknown requests never reach the handler, read-only peers cannot
// call write endpoints, and PeerFromContext carries the kernel-verified peer.
func TestServeWithEnforcesDefaultDenyAndPeerContext(t *testing.T) {
	dir := shortSocketDir(t)
	sock := filepath.Join(dir, "ctl.sock")

	selfAuthz := Authorizer{OwnerUID: uint32(os.Getuid()), OwnerSID: CurrentSID(), Private: true}
	ln, err := ListenWith(ListenOptions{Path: sock, Mode: 0o600, Authorizer: selfAuthz})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var gotPeer Peer
	var hasPeer bool
	h := &stubHandler{fn: func(ctx context.Context, req Request, access Access) Response {
		gotPeer, hasPeer = PeerFromContext(ctx)
		return Response{OK: true, Info: &Info{Access: access}}
	}}
	done := make(chan error, 1)
	go func() { done <- ServeWith(ctx, ln, h, selfAuthz) }()
	t.Cleanup(func() { cancel(); <-done })

	c := NewClient(sock)
	// Valid request succeeds and populates kernel Peer on ctx.
	if _, err := c.Do(ctx, Request{Type: RequestInfo}); err != nil {
		t.Fatalf("RequestInfo: %v", err)
	}
	if !hasPeer || !gotPeer.Known {
		t.Fatalf("PeerFromContext missing or unknown: (%+v, %v)", gotPeer, hasPeer)
	}
	// Unknown request must be rejected BEFORE reaching Handler.Handle.
	before := h.called.Load()
	_, err = c.Do(ctx, Request{Type: RequestType("malicious.exec")})
	if err == nil || !strings.Contains(err.Error(), "unknown request") {
		t.Fatalf("unknown request: err = %v, want unknown request error", err)
	}
	if h.called.Load() != before {
		t.Fatal("unknown request reached Handler.Handle (default-deny bypassed)")
	}
	// Oversized request (>1 MiB) must be refused without reaching Handler.
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	big := strings.Repeat("A", maxRequestSize+1024) + "\n"
	_, _ = conn.Write([]byte(big))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 512)
	n, _ := conn.Read(buf)
	var resp Response
	if err := json.Unmarshal(buf[:n], &resp); err != nil || resp.OK || !strings.Contains(resp.Error, "limit") {
		t.Fatalf("oversized request reply = %q (%v)", string(buf[:n]), err)
	}
	if h.called.Load() != before {
		t.Fatal("oversized request reached Handler.Handle")
	}
}

// TestServeWithDeniedPeerReceivesNoReply verifies an unauthorized client gets
// its connection closed silently without leaking daemon banners or errors.
func TestServeWithDeniedPeerReceivesNoReply(t *testing.T) {
	dir := shortSocketDir(t)
	sock := filepath.Join(dir, "denied.sock")
	// Authorizer that matches nobody (different UID and SID).
	denyAll := Authorizer{OwnerUID: ^uint32(0) - 1, OwnerSID: "S-1-5-21-0-999999", Private: true}
	ln, err := ListenWith(ListenOptions{Path: sock, Mode: 0o600, Authorizer: denyAll})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &stubHandler{}
	done := make(chan error, 1)
	go func() { done <- ServeWith(ctx, ln, h, denyAll) }()
	t.Cleanup(func() { cancel(); <-done })

	c := NewClient(sock)
	if _, err := c.Do(ctx, Request{Type: RequestInfo}); err == nil {
		t.Fatal("unauthorized peer received a valid response")
	}
	if h.called.Load() != 0 {
		t.Fatal("unauthorized peer reached Handler.Handle")
	}
}

// TestListenRefusesRegularFileAndSymlink verifies ListenWith never unlinks an
// attacker-planted regular file or symlink at the socket path.
func TestListenRefusesRegularFileAndSymlink(t *testing.T) {
	dir := shortSocketDir(t)
	reg := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(reg, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(reg); err == nil || !strings.Contains(err.Error(), "non-socket") {
		t.Fatalf("Listen on regular file = %v, want non-socket error", err)
	}
	if got, err := os.ReadFile(reg); err != nil || string(got) != "precious" {
		t.Fatalf("regular file was damaged: %q %v", got, err)
	}
	if runtime.GOOS != "windows" {
		linkDir := filepath.Join(dir, "ld")
		target := shortSocketDir(t)
		if err := os.Symlink(target, linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := Listen(filepath.Join(linkDir, "ctl.sock")); err == nil || !errors.Is(err, os.ErrInvalid) && !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("Listen into symlink dir = %v, want symlink error", err)
		}
	}
}
