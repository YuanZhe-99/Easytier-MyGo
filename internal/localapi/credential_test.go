package localapi

import "testing"

// TestIncompleteWindowsCredentials rejects incomplete kernel evidence even for the configured operator.
func TestIncompleteWindowsCredentials(t *testing.T) {
	a := Authorizer{OwnerSID: "S-1-5-18", WriteSIDs: []string{"operator"}, AdminsWrite: true}
	for _, p := range []Peer{
		{Known: true, SID: "operator", ElevationChecked: true},
		{Known: true, SID: "operator", IntegrityLevel: IntegrityMedium},
		{Known: true, SID: "admin", Admin: true, IntegrityLevel: 0x3000},
		{Known: true, SID: "S-1-5-18"},
		{Known: true, ElevationChecked: true, IntegrityLevel: IntegrityMedium},
	} {
		if a.Access(p) != AccessDenied || p.IsAdmin() {
			t.Errorf("incomplete credentials accepted: %+v", p)
		}
	}
}
