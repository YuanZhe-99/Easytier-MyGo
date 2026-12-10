//go:build (!windows && !linux && !darwin) || android

package dnsmanager

import (
	"net"
	"time"
)

// BindDirectDial returns a standard net.Dialer on platforms where the process
// already bypasses VPN routing (e.g. Android VpnService excluded app) or has
// no interface-binding socket option.
func BindDirectDial(_ int, _ string) DialFunc {
	d := &net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext
}
