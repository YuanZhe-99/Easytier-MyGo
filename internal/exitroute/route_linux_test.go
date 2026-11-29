//go:build linux

package exitroute

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestParseNetlinkRoute(t *testing.T) {
	buildMsg := func(rt unix.RtMsg, attrs []byte) []byte {
		buf := make([]byte, unix.SizeofRtMsg+len(attrs))
		copy(buf, (*(*[unix.SizeofRtMsg]byte)(unsafe.Pointer(&rt)))[:])
		copy(buf[unix.SizeofRtMsg:], attrs)
		return buf
	}
	u32 := func(v uint32) []byte {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], v)
		return b[:]
	}

	// Default IPv4 route via gateway 192.168.1.1 on ifIndex 2, metric 100.
	var attrs []byte
	attrs = appendRtAttr(attrs, unix.RTA_TABLE, u32(unix.RT_TABLE_MAIN))
	attrs = appendRtAttr(attrs, unix.RTA_GATEWAY, []byte{192, 168, 1, 1})
	attrs = appendRtAttr(attrs, unix.RTA_OIF, u32(2))
	attrs = appendRtAttr(attrs, unix.RTA_PRIORITY, u32(100))

	data := buildMsg(unix.RtMsg{
		Family:  unix.AF_INET,
		Dst_len: 0,
		Table:   unix.RT_TABLE_MAIN,
		Type:    unix.RTN_UNICAST,
	}, attrs)

	r, ok := parseNetlinkRoute(data, unix.AF_INET, map[int]string{2: "eth0"})
	if !ok {
		t.Fatal("parseNetlinkRoute returned ok=false for valid default route")
	}
	if r.Prefix != netip.MustParsePrefix("0.0.0.0/0") {
		t.Fatalf("Prefix = %v, want 0.0.0.0/0", r.Prefix)
	}
	if r.Gateway != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("Gateway = %v, want 192.168.1.1", r.Gateway)
	}
	if r.IfIndex != 2 || r.IfName != "eth0" || r.Metric != 100 {
		t.Fatalf("unexpected route metadata: %+v", r)
	}

	// Non-main table routes (e.g. RT_TABLE_LOCAL) must be ignored.
	localData := buildMsg(unix.RtMsg{
		Family:  unix.AF_INET,
		Dst_len: 32,
		Table:   unix.RT_TABLE_LOCAL,
		Type:    unix.RTN_UNICAST,
	}, nil)
	if _, ok := parseNetlinkRoute(localData, unix.AF_INET, map[int]string{}); ok {
		t.Fatal("expected non-main table route to be ignored")
	}
}
