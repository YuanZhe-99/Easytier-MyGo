//go:build linux

package supervisor

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
)

// rejectingLibrary fails one native stop before returning to normal.
type rejectingLibrary struct {
	fakeLib
	reject bool
}

// Retain simulates a failure while the library still has the descriptor installed.
func (l *rejectingLibrary) Retain(names ...string) error {
	if l.reject {
		return os.ErrPermission
	}
	return l.fakeLib.Retain(names...)
}

// TestRetainFailureKeepsBorrowedFD checks that a rejected stop cannot recycle a live descriptor.
func TestRetainFailureKeepsBorrowedFD(t *testing.T) {
	for _, standby := range []bool{false, true} {
		lib := &rejectingLibrary{reject: true}
		mine, theirs, err := packetPair()
		if err != nil {
			t.Fatal(err)
		}
		defer closeFD(mine)
		r := &libRunner{name: "rejected", lib: lib, running: true, tunFD: theirs, attached: true}
		libRunning.Lock()
		libRunning.names[r.name] = true
		libRunning.Unlock()
		if standby {
			err = r.Sleep(0)
		} else {
			err = r.Stop(0)
		}
		libRunning.Lock()
		tracked := libRunning.names[r.name]
		libRunning.Unlock()
		var stat syscall.Stat_t
		if !errors.Is(err, os.ErrPermission) || !tracked || syscall.Fstat(theirs, &stat) != nil {
			t.Errorf("standby=%t: rejected stop dropped a live instance or fd, err=%v", standby, err)
		}
		lib.reject = false
		if err := r.Stop(0); err != nil || lib.stops != 1 || syscall.Fstat(theirs, &stat) != syscall.EBADF {
			t.Errorf("retry did not release the instance once: %v", err)
		}
	}
}

// fakeLib is EasyTier's library with one scripted instance.
type fakeLib struct {
	ran   string
	info  string
	tunFD int
	stops int
	tuned []string
}

func (f *fakeLib) Parse(string) error { return nil }
func (f *fakeLib) Run(doc string) error {
	f.ran = doc
	return nil
}
func (f *fakeLib) Retain(names ...string) error {
	f.stops++
	return nil
}
func (f *fakeLib) SetTunFD(name string, fd int) error {
	f.tuned = append(f.tuned, name)
	f.tunFD = fd
	return nil
}
func (f *fakeLib) Collect() (map[string]string, error) {
	if f.info == "" {
		return map[string]string{}, nil
	}
	return map[string]string{"mygo-n1": f.info}, nil
}

// fakeTun records what the dispatcher was given.
type fakeTun struct {
	attached map[string]int
	addrs    []netip.Prefix
	routes   []netip.Prefix
}

func (t *fakeTun) Attach(id string, fd int) { t.attached[id] = fd }
func (t *fakeTun) SetRanges(id string, a, r []netip.Prefix) {
	t.addrs, t.routes = a, r
}
func (t *fakeTun) Detach(id string) { delete(t.attached, id) }

const libRunning1 = `{"my_node_info":{"virtual_ipv4":{"address":{"addr":177211658},"network_length":24},"hostname":"phone","version":"2.6.4","peer_id":7},
"peer_route_pairs":[{"route":{"peer_id":9,"hostname":"pc","proxy_cidrs":["192.168.5.0/24"]},"peer":{"peer_id":9,"conns":[{"conn_id":"c1","peer_id":9,"stats":{"rx_bytes":10,"tx_bytes":20}}]}}],"running":true}`

// The library engine runs the document under its own instance name, gives
// the instance its packet socket only once it has an address (an earlier
// one is dropped by EasyTier), routes its subnet and its peers' proxied
// ones, and reports an instance that stopped with an error as exited.
func TestEasyTierLib(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.toml")
	os.WriteFile(path, []byte("instance_name = \"home\"\n[network_identity]\nnetwork_name = \"n\"\n"), 0o600)
	lib := &fakeLib{}
	tun := &fakeTun{attached: map[string]int{}}
	eng := NewEasyTierLib(Config{ID: "n1", Dir: dir, Logf: t.Logf}, lib, tun).(*easyTierLib)
	run := newEngineProcess(eng, dir)
	if err := run.Start(eng.Args(path)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lib.ran, `instance_name = "mygo-n1"`) {
		t.Fatalf("instance name not set: %q", lib.ran)
	}
	r := eng.Observe(t.Context(), true)
	if r.Answered || r.Core.Lifecycle != health.LifecycleStarting || len(tun.attached) != 0 {
		t.Fatalf("starting round: answered=%v core=%+v attached=%v", r.Answered, r.Core, tun.attached)
	}
	lib.info = libRunning1
	r = eng.Observe(t.Context(), false)
	if !r.Answered || r.Instance.Level != health.LevelHealthy || len(r.Conns) != 1 {
		t.Fatalf("running round: %+v", r)
	}
	if len(lib.tuned) != 1 || tun.attached["n1"] == 0 {
		t.Fatalf("packet socket: tuned %v attached %v", lib.tuned, tun.attached)
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.144.9.0/24"), netip.MustParsePrefix("192.168.5.0/24")}
	if len(tun.routes) != 2 || tun.routes[0] != want[0] || tun.routes[1] != want[1] || tun.addrs[0].String() != "10.144.9.10/24" {
		t.Fatalf("ranges: %v %v", tun.addrs, tun.routes)
	}
	if idle := eng.observe(t.Context(), false, false); !idle.Answered || idle.Instance.Level != health.LevelHealthy || idle.Counted || len(idle.Conns) != 0 {
		t.Fatal("idle check lost health or collected traffic")
	}
	if len(lib.tuned) != 1 {
		t.Fatalf("socket attached twice")
	}
	lib.info = `{"running":false,"error_msg":"tun device lost"}`
	eng.Observe(t.Context(), false)
	if alive, why := run.Alive(); alive || !strings.Contains(why, "tun device lost") {
		t.Fatalf("after failure: alive=%v %q", alive, why)
	}
	select {
	case <-run.Exited():
	default:
		t.Fatal("no exit notice")
	}
	if len(tun.attached) != 0 || lib.stops != 1 {
		t.Fatalf("not cleaned up: attached %v stops %d", tun.attached, lib.stops)
	}
}

// An in-process tailnet node routes Tailscale's ranges, its peers' subnets
// only when the document accepts routes, and everything while an exit
// node is in use.
func TestTSRanges(t *testing.T) {
	st := &ts.Status{
		Self: &ts.PeerStatus{TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.101.102.103"), netip.MustParseAddr("fd7a:115c:a1e0::1")}},
		Peer: map[string]*ts.PeerStatus{"a": {PrimaryRoutes: []netip.Prefix{netip.MustParsePrefix("192.168.7.0/24")}}},
	}
	addrs, routes := tsRanges(st, false)
	if len(addrs) != 2 || addrs[0].String() != "100.101.102.103/10" || addrs[1].String() != "fd7a:115c:a1e0::1/48" || len(routes) != 2 {
		t.Fatalf("plain: %v %v", addrs, routes)
	}
	if _, routes = tsRanges(st, true); len(routes) != 3 {
		t.Fatalf("accepting routes: %v", routes)
	}
	st.ExitNodeStatus = &ts.ExitNodeStatus{Online: true}
	if _, routes = tsRanges(st, false); !slices.Contains(routes, netip.MustParsePrefix("0.0.0.0/0")) || !slices.Contains(routes, netip.MustParsePrefix("::/0")) {
		t.Fatalf("exit node: %v", routes)
	}
	if a, r := tsRanges(&ts.Status{}, true); a != nil || r != nil {
		t.Fatalf("no node: %v %v", a, r)
	}
}

func TestRoutesOfIncludesCrossSubnetPeerIPv4(t *testing.T) {
	self := netip.MustParsePrefix("10.144.9.20/24")
	pairs := []coreadapter.PeerRoutePair{
		{
			Route: coreadapter.PeerRoute{
				// Same subnet as self -> covered by 10.144.9.0/24, no extra /32 needed.
				IPv4Addr: &coreadapter.IPCIDR{Address: coreadapter.IPAddr{Addr: 0x0a90090a}, NetworkLength: 24},
			},
		},
		{
			Route: coreadapter.PeerRoute{
				// Different subnet -> must add /32 route plus ProxyCIDRs.
				IPv4Addr:   &coreadapter.IPCIDR{Address: coreadapter.IPAddr{Addr: 0x0a900a05}, NetworkLength: 32},
				ProxyCIDRs: []string{"192.168.55.0/24"},
			},
		},
	}
	got := routesOf(self, pairs)
	want := []netip.Prefix{
		netip.MustParsePrefix("10.144.9.0/24"),
		netip.MustParsePrefix("10.144.10.5/32"),
		netip.MustParsePrefix("192.168.55.0/24"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("routesOf = %v, want %v", got, want)
	}
}
