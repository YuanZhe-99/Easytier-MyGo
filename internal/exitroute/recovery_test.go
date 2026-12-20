package exitroute

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

// failingRoutes models a partial kernel operation or temporary route denial without touching host routes.
type failingRoutes struct {
	*fakeBackend
	partial, denySplit, denyAdd, denyDelete bool
}

// AddSplitDefault can fail after installing only the first half of the default.
func (b *failingRoutes) AddSplitDefault(i int, name string, ip netip.Addr) error {
	if b.partial {
		b.routes = append(b.routes, OSRoute{Prefix: splitLow, IfIndex: i, IfName: name})
		return os.ErrPermission
	}
	return b.fakeBackend.AddSplitDefault(i, name, ip)
}

// DelSplitDefault simulates a transient removal failure.
func (b *failingRoutes) DelSplitDefault(i int, name string, ip netip.Addr) error {
	if b.denySplit {
		return os.ErrPermission
	}
	return b.fakeBackend.DelSplitDefault(i, name, ip)
}

// AddBypassHost can refuse a host route before the TUN takes over.
func (b *failingRoutes) AddBypassHost(dst, gw netip.Addr, i int, name string) error {
	if b.denyAdd {
		return os.ErrPermission
	}
	return b.fakeBackend.AddBypassHost(dst, gw, i, name)
}

// DelBypassHost can leave a previously installed route in place.
func (b *failingRoutes) DelBypassHost(dst, gw netip.Addr, i int, name string) error {
	if b.denyDelete {
		return os.ErrPermission
	}
	return b.fakeBackend.DelBypassHost(dst, gw, i, name)
}

// TestRouteRecovery verifies durable cleanup after partial installs, interrupted removals and adapter changes.
func TestRouteRecovery(t *testing.T) {
	for _, mode := range []string{
		"partial", "clear", "orphan", "restart", "rebind", "remove", "add", "wake", "existing", "foreign",
		"lost", "invalid", "changed", "gateway", "adapter", "retry", "half", "preconfigured", "journal-retry",
	} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "test")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			b := &failingRoutes{fakeBackend: &fakeBackend{tunIP: netip.MustParseAddr("10.9.1.2"), tunIdx: 6, tunName: "test6", routes: []OSRoute{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), IfIndex: 1, IfName: "lan", Gateway: netip.MustParseAddr("192.168.1.1")}}}}
			lease := &fakeLease{}
			cfg := ManagerConfig{Dir: dir, NetworkID: "test", Lease: lease, Backend: b}
			m := NewManager(cfg)
			in := SyncInput{Active: true, Privileged: true, AutoRoute: true, TUNPrefix: netip.PrefixFrom(b.tunIP, 24), ConfiguredExits: []string{"10.9.1.1"}, ExitPeerOnline: true, RemoteAddrs: []string{"203.0.113.2"}}
			if mode == "half" {
				b.routes = append(b.routes, OSRoute{Prefix: splitHigh, IfIndex: b.tunIdx, IfName: b.tunName, Metric: 50})
				if out := m.Sync(in); !out.Conflict || out.SystemRouted || out.Error != "" {
					t.Errorf("adopted an existing half of the default: %+v", out)
				}
				if err := m.Clear(); err != nil || len(b.routes) != 2 || b.routes[1].Prefix != splitHigh {
					t.Fatal("lost the pre-existing half", err, b.routes)
				}
				return
			}
			if mode == "foreign" {
				b.routes = append(b.routes, OSRoute{Prefix: splitLow, IfIndex: 6, IfName: "test6", Metric: 15}, OSRoute{Prefix: splitHigh, IfIndex: 6, IfName: "test6", Metric: 15})
				if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
					t.Fatal("preconfigured TUN should work", out)
				}
				if err := m.Clear(); err != nil || len(b.routes) != 3 {
					t.Fatal("destroyed preconfigured defaults", err, b.routes)
				}
				return
			}
			if mode == "invalid" {
				file := filepath.Join(dir, stateFileName)
				if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
				m = NewManager(cfg)
				if out := m.Sync(in); out.Error == "" || len(b.calls) != 0 {
					t.Error("overwrote unreadable journal", out, b.calls)
				}
				if err := m.Clear(); err == nil {
					t.Error("reported success for unreadable journal")
				}
				if data, err := os.ReadFile(file); err != nil || string(data) != "{" {
					t.Error("lost recovery evidence", err)
				}
				if err := os.Remove(file); err == nil {
					if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
						t.Error("manager did not recover after repair", out)
					}
				}
				return
			}
			if mode == "partial" {
				in.RemoteAddrs = nil
				b.partial = true
			}
			if mode == "add" {
				b.denyAdd = true
			}
			if mode == "existing" {
				b.routes = append(b.routes, OSRoute{Prefix: netip.MustParsePrefix("203.0.113.2/32"), IfIndex: 1, Gateway: b.routes[0].Gateway, Metric: 99})
				if out := m.Sync(in); out.Error != "" || !out.SystemRouted {
					t.Fatal("physical host route should allow normal use", out)
				}
				if err := m.Clear(); err != nil || len(b.routes) != 2 || b.routes[1].Metric != 99 {
					t.Fatal("removed an existing physical route", err, b.routes)
				}
				return
			}
			out := m.Sync(in)
			if mode == "partial" {
				if out.Error == "" {
					t.Fatal("missed partial install")
				}
				if err := CleanupAll(root, b); err != nil || len(b.routes) != 1 {
					t.Fatal("half the default remains after restart", b.routes, err)
				}
				return
			}
			if mode == "add" {
				if out.Error == "" || out.SystemRouted {
					t.Fatal("installed without bypass", out)
				}
				b.denyAdd = false
				out = m.Sync(in)
			}
			if out.Error != "" || !out.SystemRouted || len(b.routes) != 4 {
				t.Fatal("missing physical bypass or split route", out, b.routes)
			}
			switch mode {
			case "lost":
				b.tunIdx = 0
				if got := m.Sync(in); got.Error != "" || len(b.routes) != 1 || len(LoadAll(root)) != 0 || lease.Owner() != "" {
					t.Fatal("routes survived TUN loss", got, b.routes, lease.Owner())
				}
				b.tunIdx = 6
				if got := m.Sync(in); got.Error != "" || !got.SystemRouted {
					t.Fatal("TUN return", got)
				}
			case "gateway", "adapter", "retry":
				// The old /32 remains in the OS when the physical default changes.
				def := &b.routes[0]
				def.Gateway = netip.MustParseAddr("192.168.1.254")
				if mode == "adapter" {
					def.IfIndex, def.IfName = 2, "wlan"
				}
				if mode == "retry" {
					b.denyDelete = true
					if got := m.Sync(in); got.Error == "" || len(b.routes) != 4 {
						t.Fatal("failed withdrawal lost the old path", got, b.routes)
					}
					b.denyDelete, b.denyAdd = false, true
					m = NewManager(cfg)
					if got := m.Sync(in); got.Error == "" || len(b.routes) != 3 {
						t.Fatal("failed replacement went unnoticed", got, b.routes)
					}
					b.denyAdd = false
					m = NewManager(cfg)
				}
				if got := m.Sync(in); got.Error != "" || !got.SystemRouted || len(b.routes) != 4 {
					t.Fatal("lost peer bypass during link change", got, b.routes)
				}
				for _, r := range b.routes {
					if r.Prefix.Bits() == 32 && (r.Gateway != def.Gateway || r.IfIndex != def.IfIndex) {
						t.Fatal("peer still uses previous link", r)
					}
				}
			case "changed":
				b.routes[1].Gateway = netip.MustParseAddr("192.168.1.254")
				if got := m.Sync(in); got.Error != "" || len(b.routes) != 4 {
					t.Error("replaced foreign host route", got, b.routes)
				}
				if err := m.Clear(); err != nil || len(b.routes) != 2 || b.routes[1].Gateway.String() != "192.168.1.254" {
					t.Fatal("other application's host route deleted", err, b.routes)
				}
				return
			case "clear":
				b.denyDelete = true
				if err := m.Clear(); err == nil || len(LoadAll(root)) != 1 || lease.Owner() != "test" {
					t.Fatal("lost cleanup state or lease after failed clear", err)
				}
				b.denyDelete = false
			case "orphan", "restart":
				b.denySplit = true
				if err := CleanupAll(root, b); err == nil || len(LoadAll(root)) != 1 {
					t.Fatal("lost startup retry record", err)
				}
				b.denySplit = false
				if mode == "restart" {
					m = NewManager(cfg)
				} else {
					if err := CleanupAll(root, b); err != nil || len(b.routes) != 1 || len(LoadAll(root)) != 0 {
						t.Fatal("orphan cleanup retry", b.routes, err)
					}
					return
				}
			case "preconfigured", "journal-retry":
				// Changing to an already routed TUN may need no new kernel writes.
				// If the manager crashes now, its old interface can be reused.
				b.tunIdx, b.tunName = 7, "test7"
				for _, prefix := range []netip.Prefix{splitLow, splitHigh} {
					b.routes = append(b.routes, OSRoute{Prefix: prefix, IfIndex: 7, IfName: "test7", Metric: 15})
				}
				if mode == "journal-retry" {
					// Block journal writes during the switch, including for a privileged test process.
					if err := os.Rename(dir, dir+"-saved"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(dir, nil, 0600); err != nil {
						t.Fatal(err)
					}
					if got := m.Sync(in); got.Error == "" || len(b.routes) != 4 {
						t.Fatal("retired split journal write failure went unnoticed", got, b.routes)
					}
					if err := os.Remove(dir); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(dir+"-saved", dir); err != nil {
						t.Fatal(err)
					}
					b.denySplit = true // Only the journal write needs a retry.
				}
				if got := m.Sync(in); got.Error != "" || !got.SystemRouted || len(b.routes) != 4 {
					t.Fatal("switch to preconfigured adapter", got, b.routes)
				}
				b.denySplit = false
				b.routes = append(b.routes, OSRoute{Prefix: splitHigh, IfIndex: 6, IfName: "test6", Metric: 50})
				if err := CleanupAll(root, b); err != nil || len(b.routes) != 4 || b.routes[3].IfIndex != 6 {
					t.Fatal("crash cleanup reclaimed the retired adapter", err, b.routes)
				}
				return
			case "rebind":
				b.tunIdx, b.tunName, b.denySplit = 7, "test7", true
				if got := m.Sync(in); got.Error == "" || len(b.routes) != 4 {
					t.Fatal("old default lost on adapter change", got, b.routes)
				}
				b.denySplit = false
				if got := m.Sync(in); got.Error != "" || !got.SystemRouted || len(b.routes) != 4 {
					t.Fatal("adapter retry", got, b.routes)
				}
			case "remove":
				in.RemoteAddrs = nil
				b.denyDelete = true
				if got := m.Sync(in); got.Error == "" {
					t.Fatal("ignored obsolete bypass removal error")
				}
				b.denyDelete = false
				if got := m.Sync(in); got.Error != "" || len(b.routes) != 3 {
					t.Fatal("obsolete bypass retained", got, b.routes)
				}
			case "wake":
				b.routes = append(b.routes[:1], b.routes[2:]...)
				if got := m.Sync(in); got.Error != "" || len(b.routes) != 4 {
					t.Fatal("lost bypass after wake", got, b.routes)
				}
			}
			if err := m.Clear(); err != nil || lease.Owner() != "" || len(b.routes) != 1 || len(LoadAll(root)) != 0 {
				t.Fatal("clear did not restore physical routing", err, b.routes)
			}
		})
	}
}
