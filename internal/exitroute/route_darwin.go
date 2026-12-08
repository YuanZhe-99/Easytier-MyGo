//go:build darwin

package exitroute

import (
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strings"
)

type darwinBackend struct{}

// DefaultBackend returns the host OS routing backend.
func DefaultBackend() Backend { return darwinBackend{} }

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

func (darwinBackend) AddSplitDefault(_ int, tunIfName string, _ netip.Addr) error {
	if tunIfName == "" {
		return fmt.Errorf("missing TUN interface name")
	}
	for _, netCIDR := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		_ = exec.Command("/sbin/route", "-n", "delete", "-net", netCIDR).Run()
		out, err := exec.Command("/sbin/route", "-n", "add", "-net", netCIDR, "-interface", tunIfName).CombinedOutput()
		if text, failed := darwinRouteError(out, err); failed {
			if err != nil {
				return fmt.Errorf("route add %s: %w: %s", netCIDR, err, text)
			}
			return fmt.Errorf("route add %s: %s", netCIDR, text)
		}
	}
	return nil
}

func (darwinBackend) DelSplitDefault(_ int, tunIfName string, _ netip.Addr) error {
	for _, netCIDR := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		if tunIfName != "" {
			out, err := exec.Command("/sbin/route", "-n", "delete", "-net", netCIDR, "-interface", tunIfName).CombinedOutput()
			if _, failed := darwinRouteError(out, err); !failed {
				continue
			}
		}
		_ = exec.Command("/sbin/route", "-n", "delete", "-net", netCIDR).Run()
	}
	return nil
}

func (darwinBackend) AddBypassHost(dst, gw netip.Addr, _ int, physIfName string) error {
	ip := dst.Unmap().String()
	_ = exec.Command("/sbin/route", "-n", "delete", "-host", ip).Run()
	var cmd *exec.Cmd
	if gw.IsValid() && gw.Is4() {
		cmd = exec.Command("/sbin/route", "-n", "add", "-host", ip, gw.String())
	} else if physIfName != "" {
		cmd = exec.Command("/sbin/route", "-n", "add", "-host", ip, "-interface", physIfName)
	} else {
		return fmt.Errorf("no physical gateway or interface for bypass %s", ip)
	}
	out, err := cmd.CombinedOutput()
	if text, failed := darwinRouteError(out, err); failed {
		if err != nil {
			return fmt.Errorf("route add host %s: %w: %s", ip, err, text)
		}
		return fmt.Errorf("route add host %s: %s", ip, text)
	}
	return nil
}

func (darwinBackend) DelBypassHost(dst, _ netip.Addr, _ int, _ string) error {
	_ = exec.Command("/sbin/route", "-n", "delete", "-host", dst.Unmap().String()).Run()
	return nil
}
