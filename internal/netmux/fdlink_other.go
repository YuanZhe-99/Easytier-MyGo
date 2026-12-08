//go:build !linux

package netmux

// Attach is a no-op stub on non-Linux hosts so *Mux satisfies supervisor.TunHost
// cross-platform; Android/Linux uses fdlink_linux.go.
func (m *Mux) Attach(string, int) {}
