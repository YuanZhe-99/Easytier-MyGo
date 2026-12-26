package dnsmanager

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/net/dns/dnsmessage"
)

// Metrics reports lifetime request counts without query names or endpoints.
// UpstreamRequests counts DNS writes, HTTP requests written and instance
// exchanges submitted. ProbeRequests covers the same events during checks.
type Metrics struct {
	UpstreamRequests, ProbeRequests, SystemProbes, CacheHits, Coalesced uint64
}

// dnsCounters separates probe traffic from user activity across transports.
type dnsCounters struct{ requests, probes, system, hits, joined atomic.Uint64 }

// Metrics snapshots the manager's DNS counters.
func (m *Manager) Metrics() Metrics { return m.fwd.Metrics() }

// Metrics snapshots the forwarder's DNS counters.
func (f *Forwarder) Metrics() Metrics {
	c := &f.counts
	return Metrics{UpstreamRequests: c.requests.Load(), ProbeRequests: c.probes.Load(), SystemProbes: c.system.Load(), CacheHits: c.hits.Load(), Coalesced: c.joined.Load()}
}

// probeKey identifies preflight and loop checks, which must always reach the wire.
type probeKey struct{}

// sent accounts for one submitted request, including retries and bootstrap traffic.
func (f *Forwarder) sent(ctx context.Context) {
	if ctx.Value(probeKey{}) != nil {
		f.counts.probes.Add(1)
	} else {
		f.counts.requests.Add(1)
	}
}

// resolutionView separates overlapping split, global and user-defined routes.
type resolutionView struct {
	rule            Rule
	network, suffix string
	policy          uint64
}

// viewKey carries routing identity through the existing exchanger interfaces.
type viewKey struct{}

// instanceExchange shares live instance requests without persisting their answers.
type instanceExchange struct {
	f       *Forwarder
	ex      Exchanger
	network string
}

// Exchange counts each handoff to a userspace resolver once.
func (i instanceExchange) Exchange(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if i.ex == nil {
		return dnsmessage.Message{}, netip.AddrPort{}, errNoUpstream
	}
	res, err := i.f.shared(ctx, q, "instance:"+i.network, func(ctx context.Context) (ExchangeResult, error) {
		i.f.sent(ctx)
		msg, _, err := i.ex.Exchange(ctx, servers, q)
		return ExchangeResult{Msg: msg}, err
	})
	return res.Msg, netip.AddrPort{}, err
}

// flight holds one operation while at least one caller still needs its answer.
type flight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	entry   cacheEntry
	err     error
}

// answer restores each caller's question spelling and transaction ID.
func (e cacheEntry) answer(q dnsmessage.Message) ExchangeResult {
	res := e.ExchangeResult
	res.Msg = ageMessage(res.Msg, timeNow().Sub(e.stored))
	res.Msg.Header.ID = q.Header.ID
	res.Msg.Questions = slices.Clone(q.Questions)
	return res
}

// shared atomically checks the cache and joins compatible DNS requests. The
// packed key includes class, flags and EDNS options. Each waiter owns its
// deadline. The last departure cancels the independent upstream operation.
func (f *Forwarder) shared(ctx context.Context, q dnsmessage.Message, servers string, exchange func(context.Context) (ExchangeResult, error)) (ExchangeResult, error) {
	if err := ctx.Err(); err != nil {
		return ExchangeResult{}, err
	}
	wire := q
	wire.Header.ID = 0
	wire.Questions = slices.Clone(q.Questions)
	name := &wire.Questions[0].Name
	for i := range int(name.Length) {
		if name.Data[i] >= 'A' && name.Data[i] <= 'Z' {
			name.Data[i] += 'a' - 'A'
		}
	}
	wire.Additionals = slices.Clone(q.Additionals)
	wire.Answers = slices.Clone(q.Answers)
	wire.Authorities = slices.Clone(q.Authorities)
	packed, err := wire.Pack()
	if err != nil {
		return ExchangeResult{}, err
	}
	view, _ := ctx.Value(viewKey{}).(resolutionView)
	key := cacheKey{wire: string(packed), srv: servers, view: view}
	if ctx.Value(probeKey{}) != nil {
		res, err := exchange(ctx)
		res.Msg.Header.ID = q.Header.ID
		return res, err
	}
	f.mu.Lock()
	key.generation = f.generation
	if e, ok := f.cache[key]; ok && timeNow().Before(e.expires) {
		f.mu.Unlock()
		f.counts.hits.Add(1)
		return e.answer(q), nil
	}
	call := f.flights[key]
	if call == nil {
		if f.flights == nil {
			f.flights = make(map[cacheKey]*flight)
		}
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &flight{done: make(chan struct{}), cancel: cancel}
		f.flights[key] = call
		go func() {
			defer cancel()
			res, err := exchange(work)
			entry := cacheEntry{ExchangeResult: res, stored: timeNow()}
			f.mu.Lock()
			if f.flights[key] == call {
				delete(f.flights, key)
				if err == nil && key.generation == f.generation && !res.DirectFallback && !strings.HasPrefix(servers, "instance:") {
					if ttl := cacheTTL(res.Msg); ttl > 0 {
						f.putCacheLocked(key, entry, ttl)
					}
				}
			}
			call.entry, call.err = entry, err
			close(call.done)
			f.mu.Unlock()
		}()
	} else {
		f.counts.joined.Add(1)
	}
	call.waiters++
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		f.mu.Lock()
		call.waiters--
		if call.waiters == 0 && f.flights[key] == call {
			delete(f.flights, key)
			call.cancel()
		}
		f.mu.Unlock()
		return ExchangeResult{}, ctx.Err()
	case <-call.done:
		if call.err != nil {
			return ExchangeResult{}, call.err
		}
		return call.entry.answer(q), nil
	}
}

// pinGlobalExit uses one exit snapshot for both the cache key and dialing.
func (f *Forwarder) pinGlobalExit(groups []ResolvedGroup) []ResolvedGroup {
	provider, ok := f.ExitDial.(interface{ ActiveGlobalExit() (string, string) })
	if !ok {
		return groups
	}
	var network, node string
	pinned := false
	for i, g := range groups {
		copied := false
		for j, t := range g.Targets {
			if t.Route != RouteExit || t.ExitNetwork != "" {
				continue
			}
			if !pinned {
				network, node = provider.ActiveGlobalExit()
				groups = slices.Clone(groups)
				pinned = true
			}
			if !copied {
				groups[i].Targets = slices.Clone(g.Targets)
				copied = true
			}
			groups[i].Targets[j].ExitNetwork, groups[i].Targets[j].ExitNode = network, node
		}
	}
	return groups
}
