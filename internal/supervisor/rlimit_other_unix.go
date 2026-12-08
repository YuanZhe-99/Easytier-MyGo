//go:build unix && !darwin

package supervisor

// platformMaxFileLimit returns 0 on non-Darwin Unix platforms where Rlimit.Max
// is already bounded by the kernel.
func platformMaxFileLimit() uint64 { return 0 }
