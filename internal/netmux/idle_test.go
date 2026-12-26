package netmux

import (
	"net/netip"
	"testing"
)

// TestIdleRoutePublication verifies that a repeated observation cannot rebuild the routing table.
func TestIdleRoutePublication(t *testing.T) {
	m := New(Options{})
	spec := BackendSpec{ID: "a", SelfV4: netip.MustParseAddr("10.42.0.1"), Peers: []netip.Addr{netip.MustParseAddr("10.42.0.2")}}
	m.UpsertBackend(spec)
	before := m.Table()
	m.UpsertBackend(spec)
	m.SetComputers(nil)
	if m.Table() != before {
		t.Error("empty diff replaced table")
	}
	spec.Peers[0] = netip.MustParseAddr("10.42.0.3")
	m.UpsertBackend(spec)
	if m.Table() == before {
		t.Fatal("changed address ignored")
	}
}
