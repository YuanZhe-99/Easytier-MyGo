package supervisor

import "testing"

// TestWintunRepairRefused checks that even a forced repair only reports the refusal.
func TestWintunRepairRefused(t *testing.T) {
	for _, tc := range []struct {
		privileged, force bool
		reports           int
	}{{false, true, 0}, {true, false, 0}, {true, true, 1}} {
		reports := 0
		HealBrokenWintun(tc.privileged, tc.force, func(string, ...any) { reports++ })
		if reports != tc.reports {
			t.Fatalf("unexpected repair reports: %d", reports)
		}
	}
	HealBrokenWintun(true, true, nil)
}

// TestIsWintunSetupError keeps adapter failure diagnostics independent of repair.
func TestIsWintunSetupError(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"WinTun: Failed to setup adapter", true},
		{"tun device error err=rust tun error Failed to create adapter", true},
		{"create Fusion TUN: Error creating interface: The system cannot find the file specified.", true},
		{"wintun adapter failed with ntstatus 0xC00002F0", true},
		{"connection refused dialing peer", false}, {"", false},
	} {
		if IsWintunSetupError(tc.text) != tc.want {
			t.Errorf("unexpected classification for %q", tc.text)
		}
	}
}
