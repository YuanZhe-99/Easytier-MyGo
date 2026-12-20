//go:build linux

package exitroute

import (
	"encoding/binary"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// TestPrivateNetlinkRecovery runs exclusively in a new network namespace with dummy interfaces.
// Inputs: set ET_TEST_PRIVATE_NETNS=1 to run when unprivileged user namespaces and iproute2 are available.
func TestPrivateNetlinkRecovery(t *testing.T) {
	const env = "ET_TEST_PRIVATE_NETNS"
	if os.Getenv(env) != "child" {
		if os.Getenv(env) != "1" {
			t.Skip("opt in to a private Linux route table")
		}
		cmd := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--net", os.Args[0], "-test.run=^TestPrivateNetlinkRecovery$", "-test.v")
		cmd.Env = append(os.Environ(), env+"=child")
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("isolated routes: %v\n%s", e, out)
		} else {
			t.Log(string(out))
		}
		return
	}
	b := DefaultBackend()
	initial, e := b.ListIPv4Routes()
	if e != nil || len(initial) != 0 {
		t.Fatal("expected an isolated namespace", initial, e)
	}
	ip := func(args ...string) {
		t.Helper()
		if out, e := exec.CommandContext(t.Context(), "ip", args...).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	for _, name := range []string{"labtun", "lablan"} {
		ip("link", "add", name, "type", "dummy")
		ip("link", "set", name, "up")
	}
	ip("addr", "add", "10.9.1.2/24", "dev", "labtun")
	ip("addr", "add", "192.168.1.2/24", "dev", "lablan")
	ip("route", "add", "default", "via", "192.168.1.1", "dev", "lablan")
	before, e := b.ListIPv4Routes()
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	m := NewManager(ManagerConfig{Dir: filepath.Join(root, "lab"), NetworkID: "lab", Backend: b})
	in := SyncInput{Active: true, Privileged: true, AutoRoute: true, TUNPrefix: netip.MustParsePrefix("10.9.1.2/24"), ConfiguredExits: []string{"10.9.1.1"}, ExitPeerOnline: true, RemoteAddrs: []string{"203.0.113.2"}}
	for i := range 2 {
		if i == 1 {
			ip("route", "del", "203.0.113.2/32")
		}
		if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
			t.Fatal(out)
		}
		r, e := b.ListIPv4Routes()
		if e != nil || len(r) != len(before)+3 {
			t.Fatal("incomplete routes", i, r, e)
		}
		t.Log("installed", r)
	}
	// A missing half of our own journaled pair is repairable.
	ip("route", "del", "128.0.0.0/1", "dev", "labtun", "metric", "50")
	if out := m.Sync(in); out.Error != "" || out.Conflict || !out.SystemRouted {
		t.Fatal("failed to repair owned split", out)
	}
	// Linux retains an explicit host route when only the default gateway changes.
	ip("route", "replace", "default", "via", "192.168.1.254", "dev", "lablan")
	if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
		t.Fatal(out)
	}
	moved, err := b.ListIPv4Routes()
	if err != nil || !slices.ContainsFunc(moved, func(r OSRoute) bool {
		return r.Prefix == netip.MustParsePrefix("203.0.113.2/32") && r.Gateway.String() == "192.168.1.254" && r.IfName == "lablan"
	}) {
		t.Fatal("missing peer bypass after gateway change", moved, err)
	}
	ip("route", "replace", "default", "via", "192.168.1.1", "dev", "lablan")
	// An administrator can add the same next hop at a different metric.
	ip("route", "add", "203.0.113.2/32", "via", "192.168.1.254", "dev", "lablan", "proto", "static", "metric", "5")
	ip("route", "add", "0.0.0.0/1", "dev", "labtun", "proto", "static", "metric", "5")
	if err := CleanupAll(root, b); err != nil {
		t.Fatal(err)
	}
	kept, err := b.ListIPv4Routes()
	if err != nil || len(kept) != len(before)+2 {
		t.Fatal("unexpected routes after crash cleanup", kept, err)
	}
	for _, prefix := range []string{"0.0.0.0/1", "203.0.113.2/32"} {
		if !slices.ContainsFunc(kept, func(r OSRoute) bool { return r.Prefix.String() == prefix && r.Metric == 5 }) {
			t.Fatal("removed a route with a different metric", kept)
		}
		ip("route", "del", prefix, "metric", "5")
	}
	after, e := b.ListIPv4Routes()
	if e != nil || !slices.Equal(before, after) {
		t.Fatal("physical routes changed", before, after, e)
	}
	// A parallel route may already point at the next physical gateway. Never
	// adopt it, and do not strand the old bypass when the default moves.
	m = NewManager(ManagerConfig{Dir: filepath.Join(root, "lab"), NetworkID: "lab", Backend: b})
	if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
		t.Fatal(out)
	}
	ip("route", "add", "203.0.113.2/32", "via", "192.168.1.254", "dev", "lablan", "proto", "static", "metric", "5")
	ip("route", "replace", "default", "via", "192.168.1.254", "dev", "lablan")
	if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
		t.Fatal(out)
	}
	if err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	kept, err = b.ListIPv4Routes()
	if err != nil || len(kept) != len(before)+1 || !slices.ContainsFunc(kept, func(r OSRoute) bool {
		return r.Prefix == netip.MustParsePrefix("203.0.113.2/32") && r.Metric == 5 && r.Gateway.String() == "192.168.1.254"
	}) {
		t.Fatal("expected only the administrator's host route after migration", kept, err)
	}
	ip("route", "del", "203.0.113.2/32", "metric", "5")
	ip("route", "add", "128.0.0.0/1", "dev", "labtun", "proto", "static", "metric", "50")
	if out := m.Sync(in); !out.Conflict || out.SystemRouted {
		t.Errorf("adopted existing single half: %+v", out)
	}
	if err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	kept, err = b.ListIPv4Routes()
	if err != nil || !slices.ContainsFunc(kept, func(r OSRoute) bool { return r.Prefix == splitHigh && r.IfName == "labtun" && r.Metric == 50 }) {
		t.Fatal("lost pre-existing half on same adapter", kept, err)
	}
	ip("route", "del", "128.0.0.0/1", "dev", "labtun", "metric", "50")
	ip("route", "add", "0.0.0.0/1", "dev", "lablan", "metric", "50")
	m = NewManager(ManagerConfig{Dir: filepath.Join(root, "lab"), NetworkID: "lab", Backend: b})
	out := m.Sync(in)
	if out.Error == "" && !out.Conflict {
		t.Errorf("ignored existing route conflict: %+v", out)
	}
	if err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	remaining, err := b.ListIPv4Routes()
	if err != nil || !slices.ContainsFunc(remaining, func(r OSRoute) bool { return r.Prefix == splitLow && r.IfName == "lablan" && r.Metric == 50 }) {
		t.Fatal("lost existing default on physical interface", remaining, err)
	}
	ip("route", "del", "0.0.0.0/1", "dev", "lablan", "metric", "50")
	if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
		t.Fatal(out)
	}
	// Switch to a preconfigured pair with the same physical peer bypass. A
	// later crash cleanup must leave both the new pair and reused adapter alone.
	ip("link", "add", "labnext", "type", "dummy")
	ip("link", "set", "labnext", "up")
	ip("addr", "add", "10.9.2.2/24", "dev", "labnext")
	for _, prefix := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		ip("route", "add", prefix, "dev", "labnext", "metric", "15")
	}
	in.TUNPrefix = netip.MustParsePrefix("10.9.2.2/24")
	if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
		t.Fatal(out)
	}
	ip("route", "add", "128.0.0.0/1", "dev", "labtun", "proto", "static", "metric", "50")
	if err := CleanupAll(root, b); err != nil {
		t.Fatal(err)
	}
	remaining, err = b.ListIPv4Routes()
	if err != nil || len(remaining) != len(before)+4 || !slices.ContainsFunc(remaining, func(r OSRoute) bool {
		return r.Prefix == splitHigh && r.IfName == "labtun" && r.Metric == 50
	}) {
		t.Fatal("crash cleanup touched routes after adapter reuse", remaining, err)
	}
}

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
