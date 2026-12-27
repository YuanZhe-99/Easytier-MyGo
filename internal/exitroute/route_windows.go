//go:build windows

package exitroute

import (
	"errors"
	"fmt"
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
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

type windowsBackend struct{}

// DefaultBackend returns the host OS routing backend.
func DefaultBackend() Backend { return windowsBackend{} }

func (windowsBackend) FindTUN(tunIP netip.Addr) (int, string, bool) {
	return FindTUNByInterfaces(tunIP)
}

func (windowsBackend) ListIPv4Routes() ([]OSRoute, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return nil, err
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))

	ifMetrics := map[uint32]uint32{}
	getIfMetric := func(idx uint32) uint32 {
		if m, ok := ifMetrics[idx]; ok {
			return m
		}
		var row windows.MibIpInterfaceRow
		row.Family = windows.AF_INET
		row.InterfaceIndex = idx
		var m uint32
		if err := windows.GetIpInterfaceEntry(&row); err == nil {
			m = row.Metric
		}
		ifMetrics[idx] = m
		return m
	}

	rows := table.Rows()
	out := make([]OSRoute, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		if r.Loopback != 0 {
			continue
		}
		dst, ok := rawSockaddrIPv4(&r.DestinationPrefix.Prefix)
		if !ok {
			continue
		}
		pfx := netip.PrefixFrom(dst, int(r.DestinationPrefix.PrefixLength))
		gw, _ := rawSockaddrIPv4(&r.NextHop)
		if gw == netip.IPv4Unspecified() {
			gw = netip.Addr{}
		}
		metric := r.Metric + getIfMetric(r.InterfaceIndex)
		out = append(out, OSRoute{
			Prefix:  pfx,
			Gateway: gw,
			IfIndex: int(r.InterfaceIndex),
			Metric:  metric,
		})
	}
	return out, nil
}

// ListIPv6Routes reads active destinations for Fusion address conflict checks.
func (windowsBackend) ListIPv6Routes() ([]OSRoute, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET6, &table); err != nil {
		return nil, err
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	var routes []OSRoute
	for _, r := range table.Rows() {
		if r.Loopback != 0 || r.DestinationPrefix.Prefix.Family != windows.AF_INET6 {
			continue
		}
		addr := (*windows.RawSockaddrInet6)(unsafe.Pointer(&r.DestinationPrefix.Prefix))
		routes = append(routes, OSRoute{Prefix: netip.PrefixFrom(netip.AddrFrom16(addr.Addr), int(r.DestinationPrefix.PrefixLength)), IfIndex: int(r.InterfaceIndex)})
	}
	return routes, nil
}

func (windowsBackend) HasNonTUNIPv6Default(tunIfIndex int) bool {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET6, &table); err != nil {
		return false
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	for _, r := range table.Rows() {
		if r.Loopback != 0 || r.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		if int(r.InterfaceIndex) != tunIfIndex {
			return true
		}
	}
	return false
}

func (windowsBackend) AddSplitDefault(tunIfIndex int, _ string, _ netip.Addr) error {
	for _, pfx := range []netip.Prefix{splitLow, splitHigh} {
		if err := winRouteOp(procCreateIpForwardEntry2, tunIfIndex, pfx, netip.Addr{}, 5, winErrObjectAlreadyExists); err != nil {
			return err
		}
	}
	return nil
}

func (windowsBackend) DelSplitDefault(tunIfIndex int, _ string, _ netip.Addr) error {
	var firstErr error
	for _, pfx := range []netip.Prefix{splitLow, splitHigh} {
		if err := winRouteOp(procDeleteIpForwardEntry2, tunIfIndex, pfx, netip.Addr{}, 5, winErrNotFound); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (windowsBackend) AddBypassHost(dst, gw netip.Addr, physIfIndex int, _ string) error {
	pfx := netip.PrefixFrom(dst.Unmap(), 32)
	return winRouteOp(procCreateIpForwardEntry2, physIfIndex, pfx, gw, 0, winErrObjectAlreadyExists)
}

func (windowsBackend) DelBypassHost(dst, gw netip.Addr, physIfIndex int, _ string) error {
	pfx := netip.PrefixFrom(dst.Unmap(), 32)
	return winRouteOp(procDeleteIpForwardEntry2, physIfIndex, pfx, gw, 0, winErrNotFound)
}

func winRouteOp(proc *windows.LazyProc, ifIndex int, pfx netip.Prefix, gw netip.Addr, metric uint32, ignoreErr syscall.Errno) error {
	if ifIndex <= 0 {
		return errors.New("invalid interface index")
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
	row.DestinationPrefix = windows.IpAddressPrefix{
		Prefix:       toRawSockaddrInet4(pfx.Addr()),
		PrefixLength: uint8(pfx.Bits()),
	}
	if gw.IsValid() && gw.Is4() {
		row.NextHop = toRawSockaddrInet4(gw)
	} else {
		row.NextHop.Family = windows.AF_INET
	}
	row.Metric = metric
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

func rawSockaddrIPv4(sa *windows.RawSockaddrInet) (netip.Addr, bool) {
	if sa.Family != windows.AF_INET {
		return netip.Addr{}, false
	}
	v4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(sa))
	return netip.AddrFrom4(v4.Addr), true
}

func toRawSockaddrInet4(addr netip.Addr) windows.RawSockaddrInet {
	var out windows.RawSockaddrInet
	v4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&out))
	v4.Family = windows.AF_INET
	if addr.IsValid() && addr.Is4() {
		v4.Addr = addr.Unmap().As4()
	}
	return out
}
