package balancer

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

// adapterName asks wireguard-go's CreateTUN to allocate the next free utun
// interface on macOS.
const adapterName = "utun"

// darwinSystem manages the balancer's utun interface, global host routes,
// and interface-scoped host routes on macOS.
type darwinSystem struct {
	run func(name string, args ...string) ([]byte, error)
}

func newSystem() system { return &darwinSystem{run: execCombined} }

func execCombined(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// cleanup has nothing to do at startup on macOS: closing a utun destroys its
// routes automatically, and Close removes scoped and global host routes.
func (*darwinSystem) cleanup() {}

// up assigns the balancer's link-local address and MTU to the utun device.
func (d *darwinSystem) up(name string) error {
	out, err := d.run("/sbin/ifconfig", name, "inet", adapterAddr, adapterAddr, "mtu", "1280", "up")
	if err != nil {
		return fmt.Errorf("ifconfig %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// routeError inspects /sbin/route output and exit status. On macOS, /sbin/route
// can exit 0 even when the routing socket rejects an operation (such as
// "route: writing to routing socket: File exists"), so error text must be
// checked alongside err.
// Inputs: out is combined stdout/stderr from /sbin/route; err is exec error.
// Returns: trimmed output text and whether the routing socket call failed.
func routeError(out []byte, err error) (text string, failed bool) {
	text = strings.TrimSpace(string(out))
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

func formatRouteErr(cmd string, text string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w: %s", cmd, err, text)
	}
	return fmt.Errorf("%s: %s", cmd, text)
}

// route adds or removes a global host route pointing dst at the balancer
// utun. Because macOS /sbin/route may exit 0 on routing-socket failures, it
// checks both exit status and output text; on File exists, it confirms that the
// existing route already points to name rather than silently leaving an
// unrelated route in place.
func (d *darwinSystem) route(add bool, name string, dst netip.Addr) error {
	ipStr := dst.String()
	if add {
		out, err := d.run("/sbin/route", "-n", "add", "-host", ipStr, "-interface", name)
		text, failed := routeError(out, err)
		if !failed {
			return nil
		}
		if strings.Contains(strings.ToLower(text), "file exists") {
			if getOut, gerr := d.run("/sbin/route", "-n", "get", ipStr); gerr == nil && routeHasInterface(string(getOut), name) {
				return nil
			}
		}
		return formatRouteErr(fmt.Sprintf("route add -host %s -interface %s", ipStr, name), text, err)
	}
	out, err := d.run("/sbin/route", "-n", "delete", "-host", ipStr, "-interface", name)
	text, failed := routeError(out, err)
	if !failed || strings.Contains(strings.ToLower(text), "not in table") {
		return nil
	}
	return formatRouteErr(fmt.Sprintf("route delete -host %s -interface %s", ipStr, name), text, err)
}

// scoped adds or removes an interface-scoped (-ifscope) host route to dst
// on ifName so sockets bound with IP_BOUND_IF reach dst over that network's
// utun even while the global route points to the balancer utun. Both exit
// status and routing-socket output are checked because macOS /sbin/route may
// exit 0 on routing-socket errors.
func (d *darwinSystem) scoped(add bool, dst netip.Addr, ifName string) error {
	if ifName == "" {
		return nil
	}
	ipStr := dst.String()
	if add {
		out, err := d.run("/sbin/route", "-n", "add", "-host", ipStr, "-interface", ifName, "-ifscope", ifName)
		text, failed := routeError(out, err)
		if !failed || strings.Contains(strings.ToLower(text), "file exists") {
			return nil
		}
		return formatRouteErr(fmt.Sprintf("route add -host %s -interface %s -ifscope %s", ipStr, ifName, ifName), text, err)
	}
	out, err := d.run("/sbin/route", "-n", "delete", "-host", ipStr, "-interface", ifName, "-ifscope", ifName)
	text, failed := routeError(out, err)
	if !failed || strings.Contains(strings.ToLower(text), "not in table") {
		return nil
	}
	return formatRouteErr(fmt.Sprintf("route delete -host %s -interface %s -ifscope %s", ipStr, ifName, ifName), text, err)
}

func routeHasInterface(out, name string) bool {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "interface:" && fields[1] == name {
			return true
		}
	}
	return false
}

// bindInterface keeps a connection on one interface (IP_BOUND_IF).
func bindInterface(fd uintptr, ifIndex int, _ string) error {
	if ifIndex == 0 {
		return nil
	}
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, ifIndex)
}
