package exitroute

import (
	"context"
	"net/netip"
	"slices"
	"strings"
)

// lookupBatch shares one deadline and result set across overlapping syncs.
// Closing done publishes answers to waiters, including after cancellation.
type lookupBatch struct {
	hosts   []string
	cancel  context.CancelFunc
	done    chan struct{}
	answers map[string][]netip.Addr
}

// cancelLookup abandons the batch without waiting for a resolver to return.
// The caller holds m.mu.
func (m *Manager) cancelLookup() {
	if m.lookup != nil {
		m.lookup.cancel()
		m.lookup = nil
	}
}

// refreshHosts releases m.mu during DNS and returns with it held. Only the
// newest Sync may publish answers or proceed to a live route transaction.
func (m *Manager) refreshHosts(uris []string) bool {
	now := m.now()
	var hosts []string
	for _, uri := range uris {
		host := strings.ToLower(ExtractHost(uri))
		if host == "" || now.Before(m.resolved[host].retry) {
			continue
		}
		if _, err := netip.ParseAddr(host); err != nil {
			hosts = append(hosts, host)
		}
	}
	for host, c := range m.resolved {
		if !now.Before(c.expires) && !now.Before(c.retry) {
			delete(m.resolved, host)
		}
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	if len(hosts) == 0 {
		m.cancelLookup()
		return true
	}
	b := m.lookup
	if b == nil || !slices.Equal(b.hosts, hosts) {
		m.cancelLookup()
		ctx, cancel := context.WithTimeout(context.Background(), resolveCallLimit)
		b = &lookupBatch{hosts: hosts, cancel: cancel, done: make(chan struct{}), answers: make(map[string][]netip.Addr)}
		m.lookup = b
		go m.lookupHosts(ctx, b)
	}
	generation := m.generation
	m.mu.Unlock()
	<-b.done
	m.mu.Lock()
	if generation != m.generation || m.lookup != b {
		return false
	}
	m.cancelLookup()
	now = m.now()
	for host, addrs := range b.answers {
		c := m.resolved[host]
		if len(addrs) > 0 {
			c = cachedResolve{addrs: addrs, retry: now.Add(resolveCacheTTL), expires: now.Add(resolveCacheTTL + resolveStaleGrace)}
		} else {
			c.retry = now.Add(resolveNegativeTTL)
		}
		m.resolved[host] = c
	}
	return true
}

// lookupHosts bounds the entire batch and admits at most one resolver call per
// manager, including an injected resolver that ignores cancellation. Hosts not
// attempted in time remain eligible on the next pass.
func (m *Manager) lookupHosts(ctx context.Context, b *lookupBatch) {
	defer close(b.done)
	defer b.cancel()
	for _, host := range b.hosts {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case m.lookupSlot <- struct{}{}:
		}
		result := make(chan []netip.Addr, 1)
		go func() {
			defer func() { <-m.lookupSlot }()
			if ctx.Err() != nil {
				return
			}
			var addrs []netip.Addr
			var err error
			if m.resolve != nil {
				addrs, err = m.resolve(host)
			} else {
				addrs, err = defaultResolve(ctx, host)
			}
			if err != nil {
				addrs = nil
			}
			result <- slices.Clone(addrs)
		}()
		select {
		case <-ctx.Done():
			b.answers[host] = nil
			return
		case addrs := <-result:
			b.answers[host] = addrs
		}
	}
}
