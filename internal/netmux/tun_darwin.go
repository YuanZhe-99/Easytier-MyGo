//go:build darwin

package netmux

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
)

type darwinTUNSystem struct {
	run func(name string, args ...string) ([]byte, error)
}

func newTUNSystem() tunSystem { return &darwinTUNSystem{run: execCombined} }

func execCombined(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// adapterName asks wireguard-go's CreateTUN to allocate the next free utun.
func (*darwinTUNSystem) adapterName() string { return "utun" }

// cleanup is a no-op on macOS: closing a utun destroys its interface routes
// automatically, and Fusion never touches en0's global default route.
func (*darwinTUNSystem) cleanup() {}

// up sets a point-to-point peer only when the protocol stack needs a second host.
func (d *darwinTUNSystem) up(name string, a Addresses) error {
	peer := a.IPv4.Addr()
	if a.IPv4.Bits() != 32 {
		peer = peer.Next()
	}
	out, err := d.run("/sbin/ifconfig", name, "inet", a.IPv4.Addr().String(), peer.String(), "mtu", "1280", "up")
	if err != nil {
		return fmt.Errorf("ifconfig %s inet: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	// IPv6 is best-effort on systems with IPv6 disabled.
	_, err = d.run("/sbin/ifconfig", name, "inet6", a.IPv6.Addr().String(), "prefixlen", fmt.Sprint(a.IPv6.Bits()), "up")
	if err != nil && a.IPv6.Bits() != 128 {
		return err
	}
	return nil
}

// darwinRouteError checks both exit status and routing-socket error text
// because macOS /sbin/route can exit 0 on File exists / not in table errors.
func darwinRouteError(out []byte, err error) (string, bool) {
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, true
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "writing to routing socket:") ||
		strings.Contains(lower, "file exists") ||
		strings.Contains(lower, "not in table") {
		return text, true
	}
	return text, false
}

func (d *darwinTUNSystem) addRoute(name string, pfx netip.Prefix) error {
	pfx = pfx.Masked()
	out, err := d.run("/sbin/route", darwinRouteArgs("add", name, pfx)...)
	text, failed := darwinRouteError(out, err)
	if !failed || strings.Contains(strings.ToLower(text), "file exists") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("route add %s: %w: %s", pfx, err, text)
	}
	return fmt.Errorf("route add %s: %s", pfx, text)
}

func (d *darwinTUNSystem) delRoute(name string, pfx netip.Prefix) error {
	pfx = pfx.Masked()
	out, err := d.run("/sbin/route", darwinRouteArgs("delete", name, pfx)...)
	text, failed := darwinRouteError(out, err)
	if !failed || strings.Contains(strings.ToLower(text), "not in table") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("route delete %s: %w: %s", pfx, err, text)
	}
	return fmt.Errorf("route delete %s: %s", pfx, text)
}
