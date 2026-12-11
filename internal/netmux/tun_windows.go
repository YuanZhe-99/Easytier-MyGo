//go:build windows

package netmux

import (
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

type windowsTUNSystem struct{}

func newTUNSystem() tunSystem { return windowsTUNSystem{} }

func (windowsTUNSystem) adapterName() string { return "EasyTier MyGo" }

func (windowsTUNSystem) cleanup() {}

func netshCmd(args ...string) error {
	bin, err := fsutil.SystemBin("netsh")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("netsh %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

func winIfIndex(name string) (string, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(ifc.Index), nil
}

func (windowsTUNSystem) up(name string) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	if err := netshCmd("interface", "ipv4", "set", "address", "name="+idx, "source=static", "address="+FusionIPv4.String(), "mask=255.255.255.255"); err != nil {
		return err
	}
	_ = netshCmd("interface", "ipv6", "set", "address", "interface="+idx, "address="+FusionIPv6.String()+"/128", "store=active")
	if err := netshCmd("interface", "ipv4", "set", "subinterface", idx, "mtu=1280", "store=active"); err != nil {
		return err
	}
	return netshCmd("interface", "ipv4", "set", "interface", "interface="+idx, "metric=1")
}

func (windowsTUNSystem) addRoute(name string, pfx netip.Prefix) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	fam := "ipv4"
	if pfx.Addr().Is6() {
		fam = "ipv6"
	}
	err = netshCmd("interface", fam, "add", "route", "prefix="+pfx.Masked().String(), "interface="+idx, "metric=1", "store=active")
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists") {
		return nil
	}
	return err
}

func (windowsTUNSystem) delRoute(name string, pfx netip.Prefix) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	fam := "ipv4"
	if pfx.Addr().Is6() {
		fam = "ipv6"
	}
	err = netshCmd("interface", fam, "delete", "route", "prefix="+pfx.Masked().String(), "interface="+idx, "store=active")
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "not found") {
		return nil
	}
	return err
}
