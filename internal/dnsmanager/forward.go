package dnsmanager

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ResolvedTarget is one concrete upstream server with its transport and path.
type ResolvedTarget struct {
	Key         string
	Label       string
	Parsed      ParsedUpstream
	Bootstrap   netip.Addr
	Route       UpstreamRoute
	ExitNetwork string
	ExitNode    string
}

// ResolvedGroup is one logical entry in the ordered upstream list: the dynamic
// system DNS entry expands to one or more targets, while a custom entry holds
// a single target.
type ResolvedGroup struct {
	Key     string
	Targets []ResolvedTarget
}

// ExchangeResult is the answer returned by ExchangeGroups.
type ExchangeResult struct {
	Msg            dnsmessage.Message
	Upstream       string
	Network        string // exit network ID when answered through an exit node
	DirectFallback bool   // true when an exit-routed target fell back to direct
}

// GroupExchanger forwards a query across ordered upstream groups using strategy.
type GroupExchanger interface {
	ExchangeGroups(ctx context.Context, groups []ResolvedGroup, strategy UpstreamStrategy, q dnsmessage.Message) (ExchangeResult, error)
}

type rttStat struct {
	ewma      time.Duration
	samples   int
	failUntil time.Time
}

// Forwarder sends queries to upstream servers over UDP, TCP, DoT (RFC 7858),
// and DoH (RFC 8484), supporting multiple query strategies, direct physical
// dialing, exit-node dialing with direct fallback, and response caching.
// Safe for concurrent use.
type Forwarder struct {
	// Timeout bounds one server's attempt (default 2 s for plain DNS, 3-4 s
	// for TLS/HTTPS).
	Timeout time.Duration
	// MaxEntries bounds the cache (default 2048).
	MaxEntries int
	// Dial opens connections (tests); nil uses net.Dialer.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// DirectDial opens direct physical-network connections (bypassing any
	// active global exit node). Nil falls back to Dial or net.Dialer.
	DirectDial DialFunc
	// ExitDial opens connections through an exit node (nil means unavailable).
	ExitDial ExitDialer
	// BootstrapUpstreams returns this computer's raw DNS servers for
	// resolving hostname-based direct DoH/DoT servers without calling OS DNS.
	BootstrapUpstreams func() []netip.AddrPort
	// HTTP is the DNS-over-HTTPS client (tests); nil uses one without proxies.
	HTTP *http.Client
	// TLSConfig optionally overrides TLS settings for DoT/DoH (tests).
	TLSConfig *tls.Config

	mu         sync.Mutex
	cache      map[cacheKey]cacheEntry
	bootCache  map[bootKey]bootEntry
	dohClients map[string]*dohPoolEntry
	tlsCache   tls.ClientSessionCache

	rttMu    sync.Mutex
	rttStats map[string]*rttStat
	fastTick uint64
}

type cacheKey struct {
	name string
	typ  dnsmessage.Type
	srv  string
}

type cacheEntry struct {
	msg            dnsmessage.Message
	from           netip.AddrPort
	upstream       string
	network        string
	directFallback bool
	stored         time.Time
	expires        time.Time
}

// maxCacheTTL and maxNegativeTTL bound how long answers are kept.
const (
	maxCacheTTL         = 300 * time.Second
	maxNegativeTTL      = 60 * time.Second
	fastestFailCooldown = 15 * time.Second
	fastestExploreEvery = 20
)

// isDefinitive reports whether m is a usable DNS reply rather than a server
// error that should trigger failover to another upstream.
func isDefinitive(m dnsmessage.Message) bool {
	return m.Header.RCode == dnsmessage.RCodeSuccess || m.Header.RCode == dnsmessage.RCodeNameError
}

func (f *Forwarder) directDialFn() DialFunc {
	if f.DirectDial != nil {
		return f.DirectDial
	}
	if f.Dial != nil {
		return f.Dial
	}
	var d net.Dialer
	return d.DialContext
}

// Exchange asks plain DNS servers in order until one answers (used by
// forwarding rules and Tailscale split DNS).
// Returns: the answer (from the cache when fresh, TTLs reduced by its age)
// and the server that gave it.
func (f *Forwarder) Exchange(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if len(q.Questions) != 1 {
		return dnsmessage.Message{}, netip.AddrPort{}, errors.New("one question per query")
	}
	key := cacheKey{name: strings.ToLower(q.Questions[0].Name.String()), typ: q.Questions[0].Type, srv: fmt.Sprint(servers)}
	if m, from, ok := f.cached(key); ok {
		return m, from, nil
	}
	m, s, err := f.race(ctx, servers, q)
	if err != nil {
		return dnsmessage.Message{}, netip.AddrPort{}, err
	}
	f.store(key, m, s)
	return m, s, nil
}

// ExchangeGroups asks groups according to strategy, caching definitive answers.
func (f *Forwarder) ExchangeGroups(ctx context.Context, groups []ResolvedGroup, strategy UpstreamStrategy, q dnsmessage.Message) (ExchangeResult, error) {
	if len(q.Questions) != 1 {
		return ExchangeResult{}, errors.New("one question per query")
	}
	strategy = EffectiveStrategy(strategy)
	key := cacheKey{
		name: strings.ToLower(q.Questions[0].Name.String()),
		typ:  q.Questions[0].Type,
		srv:  groupsCacheKey(strategy, groups),
	}
	if res, ok := f.cachedGroup(key); ok {
		return res, nil
	}
	res, err := f.exchangeGroupsUncached(ctx, groups, strategy, q)
	if err != nil {
		return ExchangeResult{}, err
	}
	f.storeGroup(key, res)
	return res, nil
}

func groupsCacheKey(strategy UpstreamStrategy, groups []ResolvedGroup) string {
	var b strings.Builder
	b.WriteString(string(strategy))
	for _, g := range groups {
		b.WriteByte('|')
		for i, t := range g.Targets {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(t.Key)
		}
	}
	return b.String()
}

// exchangeGroupsUncached forwards q across groups using strategy without
// reading or writing the response cache.
func (f *Forwarder) exchangeGroupsUncached(ctx context.Context, groups []ResolvedGroup, strategy UpstreamStrategy, q dnsmessage.Message) (ExchangeResult, error) {
	active := make([]ResolvedGroup, 0, len(groups))
	for _, g := range groups {
		if len(g.Targets) > 0 {
			active = append(active, g)
		}
	}
	if len(active) == 0 {
		return ExchangeResult{}, errNoUpstream
	}
	switch EffectiveStrategy(strategy) {
	case StrategyStrict:
		return f.runStrict(ctx, active, q)
	case StrategyParallel:
		return f.runParallel(ctx, active, q)
	case StrategyFastest:
		ordered := f.orderByFastest(active)
		return f.runStaggered(ctx, ordered, q, true)
	default:
		return f.runStaggered(ctx, active, q, false)
	}
}

type groupAnswer struct {
	idx  int
	key  string
	res  ExchangeResult
	took time.Duration
	err  error
}

// runStrict asks groups strictly one at a time in order, never querying a
// lower-priority group until the current one returns an error or non-definitive
// reply (such as SERVFAIL or REFUSED).
func (f *Forwarder) runStrict(ctx context.Context, groups []ResolvedGroup, q dnsmessage.Message) (ExchangeResult, error) {
	var lastErr error
	var lastNonDef *ExchangeResult
	for _, g := range groups {
		if ctx.Err() != nil {
			return ExchangeResult{}, ctx.Err()
		}
		res, err := f.askGroup(ctx, g, q)
		if err != nil {
			lastErr = err
			continue
		}
		if isDefinitive(res.Msg) {
			return res, nil
		}
		cp := res
		lastNonDef = &cp
	}
	if lastNonDef != nil {
		return *lastNonDef, nil
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return ExchangeResult{}, lastErr
}

// runParallel launches every target across all groups simultaneously and
// returns the first definitive answer, cancelling slower in-flight queries.
func (f *Forwarder) runParallel(ctx context.Context, groups []ResolvedGroup, q dnsmessage.Message) (ExchangeResult, error) {
	var targets []ResolvedTarget
	for _, g := range groups {
		targets = append(targets, g.Targets...)
	}
	if len(targets) == 0 {
		return ExchangeResult{}, errNoUpstream
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan groupAnswer, len(targets))
	for _, t := range targets {
		target := t
		go func() {
			start := timeNow()
			res, err := f.askTarget(ctx, target, q)
			results <- groupAnswer{key: target.Key, res: res, took: timeNow().Sub(start), err: err}
		}()
	}
	var lastErr error
	var lastNonDef *ExchangeResult
	for range len(targets) {
		select {
		case r := <-results:
			if r.err != nil {
				lastErr = r.err
				continue
			}
			if isDefinitive(r.res.Msg) {
				return r.res, nil
			}
			cp := r.res
			lastNonDef = &cp
		case <-ctx.Done():
			if lastNonDef != nil {
				return *lastNonDef, nil
			}
			return ExchangeResult{}, ctx.Err()
		}
	}
	if lastNonDef != nil {
		return *lastNonDef, nil
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return ExchangeResult{}, lastErr
}

// runStaggered asks groups in order, starting the next group when the previous
// has not answered within stagger or failed; when recordRTT is set, updates
// EWMA latency stats for StrategyFastest and penalizes earlier groups that
// lost the stagger race so dead/slow servers do not stay permanently untried.
func (f *Forwarder) runStaggered(ctx context.Context, groups []ResolvedGroup, q dnsmessage.Message, recordRTT bool) (ExchangeResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan groupAnswer, len(groups))
	startedAt := make([]time.Time, len(groups))
	done := make([]bool, len(groups))
	next, pending := 0, 0
	start := func() {
		idx := next
		g := groups[idx]
		startedAt[idx] = timeNow()
		next++
		pending++
		go func() {
			t0 := timeNow()
			res, err := f.askGroup(ctx, g, q)
			results <- groupAnswer{idx: idx, key: g.Key, res: res, took: timeNow().Sub(t0), err: err}
		}()
	}
	start()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var lastErr error
	var lastNonDef *ExchangeResult
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			done[r.idx] = true
			if r.err == nil && isDefinitive(r.res.Msg) {
				if recordRTT {
					now := timeNow()
					f.recordRTT(r.key, r.took, true)
					for i := 0; i < r.idx; i++ {
						if !done[i] && !startedAt[i].IsZero() {
							f.recordStaggerLoss(groups[i].Key, now.Sub(startedAt[i]))
						}
					}
				}
				return r.res, nil
			}
			if recordRTT && ctx.Err() == nil {
				f.recordRTT(r.key, r.took, false)
			}
			if r.err != nil {
				lastErr = r.err
			} else {
				cp := r.res
				lastNonDef = &cp
			}
			if next < len(groups) {
				start()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if next < len(groups) {
				start()
				timer.Reset(stagger)
			}
		case <-ctx.Done():
			if lastNonDef != nil {
				return *lastNonDef, nil
			}
			return ExchangeResult{}, ctx.Err()
		}
	}
	if lastNonDef != nil {
		return *lastNonDef, nil
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return ExchangeResult{}, lastErr
}

// recordStaggerLoss records that an earlier group was given at least one
// stagger window and still lost to a later group, marking it tried with a
// penalized RTT and brief cooldown so dead/hung servers do not remain first.
func (f *Forwarder) recordStaggerLoss(key string, elapsed time.Duration) {
	if key == "" {
		return
	}
	now := timeNow()
	if elapsed < stagger {
		elapsed = stagger
	}
	penalty := elapsed + stagger
	f.rttMu.Lock()
	defer f.rttMu.Unlock()
	if f.rttStats == nil {
		f.rttStats = map[string]*rttStat{}
	}
	st := f.rttStats[key]
	if st == nil {
		st = &rttStat{}
		f.rttStats[key] = st
	}
	if st.samples == 0 {
		st.ewma = penalty
	} else {
		st.ewma = time.Duration(0.7*float64(st.ewma) + 0.3*float64(penalty))
	}
	st.samples++
	st.failUntil = now.Add(fastestFailCooldown)
}

func (f *Forwarder) recordRTT(key string, took time.Duration, ok bool) {
	if key == "" {
		return
	}
	now := timeNow()
	f.rttMu.Lock()
	defer f.rttMu.Unlock()
	if f.rttStats == nil {
		f.rttStats = map[string]*rttStat{}
	}
	st := f.rttStats[key]
	if st == nil {
		st = &rttStat{}
		f.rttStats[key] = st
	}
	if !ok {
		st.failUntil = now.Add(fastestFailCooldown)
		return
	}
	st.failUntil = time.Time{}
	if took < time.Millisecond {
		took = time.Millisecond
	}
	if st.samples == 0 {
		st.ewma = took
	} else {
		st.ewma = time.Duration(0.7*float64(st.ewma) + 0.3*float64(took))
	}
	st.samples++
}

func (f *Forwarder) orderByFastest(groups []ResolvedGroup) []ResolvedGroup {
	if len(groups) <= 1 {
		return groups
	}
	now := timeNow()
	f.rttMu.Lock()
	f.fastTick++
	tick := f.fastTick
	type scored struct {
		g       ResolvedGroup
		failed  bool
		untried bool
		ewma    time.Duration
		idx     int
	}
	list := make([]scored, len(groups))
	for i, g := range groups {
		s := scored{g: g, idx: i, untried: true}
		if st := f.rttStats[g.Key]; st != nil {
			s.failed = now.Before(st.failUntil)
			if st.samples > 0 {
				s.untried = false
				s.ewma = st.ewma
			}
		}
		list[i] = s
	}
	f.rttMu.Unlock()

	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.failed != b.failed {
			return !a.failed
		}
		if a.untried != b.untried {
			return a.untried // measure untried entries promptly
		}
		if a.ewma != b.ewma {
			return a.ewma < b.ewma
		}
		return a.idx < b.idx
	})
	out := make([]ResolvedGroup, len(list))
	for i, s := range list {
		out[i] = s.g
	}
	// Periodically re-probe a non-leading healthy group so a server that
	// became faster (e.g. after switching networks) gets promoted.
	if tick%fastestExploreEvery == 0 && len(out) >= 2 && !list[1].failed {
		probeIdx := 1 + int((tick/fastestExploreEvery)%uint64(len(out)-1))
		if !list[probeIdx].failed {
			out[0], out[probeIdx] = out[probeIdx], out[0]
		}
	}
	return out
}

// askGroup queries one logical group (a single custom server, or the dynamic
// system DNS servers raced with internal 300 ms stagger).
func (f *Forwarder) askGroup(ctx context.Context, g ResolvedGroup, q dnsmessage.Message) (ExchangeResult, error) {
	if len(g.Targets) == 1 {
		return f.askTarget(ctx, g.Targets[0], q)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan groupAnswer, len(g.Targets))
	next, pending := 0, 0
	start := func() {
		t := g.Targets[next]
		next++
		pending++
		go func() {
			res, err := f.askTarget(ctx, t, q)
			results <- groupAnswer{res: res, err: err}
		}()
	}
	start()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var lastErr error
	var lastNonDef *ExchangeResult
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err == nil && isDefinitive(r.res.Msg) {
				return r.res, nil
			}
			if r.err != nil {
				lastErr = r.err
			} else {
				cp := r.res
				lastNonDef = &cp
			}
			if next < len(g.Targets) {
				start()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if next < len(g.Targets) {
				start()
				timer.Reset(stagger)
			}
		case <-ctx.Done():
			if lastNonDef != nil {
				return *lastNonDef, nil
			}
			return ExchangeResult{}, ctx.Err()
		}
	}
	if lastNonDef != nil {
		return *lastNonDef, nil
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return ExchangeResult{}, lastErr
}

// askTarget queries one concrete target over its configured route (direct or
// exit node); an exit-routed target automatically falls back to direct when
// the exit node is unavailable or fails.
func (f *Forwarder) askTarget(ctx context.Context, target ResolvedTarget, q dnsmessage.Message) (ExchangeResult, error) {
	if target.Route == RouteExit {
		if f.ExitDial != nil {
			m, netID, err := f.askViaExit(ctx, target, q)
			if err == nil && isDefinitive(m) {
				return ExchangeResult{Msg: m, Upstream: target.Label, Network: netID}, nil
			}
			// Exit node unavailable or failed: fall back to a direct connection.
			dm, derr := f.askDirect(ctx, target, q)
			if derr == nil {
				return ExchangeResult{Msg: dm, Upstream: target.Label, DirectFallback: true}, nil
			}
			if err == nil {
				return ExchangeResult{Msg: m, Upstream: target.Label, Network: netID}, nil
			}
			return ExchangeResult{}, err
		}
		dm, derr := f.askDirect(ctx, target, q)
		if derr != nil {
			return ExchangeResult{}, derr
		}
		return ExchangeResult{Msg: dm, Upstream: target.Label, DirectFallback: true}, nil
	}
	m, err := f.askDirect(ctx, target, q)
	if err != nil {
		return ExchangeResult{}, err
	}
	return ExchangeResult{Msg: m, Upstream: target.Label}, nil
}

// askDirect queries target directly via DirectDial (bypassing global exit
// routes when active).
func (f *Forwarder) askDirect(ctx context.Context, target ResolvedTarget, q dnsmessage.Message) (dnsmessage.Message, error) {
	dial := f.directDialFn()
	p := target.Parsed
	switch p.Proto {
	case ProtoTCP:
		return f.askTCPWith(ctx, dial, p.AddrPort, q)
	case ProtoDoT:
		ip, err := f.resolveBootstrapIP(ctx, p.Host, "direct", target.Bootstrap, nil)
		if err != nil {
			return dnsmessage.Message{}, err
		}
		return f.askDoT(ctx, dial, p.Host, joinHostPort(ip.String(), p.Port), q)
	case ProtoDoH:
		ip, err := f.resolveBootstrapIP(ctx, p.Host, "direct", target.Bootstrap, nil)
		if err != nil {
			return dnsmessage.Message{}, err
		}
		m, _, err := f.askDoHTarget(ctx, target, "direct", dial, "", joinHostPort(ip.String(), p.Port), q)
		return m, err
	default:
		return f.askWith(ctx, dial, p.AddrPort, q)
	}
}

// askViaExit queries target through f.ExitDial (auto-upgrading plain UDP to
// RFC 1035 TCP DNS on TCP-only backends such as EasyTier Fusion SOCKS5, and
// resolving hostname DoH/DoT through the exit when needed).
func (f *Forwarder) askViaExit(ctx context.Context, target ResolvedTarget, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	p := target.Parsed
	effNet, effNode := target.ExitNetwork, target.ExitNode
	if effNet == "" {
		if prov, ok := f.ExitDial.(interface{ ActiveGlobalExit() (string, string) }); ok {
			effNet, effNode = prov.ActiveGlobalExit()
			if effNet == "" {
				return dnsmessage.Message{}, "", ErrExitUnavailable
			}
		}
	}
	resolvedNet := effNet
	dialExit := func(dctx context.Context, network, addr string) (net.Conn, error) {
		c, netID, err := f.ExitDial.DialExit(dctx, effNet, effNode, network, addr)
		if netID != "" {
			resolvedNet = netID
		}
		return c, err
	}
	routeKey := "exit:" + effNet + ":" + effNode
	switch p.Proto {
	case ProtoUDP:
		m, err := f.askWith(ctx, dialExit, p.AddrPort, q)
		if errors.Is(err, ErrExitTCPOnly) {
			m, err = f.askTCPWith(ctx, dialExit, p.AddrPort, q)
		}
		return m, resolvedNet, err
	case ProtoTCP:
		m, err := f.askTCPWith(ctx, dialExit, p.AddrPort, q)
		return m, resolvedNet, err
	case ProtoDoT:
		dialAddr := joinHostPort(p.Host, p.Port)
		if target.Bootstrap.IsValid() {
			dialAddr = joinHostPort(target.Bootstrap.String(), p.Port)
		} else if p.AddrPort.IsValid() {
			dialAddr = p.AddrPort.String()
		}
		m, err := f.askDoT(ctx, dialExit, p.Host, dialAddr, q)
		if errors.Is(err, ErrExitNeedsIP) {
			ip, berr := f.resolveBootstrapIP(ctx, p.Host, routeKey, target.Bootstrap, dialExit)
			if berr != nil {
				return dnsmessage.Message{}, resolvedNet, berr
			}
			m, err = f.askDoT(ctx, dialExit, p.Host, joinHostPort(ip.String(), p.Port), q)
		}
		return m, resolvedNet, err
	case ProtoDoH:
		dialAddr := joinHostPort(p.Host, p.Port)
		if target.Bootstrap.IsValid() {
			dialAddr = joinHostPort(target.Bootstrap.String(), p.Port)
		} else if p.AddrPort.IsValid() {
			dialAddr = p.AddrPort.String()
		}
		m, netID, err := f.askDoHExitTarget(ctx, target, routeKey, effNet, effNode, dialAddr, q)
		if errors.Is(err, ErrExitNeedsIP) {
			ip, berr := f.resolveBootstrapIP(ctx, p.Host, routeKey, target.Bootstrap, dialExit)
			if berr != nil {
				return dnsmessage.Message{}, resolvedNet, berr
			}
			m, netID, err = f.askDoHExitTarget(ctx, target, routeKey, effNet, effNode, joinHostPort(ip.String(), p.Port), q)
		}
		if netID != "" {
			resolvedNet = netID
		}
		return m, resolvedNet, err
	default:
		return dnsmessage.Message{}, "", fmt.Errorf("unsupported DNS protocol %q", p.Proto)
	}
}

// stagger is how long the forwarder waits for a server before it also
// asks the next one.
const stagger = 300 * time.Millisecond

type answerFrom struct {
	m   dnsmessage.Message
	s   netip.AddrPort
	err error
}

// race asks the servers in order, starting the next one when the previous
// has not answered within stagger (or failed / returned SERVFAIL or REFUSED),
// and returns the first definitive answer. A dead first server therefore costs
// a fraction of a second.
func (f *Forwarder) race(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if len(servers) == 0 {
		return dnsmessage.Message{}, netip.AddrPort{}, errNoUpstream
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan answerFrom, len(servers))
	next, pending := 0, 0
	start := func() {
		s := servers[next]
		next++
		pending++
		go func() {
			m, err := f.ask(ctx, s, q)
			results <- answerFrom{m, s, err}
		}()
	}
	start()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var lastErr error
	var lastNonDef *answerFrom
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err == nil && isDefinitive(r.m) {
				return r.m, r.s, nil
			}
			if r.err != nil {
				lastErr = r.err
			} else {
				cp := r
				lastNonDef = &cp
			}
			if next < len(servers) {
				start()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if next < len(servers) {
				start()
				timer.Reset(stagger)
			}
		case <-ctx.Done():
			if lastNonDef != nil {
				return lastNonDef.m, lastNonDef.s, nil
			}
			return dnsmessage.Message{}, netip.AddrPort{}, ctx.Err()
		}
	}
	if lastNonDef != nil {
		return lastNonDef.m, lastNonDef.s, nil
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return dnsmessage.Message{}, netip.AddrPort{}, lastErr
}

// Flush empties the response cache, bootstrap cache, pooled DoH clients, and
// EWMA latency statistics.
func (f *Forwarder) Flush() {
	f.mu.Lock()
	f.cache = nil
	f.bootCache = nil
	oldClients := f.dohClients
	f.dohClients = nil
	f.mu.Unlock()
	for _, c := range oldClients {
		c.client.CloseIdleConnections()
	}
	f.rttMu.Lock()
	f.rttStats = nil
	f.rttMu.Unlock()
}

func (f *Forwarder) cached(k cacheKey) (dnsmessage.Message, netip.AddrPort, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.cache[k]
	if !ok {
		return dnsmessage.Message{}, netip.AddrPort{}, false
	}
	now := timeNow()
	if !now.Before(e.expires) {
		delete(f.cache, k)
		return dnsmessage.Message{}, netip.AddrPort{}, false
	}
	return ageMessage(e.msg, now.Sub(e.stored)), e.from, true
}

func (f *Forwarder) cachedGroup(k cacheKey) (ExchangeResult, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.cache[k]
	if !ok {
		return ExchangeResult{}, false
	}
	now := timeNow()
	if !now.Before(e.expires) {
		delete(f.cache, k)
		return ExchangeResult{}, false
	}
	return ExchangeResult{
		Msg:            ageMessage(e.msg, now.Sub(e.stored)),
		Upstream:       e.upstream,
		Network:        e.network,
		DirectFallback: e.directFallback,
	}, true
}

func ageMessage(m dnsmessage.Message, elapsed time.Duration) dnsmessage.Message {
	age := uint32(elapsed / time.Second)
	m.Answers = ageRRs(m.Answers, age)
	m.Authorities = ageRRs(m.Authorities, age)
	m.Additionals = ageRRs(m.Additionals, age)
	return m
}

func ageRRs(rrs []dnsmessage.Resource, age uint32) []dnsmessage.Resource {
	out := make([]dnsmessage.Resource, len(rrs))
	for i, r := range rrs {
		if r.Header.Type != dnsmessage.TypeOPT {
			if r.Header.TTL > age {
				r.Header.TTL -= age
			} else {
				r.Header.TTL = 0
			}
		}
		out[i] = r
	}
	return out
}

func cacheTTL(m dnsmessage.Message) time.Duration {
	switch {
	case m.Header.Truncated:
		return 0
	case m.Header.RCode == dnsmessage.RCodeSuccess && len(m.Answers) > 0:
		ttl := maxCacheTTL
		for _, a := range m.Answers {
			ttl = min(ttl, time.Duration(a.Header.TTL)*time.Second)
		}
		return ttl
	case m.Header.RCode == dnsmessage.RCodeSuccess || m.Header.RCode == dnsmessage.RCodeNameError:
		var ttl time.Duration
		for _, a := range m.Authorities {
			if s, ok := a.Body.(*dnsmessage.SOAResource); ok {
				ttl = min(time.Duration(min(a.Header.TTL, s.MinTTL))*time.Second, maxNegativeTTL)
			}
		}
		return ttl
	default:
		return 0
	}
}

// store caches an answer for its lowest TTL (successes, up to 5 minutes)
// or its SOA minimum (no such name / no data, up to a minute). Failures
// and truncated answers are not cached.
func (f *Forwarder) store(k cacheKey, m dnsmessage.Message, from netip.AddrPort) {
	ttl := cacheTTL(m)
	if ttl <= 0 {
		return
	}
	f.putCache(k, cacheEntry{msg: m, from: from, upstream: from.String()}, ttl)
}

func (f *Forwarder) storeGroup(k cacheKey, res ExchangeResult) {
	ttl := cacheTTL(res.Msg)
	if ttl <= 0 {
		return
	}
	f.putCache(k, cacheEntry{
		msg:            res.Msg,
		upstream:       res.Upstream,
		network:        res.Network,
		directFallback: res.DirectFallback,
	}, ttl)
}

func (f *Forwarder) putCache(k cacheKey, entry cacheEntry, ttl time.Duration) {
	maxEntries := f.MaxEntries
	if maxEntries <= 0 {
		maxEntries = 2048
	}
	now := timeNow()
	entry.stored = now
	entry.expires = now.Add(ttl)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		f.cache = map[cacheKey]cacheEntry{}
	}
	if len(f.cache) >= maxEntries {
		for key, e := range f.cache {
			if !now.Before(e.expires) {
				delete(f.cache, key)
			}
		}
		for key := range f.cache {
			if len(f.cache) < maxEntries {
				break
			}
			delete(f.cache, key)
		}
	}
	f.cache[k] = entry
}

// ask sends one query to one server using f.Dial (or net.Dialer), retrying
// over TCP when truncated.
func (f *Forwarder) ask(ctx context.Context, s netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, error) {
	dial := f.Dial
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	return f.askWith(ctx, dial, s, q)
}

// askWith sends one query to s using dial over UDP, retrying over TCP when
// truncated.
func (f *Forwarder) askWith(ctx context.Context, dial DialFunc, s netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	q.Header.ID = uint16(rand.Uint32())
	q.Header.RecursionDesired = true
	q.Header.Response = false
	packed, err := q.Pack()
	if err != nil {
		return dnsmessage.Message{}, err
	}
	m, err := f.roundTripWith(ctx, dial, "udp", s, packed, q)
	if err == nil && m.Header.Truncated {
		m, err = f.roundTripWith(ctx, dial, "tcp", s, packed, q)
	}
	return m, err
}

// askTCPWith sends one query to s over RFC 1035 TCP DNS using dial.
func (f *Forwarder) askTCPWith(ctx context.Context, dial DialFunc, s netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	q.Header.ID = uint16(rand.Uint32())
	q.Header.RecursionDesired = true
	q.Header.Response = false
	packed, err := q.Pack()
	if err != nil {
		return dnsmessage.Message{}, err
	}
	return f.roundTripWith(ctx, dial, "tcp", s, packed, q)
}

func (f *Forwarder) roundTrip(ctx context.Context, network string, s netip.AddrPort, packed []byte, q dnsmessage.Message) (dnsmessage.Message, error) {
	dial := f.Dial
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	return f.roundTripWith(ctx, dial, network, s, packed, q)
}

func (f *Forwarder) roundTripWith(ctx context.Context, dial DialFunc, network string, s netip.AddrPort, packed []byte, q dnsmessage.Message) (dnsmessage.Message, error) {
	conn, err := dial(ctx, network, s.String())
	if err != nil {
		return dnsmessage.Message{}, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if network == "tcp" {
		buf := make([]byte, 2+len(packed))
		binary.BigEndian.PutUint16(buf, uint16(len(packed)))
		copy(buf[2:], packed)
		if _, err := conn.Write(buf); err != nil {
			return dnsmessage.Message{}, err
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			return dnsmessage.Message{}, err
		}
		body := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return dnsmessage.Message{}, err
		}
		return matchReply(body, q)
	}
	if _, err := conn.Write(packed); err != nil {
		return dnsmessage.Message{}, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return dnsmessage.Message{}, err
		}
		if m, err := matchReply(buf[:n], q); err == nil {
			return m, nil
		}
		// A stray or spoofed datagram: keep waiting for ours.
	}
}

// matchReply parses an answer and checks it belongs to q.
func matchReply(b []byte, q dnsmessage.Message) (dnsmessage.Message, error) {
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		return m, err
	}
	if !m.Header.Response || m.Header.ID != q.Header.ID || len(m.Questions) != 1 ||
		!strings.EqualFold(m.Questions[0].Name.String(), q.Questions[0].Name.String()) || m.Questions[0].Type != q.Questions[0].Type {
		return m, errors.New("mismatched reply")
	}
	return m, nil
}

// buildResolvedGroups resolves UpstreamEntry entries into concrete query
// groups using sysAddrs for the dynamic "system" placeholder.
func buildResolvedGroups(entries []UpstreamEntry, sysAddrs []netip.AddrPort) []ResolvedGroup {
	groups := make([]ResolvedGroup, 0, len(entries))
	for _, raw := range entries {
		e := normalizeEntry(raw)
		switch e.Kind {
		case UpstreamSystem:
			if len(sysAddrs) == 0 {
				continue
			}
			targets := make([]ResolvedTarget, 0, len(sysAddrs))
			for _, ap := range sysAddrs {
				targets = append(targets, ResolvedTarget{
					Key:   "sys:" + ap.String(),
					Label: ap.String(),
					Parsed: ParsedUpstream{
						Proto:    ProtoUDP,
						AddrPort: ap,
						Host:     ap.Addr().String(),
						Port:     ap.Port(),
						Raw:      ap.String(),
					},
					Route: RouteDirect,
				})
			}
			groups = append(groups, ResolvedGroup{Key: "system", Targets: targets})
		case UpstreamCustom:
			p, err := ParseUpstream(e.Address)
			if err != nil {
				continue
			}
			boot, _ := ParseBootstrap(e.Bootstrap)
			route := e.Route
			if route == "" {
				route = RouteDirect
			}
			key := fmt.Sprintf("custom:%s:%s:%s:%s:%s", p.Raw, boot.String(), route, e.ExitNetwork, e.ExitNode)
			groups = append(groups, ResolvedGroup{
				Key: key,
				Targets: []ResolvedTarget{{
					Key:         key,
					Label:       p.Raw,
					Parsed:      p,
					Bootstrap:   boot,
					Route:       route,
					ExitNetwork: e.ExitNetwork,
					ExitNode:    e.ExitNode,
				}},
			})
		}
	}
	return slices.Clip(groups)
}
