//go:build linux

package localapi

import (
	"slices"
	"testing"
)

// TestParseProcStatusGroupsVerifiesUIDAndGID checks that PID reuse by another
// user or a setuid process cannot spoof supplementary group membership.
func TestParseProcStatusGroupsVerifiesUIDAndGID(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		wantUID uint32
		wantGID uint32
		want    []uint32
	}{
		{
			name:    "matching real and effective UID/GID",
			status:  "Name:\tctl\nUid:\t1000\t1000\t1000\t1000\nGid:\t1000\t1000\t1000\t1000\nGroups:\t27 990 1000\n",
			wantUID: 1000,
			wantGID: 1000,
			want:    []uint32{27, 990, 1000},
		},
		{
			name:    "PID reused by another UID in helper group",
			status:  "Name:\tother\nUid:\t1001\t1001\t1001\t1001\nGid:\t1001\t1001\t1001\t1001\nGroups:\t990 1001\n",
			wantUID: 1000,
			wantGID: 1000,
			want:    nil,
		},
		{
			name:    "setuid binary mismatching effective UID",
			status:  "Name:\tsudo\nUid:\t1000\t0\t0\t0\nGid:\t1000\t1000\t1000\t1000\nGroups:\t0 990\n",
			wantUID: 1000,
			wantGID: 1000,
			want:    nil,
		},
		{
			name:    "missing Uid/Gid lines fails closed",
			status:  "Name:\tweird\nGroups:\t990\n",
			wantUID: 1000,
			wantGID: 1000,
			want:    nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseProcStatusGroups(tc.status, tc.wantUID, tc.wantGID)
			if !slices.Equal(got, tc.want) {
				t.Errorf("parseProcStatusGroups = %v, want %v", got, tc.want)
			}
		})
	}
}
