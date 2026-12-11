//go:build !unix && !windows

package daemon

// Non-Unix, non-Windows targets currently do not lock state directories.
func lockState(string) (func(), error) { return func() {}, nil }
