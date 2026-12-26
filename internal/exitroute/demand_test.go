package exitroute

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// countedRoutes records expensive lookups even when no routes change.
type countedRoutes struct {
	*fakeBackend
	scans int
}

// ListIPv4Routes counts each kernel table read.
func (b *countedRoutes) ListIPv4Routes() ([]OSRoute, error) {
	b.scans++
	return b.fakeBackend.ListIPv4Routes()
}

// routeFixture builds an isolated physical path and a selected exit.
func routeFixture() (*countedRoutes, SyncInput) {
	b := &countedRoutes{fakeBackend: &fakeBackend{tunIdx: 2, tunName: "test", tunIP: netip.MustParseAddr("192.0.2.1"), routes: []OSRoute{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), IfIndex: 1, IfName: "lan"}}}}
	return b, SyncInput{Active: true, AutoRoute: true, Privileged: true, ExitPeerOnline: true, TUNPrefix: netip.PrefixFrom(b.tunIP, 24), ConfiguredExits: []string{"test"}, PeerURIs: []string{"tcp://relay.example:1234"}}
}

// TestSharedLookupDeadline checks coalescing and a single budget across hosts.
func TestSharedLookupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, in := routeFixture()
		in.PeerURIs = append(in.PeerURIs, in.PeerURIs[0], "tcp://second.example:1234")
		calls := 0
		release := make(chan struct{})
		defer close(release)
		m := NewManager(ManagerConfig{Backend: b, Resolve: func(string) ([]netip.Addr, error) {
			calls++
			if calls == 1 {
				time.Sleep(1500 * time.Millisecond)
			} else {
				<-release
			}
			return nil, nil
		}})
		start := time.Now()
		done := make(chan SyncOutput, 2)
		go func() { done <- m.Sync(in) }()
		synctest.Wait()
		go func() { done <- m.Sync(in) }()
		<-done
		<-done
		synctest.Wait()
		if time.Since(start) != 2*time.Second || calls != 2 || len(b.calls) != 1 {
			t.Fatalf("elapsed=%v calls=%d writes=%d", time.Since(start), calls, len(b.calls))
		}
	})
}

// TestIdleExitDoesNoIO checks that an idle manager leaves a later journal alone.
func TestIdleExitDoesNoIO(t *testing.T) {
	b, in := routeFixture()
	dir := t.TempDir()
	m := NewManager(ManagerConfig{Backend: b, Dir: dir})
	path := filepath.Join(dir, stateFileName)
	if err := os.WriteFile(path, []byte("unowned"), 0600); err != nil {
		t.Fatal(err)
	}
	in.ConfiguredExits = nil
	for range 100 {
		m.Sync(in)
		m.Sync(SyncInput{})
		if err := m.Clear(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); err != nil || b.scans != 0 || len(b.calls) != 0 {
		t.Fatalf("idle scans=%d calls=%d journal=%v", b.scans, len(b.calls), err)
	}
}

// TestClearSupersedesLookup prevents late DNS results from reinstalling a withdrawn exit.
func TestClearSupersedesLookup(t *testing.T) {
	b, in := routeFixture()
	started, release := make(chan struct{}), make(chan struct{})
	m := NewManager(ManagerConfig{Backend: b, Resolve: func(string) ([]netip.Addr, error) {
		close(started)
		<-release
		return []netip.Addr{netip.MustParseAddr("203.0.113.1")}, nil
	}})
	done := make(chan SyncOutput, 1)
	go func() { done <- m.Sync(in) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("missing lookup")
	}
	cleared := make(chan error, 1)
	go func() { cleared <- m.Clear() }()
	select {
	case err := <-cleared:
		close(release)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("Clear blocked on DNS")
	}
	if out := <-done; out.SystemRouted || len(b.calls) != 0 {
		t.Fatal("late DNS reactivated routes")
	}
}

// TestNegativeCacheBoundsStaleBypass checks retry suppression and eventual expiry.
func TestNegativeCacheBoundsStaleBypass(t *testing.T) {
	b, in := routeFixture()
	now := time.Now()
	calls := 0
	m := NewManager(ManagerConfig{Backend: b, Now: func() time.Time { return now }, Resolve: func(string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{netip.MustParseAddr("203.0.113.1")}, nil
		}
		return nil, nil
	}})
	m.Sync(in)
	now = now.Add(5 * time.Minute)
	for range 20 {
		m.Sync(in)
	}
	if calls != 2 || len(b.routes) != 4 {
		t.Fatalf("retry storm or lost grace: calls=%d routes=%d", calls, len(b.routes))
	}
	now = now.Add(time.Hour)
	m.Sync(in)
	if calls != 3 || len(b.routes) != 3 {
		t.Fatal("expired DNS answer still bypasses exit")
	}
}
