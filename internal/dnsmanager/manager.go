package dnsmanager

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Settings are the user's DNS choices (persisted in <state>/dns/settings.json).
type Settings struct {
	// Off turns MyGo DNS off: EasyTier's own MagicDNS keeps its documents'
	// behavior and nothing is routed to this resolver.
	Off bool `json:"off,omitempty"`
	// All sends every DNS query of this computer to the resolver, which
	// forwards what is not ours ("handle all DNS"); off routes only our
	// zones.
	All bool `json:"all,omitempty"`
	// Upstreams replace this computer's DNS servers for forwarded names
	// ("ip" or "ip:port"); empty uses the computer's own. Kept for backward
	// compatibility with pre-0.6.2 configs; new callers use UpstreamList.
	Upstreams []string `json:"upstreams,omitempty"`
	// UpstreamList is the ordered list of upstream DNS entries (the dynamic
	// "system" placeholder and custom UDP/TCP/DoT/DoH servers with direct or
	// exit-node routing). Empty defaults to [system] (or legacy Upstreams).
	UpstreamList []UpstreamEntry `json:"upstream_list,omitempty"`
	// UpstreamStrategy chooses how UpstreamList is queried: "fallback"
	// (default, ordered with 300 ms stagger), "strict" (strict sequential),
	// "parallel" (concurrent race), or "fastest" (adaptive lowest RTT).
	UpstreamStrategy UpstreamStrategy `json:"upstream_strategy,omitempty"`
	// Rules send names under a suffix to their own servers.
	Rules []ForwardRule `json:"rules,omitempty"`
	// Aliases are names of the user's own under mygo.internal, each
	// pointing at another name (alias → target), answered as a CNAME with
	// the target's addresses. A network's own name wins over an alias.
	Aliases map[string]string `json:"aliases,omitempty"`
	// TailnetUpstream is the Tailscale network whose global DNS servers
	// answer all other names while it runs ("": this computer's servers;
	// off by default, PLAN.md D5).
	TailnetUpstream string `json:"tailnet_upstream,omitempty"`
}

// Validate checks addresses, upstream entries, strategies, and suffixes.
func (s Settings) Validate() error {
	if !ValidStrategy(s.UpstreamStrategy) {
		return fmt.Errorf("unknown DNS query strategy %q", s.UpstreamStrategy)
	}
	if err := ValidateUpstreamList(s.UpstreamList); err != nil {
		return err
	}
	for _, u := range s.Upstreams {
		if _, err := ParseUpstream(u); err != nil {
			return err
		}
	}
	for _, r := range s.Rules {
		if !ValidZone(r.Suffix) {
			return fmt.Errorf("%q is not a domain", r.Suffix)
		}
		if InZone(Canonical(r.Suffix), Zone) {
			return fmt.Errorf("%s names are always answered by EasyTier MyGo", Zone)
		}
		if len(r.Servers) == 0 {
			return fmt.Errorf("the rule for %s has no server", r.Suffix)
		}
		for _, sv := range r.Servers {
			if _, ok := ParseServer(sv); !ok {
				return fmt.Errorf("%q is not a DNS server address", sv)
			}
		}
	}
	for alias, target := range s.Aliases {
		a, t := Canonical(alias), Canonical(target)
		if !ValidZone(a) || !InZone(a, Zone) || a == Zone {
			return fmt.Errorf("an alias is a name under %s, not %q", Zone, alias)
		}
		if !ValidZone(t) || t == a {
			return fmt.Errorf("%q is not a name the alias %s can point at", target, alias)
		}
	}
	return nil
}

// canonicalAliases lower-cases aliases and their targets.
func canonicalAliases(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for a, t := range in {
		out[Canonical(a)] = Canonical(t)
	}
	return out
}

// State is what the resolver does now.
type State string

const (
	StateOff         State = "off"         // the user turned MyGo DNS off
	StateIdle        State = "idle"        // on, but no network is running
	StateActive      State = "active"      // answering and routed
	StateUnavailable State = "unavailable" // this daemon cannot change system DNS (no privileges)
	StateUnsupported State = "unsupported" // this computer's DNS setup cannot be routed
	StateFailed      State = "failed"      // routing or serving failed (Error)
)

// Pause says why every other name is not routed to the resolver although
// "handle all DNS" is on: the names then go to this computer's servers as
// they would without MyGo DNS, instead of failing for the whole computer.
type Pause string

const (
	PauseNone Pause = ""
	// PauseUnreachable: this computer's lookups did not reach the resolver
	// (another VPN or a firewall may hold DNS).
	PauseUnreachable Pause = "unreachable"
	// PauseNoAnswer: the servers that answer other names did not answer.
	PauseNoAnswer Pause = "no-answer"
	// PauseLoop: forwarding to upstream looped back into this resolver
	// (another VPN or DNS proxy may be forwarding through system DNS).
	PauseLoop Pause = "loop"
)

// NetworkInfo is one running network's part of the names.
type NetworkInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Zone  string `json:"zone"`
	// LabelAuto: the zone's label follows the network's name (no label of
	// the user's).
	LabelAuto  bool   `json:"label_auto,omitempty"`
	LegacyZone string `json:"legacy_zone,omitempty"`
	NoTUN      bool   `json:"no_tun,omitempty"`
	Records    int    `json:"records"`
	// Tailnet is a Tailscale network's DNS: the suffixes it answers or
	// forwards, its global servers, and whether its own tailscaled
	// forwards (userspace mode).
	Tailnet *TailnetInfo `json:"tailnet,omitempty"`
}

// TailnetInfo is a tailnet's part of MyGo DNS.
type TailnetInfo struct {
	Routes      []SplitRoute `json:"routes,omitempty"`
	Resolvers   []string     `json:"resolvers,omitempty"`
	ViaInstance bool         `json:"via_instance,omitempty"`
}

// QueryLog is one recent query (in memory only).
type QueryLog struct {
	Time           time.Time `json:"time"`
	Name           string    `json:"name"`
	Type           string    `json:"type"`
	Rule           Rule      `json:"rule"`
	Suffix         string    `json:"suffix,omitempty"`
	Upstream       string    `json:"upstream,omitempty"`
	Network        string    `json:"network,omitempty"`
	DirectFallback bool      `json:"direct_fallback,omitempty"`
	RCode          string    `json:"rcode"`
	Answers        []string  `json:"answers,omitempty"`
	MS             float64   `json:"ms"`
}

// Status describes MyGo DNS for clients.
type Status struct {
	Settings Settings `json:"settings"`
	State    State    `json:"state"`
	Error    string   `json:"error,omitempty"`
	// AllPaused: "handle all DNS" is on but other names are not routed
	// here now, and why (checked again at every retry or network change).
	AllPaused Pause    `json:"all_paused,omitempty"`
	System    string   `json:"system,omitempty"`
	Listen    string   `json:"listen,omitempty"`
	Zones     []string `json:"zones,omitempty"`
	// Upstreams are the flattened effective upstream addresses for display
	// and compatibility with older clients.
	Upstreams []string `json:"upstreams,omitempty"`
	// SystemUpstreams are this computer's currently detected DNS servers
	// (always populated even when custom upstreams are configured or in No
	// privileges mode).
	SystemUpstreams []string `json:"system_upstreams,omitempty"`
	// UpstreamStates reports live route/fallback status for each entry of
	// EffectiveUpstreams(Settings).
	UpstreamStates []UpstreamState `json:"upstream_states,omitempty"`
	// ExitCandidates lists the exit nodes selectable for custom DNS entries
	// in the current run mode and network mode.
	ExitCandidates []DNSExitCandidate `json:"exit_candidates,omitempty"`
	Networks       []NetworkInfo      `json:"networks,omitempty"`
	Records        []Record           `json:"records,omitempty"`
	Conflicts      []Conflict         `json:"conflicts,omitempty"`
	Recent         []QueryLog         `json:"recent,omitempty"`
}

// Options configure a manager.
type Options struct {
	// Dir holds settings.json and bindings.json.
	Dir string
	// System routes this computer's DNS (nil: this daemon cannot, e.g.
	// without privileges).
	System System
	// SystemUpstreams reads this computer's DNS servers read-only without
	// requiring administrator privileges (used when System is nil).
	SystemUpstreams func() []netip.AddrPort
	// DirectDial opens direct physical-network connections that bypass any
	// active global exit node (nil uses net.Dialer).
	DirectDial DialFunc
	// ExitDial opens connections through a chosen exit node (nil falls back
	// to direct).
	ExitDial ExitDialer
	// ExitCandidates reports exit nodes selectable for custom DNS entries.
	ExitCandidates func() []DNSExitCandidate
	// UpstreamState reports live direct-fallback status for an exit-routed
	// upstream entry.
	UpstreamState func(e UpstreamEntry) (directFallback bool, reason string)
	// Instance is a Tailscale network's own resolver (userspace tailnets).
	Instance func(network string) Exchanger
	// RetryEvery overrides how often Run retries after StateFailed or
	// StateUnsupported (defaults to 1 minute when <= 0).
	RetryEvery time.Duration
	Logf       func(string, ...any)
}

// Manager owns the registry, the resolver, its server and the system
// routing. Safe for concurrent use; system changes run on one goroutine.
type Manager struct {
	opts Options
	reg  *Registry
	fwd  *Forwarder
	wake chan struct{}
	// syncMu serializes sync (system changes run one at a time).
	syncMu         sync.Mutex
	cleanupPending bool // guarded by syncMu, also covers a partly prepared OS adapter

	mu       sync.Mutex
	settings Settings
	state    State
	err      string
	listen   string
	routed   string // zones and mode last routed ("" when nothing)
	server   *Server
	recent   []QueryLog
	// supportErr is the adapter's last Supported answer, at checkedAt.
	supportErr error
	checkedAt  time.Time
	syncCount  atomic.Int64

	// The catch-all ("." with "handle all DNS"): allOK while it is
	// verified and routed; allDue when it must be checked at the next
	// sync; allPaused why it is not routed; allChecked when it was last
	// checked; failStreak forwarded names that failed in a row since.
	allOK      bool
	allDue     bool
	allPaused  Pause
	allChecked time.Time
	failStreak int
	// probeName is the name of the system check in flight (or the last
	// one, so the DNS client's retries of it stay out of the log);
	// probeSeen closes when the resolver receives it.
	probeName string
	probeSeen chan struct{}
	// loopName is the post-route loop-detection nonce; loopSeen closes if
	// an upstream query loops back into this resolver; pausedSysKey records
	// the system upstreams at the time PauseLoop fired so retries do not
	// flap while nothing changed.
	loopName     string
	loopSeen     chan struct{}
	pausedSysKey string
}

// The catch-all's checks: a check of this computer's path tries
// probeTries names, each waiting probeWait; one of the servers for other
// names has upstreamWait to answer. failStreakMax forwarded names failing
// in a row check again, at most every recheckGap.
const (
	probeTries    = 3
	probeWait     = 1500 * time.Millisecond
	upstreamWait  = 4 * time.Second
	failStreakMax = 3
)

// recheckGap is a variable so tests need not wait for it.
var recheckGap = 10 * time.Second

// maxRecent bounds the query log.
const maxRecent = 100

// New opens the manager.
// Side effects: reads <dir>/settings.json and bindings.json.
func New(opts Options) *Manager {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	m := &Manager{opts: opts, wake: make(chan struct{}, 1), state: StateIdle, allDue: true}
	m.fwd = &Forwarder{
		DirectDial:         opts.DirectDial,
		ExitDial:           opts.ExitDial,
		BootstrapUpstreams: m.systemUpstreams,
	}
	if opts.Dir != "" {
		if _, err := fsutil.ReadJSON(filepath.Join(opts.Dir, "settings.json"), &m.settings); err != nil {
			opts.Logf("dns settings: %v", err)
		}
		m.reg = NewRegistry(filepath.Join(opts.Dir, "bindings.json"), opts.Logf)
	} else {
		m.reg = NewRegistry("", opts.Logf)
	}
	m.reg.OnChange(m.poke)
	return m
}

// NotifyNetworkChange wakes a paused catch-all check promptly after a network
// connects, an exit node comes online, or the host's network changes (avoiding
// a 60 s wait after boot or resume in Background service mode).
func (m *Manager) NotifyNetworkChange() {
	m.invalidateUpstreams()
	m.mu.Lock()
	wake := false
	if m.state == StateActive && m.allPaused != PauseNone && !m.allDue && time.Since(m.allChecked) >= recheckGap {
		if m.allPaused != PauseLoop || fmt.Sprint(m.systemUpstreams()) != m.pausedSysKey {
			m.allDue, wake = true, true
		}
	}
	m.mu.Unlock()
	if wake {
		m.poke()
	}
}

// Registry is the names' registry the daemon feeds.
func (m *Manager) Registry() *Registry { return m.reg }

// SetPriority updates the network priority order for reverse PTR tie-breaking.
func (m *Manager) SetPriority(order []string) { m.reg.SetPriority(order) }

// ResolveHost resolves a hostname using MyGo DNS's in-process resolver (A and
// AAAA) and returns the resolved IP addresses along with the owning network ID
// when answered by a network, tailnet, split-DNS, or exit rule.
// Inputs: host is a domain name (trailing dot optional).
// Returns: resolved addresses (IPv4 first, then IPv6), the owning network ID
// ("" for generic upstream/forward answers), and handled=true when MyGo DNS
// authoritatively owns the name (so callers must not fall back to OS DNS even
// if addrs is empty, preserving the "private names are never forwarded" rule).
func (m *Manager) ResolveHost(ctx context.Context, host string) (addrs []netip.Addr, networkID string, handled bool) {
	if m == nil {
		return nil, "", false
	}
	s := m.Settings()
	if s.Off {
		return nil, "", false
	}
	n, err := dnsmessage.NewName(Canonical(host) + ".")
	if err != nil {
		return nil, "", false
	}
	res := m.resolver()
	// When Handle all DNS is off, leave public internet names unhandled so
	// Fusion proxy keeps zero-DNS-leak remote resolution via any active exit.
	res.SkipUpstream = !s.All
	for _, qtype := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		q := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: 1, RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: n, Type: qtype, Class: dnsmessage.ClassINET}},
		}
		ans := res.Resolve(ctx, q)
		switch ans.Rule {
		case RuleNetwork, RuleLegacy, RulePrivate, RuleAlias, RuleTailnet, RuleSplit, RuleForward:
			handled = true
		}
		if ans.Network != "" && networkID == "" && ans.Rule != RuleUpstream {
			networkID = ans.Network
		}
		if ans.Msg.Header.RCode != dnsmessage.RCodeSuccess {
			continue
		}
		for _, rr := range ans.Msg.Answers {
			switch b := rr.Body.(type) {
			case *dnsmessage.AResource:
				addrs = append(addrs, netip.AddrFrom4(b.A))
			case *dnsmessage.AAAAResource:
				addrs = append(addrs, netip.AddrFrom16(b.AAAA))
			}
		}
	}
	return addrs, networkID, handled || len(addrs) > 0
}

// Settings returns the current settings.
func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// Enabled reports whether MyGo DNS is on.
func (m *Manager) Enabled() bool { return !m.Settings().Off }

// Replaces reports whether MyGo DNS takes over EasyTier's own MagicDNS on
// this computer: it is on and the system adapter can route DNS here. Only
// then are networks started with accept_dns off.
func (m *Manager) Replaces() bool {
	if !m.Enabled() || m.opts.System == nil {
		return false
	}
	return m.supported(false) == nil
}

// supported asks the adapter, at most every 30 s unless fresh is set.
func (m *Manager) supported(fresh bool) error {
	m.mu.Lock()
	if !fresh && !m.checkedAt.IsZero() && time.Since(m.checkedAt) < 30*time.Second {
		err := m.supportErr
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	err := m.opts.System.Supported()
	m.mu.Lock()
	m.supportErr, m.checkedAt = err, time.Now()
	m.mu.Unlock()
	return err
}

// SetSettings validates, persists and applies new settings.
func (m *Manager) SetSettings(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	s.Rules = SortRules(s.Rules)
	s.Aliases = canonicalAliases(s.Aliases)
	if len(s.UpstreamList) > 0 {
		s.UpstreamList = NormalizeUpstreamList(s.UpstreamList)
		s.Upstreams = nil // superseded by UpstreamList
	}
	if s.UpstreamStrategy == StrategyFallback {
		s.UpstreamStrategy = "" // canonical default
	}
	if m.opts.Dir != "" {
		if err := fsutil.WriteJSON(filepath.Join(m.opts.Dir, "settings.json"), s); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.settings = s
	m.allDue = true // other names may now go elsewhere: check the catch-all again
	m.pausedSysKey = ""
	m.mu.Unlock()
	m.invalidateUpstreams()
	m.fwd.Flush()
	// Applied before returning, so the caller's next status is current.
	m.sync()
	m.poke()
	return nil
}

// needsRetry reports whether the manager should arm a periodic retry timer:
// only after a system routing failure or unsupported-system check, or while
// the catch-all is paused; never while idle, off, unavailable, or active
// with nothing paused.
func (m *Manager) needsRetry() bool {
	m.mu.Lock()
	st, paused := m.state, m.allPaused
	m.mu.Unlock()
	return st == StateFailed || st == StateUnsupported || (st == StateActive && paused != PauseNone)
}

func (m *Manager) retryInterval() time.Duration {
	if m.opts.RetryEvery > 0 {
		return m.opts.RetryEvery
	}
	return time.Minute
}

func (m *Manager) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run applies changes until ctx ends, then removes the system routing and
// stops serving.
// Side effects: at start, clears what an earlier daemon may have left.
func (m *Manager) Run(ctx context.Context) {
	m.syncMu.Lock()
	m.cleanupPending = m.opts.System != nil
	m.syncMu.Unlock()
	m.sync()
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	armRetry := func() {
		if !m.needsRetry() {
			if retryTimer != nil {
				if !retryTimer.Stop() {
					select {
					case <-retryTimer.C:
					default:
					}
				}
				retryTimer = nil
				retryC = nil
			}
			return
		}
		interval := m.retryInterval()
		if retryTimer == nil {
			retryTimer = time.NewTimer(interval)
		} else {
			if !retryTimer.Stop() {
				select {
				case <-retryTimer.C:
				default:
				}
			}
			retryTimer.Reset(interval)
		}
		retryC = retryTimer.C
	}
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	armRetry()
	for {
		select {
		case <-ctx.Done():
			m.syncMu.Lock()
			m.stop()
			m.syncMu.Unlock()
			return
		case <-m.wake:
		case <-retryC:
			// A previous failure or unsupported check is retried, and a
			// paused catch-all checked again (a forwarding loop waits until
			// system upstreams or settings change so it never flaps).
			m.invalidateUpstreams()
			curSys := fmt.Sprint(m.systemUpstreams())
			m.mu.Lock()
			if m.allPaused == PauseNoAnswer || m.allPaused == PauseUnreachable ||
				(m.allPaused == PauseLoop && curSys != m.pausedSysKey) {
				m.allDue = true
			}
			m.mu.Unlock()
		}
		m.sync()
		armRetry()
	}
}

// sync makes serving and routing follow the settings and the table.
// Notes: serialized, since Run and SetSettings both call it.
func (m *Manager) sync() {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	m.syncCount.Add(1)
	if m.cleanupPending {
		m.stop()
		if m.cleanupPending {
			return
		}
	}
	s := m.Settings()
	t := m.reg.Table()
	running := len(m.reg.Sources()) > 0
	switch {
	case s.Off:
		m.stopAs(StateOff, "")
		return
	case m.opts.System == nil:
		m.stopAs(StateUnavailable, "")
		return
	}
	if err := m.supported(false); err != nil {
		m.stopAs(StateUnsupported, err.Error())
		return
	}
	if !running {
		m.stopAs(StateIdle, "")
		return
	}
	if err := m.serve(); err != nil {
		m.cleanupPending = true
		m.stopAs(StateFailed, err.Error())
		return
	}
	m.mu.Lock()
	listen := m.listen
	allOn, due := m.allOK && s.All, m.allDue
	if !s.All {
		m.allOK, m.allDue, m.allPaused, m.failStreak = false, true, PauseNone, 0
	}
	m.mu.Unlock()
	// The zones, and every other name only while that was checked: a
	// catch-all that is not answered would take the whole computer's DNS
	// with it.
	if err := m.route(listen, t.Zones, allOn); err != nil {
		m.stopAs(StateFailed, err.Error())
		return
	}
	if s.All && due {
		m.invalidateUpstreams()
		pause := m.checkAllPre()
		if pause == PauseNone {
			m.mu.Lock()
			m.allPaused = PauseNone
			m.mu.Unlock()
			if err := m.route(listen, t.Zones, true); err != nil {
				m.stopAs(StateFailed, err.Error())
				return
			}
			pause = m.checkAllPost()
			if pause != PauseNone {
				if err := m.route(listen, t.Zones, false); err != nil {
					m.stopAs(StateFailed, err.Error())
					return
				}
			}
		} else if allOn {
			if err := m.route(listen, t.Zones, false); err != nil {
				m.stopAs(StateFailed, err.Error())
				return
			}
		}
		sysKey := fmt.Sprint(m.systemUpstreams())
		m.mu.Lock()
		m.allOK, m.allDue, m.allPaused = pause == PauseNone, false, pause
		m.allChecked, m.failStreak, m.pausedSysKey = time.Now(), 0, sysKey
		m.mu.Unlock()
		if pause != PauseNone {
			m.opts.Logf("dns: other names stay with this computer's servers (%s)", pause)
		}
	}
	m.setState(StateActive, "")
}

// route routes zones, and every name when all, to the resolver at listen
// unless that is what is routed already.
// Returns: the adapter's error; what it may have set is then cleared by
// the next stop.
func (m *Manager) route(listen string, zones []string, all bool) error {
	key := fmt.Sprint(zones, all)
	m.mu.Lock()
	same := m.routed == key
	m.mu.Unlock()
	if same {
		return nil
	}
	if err := m.opts.System.Route(listen, zones, all); err != nil {
		m.opts.Logf("dns: route: %v", err)
		m.mu.Lock()
		m.routed = "failed" // so stop clears what Route may have set
		m.mu.Unlock()
		return err
	}
	m.mu.Lock()
	m.routed = key
	m.mu.Unlock()
	m.opts.Logf("dns: routing %s to %s (all names: %v)", strings.Join(zones, " "), listen, all)
	return nil
}

// checkAllPre runs before routing the catch-all ".": verifies this computer's
// lookups reach the resolver (Prober) and that the servers for other names
// answer without the cache.
// Returns: PauseNone, or why the catch-all stays off.
// Notes: runs under syncMu and without mu, since the resolver serves probes
// meanwhile; takes up to probeTries × probeWait + upstreamWait.
func (m *Manager) checkAllPre() Pause {
	if !m.probeSystem() {
		return PauseUnreachable
	}
	ctx, cancel := context.WithTimeout(context.Background(), upstreamWait)
	defer cancel()
	if !m.upstreamAnswers(ctx) {
		return PauseNoAnswer
	}
	return PauseNone
}

// checkAllPost runs immediately after routing the catch-all ".": sends a
// unique nonce query upstream to confirm that enabling "." did not introduce
// a forwarding loop with another VPN or DNS proxy (e.g. a TUN proxy whose
// resolver forwards back through OS DNS, issue #6).
// Returns: PauseLoop if the nonce returned to this resolver, PauseNoAnswer if
// upstreams stopped answering once "." took effect, or PauseNone.
func (m *Manager) checkAllPost() Pause {
	m.invalidateUpstreams()
	name := fmt.Sprintf("_loop-%016x.invalid", rand.Uint64())
	seen := make(chan struct{})
	m.mu.Lock()
	m.loopName, m.loopSeen = name, seen
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.loopName == name {
			m.loopSeen = nil
		}
		m.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), upstreamWait)
	defer cancel()
	done := make(chan Result, 1)
	go func() {
		r := m.resolver()
		r.Exchange = uncached{m.fwd}
		q := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
		}
		done <- r.upstream(ctx, q, m.reg.Table(), ".")
	}()
	select {
	case <-seen:
		cancel()
		return PauseLoop
	case res := <-done:
		select {
		case <-seen:
			return PauseLoop
		default:
		}
		if res.Rule == RuleExit {
			return PauseNone
		}
		switch res.Msg.Header.RCode {
		case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
			return PauseNone
		}
		return PauseNoAnswer
	}
}

// probeSystem asks the system resolver, as programs do, for a name of the
// MyGo zone that nothing else uses, and reports whether it reached this
// resolver. An adapter without a Prober passes.
func (m *Manager) probeSystem() bool {
	p, ok := m.opts.System.(Prober)
	if !ok {
		return true
	}
	for range probeTries {
		name := fmt.Sprintf("_probe-%016x.%s", rand.Uint64(), Zone)
		seen := make(chan struct{})
		m.mu.Lock()
		m.probeName, m.probeSeen = name, seen
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), probeWait)
		go p.Probe(ctx, name)
		reached := false
		select {
		case <-seen:
			reached = true
		case <-ctx.Done():
		}
		cancel()
		if reached {
			return true
		}
	}
	return false
}

// upstreamAnswers asks the root's name servers the way any other name is
// forwarded (the tailnet chosen for all other names, this computer's or
// the configured servers), without the cache.
// Notes: while a tailnet exit node carries this computer's traffic, other
// names never fall back to this computer's servers (they would leave
// beside the exit node), so that path always passes.
func (m *Manager) upstreamAnswers(ctx context.Context) bool {
	r := m.resolver()
	r.Exchange = uncached{m.fwd}
	q := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeNS, Class: dnsmessage.ClassINET}},
	}
	res := r.upstream(ctx, q, m.reg.Table(), ".")
	if res.Rule == RuleExit {
		return true
	}
	switch res.Msg.Header.RCode {
	case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
		return true
	}
	return false
}

// uncached forwards without the forwarder's cache (the catch-all's check
// must reach a server).
type uncached struct{ f *Forwarder }

func (u uncached) Exchange(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if len(servers) == 0 {
		return dnsmessage.Message{}, netip.AddrPort{}, errNoUpstream
	}
	return u.f.race(ctx, servers, q)
}

func (u uncached) ExchangeGroups(ctx context.Context, groups []ResolvedGroup, strategy UpstreamStrategy, q dnsmessage.Message) (ExchangeResult, error) {
	return u.f.exchangeGroupsUncached(ctx, groups, strategy, q)
}

func (u uncached) ExchangeDoH(ctx context.Context, urls []string, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	return u.f.ExchangeDoH(ctx, urls, q)
}

// serve starts the server on the adapter's address when it is not running.
func (m *Manager) serve() error {
	m.mu.Lock()
	running := m.server != nil
	m.mu.Unlock()
	if running {
		return nil
	}
	addr, err := m.opts.System.Prepare()
	if err != nil {
		return err
	}
	srv := &Server{Resolve: m.resolve, OnQuery: m.logQuery}
	listen, err := srv.Listen(addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	m.mu.Lock()
	m.server, m.listen = srv, listen
	m.mu.Unlock()
	return nil
}

// stopAs reports the requested state only once the system adapter has confirmed cleanup.
func (m *Manager) stopAs(state State, detail string) {
	m.stop()
	if !m.cleanupPending {
		m.setState(state, detail)
	}
}

// stop removes the routing and stops the server; the catch-all is checked
// again before it is routed next time.
func (m *Manager) stop() {
	m.mu.Lock()
	srv, routed := m.server, m.routed
	m.server, m.routed, m.listen = nil, "", ""
	m.allOK, m.allDue, m.allPaused, m.failStreak = false, true, PauseNone, 0
	m.mu.Unlock()
	if (routed != "" || srv != nil || m.cleanupPending) && m.opts.System != nil {
		err := m.opts.System.Clear()
		m.cleanupPending = err != nil
		if err != nil {
			m.opts.Logf("dns: clear: %v", err)
			m.setState(StateFailed, err.Error())
		}
	}
	if srv != nil {
		srv.Close()
	}
}

func (m *Manager) setState(s State, err string) {
	m.mu.Lock()
	m.state, m.err = s, err
	m.mu.Unlock()
}

// resolver builds the resolver for the current settings.
func (m *Manager) resolver() *Resolver {
	s := m.Settings()
	return &Resolver{
		Table:              m.reg.Table,
		Rules:              s.Rules,
		Aliases:            s.Aliases,
		Upstreams:          m.upstreams,
		UpstreamGroups:     m.upstreamGroups,
		UpstreamStrategy:   EffectiveStrategy(s.UpstreamStrategy),
		HasCustomUpstreams: HasCustomUpstreams(s),
		Exchange:           m.fwd,
		Instance:           m.opts.Instance,
		TailnetUpstream:    s.TailnetUpstream,
	}
}

func (m *Manager) resolve(ctx context.Context, q dnsmessage.Message) Result {
	if len(q.Questions) == 1 {
		qname := Canonical(q.Questions[0].Name.String())
		m.mu.Lock()
		isLoop := m.loopName != "" && qname == m.loopName
		if isLoop && m.loopSeen != nil {
			close(m.loopSeen)
			m.loopSeen = nil
		}
		m.mu.Unlock()
		if isLoop {
			return Result{Msg: reply(q, dnsmessage.RCodeServerFailure), Rule: RulePrivate}
		}
	}
	return m.resolver().Resolve(ctx, q)
}

// invalidateUpstreams clears any short-TTL OS DNS server cache on the active
// System adapter so subsequent lookups observe fresh host network state.
func (m *Manager) invalidateUpstreams() {
	if inv, ok := m.opts.System.(upstreamsInvalidator); ok {
		inv.InvalidateUpstreams()
	}
}

// systemUpstreams returns this computer's currently detected DNS servers
// without requiring privileged routing capabilities.
func (m *Manager) systemUpstreams() []netip.AddrPort {
	if m.opts.System != nil {
		return m.opts.System.Upstreams()
	}
	if m.opts.SystemUpstreams != nil {
		return m.opts.SystemUpstreams()
	}
	return nil
}

// upstreamGroups builds the ordered upstream groups from settings and live
// system DNS servers.
func (m *Manager) upstreamGroups() []ResolvedGroup {
	return buildResolvedGroups(EffectiveUpstreams(m.Settings()), m.systemUpstreams())
}

// upstreams are the plain configured servers, else the computer's own.
func (m *Manager) upstreams() []netip.AddrPort {
	s := m.Settings()
	if len(s.Upstreams) > 0 {
		return parseServers(s.Upstreams)
	}
	return m.systemUpstreams()
}

// logQuery observes every query the server answered: it keeps the recent
// ones, marks the system check's name as received, and checks the
// catch-all again when forwarded names keep failing.
// Side effects: may wake Run, which then pauses the catch-all when its
// check fails.
func (m *Manager) logQuery(q dnsmessage.Question, r Result, took time.Duration) {
	l := QueryLog{Time: timeNow(), Name: Canonical(q.Name.String()), Type: typeName(q.Type), Rule: r.Rule, Suffix: r.Suffix,
		Upstream: r.Upstream, Network: r.Network, DirectFallback: r.DirectFallback, RCode: rcodeName(r.Msg.Header.RCode), Answers: addrsOf(r.Msg),
		MS: float64(took.Microseconds()) / 1000}
	recheck := false
	invalidate := false
	m.mu.Lock()
	if (m.probeName != "" && l.Name == m.probeName) || (m.loopName != "" && l.Name == m.loopName) {
		if m.probeName != "" && l.Name == m.probeName && m.probeSeen != nil {
			close(m.probeSeen)
			m.probeSeen = nil
		}
		m.mu.Unlock()
		return
	}
	if r.Rule == RuleUpstream && r.Msg.Header.RCode == dnsmessage.RCodeServerFailure {
		invalidate = true
	}
	if m.allOK && r.Rule == RuleUpstream {
		if r.Msg.Header.RCode == dnsmessage.RCodeServerFailure {
			m.failStreak++
			if m.failStreak >= failStreakMax && !m.allDue && time.Since(m.allChecked) >= recheckGap {
				m.allDue, recheck = true, true
			}
		} else {
			m.failStreak = 0
		}
	}
	m.recent = append(m.recent, l)
	if len(m.recent) > maxRecent {
		m.recent = slices.Delete(m.recent, 0, len(m.recent)-maxRecent)
	}
	m.mu.Unlock()
	if invalidate {
		m.invalidateUpstreams()
	}
	if recheck {
		m.poke()
	}
}

// Query answers a name as the resolver would, for diagnostics; it works
// whether or not the system routes queries here.
func (m *Manager) Query(ctx context.Context, name, typ string) (QueryLog, error) {
	n, err := dnsmessage.NewName(Canonical(name) + ".")
	if err != nil || Canonical(name) == "" {
		return QueryLog{}, errors.New("not a domain name")
	}
	t, ok := typeOf(typ)
	if !ok {
		return QueryLog{}, fmt.Errorf("unknown record type %q", typ)
	}
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 1, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: t, Class: dnsmessage.ClassINET}}}
	start := time.Now()
	r := m.resolver().Resolve(ctx, q)
	return QueryLog{Time: timeNow(), Name: Canonical(name), Type: typeName(t), Rule: r.Rule, Suffix: r.Suffix,
		Upstream: r.Upstream, Network: r.Network, DirectFallback: r.DirectFallback, RCode: rcodeName(r.Msg.Header.RCode), Answers: addrsOf(r.Msg),
		MS: float64(time.Since(start).Microseconds()) / 1000}, nil
}

// State is the current state alone (cheap; Status gathers everything).
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Status reports the state, the names and recent queries.
func (m *Manager) Status() Status {
	t := m.reg.Table()
	m.mu.Lock()
	st := Status{Settings: m.settings, State: m.state, Error: m.err, Listen: m.listen, Recent: slices.Clone(m.recent)}
	m.mu.Unlock()
	if m.opts.System != nil {
		st.System = m.opts.System.Name()
	}
	if st.State == StateActive {
		st.Zones = t.Zones
		if st.Settings.All {
			m.mu.Lock()
			st.AllPaused = m.allPaused
			m.mu.Unlock()
		}
	}
	sysAddrs := m.systemUpstreams()
	for _, u := range sysAddrs {
		st.SystemUpstreams = append(st.SystemUpstreams, u.String())
	}
	entries := EffectiveUpstreams(st.Settings)
	st.Upstreams = FormatUpstreamsDisplay(entries, sysAddrs)
	for _, e := range entries {
		us := UpstreamState{Kind: e.Kind, Address: e.Address, Route: e.Route}
		if e.Kind == UpstreamCustom {
			if p, err := ParseUpstream(e.Address); err == nil {
				us.Proto = p.Proto
			}
			if e.Route == RouteExit && m.opts.UpstreamState != nil {
				us.DirectFallback, us.Reason = m.opts.UpstreamState(e)
			}
		}
		st.UpstreamStates = append(st.UpstreamStates, us)
	}
	if m.opts.ExitCandidates != nil {
		st.ExitCandidates = m.opts.ExitCandidates()
	}
	counts := map[string]int{}
	for _, r := range t.Records {
		counts[r.Network]++
	}
	for _, s := range m.reg.Sources() {
		ni := NetworkInfo{ID: s.Network, Title: s.Title, Zone: NetworkZone(s.Label),
			LabelAuto: s.LabelAuto, LegacyZone: s.LegacyZone, NoTUN: s.NoTUN, Records: counts[s.Network]}
		if tn := s.Tailnet; tn != nil {
			ni.Tailnet = &TailnetInfo{Routes: tn.Routes, Resolvers: tn.Resolvers, ViaInstance: tn.ViaInstance}
		}
		st.Networks = append(st.Networks, ni)
	}
	st.Records, st.Conflicts = t.Records, t.Conflicts
	return st
}

// Names returns the MyGo name of each host of a network ("" when it has
// none or conflicts), keyed by hostname.
func (m *Manager) Names(network string) map[string]string {
	out := map[string]string{}
	for _, r := range m.reg.Table().Records {
		if r.Network == network && !r.Legacy && !r.Tailnet {
			out[r.Host] = r.Name
		}
	}
	return out
}

// Cleanup removes what the platform adapter may have left (uninstall).
func Cleanup() error {
	if s := DefaultSystem(); s != nil {
		return s.Clear()
	}
	return nil
}

func addrsOf(m dnsmessage.Message) []string {
	var out []string
	for _, r := range m.Answers {
		switch b := r.Body.(type) {
		case *dnsmessage.AResource:
			out = append(out, netip.AddrFrom4(b.A).String())
		case *dnsmessage.AAAAResource:
			out = append(out, netip.AddrFrom16(b.AAAA).String())
		case *dnsmessage.PTRResource:
			out = append(out, Canonical(b.PTR.String()))
		case *dnsmessage.CNAMEResource:
			out = append(out, Canonical(b.CNAME.String()))
		case *dnsmessage.TXTResource:
			out = append(out, strings.Join(b.TXT, ""))
		}
	}
	return out
}

var typeNames = map[dnsmessage.Type]string{dnsmessage.TypeA: "A", dnsmessage.TypeAAAA: "AAAA", dnsmessage.TypePTR: "PTR",
	dnsmessage.TypeCNAME: "CNAME", dnsmessage.TypeTXT: "TXT", dnsmessage.TypeMX: "MX", dnsmessage.TypeSRV: "SRV",
	dnsmessage.TypeNS: "NS", dnsmessage.TypeSOA: "SOA", dnsmessage.TypeALL: "ANY", 65: "HTTPS"}

func typeName(t dnsmessage.Type) string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("TYPE%d", t)
}

func typeOf(s string) (dnsmessage.Type, bool) {
	if s == "" {
		return dnsmessage.TypeA, true
	}
	for t, n := range typeNames {
		if strings.EqualFold(n, s) {
			return t, true
		}
	}
	return 0, false
}

func rcodeName(c dnsmessage.RCode) string {
	switch c {
	case dnsmessage.RCodeSuccess:
		return "ok"
	case dnsmessage.RCodeNameError:
		return "no-such-name"
	case dnsmessage.RCodeServerFailure:
		return "server-failure"
	case dnsmessage.RCodeRefused:
		return "refused"
	case dnsmessage.RCodeFormatError:
		return "format-error"
	}
	return fmt.Sprintf("rcode-%d", c)
}
