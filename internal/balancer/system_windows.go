package balancer

import (
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

// adapterName is the balancer's Wintun adapter.
const adapterName = "MyGo Balance"

type windowsSystem struct{}

func newSystem() system { return windowsSystem{} }

func netsh(args ...string) error {
	cmd := exec.Command("netsh", args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("netsh %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

func index(name string) (string, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(ifc.Index), nil
}

// cleanup has nothing to do: the adapter and its routes end with the
// process.
func (windowsSystem) cleanup() {}

// up gives the adapter a link-local address and the lowest interface
// metric, so its host routes win over the networks' own host routes.
func (windowsSystem) up(name string) error {
	idx, err := index(name)
	if err != nil {
		return err
	}
	if err := netsh("interface", "ipv4", "set", "address", "name="+idx, "source=static", "address="+adapterAddr, "mask=255.255.255.255"); err != nil {
		return err
	}
	return netsh("interface", "ipv4", "set", "interface", "interface="+idx, "metric=1")
}

func (windowsSystem) route(add bool, name string, dst netip.Addr) error {
	idx, err := index(name)
	if err != nil {
		return err
	}
	if add {
		return netsh("interface", "ipv4", "add", "route", "prefix="+dst.String()+"/32", "interface="+idx, "metric=0", "store=active")
	}
	err = netsh("interface", "ipv4", "delete", "route", "prefix="+dst.String()+"/32", "interface="+idx, "store=active")
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "not found") {
		return nil
	}
	return err
}

func (windowsSystem) scoped(bool, netip.Addr, string) error { return nil }

// ipUnicastIf is IP_UNICAST_IF: send through this interface only.
const ipUnicastIf = 31

func bindInterface(fd uintptr, ifIndex int, _ string) error {
	if ifIndex == 0 {
		return nil
	}
	// IPv4 takes the index in network byte order.
	var b [4]byte
	b[0], b[1], b[2], b[3] = byte(ifIndex>>24), byte(ifIndex>>16), byte(ifIndex>>8), byte(ifIndex)
	v := int(uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24)
	return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, v)
}
