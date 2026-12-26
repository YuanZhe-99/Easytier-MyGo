package exitroute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// DefaultOfflineGrace is how long an active exit route stays installed after
// the selected exit peer goes offline before failing open.
const DefaultOfflineGrace = 8 * time.Second

const (
	stateFileName      = "exitroute.json"
	resolveCacheTTL    = 5 * time.Minute
	resolveNegativeTTL = 30 * time.Second
	resolveStaleGrace  = time.Minute
	resolveCallLimit   = 2 * time.Second
)

// Lease coordinates single-network ownership of host exit routes across the
// daemon.
type Lease interface {
	Acquire(networkID string) bool
	Release(networkID string)
	Owner() string
}

// SyncInput describes the current state of one network for exit-route
// inspection and management.
type SyncInput struct {
	Active          bool
	Mini            bool
	NoTUN           bool
	Privileged      bool
	AutoRoute       bool
	TUNPrefix       netip.Prefix
	ConfiguredExits []string
	ExitPeerOnline  bool
	PeerURIs        []string
	RemoteAddrs     []string
}

// SyncOutput reports the observed OS routing state and any management outcome.
type SyncOutput struct {
	SystemRouted bool
	IPv6Bypassed bool
	Conflict     bool
	Error        string
}

type cachedResolve struct {
	addrs          []netip.Addr
	retry, expires time.Time
}

// Manager inspects and reconciles split default routes and underlay bypasses
// for one network. Safe for concurrent use across worker and API goroutines.
type Manager struct {
	mu              sync.Mutex
	backend         Backend
	lease           Lease
	networkID       string
	statePath       string
	stateErr        error
	journal, leased bool
	generation      uint64
	lookup          *lookupBatch
	lookupSlot      chan struct{}
	grace           time.Duration
	now             func() time.Time
	resolve         func(string) ([]netip.Addr, error)

	installedSplit    bool
	splitJournalDirty bool // The old split was removed. Retry only the journal update.
	tunIfIndex        int
	tunIfName         string
	tunIP             netip.Addr
	bypasses          []BypassRoute
	offlineSince      time.Time
	resolved          map[string]cachedResolve
}

// ManagerConfig configures a per-network exit-route Manager.
type ManagerConfig struct {
	NetworkID    string
	Dir          string
	Backend      Backend
	Lease        Lease
	OfflineGrace time.Duration
	Now          func() time.Time
	Resolve      func(string) ([]netip.Addr, error)
}

// NewManager creates a Manager for one network.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.OfflineGrace <= 0 {
		cfg.OfflineGrace = DefaultOfflineGrace
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	statePath := ""
	if cfg.Dir != "" {
		statePath = filepath.Join(cfg.Dir, stateFileName)
	}
	m := &Manager{
		backend:    cfg.Backend,
		lease:      cfg.Lease,
		networkID:  cfg.NetworkID,
		statePath:  statePath,
		grace:      cfg.OfflineGrace,
		now:        cfg.Now,
		resolve:    cfg.Resolve,
		lookupSlot: make(chan struct{}, 1),
		resolved:   map[string]cachedResolve{},
	}
	// A previous manager or startup cleanup may have been denied by the OS.
	if err := m.loadStateLocked(); err != nil {
		m.stateErr = err
	}
	return m
}

// loadStateLocked reads and validates the durable route journal.
// Side effects: updates the manager's owned route set after a successful read.
// Notes: an unreadable journal is returned to the caller so it cannot be overwritten by reconciliation.
func (m *Manager) loadStateLocked() error {
	if m.statePath == "" || m.backend == nil {
		return nil
	}
	var st PersistedState
	ok, err := fsutil.ReadJSON(m.statePath, &st)
	if err != nil {
		return fmt.Errorf("read exitroute state: %w", err)
	}
	if !ok {
		return nil
	}
	if st.NetworkID != m.networkID {
		return fmt.Errorf("exitroute state belongs to another network")
	}
	if st.SplitInstalled {
		if st.TUNIfIndex <= 0 || st.TUNIfName == "" {
			return fmt.Errorf("exitroute state has an invalid TUN identity")
		}
		var parseErr error
		m.tunIP, parseErr = netip.ParseAddr(st.TUNIP)
		if parseErr != nil || !m.tunIP.Is4() {
			return fmt.Errorf("exitroute state has an invalid TUN address")
		}
	} else {
		m.tunIP = netip.Addr{}
	}
	for _, b := range st.Bypasses {
		dst, parseErr := netip.ParseAddr(b.Dst)
		if parseErr != nil || !dst.Is4() || b.IfIndex <= 0 {
			return fmt.Errorf("exitroute state has an invalid bypass")
		}
		if b.Gateway != "" {
			gw, parseErr := netip.ParseAddr(b.Gateway)
			if parseErr != nil || !gw.Is4() {
				return fmt.Errorf("exitroute state has an invalid bypass gateway")
			}
		}
	}
	m.installedSplit, m.tunIfIndex, m.tunIfName = st.SplitInstalled, st.TUNIfIndex, st.TUNIfName
	m.bypasses = slices.Clone(st.Bypasses)
	m.journal = true
	m.leased = m.lease != nil && m.lease.Owner() == m.networkID
	return nil
}

// defaultResolve shares the batch deadline across all configured hosts.
func defaultResolve(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip); ok {
			a = a.Unmap()
			if a.Is4() {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// Sync inspects the OS routing table and, when enabled and permitted,
// installs, updates, or withdraws managed exit routes.
func (m *Manager) Sync(in SyncInput) SyncOutput {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend == nil {
		return SyncOutput{}
	}
	if m.stateErr != nil {
		if err := m.loadStateLocked(); err != nil {
			return SyncOutput{Error: err.Error()}
		}
		m.stateErr = nil
	}

	m.generation++
	inspect := in.Active && !in.Mini && !in.NoTUN && len(in.ConfiguredExits) > 0
	manage := inspect && in.AutoRoute && in.Privileged
	if !manage || !in.ExitPeerOnline {
		m.cancelLookup()
		keep := false
		if manage && m.installedSplit {
			now := m.now()
			if m.offlineSince.IsZero() {
				m.offlineSince = now
			}
			keep = now.Sub(m.offlineSince) < m.grace
		}
		if !keep {
			if err := m.clearLocked(); err != nil {
				return SyncOutput{Error: err.Error()}
			}
		}
		if !inspect {
			return SyncOutput{}
		}
	} else {
		m.offlineSince = time.Time{}
		// Avoid resolving for an already occupied lease. Acquire after DNS so
		// authorization is current even when the selection changed mid-lookup.
		if m.lease != nil {
			if owner := m.lease.Owner(); owner != "" && owner != m.networkID {
				return m.conflictLocked()
			}
		}
		if !in.TUNPrefix.IsValid() {
			m.cancelLookup()
		} else if !m.refreshHosts(in.PeerURIs) {
			return SyncOutput{}
		}
		if m.lease != nil {
			if !m.lease.Acquire(m.networkID) {
				return m.conflictLocked()
			}
			m.leased = true
		}
	}

	var tunIdx int
	var tunName string
	var tunOK bool
	if in.TUNPrefix.IsValid() && in.TUNPrefix.Addr().IsValid() {
		tunIdx, tunName, tunOK = m.backend.FindTUN(in.TUNPrefix.Addr())
	}

	routes, listErr := m.backend.ListIPv4Routes()
	var ev Evaluation
	if listErr == nil {
		ev = Evaluate(routes, tunIdx)
	}
	ipv6Bypassed := ev.SystemRouted && tunIdx > 0 && m.backend.HasNonTUNIPv6Default(tunIdx)

	if listErr != nil {
		return SyncOutput{Error: listErr.Error()}
	}
	if !manage || !in.ExitPeerOnline {
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
	}
	if !tunOK || tunIdx <= 0 || !ev.HasPhysDefault {
		if err := m.clearLocked(); err != nil {
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		return SyncOutput{SystemRouted: false, IPv6Bypassed: false}
	}
	// If the TUN interface changed (core restart), withdraw the old split route first.
	if m.installedSplit && (m.tunIfIndex != tunIdx || m.tunIfName != tunName || m.tunIP != in.TUNPrefix.Addr()) {
		if err := m.backend.DelSplitDefault(m.tunIfIndex, m.tunIfName, m.tunIP); err != nil {
			return SyncOutput{Error: err.Error()}
		}
		m.installedSplit = false
		m.tunIfIndex, m.tunIfName, m.tunIP = 0, "", netip.Addr{}
		m.splitJournalDirty = true
	}
	// A preconfigured replacement TUN may need no further writes. Retire the
	// old pair now so crash cleanup cannot reclaim a reused interface.
	if m.splitJournalDirty {
		if err := m.persist(); err != nil {
			return SyncOutput{Error: err.Error()}
		}
		m.splitJournalDirty = false
		fresh, err := m.backend.ListIPv4Routes()
		if err != nil {
			return SyncOutput{Error: err.Error()}
		}
		routes = fresh
		ev = Evaluate(routes, tunIdx)
		ipv6Bypassed = ev.SystemRouted && tunIdx > 0 && m.backend.HasNonTUNIPv6Default(tunIdx)
	}
	// The backend owns both halves as a pair. Repairing our own partial pair
	// is safe, but completing somebody else's would claim their existing /1.
	if !ev.SystemRouted && (ev.SplitConflict || !m.installedSplit && slices.ContainsFunc(routes, func(r OSRoute) bool {
		return r.Prefix == splitLow || r.Prefix == splitHigh
	})) {
		return SyncOutput{Conflict: true}
	}

	// Compute desired underlay /32 bypass routes.
	wantBypasses := m.planBypasses(routes, tunIdx, in.TUNPrefix, ev, in.PeerURIs, in.RemoteAddrs, m.now())
	if err := m.reconcileBypasses(routes, wantBypasses); err != nil {
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
	}

	if !ev.SystemRouted {
		m.tunIfIndex, m.tunIfName, m.tunIP = tunIdx, tunName, in.TUNPrefix.Addr()
		// Record both halves before the first OS call. The backend may install only one.
		previous := m.installedSplit
		m.installedSplit = true
		if err := m.persist(); err != nil {
			m.installedSplit = previous
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		if err := m.backend.AddSplitDefault(tunIdx, tunName, m.tunIP); err != nil {
			return SyncOutput{Error: errors.Join(err, m.clearLocked()).Error()}
		}
		if routes2, err := m.backend.ListIPv4Routes(); err == nil {
			ev = Evaluate(routes2, tunIdx)
			ipv6Bypassed = ev.SystemRouted && m.backend.HasNonTUNIPv6Default(tunIdx)
		} else {
			return SyncOutput{Error: err.Error()}
		}
	}

	return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
}

// planBypasses projects literals and unexpired cached answers onto the live table.
func (m *Manager) planBypasses(routes []OSRoute, tunIdx int, tunPrefix netip.Prefix, ev Evaluation, peerURIs, remoteAddrs []string, now time.Time) []BypassRoute {
	seen := map[netip.Addr]struct{}{}
	addHost := func(raw string, allowDNS bool) {
		host := ExtractHost(raw)
		if host == "" {
			return
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			addr = addr.Unmap()
			if NeedsBypass(routes, addr, tunIdx, tunPrefix) {
				seen[addr] = struct{}{}
			}
			return
		}
		if !allowDNS {
			return
		}
		c := m.resolved[strings.ToLower(host)]
		if !now.Before(c.expires) {
			return
		}
		for _, a := range c.addrs {
			if NeedsBypass(routes, a, tunIdx, tunPrefix) {
				seen[a] = struct{}{}
			}
		}
	}

	for _, r := range remoteAddrs {
		addHost(r, false)
	}
	for _, u := range peerURIs {
		addHost(u, true)
	}

	gwStr := ""
	if ev.PhysGateway.IsValid() {
		gwStr = ev.PhysGateway.String()
	}
	var out []BypassRoute
	for ip := range seen {
		out = append(out, BypassRoute{
			Dst:     ip.String(),
			Gateway: gwStr,
			IfIndex: ev.PhysIfIndex,
			IfName:  ev.PhysIfName,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dst < out[j].Dst })
	return out
}

// matches checks a live host route against the recorded path for its destination.
// Some backends expose only the interface index.
func (b BypassRoute) matches(r OSRoute) bool {
	gw, _ := netip.ParseAddr(b.Gateway)
	return r.IfIndex == b.IfIndex && r.Gateway == gw && (r.IfName == "" || r.IfName == b.IfName)
}

// reconcileBypasses journals owned routes and compares them with the live table on every wake.
func (m *Manager) reconcileBypasses(routes []OSRoute, want []BypassRoute) error {
	live := make(map[string][]OSRoute)
	for _, r := range routes {
		if r.Prefix.Bits() == 32 {
			ip := r.Prefix.Addr().String()
			live[ip] = append(live[ip], r)
		}
	}
	// Compare against the previous path. A default gateway change leaves our
	// old /32 in place, and we must replace it in this same pass.
	owned := make(map[string]BypassRoute, len(m.bypasses))
	for _, b := range m.bypasses {
		owned[b.Dst] = b
	}
	want = slices.DeleteFunc(want, func(w BypassRoute) bool {
		paths := live[w.Dst]
		if len(paths) == 0 {
			return false
		}
		prev, ok := owned[w.Dst]
		// A second path may already use the new gateway. Do not adopt it.
		return !ok || len(paths) != 1 || !prev.matches(paths[0])
	})
	// Remove obsolete or changed-gateway bypass routes.
	for _, cur := range m.bypasses {
		if slices.Contains(want, cur) || !slices.ContainsFunc(live[cur.Dst], cur.matches) {
			continue
		}
		if dst, err := netip.ParseAddr(cur.Dst); err == nil {
			gw, _ := netip.ParseAddr(cur.Gateway)
			if err := m.backend.DelBypassHost(dst, gw, cur.IfIndex, cur.IfName); err != nil {
				return err
			}
		}
	}
	// Persist before adding new routes so crash recovery always sees them.
	prev := m.bypasses
	if !slices.Equal(prev, want) {
		m.bypasses = want
		if err := m.persist(); err != nil {
			m.bypasses = prev
			return err
		}
	}
	for _, w := range want {
		gw, _ := netip.ParseAddr(w.Gateway)
		if !slices.ContainsFunc(live[w.Dst], w.matches) {
			dst, err := netip.ParseAddr(w.Dst)
			if err != nil {
				continue
			}
			if err := m.backend.AddBypassHost(dst, gw, w.IfIndex, w.IfName); err != nil {
				return err
			}
		}
	}
	return nil
}

// Clear withdraws any installed split default routes and bypass routes,
// removes the persisted state file, and releases the exit-route lease.
func (m *Manager) Clear() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	m.cancelLookup()
	if m.stateErr != nil {
		if err := m.loadStateLocked(); err != nil {
			return err
		}
		m.stateErr = nil
	}
	return m.clearLocked()
}

// conflictLocked withdraws this manager's routes when another exit takes priority.
func (m *Manager) conflictLocked() SyncOutput {
	m.cancelLookup()
	out := SyncOutput{Conflict: true}
	if err := m.clearLocked(); err != nil {
		out.Error = err.Error()
	}
	return out
}

// clearLocked retains the journal and lease if any change could not be undone.
func (m *Manager) clearLocked() error {
	if !m.installedSplit && len(m.bypasses) == 0 && !m.journal && !m.leased && !m.splitJournalDirty {
		return nil
	}
	if m.backend != nil {
		if m.installedSplit {
			if err := m.backend.DelSplitDefault(m.tunIfIndex, m.tunIfName, m.tunIP); err != nil {
				return err
			}
			m.installedSplit = false
		}
		for len(m.bypasses) > 0 {
			b := m.bypasses[0]
			if dst, err := netip.ParseAddr(b.Dst); err == nil {
				gw, _ := netip.ParseAddr(b.Gateway)
				if err := m.backend.DelBypassHost(dst, gw, b.IfIndex, b.IfName); err != nil {
					return errors.Join(err, m.persist())
				}
			}
			m.bypasses = m.bypasses[1:]
		}
	}
	m.installedSplit = false
	m.tunIfIndex = 0
	m.tunIfName = ""
	m.tunIP = netip.Addr{}
	m.bypasses = nil
	m.offlineSince = time.Time{}
	if err := m.persist(); err != nil {
		return err
	}
	m.splitJournalDirty = false
	if m.leased {
		m.lease.Release(m.networkID)
		m.leased = false
	}
	return nil
}

// persist saves the intended route set before installation, or forgets a completed cleanup.
func (m *Manager) persist() error {
	if m.statePath == "" {
		return nil
	}
	if !m.installedSplit && len(m.bypasses) == 0 {
		if !m.journal {
			return nil
		}
		if err := os.Remove(m.statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		m.journal = false
		return nil
	}
	tunIP := ""
	if m.tunIP.IsValid() {
		tunIP = m.tunIP.String()
	}
	err := fsutil.WriteJSON(m.statePath, PersistedState{
		NetworkID:      m.networkID,
		TUNIfIndex:     m.tunIfIndex,
		TUNIfName:      m.tunIfName,
		TUNIP:          tunIP,
		SplitInstalled: m.installedSplit,
		Bypasses:       m.bypasses,
	})
	if err == nil {
		m.journal = true
	}
	return err
}

// LoadAll reads all persisted <runDir>/*/exitroute.json records without
// removing them (used when uninstall --purge will delete StateDir before
// route cleanup runs).
func LoadAll(runDir string) []PersistedState {
	if runDir == "" {
		return nil
	}
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return nil
	}
	var out []PersistedState
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		p := filepath.Join(runDir, de.Name(), stateFileName)
		var st PersistedState
		if ok, err := fsutil.ReadJSON(p, &st); ok && err == nil {
			out = append(out, st)
		}
	}
	return out
}

// CleanupStates removes OS routes recorded in states via backend b.
func CleanupStates(states []PersistedState, b Backend) error {
	if b == nil || len(states) == 0 {
		return nil
	}
	var errs []string
	for _, st := range states {
		if st.SplitInstalled {
			tunIP, _ := netip.ParseAddr(st.TUNIP)
			if err := b.DelSplitDefault(st.TUNIfIndex, st.TUNIfName, tunIP); err != nil {
				errs = append(errs, fmt.Sprintf("%s split: %v", st.NetworkID, err))
			}
		}
		for _, br := range st.Bypasses {
			if dst, err := netip.ParseAddr(br.Dst); err == nil {
				gw, _ := netip.ParseAddr(br.Gateway)
				if err := b.DelBypassHost(dst, gw, br.IfIndex, br.IfName); err != nil {
					errs = append(errs, fmt.Sprintf("%s bypass %s: %v", st.NetworkID, br.Dst, err))
				}
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("exitroute cleanup: %s", strings.Join(errs, "; "))
	}
	return nil
}

// CleanupAll scans <runDir>/*/exitroute.json and removes any leftover OS
// routes left by an earlier process crash.
func CleanupAll(runDir string, b Backend) error {
	if b == nil || runDir == "" {
		return nil
	}
	entries, err := os.ReadDir(runDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var errs []string
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		p := filepath.Join(runDir, de.Name(), stateFileName)
		var st PersistedState
		ok, err := fsutil.ReadJSON(p, &st)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if !ok {
			continue
		}
		if err := CleanupStates([]PersistedState{st}, b); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("exitroute cleanup: %s", strings.Join(errs, "; "))
	}
	return nil
}
