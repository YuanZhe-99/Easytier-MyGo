//go:build darwin

package exitroute

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strings"
)

type darwinBackend struct {
	route func(args ...string) ([]byte, error)
}

// DefaultBackend returns the host OS routing backend.
func DefaultBackend() Backend {
	return darwinBackend{route: func(args ...string) ([]byte, error) { return exec.Command("/sbin/route", args...).CombinedOutput() }}
}

func (darwinBackend) FindTUN(tunIP netip.Addr) (int, string, bool) {
	return FindTUNByInterfaces(tunIP)
}

func (darwinBackend) ListIPv4Routes() ([]OSRoute, error) {
	out, err := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("netstat: %w: %s", err, strings.TrimSpace(string(out)))
	}
	ifIndexes := map[string]int{}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			ifIndexes[iface.Name] = iface.Index
		}
	}
	return parseDarwinNetstatIPv4(string(out), ifIndexes), nil
}

// ListIPv6Routes reads IPv6 subnet and host destinations for Fusion address selection.
func (darwinBackend) ListIPv6Routes() ([]OSRoute, error) {
	out, err := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet6").Output()
	if err != nil {
		return nil, err
	}
	return parseDarwinIPv6Routes(string(out)), nil
}

func (darwinBackend) HasNonTUNIPv6Default(tunIfIndex int) bool {
	tunIfName := ""
	if tunIfIndex > 0 {
		if iface, err := net.InterfaceByIndex(tunIfIndex); err == nil {
			tunIfName = iface.Name
		}
	}
	out, err := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet6").CombinedOutput()
	if err != nil {
		return false
	}
	return parseDarwinIPv6HasDefault(string(out), tunIfName)
}

// darwinRouteError checks both exit status and routing-socket error text
// because macOS /sbin/route can exit 0 on File exists / not in table /
// unreachable routing-socket failures.
func darwinRouteError(out []byte, err error) (string, bool) {
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, true
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "writing to routing socket:") ||
		strings.Contains(lower, "file exists") ||
		strings.Contains(lower, "not in table") ||
		strings.Contains(lower, "network is unreachable") {
		return text, true
	}
	return text, false
}

func (d darwinBackend) AddSplitDefault(_ int, tunIfName string, _ netip.Addr) error {
	if tunIfName == "" {
		return fmt.Errorf("missing TUN interface name")
	}
	for _, netCIDR := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		out, err := d.route("-n", "add", "-net", netCIDR, "-interface", tunIfName)
		if text, failed := darwinRouteError(out, err); failed {
			if err != nil {
				return fmt.Errorf("route add %s: %w: %s", netCIDR, err, text)
			}
			return fmt.Errorf("route add %s: %s", netCIDR, text)
		}
	}
	return nil
}

// remove treats an absent route as success but retains the journal on any other failure.
func (d darwinBackend) remove(args ...string) error {
	out, err := d.route(append([]string{"-n", "delete"}, args...)...)
	text, failed := darwinRouteError(out, err)
	if !failed || strings.Contains(strings.ToLower(text), "not in table") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("route delete %s: %w: %s", args[1], err, text)
	}
	return fmt.Errorf("route delete %s: %s", args[1], text)
}

// DelSplitDefault removes both recorded halves without an unqualified fallback.
func (d darwinBackend) DelSplitDefault(_ int, tunIfName string, _ netip.Addr) error {
	if tunIfName == "" {
		return fmt.Errorf("missing TUN interface name")
	}
	var err error
	for _, netCIDR := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		err = errors.Join(err, d.remove("-net", netCIDR, "-interface", tunIfName))
	}
	return err
}

func (d darwinBackend) AddBypassHost(dst, gw netip.Addr, _ int, physIfName string) error {
	ip := dst.Unmap().String()
	var out []byte
	var err error
	if gw.IsValid() && gw.Is4() {
		out, err = d.route("-n", "add", "-host", ip, gw.String())
	} else if physIfName != "" {
		out, err = d.route("-n", "add", "-host", ip, "-interface", physIfName)
	} else {
		return fmt.Errorf("no physical gateway or interface for bypass %s", ip)
	}
	if text, failed := darwinRouteError(out, err); failed {
		if err != nil {
			return fmt.Errorf("route add host %s: %w: %s", ip, err, text)
		}
		return fmt.Errorf("route add host %s: %s", ip, text)
	}
	return nil
}

// DelBypassHost selects the same next hop that AddBypassHost installed.
func (d darwinBackend) DelBypassHost(dst, gw netip.Addr, _ int, physIfName string) error {
	ip := dst.Unmap().String()
	if gw.Is4() {
		return d.remove("-host", ip, gw.String())
	}
	if physIfName != "" {
		return d.remove("-host", ip, "-interface", physIfName)
	}
	return fmt.Errorf("no physical gateway or interface for bypass %s", ip)
}
