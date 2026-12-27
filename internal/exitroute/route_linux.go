//go:build linux

package exitroute

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

type linuxBackend struct{}

// DefaultBackend returns the host OS routing backend.
func DefaultBackend() Backend { return linuxBackend{} }

func (linuxBackend) FindTUN(tunIP netip.Addr) (int, string, bool) {
	return FindTUNByInterfaces(tunIP)
}

func (linuxBackend) ListIPv4Routes() ([]OSRoute, error) {
	return netlinkDumpRoutes(unix.AF_INET)
}

// ListIPv6Routes reads main-table destinations for Fusion address conflict checks.
func (linuxBackend) ListIPv6Routes() ([]OSRoute, error) { return netlinkDumpRoutes(unix.AF_INET6) }

func (linuxBackend) HasNonTUNIPv6Default(tunIfIndex int) bool {
	routes, err := netlinkDumpRoutes(unix.AF_INET6)
	if err != nil {
		return false
	}
	loIdx := 0
	if iface, err := net.InterfaceByName("lo"); err == nil {
		loIdx = iface.Index
	}
	for _, r := range routes {
		if r.Prefix.Bits() != 0 {
			continue
		}
		if r.IfIndex > 0 && r.IfIndex != tunIfIndex && r.IfIndex != loIdx {
			return true
		}
	}
	return false
}

func (linuxBackend) AddSplitDefault(tunIfIndex int, _ string, _ netip.Addr) error {
	for _, pfx := range []netip.Prefix{splitLow, splitHigh} {
		if err := netlinkRoute(unix.RTM_NEWROUTE, unix.NLM_F_CREATE|unix.NLM_F_REPLACE, pfx, netip.Addr{}, tunIfIndex, 50); err != nil {
			return err
		}
	}
	return nil
}

func (linuxBackend) DelSplitDefault(tunIfIndex int, _ string, _ netip.Addr) error {
	var firstErr error
	for _, pfx := range []netip.Prefix{splitLow, splitHigh} {
		if err := netlinkRoute(unix.RTM_DELROUTE, 0, pfx, netip.Addr{}, tunIfIndex, 50); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (linuxBackend) AddBypassHost(dst, gw netip.Addr, physIfIndex int, _ string) error {
	pfx := netip.PrefixFrom(dst.Unmap(), 32)
	return netlinkRoute(unix.RTM_NEWROUTE, unix.NLM_F_CREATE|unix.NLM_F_REPLACE, pfx, gw, physIfIndex, 10)
}

func (linuxBackend) DelBypassHost(dst, gw netip.Addr, physIfIndex int, _ string) error {
	pfx := netip.PrefixFrom(dst.Unmap(), 32)
	return netlinkRoute(unix.RTM_DELROUTE, 0, pfx, gw, physIfIndex, 10)
}

func netlinkDumpRoutes(family uint8) ([]OSRoute, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}

	req := make([]byte, unix.NLMSG_HDRLEN+unix.SizeofRtMsg)
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&req[0]))
	hdr.Len = uint32(len(req))
	hdr.Type = unix.RTM_GETROUTE
	hdr.Flags = unix.NLM_F_REQUEST | unix.NLM_F_DUMP
	hdr.Seq = 1
	rt := (*unix.RtMsg)(unsafe.Pointer(&req[unix.NLMSG_HDRLEN]))
	rt.Family = family
	rt.Table = unix.RT_TABLE_MAIN

	if err := unix.Sendto(fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}

	ifNames := map[int]string{}
	buf := make([]byte, 64*1024)
	var out []OSRoute
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return nil, err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case unix.NLMSG_DONE:
				return out, nil
			case unix.NLMSG_ERROR:
				if len(m.Data) >= 4 {
					errno := -int32(binary.LittleEndian.Uint32(m.Data[:4]))
					if errno != 0 {
						return nil, syscall.Errno(errno)
					}
				}
				return out, nil
			case unix.RTM_NEWROUTE:
				if r, ok := parseNetlinkRoute(m.Data, family, ifNames); ok {
					out = append(out, r)
				}
			}
		}
	}
}

func parseNetlinkRoute(data []byte, family uint8, ifNames map[int]string) (OSRoute, bool) {
	if len(data) < unix.SizeofRtMsg {
		return OSRoute{}, false
	}
	rt := (*unix.RtMsg)(unsafe.Pointer(&data[0]))
	if rt.Family != family || rt.Type != unix.RTN_UNICAST {
		return OSRoute{}, false
	}
	table := uint32(rt.Table)
	var dst, gw netip.Addr
	var oif int
	var metric uint32

	attrs, err := syscall.ParseNetlinkRouteAttr(&syscall.NetlinkMessage{
		Header: syscall.NlMsghdr{Type: unix.RTM_NEWROUTE},
		Data:   data,
	})
	if err != nil {
		return OSRoute{}, false
	}
	for _, a := range attrs {
		switch a.Attr.Type {
		case unix.RTA_TABLE:
			if len(a.Value) >= 4 {
				table = binary.LittleEndian.Uint32(a.Value[:4])
			}
		case unix.RTA_DST:
			if ip, ok := netip.AddrFromSlice(a.Value); ok {
				dst = ip
			}
		case unix.RTA_GATEWAY:
			if ip, ok := netip.AddrFromSlice(a.Value); ok {
				gw = ip
			}
		case unix.RTA_OIF:
			if len(a.Value) >= 4 {
				oif = int(binary.LittleEndian.Uint32(a.Value[:4]))
			}
		case unix.RTA_PRIORITY:
			if len(a.Value) >= 4 {
				metric = binary.LittleEndian.Uint32(a.Value[:4])
			}
		}
	}
	if table != unix.RT_TABLE_MAIN {
		return OSRoute{}, false
	}
	if !dst.IsValid() {
		if family == unix.AF_INET {
			dst = netip.IPv4Unspecified()
		} else {
			dst = netip.IPv6Unspecified()
		}
	}
	name := ifNames[oif]
	if name == "" && oif > 0 {
		if iface, err := net.InterfaceByIndex(oif); err == nil {
			name = iface.Name
			ifNames[oif] = name
		}
	}
	return OSRoute{
		Prefix:  netip.PrefixFrom(dst, int(rt.Dst_len)),
		Gateway: gw,
		IfIndex: oif,
		IfName:  name,
		Metric:  metric,
	}, true
}

// netlinkRoute adds or removes a main-table route with the given next hop and metric.
func netlinkRoute(cmd, flags uint16, dst netip.Prefix, gw netip.Addr, ifIndex int, metric uint32) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}

	var body []byte
	rt := unix.RtMsg{
		Family:   unix.AF_INET,
		Dst_len:  uint8(dst.Bits()),
		Table:    unix.RT_TABLE_MAIN,
		Protocol: unix.RTPROT_STATIC,
		Scope:    unix.RT_SCOPE_UNIVERSE,
		Type:     unix.RTN_UNICAST,
	}
	if !gw.IsValid() && dst.Bits() == 32 {
		rt.Scope = unix.RT_SCOPE_LINK
	}
	if cmd == unix.RTM_DELROUTE {
		rt.Scope = unix.RT_SCOPE_NOWHERE
	}
	body = append(body, (*(*[unix.SizeofRtMsg]byte)(unsafe.Pointer(&rt)))[:]...)
	if dst.Bits() > 0 {
		a4 := dst.Addr().Unmap().As4()
		body = appendRtAttr(body, unix.RTA_DST, a4[:])
	}
	if gw.IsValid() && gw.Is4() {
		a4 := gw.Unmap().As4()
		body = appendRtAttr(body, unix.RTA_GATEWAY, a4[:])
	}
	if ifIndex > 0 {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(ifIndex))
		body = appendRtAttr(body, unix.RTA_OIF, b[:])
	}
	// Without RTA_PRIORITY a delete can remove a different route to the same next hop.
	if metric > 0 {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], metric)
		body = appendRtAttr(body, unix.RTA_PRIORITY, b[:])
	}

	msg := make([]byte, unix.NLMSG_HDRLEN+len(body))
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&msg[0]))
	hdr.Len = uint32(len(msg))
	hdr.Type = cmd
	hdr.Flags = unix.NLM_F_REQUEST | unix.NLM_F_ACK | flags
	hdr.Seq = 1
	copy(msg[unix.NLMSG_HDRLEN:], body)

	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 8192)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if m.Header.Type == unix.NLMSG_ERROR && len(m.Data) >= 4 {
				code := -int32(binary.LittleEndian.Uint32(m.Data[:4]))
				if code == 0 {
					return nil
				}
				errno := syscall.Errno(code)
				if cmd == unix.RTM_DELROUTE && (errors.Is(errno, unix.ESRCH) || errors.Is(errno, unix.ENOENT)) {
					return nil
				}
				return fmt.Errorf("netlink route(%s): %w", dst, errno)
			}
		}
	}
}

func appendRtAttr(dst []byte, attrType uint16, val []byte) []byte {
	attrLen := unix.SizeofRtAttr + len(val)
	aligned := (attrLen + 3) &^ 3
	off := len(dst)
	dst = append(dst, make([]byte, aligned)...)
	a := (*unix.RtAttr)(unsafe.Pointer(&dst[off]))
	a.Len = uint16(attrLen)
	a.Type = attrType
	copy(dst[off+unix.SizeofRtAttr:], val)
	return dst
}
