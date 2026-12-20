package exitroute

import (
	"errors"
	"net/netip"
	"slices"
	"testing"
)

// TestDarwinRouteOwnership simulates route(8) errors, including its occasional successful exit on error.
func TestDarwinRouteOwnership(t *testing.T) {
	gw, dst := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("203.0.113.1")
	var result string
	var failure error
	var deletes int
	d := darwinBackend{route: func(args ...string) ([]byte, error) {
		if slices.Contains(args, "delete") {
			deletes++
			if !slices.Contains(args, "utun5") && !slices.Contains(args, gw.String()) && !slices.Contains(args, "en0") {
				t.Errorf("unscoped deletion %v", args)
			}
		}
		return []byte(result), failure
	}}
	if err := d.AddSplitDefault(12, "utun5", netip.Addr{}); err != nil {
		t.Error(err)
	}
	if err := d.AddBypassHost(dst, gw, 2, "en0"); err != nil {
		t.Error(err)
	}
	if deletes != 0 {
		t.Error("deleted before add")
	}
	result = "route: writing to routing socket: Permission denied"
	if d.DelSplitDefault(12, "utun5", netip.Addr{}) == nil {
		t.Error("split cleanup failure lost")
	}
	failure = errors.New("exit status 1")
	if d.DelBypassHost(dst, gw, 2, "en0") == nil {
		t.Error("host cleanup failure lost")
	}
	result = "route: writing to routing socket: not in table"
	if err := d.DelSplitDefault(12, "utun5", netip.Addr{}); err != nil {
		t.Error(err)
	}
	if err := d.DelBypassHost(dst, netip.Addr{}, 2, "en0"); err != nil {
		t.Error(err)
	}
	result = ""
	failure = nil
	before := deletes
	if d.DelSplitDefault(12, "", netip.Addr{}) == nil || d.DelBypassHost(dst, netip.Addr{}, 2, "") == nil || before != deletes {
		t.Error("deleted without sufficient route information")
	}
}
