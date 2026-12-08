package main

import "testing"

func TestNewerTag(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"v2.7.0", "v2.6.4", true},
		{"v2.6.4", "v2.6.4", false},
		{"v2.6.10", "v2.6.9", true},
		{"v2.6.4", "v2.7.0", false},
		{"v3.0.0-rc1", "v2.9.9", true},
		{"v1.0.0", "v1.0.0-beta.4", true},
		{"v1.0.0-beta.4", "v1.0.0", false},
		{"v1.0.0-beta.5", "v1.0.0-beta.4", true},
		{"v1.0.0-beta.10", "v1.0.0-beta.4", true},
		{"v1.0.0-rc.1", "v1.0.0-beta.4", true},
		{"v1.0.0-beta.4", "v0.11.1", true},
		{"v1.0.1-beta.1", "v1.0.0", true},
		{"v1.0.0-beta.4+meta", "v1.0.0-beta.4", false},
	}
	for _, tc := range tests {
		if got := newerTag(tc.a, tc.b); got != tc.want {
			t.Errorf("newerTag(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestMyGoUpdateTarget(t *testing.T) {
	tests := []struct {
		cur, latest, want string
	}{
		{"v1.0.0-beta.4", "v1.0.0-beta.7", "v1.0.0-beta.7"},
		{"v1.0.0-beta.7", "v1.0.0-beta.7", "v1.0.0-beta.7"},
		{"v1.0.0-beta.7", "v0.11.1", "v1.0.0-beta.7"},
		{"v1.0.0-beta.7", "v1.0.0", "v1.0.0"},
		{"", "", "latest"},
	}
	for _, tc := range tests {
		if got := mygoUpdateTarget(tc.cur, tc.latest); got != tc.want {
			t.Errorf("mygoUpdateTarget(%q, %q) = %q, want %q", tc.cur, tc.latest, got, tc.want)
		}
	}
}
