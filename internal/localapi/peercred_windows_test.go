package localapi

import (
	"testing"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"golang.org/x/sys/windows"
)

// TestProcessIdentityMatchesCurrentAdmin verifies that processIdentity reports
// the same elevated Administrators membership as CheckTokenMembership on the
// current thread token (regression: calling tok.IsMember on a primary token
// from OpenProcessToken always failed with ERROR_NO_IMPERSONATION_TOKEN).
func TestProcessIdentityMatchesCurrentAdmin(t *testing.T) {
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid: %v", err)
	}
	// Passing Token(0) to CheckTokenMembership impersonates the current thread
	// token, so it is the ground truth for whether the current process holds
	// active Administrators membership.
	wantMember, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatalf("Token(0).IsMember(Administrators): %v", err)
	}
	wantElevated := windows.GetCurrentProcessToken().IsElevated()
	wantAdmin := wantMember && wantElevated

	p, err := localipc.ProcessIdentity(windows.GetCurrentProcessId())
	if err != nil {
		t.Fatalf("processIdentity(self): %v", err)
	}
	if !p.Known || p.SID == "" {
		t.Fatalf("processIdentity(self) returned incomplete peer: %+v", p)
	}
	if p.Elevated != wantElevated {
		t.Fatalf("processIdentity(self).Elevated = %v, want %v (peer=%+v)", p.Elevated, wantElevated, p)
	}
	if p.Admin != wantAdmin || p.IsAdmin() != wantAdmin {
		t.Fatalf("processIdentity(self) Admin=%v IsAdmin=%v, want %v (member=%v elevated=%v peer=%+v)",
			p.Admin, p.IsAdmin(), wantAdmin, wantMember, wantElevated, p)
	}
}
