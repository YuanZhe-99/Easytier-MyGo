//go:build windows

package netmux

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

var (
	modIPHelpAPI                    = windows.NewLazySystemDLL("iphlpapi.dll")
	procInitializeIpForwardEntry    = modIPHelpAPI.NewProc("InitializeIpForwardEntry")
	procCreateIpForwardEntry2       = modIPHelpAPI.NewProc("CreateIpForwardEntry2")
	procDeleteIpForwardEntry2       = modIPHelpAPI.NewProc("DeleteIpForwardEntry2")
	procConvertInterfaceIndexToLuid = modIPHelpAPI.NewProc("ConvertInterfaceIndexToLuid")
)

const (
	winErrObjectAlreadyExists = syscall.Errno(5010)
	winErrNotFound            = syscall.Errno(1168)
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

func winIfIndex(name string) (int, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return 0, err
	}
	return ifc.Index, nil
}

// up assigns FusionIPv4/32 and FusionIPv6/128 with MTU 1280 and metric 1 to
// the Windows Fusion Wintun interface.
func (windowsTUNSystem) up(name string) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	idxStr := strconv.Itoa(idx)
	if err := netshCmd("interface", "ipv4", "set", "address", "name="+idxStr, "source=static", "address="+FusionIPv4.String(), "mask=255.255.255.255"); err != nil {
		return err
	}
	if err := netshCmd("interface", "ipv4", "set", "subinterface", idxStr, "mtu=1280", "store=active"); err != nil {
		return err
	}
	if err := netshCmd("interface", "ipv4", "set", "interface", "interface="+idxStr, "metric=1"); err != nil {
		return err
	}
	// IPv6 configuration is best-effort on systems with IPv6 disabled.
	if netshCmd("interface", "ipv6", "set", "address", "interface="+idxStr, "address="+FusionIPv6.String()+"/128", "store=active") == nil {
		_ = netshCmd("interface", "ipv6", "set", "subinterface", idxStr, "mtu=1280", "store=active")
		_ = netshCmd("interface", "ipv6", "set", "interface", "interface="+idxStr, "metric=1")
	}
	return nil
}

func (windowsTUNSystem) addRoute(name string, pfx netip.Prefix) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	return winTUNRouteOp(procCreateIpForwardEntry2, idx, pfx.Masked(), winErrObjectAlreadyExists)
}

func (windowsTUNSystem) delRoute(name string, pfx netip.Prefix) error {
	idx, err := winIfIndex(name)
	if err != nil {
		return err
	}
	return winTUNRouteOp(procDeleteIpForwardEntry2, idx, pfx.Masked(), winErrNotFound)
}

// winTUNRouteOp installs or removes one on-link IPv4 or IPv6 route on the
// Windows Fusion TUN adapter directly via iphlpapi.dll (avoiding per-route
// netsh.exe process creation and locale-dependent error text matching).
func winTUNRouteOp(proc *windows.LazyProc, ifIndex int, pfx netip.Prefix, ignoreErr syscall.Errno) error {
	if ifIndex <= 0 {
		return errors.New("invalid interface index")
	}
	if !pfx.IsValid() {
		return errors.New("invalid prefix")
	}
	var luid uint64
	r0, _, _ := procConvertInterfaceIndexToLuid.Call(uintptr(uint32(ifIndex)), uintptr(unsafe.Pointer(&luid)))
	if r0 != 0 {
		return fmt.Errorf("ConvertInterfaceIndexToLuid(%d): %w", ifIndex, syscall.Errno(r0))
	}
	var row windows.MibIpForwardRow2
	_, _, _ = procInitializeIpForwardEntry.Call(uintptr(unsafe.Pointer(&row)))
	row.InterfaceLuid = luid
	row.InterfaceIndex = uint32(ifIndex)
	addr := pfx.Addr().Unmap()
	row.DestinationPrefix = windows.IpAddressPrefix{
		Prefix:       toWinSockaddr(addr),
		PrefixLength: uint8(pfx.Bits()),
	}
	if addr.Is6() {
		row.NextHop.Family = windows.AF_INET6
	} else {
		row.NextHop.Family = windows.AF_INET
	}
	row.Metric = 1
	row.Protocol = windows.MIB_IPPROTO_NETMGMT
	r1, _, _ := proc.Call(uintptr(unsafe.Pointer(&row)))
	if r1 != 0 {
		errno := syscall.Errno(r1)
		if errno == ignoreErr {
			return nil
		}
		return fmt.Errorf("%s(%s): %w", proc.Name, pfx, errno)
	}
	return nil
}

// toWinSockaddr encodes an IPv4 or IPv6 address into a Win32 RawSockaddrInet union.
func toWinSockaddr(addr netip.Addr) windows.RawSockaddrInet {
	var out windows.RawSockaddrInet
	addr = addr.Unmap()
	if addr.Is6() {
		v6 := (*windows.RawSockaddrInet6)(unsafe.Pointer(&out))
		v6.Family = windows.AF_INET6
		v6.Addr = addr.As16()
		return out
	}
	v4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&out))
	v4.Family = windows.AF_INET
	if addr.IsValid() {
		v4.Addr = addr.As4()
	}
	return out
}
