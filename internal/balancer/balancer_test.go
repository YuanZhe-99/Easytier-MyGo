package balancer

import (
	"net/netip"
	"slices"
	"testing"
)

type fakeSystem struct {
	routes       map[netip.Addr]bool
	scopedRoutes map[scopedKey]bool
	ops          *[]string
}

func (fakeSystem) cleanup()        {}
func (fakeSystem) up(string) error { return nil }
func (f fakeSystem) route(add bool, _ string, dst netip.Addr) error {
	if f.ops != nil {
		op := "route-del:" + dst.String()
		if add {
			op = "route-add:" + dst.String()
		}
		*f.ops = append(*f.ops, op)
	}
	if add {
		f.routes[dst] = true
	} else {
		delete(f.routes, dst)
	}
	return nil
}
func (f fakeSystem) scoped(add bool, dst netip.Addr, ifName string) error {
	if f.ops != nil {
		op := "scoped-del:" + dst.String() + "@" + ifName
		if add {
			op = "scoped-add:" + dst.String() + "@" + ifName
		}
		*f.ops = append(*f.ops, op)
	}
	if f.scopedRoutes == nil {
		return nil
	}
	k := scopedKey{dst: dst, ifName: ifName}
	if add {
		f.scopedRoutes[k] = true
	} else {
		delete(f.scopedRoutes, k)
	}
	return nil
}

func newFake() (*Balancer, fakeSystem) {
	ops := []string{}
	f := fakeSystem{routes: map[netip.Addr]bool{}, scopedRoutes: map[scopedKey]bool{}, ops: &ops}
	return &Balancer{sys: f, byAddr: map[netip.Addr]*Target{}, routed: map[netip.Addr]bool{}, scoped: map[scopedKey]bool{}, ownIfs: map[netip.Addr]int{}, counts: map[string]uint64{}}, f
}

var (
	x = netip.MustParseAddr("10.126.126.2")
	y = netip.MustParseAddr("100.64.0.2")
)

// A computer's addresses are routed into the adapter while it has two paths
// and one of them is up (the address of a down path then goes over the
// other); with every path down, or one path only, its traffic goes the
// usual way.
func TestSetRoutes(t *testing.T) {
	b, f := newFake()
	both := []Target{{ID: "a", Paths: []Path{{Network: "et", Dst: x, Weight: 1}, {Network: "ts", Dst: y, Weight: 1}}}}
	b.Set(both)
	if !f.routes[x] || !f.routes[y] {
		t.Fatalf("two paths up: routes %v", f.routes)
	}
	one := []Target{{ID: "a", Paths: []Path{{Network: "et", Dst: x, Weight: 1}, {Network: "ts", Dst: y}}}}
	b.Set(one)
	if !f.routes[x] || !f.routes[y] {
		t.Fatalf("one of two paths up: routes %v", f.routes)
	}
	none := []Target{{ID: "a", Paths: []Path{{Network: "et", Dst: x}, {Network: "ts", Dst: y}}}}
	b.Set(none)
	if len(f.routes) != 0 || len(b.Routed()) != 0 {
		t.Fatalf("every path down: routes %v", f.routes)
	}
	b.Set([]Target{{ID: "a", Paths: []Path{{Network: "et", Dst: x, Weight: 1}}}})
	if len(f.routes) != 0 {
		t.Fatalf("one path only: routes %v", f.routes)
	}
	v6 := []Target{{ID: "a", Paths: []Path{{Network: "et", Dst: x, Weight: 1}, {Network: "ts", Dst: netip.MustParseAddr("fd7a:115c:a1e0::2"), Weight: 1}}}}
	b.Set(v6)
	if !f.routes[x] || len(f.routes) != 1 {
		t.Fatalf("IPv6 addresses are never routed: %v", f.routes)
	}
}

// A new connection takes an up path first, then the other up paths, then
// its own address's path even when that one looked down; a down path is
// never chosen first.
func TestChoose(t *testing.T) {
	b, _ := newFake()
	z := netip.MustParseAddr("10.0.0.9")
	b.Set([]Target{{ID: "a", Paths: []Path{
		{Network: "et", Dst: x, Weight: 3}, {Network: "ts", Dst: y, Weight: 1}, {Network: "lan", Dst: z}}}})
	firsts := map[string]int{}
	for range 2000 {
		got := b.choose(z)
		if len(got) != 3 || got[2].Network != "lan" {
			t.Fatalf("order %v", got)
		}
		firsts[got[0].Network]++
	}
	if firsts["lan"] != 0 || firsts["et"] < 1300 || firsts["ts"] < 300 {
		t.Fatalf("first choices %v (weights 3:1, down path never first)", firsts)
	}
	if got := b.choose(netip.MustParseAddr("10.9.9.9")); got != nil {
		t.Fatalf("an address not balanced: %v", got)
	}
}

// An echo reply mirrors the request with valid checksums.
func TestEchoReply(t *testing.T) {
	req := make([]byte, 20)
	req[0], req[8], req[9] = 0x45, 64, 1
	copy(req[12:], []byte{10, 1, 1, 1})
	copy(req[16:], x.AsSlice())
	req = append(req, echoRequest(7, 9, []byte("hello"))...)
	e, ok := parseEcho(req)
	if !ok || e.dst != x || e.id != 7 || e.seq != 9 || string(e.data) != "hello" {
		t.Fatalf("parse %+v %v", e, ok)
	}
	r := e.reply()
	if checksum(r[:20]) != 0 || checksum(r[20:]) != 0 || r[20] != 0 {
		t.Fatal("bad reply checksums or type")
	}
	if !slices.Equal(r[12:16], x.AsSlice()) || !slices.Equal(r[16:20], []byte{10, 1, 1, 1}) {
		t.Fatal("addresses not swapped")
	}
}

// Scoped routes are installed before global routes and removed after them
// so outbound BoundDialer traffic never loops into the balancer adapter.
func TestSetScopedRouteOrder(t *testing.T) {
	b, f := newFake()
	both := []Target{{ID: "a", Paths: []Path{
		{Network: "et", Dst: x, Src: netip.MustParseAddr("10.126.126.1"), IfIndex: 10, IfName: "utun10", Weight: 1},
		{Network: "ts", Dst: y, Src: netip.MustParseAddr("100.64.0.1"), IfIndex: 11, IfName: "utun11", Weight: 1},
	}}}
	if err := b.Set(both); err != nil {
		t.Fatal(err)
	}
	wantAdd := []string{
		"scoped-add:10.126.126.2@utun10",
		"scoped-add:100.64.0.2@utun11",
		"route-add:10.126.126.2",
		"route-add:100.64.0.2",
	}
	if !slices.Equal(*f.ops, wantAdd) {
		t.Fatalf("add order = %v, want %v", *f.ops, wantAdd)
	}

	*f.ops = nil
	if err := b.Set(nil); err != nil {
		t.Fatal(err)
	}
	wantDel := []string{
		"route-del:10.126.126.2",
		"route-del:100.64.0.2",
		"scoped-del:10.126.126.2@utun10",
		"scoped-del:100.64.0.2@utun11",
	}
	if !slices.Equal(*f.ops, wantDel) {
		t.Fatalf("del order = %v, want %v", *f.ops, wantDel)
	}
}
