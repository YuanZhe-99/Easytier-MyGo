//go:build !android && !with_gvisor

package netmux

import sing "github.com/sagernet/sing-tun"

// closeFailedStack releases any listener created before System failed to start.
func closeFailedStack(s sing.Stack) { _ = s.Close() }
