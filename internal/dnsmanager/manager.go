package dnsmanager

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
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
	// ("ip" or "ip:port"); empty uses the computer's own.
	Upstreams []string `json:"upstreams,omitempty"`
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

// Validate checks addresses and suffixes.
func (s Settings) Validate() error {
	for _, u := range s.Upstreams {
		if _, ok := ParseServer(u); !ok {
			return fmt.Errorf("%q is not a DNS server address", u)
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
	Time     time.Time `json:"time"`
	Name     string    `json:"name"`
	Type     string    `json:"type"`
	Rule     Rule      `json:"rule"`
	Suffix   string    `json:"suffix,omitempty"`
	Upstream string    `json:"upstream,omitempty"`
	Network  string    `json:"network,omitempty"`
	RCode    string    `json:"rcode"`
	Answers  []string  `json:"answers,omitempty"`
	MS       float64   `json:"ms"`
}

// Status describes MyGo DNS for clients.
type Status struct {
	Settings  Settings      `json:"settings"`
	State     State         `json:"state"`
	Error     string        `json:"error,omitempty"`
	System    string        `json:"system,omitempty"`
	Listen    string        `json:"listen,omitempty"`
	Zones     []string      `json:"zones,omitempty"`
	Upstreams []string      `json:"upstreams,omitempty"`
	Networks  []NetworkInfo `json:"networks,omitempty"`
	Records   []Record      `json:"records,omitempty"`
	Conflicts []Conflict    `json:"conflicts,omitempty"`
	Recent    []QueryLog    `json:"recent,omitempty"`
}

// Options configure a manager.
type Options struct {
	// Dir holds settings.json and bindings.json.
	Dir string
	// System routes this computer's DNS (nil: this daemon cannot, e.g.
	// without privileges).
	System System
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
	syncMu sync.Mutex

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
}

// maxRecent bounds the query log.
const maxRecent = 100

// New opens the manager.
// Side effects: reads <dir>/settings.json and bindings.json.
func New(opts Options) *Manager {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	m := &Manager{opts: opts, fwd: &Forwarder{}, wake: make(chan struct{}, 1), state: StateIdle}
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
	n, err := dnsmessage.NewName(Canonical(host) + ".")
	if err != nil {
		return nil, "", false
	}
	res := m.resolver()
	for _, qtype := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		q := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: 1, RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: n, Type: qtype, Class: dnsmessage.ClassINET}},
		}
		ans := res.Resolve(ctx, q)
		switch ans.Rule {
		case RuleNetwork, RuleLegacy, RulePrivate, RuleAlias, RuleTailnet, RuleSplit, RuleForward, RuleExit:
			handled = true
		}
		if ans.Network != "" && networkID == "" {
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
	if m.opts.Dir != "" {
		if err := fsutil.WriteJSON(filepath.Join(m.opts.Dir, "settings.json"), s); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.settings = s
	m.mu.Unlock()
	m.fwd.Flush()
	// Applied before returning, so the caller's next status is current.
	m.sync()
	m.poke()
	return nil
}

// needsRetry reports whether the manager should arm a periodic retry timer:
// only after a system routing failure or unsupported-system check, never while
// idle, off, unavailable, or active.
func (m *Manager) needsRetry() bool {
	m.mu.Lock()
	st := m.state
	m.mu.Unlock()
	return st == StateFailed || st == StateUnsupported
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
	if m.opts.System != nil {
		if err := m.opts.System.Clear(); err != nil {
			m.opts.Logf("dns: clean up: %v", err)
		}
	}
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
			// A previous failure or unsupported check is retried.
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
	s := m.Settings()
	t := m.reg.Table()
	running := len(m.reg.Sources()) > 0
	switch {
	case s.Off:
		m.stop()
		m.setState(StateOff, "")
		return
	case m.opts.System == nil:
		m.stop()
		m.setState(StateUnavailable, "")
		return
	}
	if err := m.supported(false); err != nil {
		m.stop()
		m.setState(StateUnsupported, err.Error())
		return
	}
	if !running {
		m.stop()
		m.setState(StateIdle, "")
		return
	}
	if err := m.serve(); err != nil {
		m.stop()
		m.setState(StateFailed, err.Error())
		return
	}
	m.mu.Lock()
	listen := m.listen
	key := fmt.Sprint(t.Zones, s.All)
	same := m.routed == key
	m.mu.Unlock()
	if !same {
		if err := m.opts.System.Route(listen, t.Zones, s.All); err != nil {
			m.opts.Logf("dns: route: %v", err)
			m.mu.Lock()
			m.routed = "failed" // so stop clears what Route may have set
			m.mu.Unlock()
			m.stop()
			m.setState(StateFailed, err.Error())
			return
		}
		m.mu.Lock()
		m.routed = key
		m.mu.Unlock()
		m.opts.Logf("dns: routing %s to %s (all names: %v)", strings.Join(t.Zones, " "), listen, s.All)
	}
	m.setState(StateActive, "")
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

// stop removes the routing and stops the server.
func (m *Manager) stop() {
	m.mu.Lock()
	srv, routed := m.server, m.routed
	m.server, m.routed, m.listen = nil, "", ""
	m.mu.Unlock()
	if routed != "" || srv != nil {
		if m.opts.System != nil {
			if err := m.opts.System.Clear(); err != nil {
				m.opts.Logf("dns: clear: %v", err)
			}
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
	return &Resolver{Table: m.reg.Table, Rules: s.Rules, Aliases: s.Aliases, Upstreams: m.upstreams, Exchange: m.fwd,
		Instance: m.opts.Instance, TailnetUpstream: s.TailnetUpstream}
}

func (m *Manager) resolve(ctx context.Context, q dnsmessage.Message) Result {
	return m.resolver().Resolve(ctx, q)
}

// upstreams are the configured servers, else the computer's own.
func (m *Manager) upstreams() []netip.AddrPort {
	s := m.Settings()
	if len(s.Upstreams) > 0 {
		return parseServers(s.Upstreams)
	}
	if m.opts.System == nil {
		return nil
	}
	return m.opts.System.Upstreams()
}

func (m *Manager) logQuery(q dnsmessage.Question, r Result, took time.Duration) {
	l := QueryLog{Time: timeNow(), Name: Canonical(q.Name.String()), Type: typeName(q.Type), Rule: r.Rule, Suffix: r.Suffix,
		Upstream: r.Upstream, Network: r.Network, RCode: rcodeName(r.Msg.Header.RCode), Answers: addrsOf(r.Msg),
		MS: float64(took.Microseconds()) / 1000}
	m.mu.Lock()
	m.recent = append(m.recent, l)
	if len(m.recent) > maxRecent {
		m.recent = slices.Delete(m.recent, 0, len(m.recent)-maxRecent)
	}
	m.mu.Unlock()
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
		Upstream: r.Upstream, Network: r.Network, RCode: rcodeName(r.Msg.Header.RCode), Answers: addrsOf(r.Msg),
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
	}
	for _, u := range m.upstreams() {
		st.Upstreams = append(st.Upstreams, u.String())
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
		if r.Network == network && !r.Legacy {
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
