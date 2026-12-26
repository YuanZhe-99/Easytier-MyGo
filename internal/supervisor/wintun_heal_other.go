//go:build !windows

package supervisor

// HealBrokenWintun is a no-op outside Windows.
func HealBrokenWintun(privileged, forceDriverStore bool, logf func(string, ...any)) {}
