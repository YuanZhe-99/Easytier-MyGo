package dnsmanager

import (
	"fmt"
	"slices"
	"testing"
)

func TestNRPTRuleSets(t *testing.T) {
	cases := []struct {
		name  string
		zones []string
		all   bool
		want  [][]string
	}{
		{
			name:  "isolates mygo.internal, legacy zone, and reverse zones",
			zones: []string{"mygo.internal", "et.net", "128.156.168.192.in-addr.arpa", "129.156.168.192.in-addr.arpa"},
			want: [][]string{
				{".mygo.internal"},
				{".et.net"},
				{".128.156.168.192.in-addr.arpa", ".129.156.168.192.in-addr.arpa"},
			},
		},
		{
			name:  "isolates forwarding suffixes and catch-all dot",
			zones: []string{"mygo.internal", "corp.example", "0.e.1.ip6.arpa"},
			all:   true,
			want: [][]string{
				{".mygo.internal"},
				{".corp.example"},
				{"."},
				{".0.e.1.ip6.arpa"},
			},
		},
		{
			name:  "ignores empty zones",
			zones: []string{"", "mygo.internal"},
			want:  [][]string{{".mygo.internal"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nrptRuleSets(tc.zones, tc.all)
			if len(got) != len(tc.want) {
				t.Fatalf("nrptRuleSets(%v, %v) = %v, want %v", tc.zones, tc.all, got, tc.want)
			}
			for i := range tc.want {
				if !slices.Equal(got[i], tc.want[i]) {
					t.Errorf("rule %d = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestNRPTRuleSetsReverseChunking(t *testing.T) {
	zones := []string{"mygo.internal", "et.net"}
	for i := range nrptMax + 1 {
		zones = append(zones, fmt.Sprintf("%d.156.168.192.in-addr.arpa", i))
	}
	got := nrptRuleSets(zones, false)
	if len(got) != 4 {
		t.Fatalf("got %d rules, want 4 (mygo.internal, et.net, 50 rev, 1 rev)", len(got))
	}
	if !slices.Equal(got[0], []string{".mygo.internal"}) || !slices.Equal(got[1], []string{".et.net"}) {
		t.Fatalf("forward rules = %v, %v", got[0], got[1])
	}
	if len(got[2]) != nrptMax || len(got[3]) != 1 {
		t.Fatalf("reverse chunk sizes = %d, %d; want %d, 1", len(got[2]), len(got[3]), nrptMax)
	}
}

func TestIsOwnedNRPTKey(t *testing.T) {
	current := fmt.Sprintf("%s%08x}", nrptPrefix, 0)
	if len(current) != 38 {
		t.Fatalf("current key %q has length %d, want 38-char GUID", current, len(current))
	}
	if !(current < "{05f735e6-e716-4d48-9d03-86ce5ef9740d}") {
		t.Fatalf("current key %q should sort ahead of EasyTier random GUID", current)
	}
	cases := []struct {
		id   string
		want bool
	}{
		{current, true},
		{"{00000000-5B7F-4E2A-9C1D-E7A500000001}", true},
		{"{6d3c8e1a-5b7f-4e2a-9c1d-e7a500000000}", true},
		{"{6D3C8E1A-5B7F-4E2A-9C1D-E7A500000002}", true},
		{"{05f735e6-e716-4d48-9d03-86ce5ef9740d}", false},
		{"{5abe529b-675b-4486-8459-25a634dacc23}", false},
	}
	for _, tc := range cases {
		if got := isOwnedNRPTKey(tc.id); got != tc.want {
			t.Errorf("isOwnedNRPTKey(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}
