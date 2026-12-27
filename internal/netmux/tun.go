//go:build !android

package netmux

import (
	"errors"
	"net/netip"
)

// ErrTUNUnsupported is returned on platforms without a Desktop Fusion TUN backend.
var ErrTUNUnsupported = errors.New("Fusion TUN is not available on this system")

// tunSystem abstracts OS-specific interface bring-up and non-default route
// installation for EasyTier-MyGo's single Desktop Fusion TUN device.
type tunSystem interface {
	adapterName() string
	cleanup()
	up(name string, addresses Addresses) error
	addRoute(name string, pfx netip.Prefix) error
	delRoute(name string, pfx netip.Prefix) error
}
