package exitroute

import (
	"context"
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

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// DefaultOfflineGrace is how long an active exit route stays installed after
// the selected exit peer goes offline before failing open.
const DefaultOfflineGrace = 8 * time.Second

const (
	stateFileName    = "exitroute.json"
	resolveCacheTTL  = 5 * time.Minute
	resolveCallLimit = 2 * time.Second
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
	addrs []netip.Addr
	at    time.Time
}

// Manager inspects and reconciles split default routes and underlay bypasses
// for one network. Safe for concurrent use across worker and API goroutines.
type Manager struct {
	mu        sync.Mutex
	backend   Backend
	lease     Lease
	networkID string
	statePath string
	grace     time.Duration
	now       func() time.Time
	resolve   func(string) ([]netip.Addr, error)

	installedSplit bool
	tunIfIndex     int
	tunIfName      string
	tunIP          netip.Addr
	bypasses       []BypassRoute
	offlineSince   time.Time
	resolved       map[string]cachedResolve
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
	if cfg.Resolve == nil {
		cfg.Resolve = defaultResolve
	}
	statePath := ""
	if cfg.Dir != "" {
		statePath = filepath.Join(cfg.Dir, stateFileName)
	}
	return &Manager{
		backend:   cfg.Backend,
		lease:     cfg.Lease,
		networkID: cfg.NetworkID,
		statePath: statePath,
		grace:     cfg.OfflineGrace,
		now:       cfg.Now,
		resolve:   cfg.Resolve,
		resolved:  map[string]cachedResolve{},
	}
}

func defaultResolve(host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), resolveCallLimit)
	defer cancel()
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

	shouldManage := in.Active && !in.Mini && !in.NoTUN && len(in.ConfiguredExits) > 0 && in.AutoRoute && in.Privileged
	if !shouldManage {
		if err := m.clearLocked(); err != nil {
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		if listErr != nil {
			return SyncOutput{Error: listErr.Error()}
		}
		if routes2, err := m.backend.ListIPv4Routes(); err == nil {
			ev = Evaluate(routes2, tunIdx)
			ipv6Bypassed = ev.SystemRouted && tunIdx > 0 && m.backend.HasNonTUNIPv6Default(tunIdx)
		}
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
	}

	now := m.now()
	if !in.ExitPeerOnline {
		if m.installedSplit {
			if m.offlineSince.IsZero() {
				m.offlineSince = now
			}
			if now.Sub(m.offlineSince) < m.grace {
				return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
			}
		}
		if err := m.clearLocked(); err != nil {
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		if routes2, err := m.backend.ListIPv4Routes(); err == nil {
			ev = Evaluate(routes2, tunIdx)
			ipv6Bypassed = ev.SystemRouted && tunIdx > 0 && m.backend.HasNonTUNIPv6Default(tunIdx)
		}
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
	}

	m.offlineSince = time.Time{}

	if m.lease != nil && !m.lease.Acquire(m.networkID) {
		_ = m.clearLocked()
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Conflict: true}
	}

	if listErr != nil {
		return SyncOutput{Error: listErr.Error()}
	}
	if !tunOK || tunIdx <= 0 || !ev.HasPhysDefault {
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
	}

	// If the TUN interface changed (core restart), withdraw the old split route first.
	if m.installedSplit && (m.tunIfIndex != tunIdx || m.tunIfName != tunName || m.tunIP != in.TUNPrefix.Addr()) {
		_ = m.backend.DelSplitDefault(m.tunIfIndex, m.tunIfName, m.tunIP)
		m.installedSplit = false
	}

	// Compute desired underlay /32 bypass routes.
	wantBypasses := m.planBypasses(routes, tunIdx, in.TUNPrefix, ev, in.PeerURIs, in.RemoteAddrs, now)
	if err := m.reconcileBypasses(wantBypasses); err != nil {
		return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
	}

	if !m.installedSplit || !ev.SystemRouted {
		m.tunIfIndex, m.tunIfName, m.tunIP = tunIdx, tunName, in.TUNPrefix.Addr()
		if err := m.persist(); err != nil {
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		if err := m.backend.AddSplitDefault(tunIdx, tunName, m.tunIP); err != nil {
			return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		m.installedSplit = true
		if err := m.persist(); err != nil {
			return SyncOutput{SystemRouted: true, IPv6Bypassed: ipv6Bypassed, Error: err.Error()}
		}
		if routes2, err := m.backend.ListIPv4Routes(); err == nil {
			ev = Evaluate(routes2, tunIdx)
			ipv6Bypassed = ev.SystemRouted && m.backend.HasNonTUNIPv6Default(tunIdx)
		} else {
			ev.SystemRouted = true
		}
	}

	return SyncOutput{SystemRouted: ev.SystemRouted, IPv6Bypassed: ipv6Bypassed}
}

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
		c, ok := m.resolved[host]
		if !ok || now.Sub(c.at) >= resolveCacheTTL {
			if addrs, err := m.resolve(host); err == nil && len(addrs) > 0 {
				c = cachedResolve{addrs: addrs, at: now}
				m.resolved[host] = c
			} else if !ok {
				return
			}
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
		// Resolve configured peer hostnames while not yet routed through TUN,
		// or refresh cached entries when TTL expires.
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

func (m *Manager) reconcileBypasses(want []BypassRoute) error {
	if slices.Equal(m.bypasses, want) {
		return nil
	}
	// Remove obsolete or changed-gateway bypass routes.
	for _, cur := range m.bypasses {
		if !slices.Contains(want, cur) {
			if dst, err := netip.ParseAddr(cur.Dst); err == nil {
				gw, _ := netip.ParseAddr(cur.Gateway)
				_ = m.backend.DelBypassHost(dst, gw, cur.IfIndex, cur.IfName)
			}
		}
	}
	// Persist before adding new routes so crash recovery always sees them.
	next := slices.Clone(want)
	prev := m.bypasses
	m.bypasses = next
	if err := m.persist(); err != nil {
		m.bypasses = prev
		return err
	}
	for _, w := range want {
		if !slices.Contains(prev, w) {
			dst, err := netip.ParseAddr(w.Dst)
			if err != nil {
				continue
			}
			gw, _ := netip.ParseAddr(w.Gateway)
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
	return m.clearLocked()
}

func (m *Manager) clearLocked() error {
	var firstErr error
	if m.backend != nil {
		if m.installedSplit {
			if err := m.backend.DelSplitDefault(m.tunIfIndex, m.tunIfName, m.tunIP); err != nil {
				firstErr = err
			}
		}
		for _, b := range m.bypasses {
			if dst, err := netip.ParseAddr(b.Dst); err == nil {
				gw, _ := netip.ParseAddr(b.Gateway)
				if err := m.backend.DelBypassHost(dst, gw, b.IfIndex, b.IfName); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	m.installedSplit = false
	m.tunIfIndex = 0
	m.tunIfName = ""
	m.tunIP = netip.Addr{}
	m.bypasses = nil
	m.offlineSince = time.Time{}
	if m.statePath != "" {
		_ = os.Remove(m.statePath)
	}
	if m.lease != nil {
		m.lease.Release(m.networkID)
	}
	return firstErr
}

func (m *Manager) persist() error {
	if m.statePath == "" {
		return nil
	}
	if !m.installedSplit && len(m.bypasses) == 0 {
		_ = os.Remove(m.statePath)
		return nil
	}
	tunIP := ""
	if m.tunIP.IsValid() {
		tunIP = m.tunIP.String()
	}
	return fsutil.WriteJSON(m.statePath, PersistedState{
		NetworkID:      m.networkID,
		TUNIfIndex:     m.tunIfIndex,
		TUNIfName:      m.tunIfName,
		TUNIP:          tunIP,
		SplitInstalled: m.installedSplit,
		Bypasses:       m.bypasses,
	})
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
		}
		_ = os.Remove(p)
	}
	if len(errs) > 0 {
		return fmt.Errorf("exitroute cleanup: %s", strings.Join(errs, "; "))
	}
	return nil
}
