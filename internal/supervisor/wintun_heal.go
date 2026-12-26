package supervisor

import "strings"

// HealBrokenWintun keeps the startup hook diagnostic-only. Neither a hardware
// ID nor a setup failure establishes ownership of an adapter or shared driver.
func HealBrokenWintun(privileged, forceDriverStore bool, logf func(string, ...any)) {
	if privileged && forceDriverStore && logf != nil {
		logf("Wintun setup failed. Automatic removal is disabled because adapter ownership is unknown.")
	}
}

// IsWintunSetupError recognizes adapter setup failures in engine diagnostics.
func IsWintunSetupError(text string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "wintun: failed to setup adapter") {
		return true
	}
	if strings.Contains(lower, "0xc00002f0") && (strings.Contains(lower, "wintun") || strings.Contains(lower, "adapter") || strings.Contains(lower, "tun")) {
		return true
	}
	if strings.Contains(lower, "failed to create adapter") &&
		(strings.Contains(lower, "wintun") || strings.Contains(lower, "tun device error") || strings.Contains(lower, "create fusion tun")) {
		return true
	}
	return (strings.Contains(lower, "error creating interface") || strings.Contains(lower, "create fusion tun")) &&
		(strings.Contains(lower, "cannot find the file specified") || strings.Contains(lower, "0x00000002") || strings.Contains(lower, "0x1f") || strings.Contains(lower, "wintun"))
}
