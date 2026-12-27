//go:build !android && with_gvisor

package netmux

import sing "github.com/sagernet/sing-tun"

// closeFailedStack releases partially bound TCP listeners before Mixed has its UDP stack.
func closeFailedStack(s sing.Stack) {
	if m, ok := s.(*sing.Mixed); ok {
		_ = m.System.Close()
		return
	}
	_ = s.Close()
}
