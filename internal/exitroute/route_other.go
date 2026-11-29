//go:build !linux && !darwin && !windows

package exitroute

// DefaultBackend returns nil on platforms without OS route management.
func DefaultBackend() Backend { return nil }
