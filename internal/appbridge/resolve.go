package appbridge

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// PeerRefresher is an optional Provider extension supporting bounded on-demand
// active samehost (TCP 25880) discovery sweeps during Resolve.
type PeerRefresher interface {
	RefreshPeers(ctx context.Context, force bool)
}

// TargetRefresher optionally narrows explicit discovery to the requested target.
type TargetRefresher interface {
	RefreshTarget(ctx context.Context, q bridge.ResolveQuery)
}

// MissRefresher limits cache misses to known paths under ordinary retry rules.
type MissRefresher interface {
	RefreshMiss(ctx context.Context, q bridge.ResolveQuery)
}

// refreshFlight retains a completion barrier until the cooldown expires.
type refreshFlight struct {
	done     chan struct{}
	finished time.Time
	canceled bool
}

// Resolve filters cached records, sharing bounded refreshes across callers.
func (h *Hub) Resolve(ctx context.Context, _ bridge.Caller, q bridge.ResolveQuery) ([]bridge.PeerRecord, error) {
	if err := h.requireEnabled(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	observed := time.Now()
	if !q.Refresh {
		out := h.filterPeers(q)
		if len(out) > 0 || (q.NodeID.IsZero() && strings.TrimSpace(q.Service) == "") {
			return out, nil
		}
	}
	refreshed, err := h.refresh(ctx, q, observed)
	if err != nil {
		return nil, err
	}
	if !q.Refresh && !refreshed {
		return nil, nil
	}
	return h.filterPeers(q), nil
}

// refresh uses separate budgets for implicit sweeps and explicit targets. Legacy
// providers scan globally, so all requests of each kind share a single slot.
func (h *Hub) refresh(ctx context.Context, q bridge.ResolveQuery, observed time.Time) (bool, error) {
	target, scoped := h.provider.(TargetRefresher)
	miss, scopedMiss := h.provider.(MissRefresher)
	legacy, canSweep := h.provider.(PeerRefresher)
	forced := bridge.ResolveQuery{Refresh: true}
	if scoped || scopedMiss {
		forced = q
		forced.Refresh = true
		forced.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Host), "."))
		forced.PublicNetID = strings.ToLower(strings.TrimSpace(q.PublicNetID))
		forced.Service = strings.ToLower(strings.TrimSpace(q.Service))
		forced.MetaKey = strings.TrimSpace(q.MetaKey)
		forced.MetaValue = strings.TrimSpace(q.MetaValue)
	}
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		h.mu.Lock()
		cooldown := h.resolveCooldown
		if cooldown <= 0 {
			cooldown = resolveRefreshCooldown
		}
		now := time.Now()
		for k, f := range h.refreshes {
			if !f.finished.IsZero() && now.Sub(f.finished) >= cooldown {
				delete(h.refreshes, k)
			}
		}
		// A pending explicit request already covers a miss on the same target.
		key := forced
		if !q.Refresh && h.refreshes[forced] == nil {
			if scopedMiss {
				key.Refresh = false
			} else {
				key = bridge.ResolveQuery{}
			}
		}
		if f := h.refreshes[key]; f != nil {
			finished := f.finished
			h.mu.Unlock()
			if !finished.IsZero() {
				// A refresh may have finished while the initial peer read was in progress.
				return finished.After(observed), ctx.Err()
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-f.done:
				if f.canceled {
					continue
				}
				return true, ctx.Err()
			}
		}
		// A scoped miss may already own the path. Wait for it to release the
		// path, then recheck explicit admission since a miss can do no work.
		if q.Refresh && scopedMiss && scoped {
			implicit := forced
			implicit.Refresh = false
			if f := h.refreshes[implicit]; f != nil && f.finished.IsZero() {
				h.mu.Unlock()
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-f.done:
					continue
				}
			}
		}
		// Bound the number of distinct untrusted query keys retained during a cooldown.
		if len(h.refreshes) >= 128 || (!canSweep && !(scoped && q.Refresh) && !(scopedMiss && !q.Refresh)) {
			h.mu.Unlock()
			return false, nil
		}
		f := &refreshFlight{done: make(chan struct{})}
		h.refreshes[key] = f
		h.mu.Unlock()
		if q.Refresh && scoped {
			target.RefreshTarget(ctx, forced)
		} else if !q.Refresh && scopedMiss {
			miss.RefreshMiss(ctx, key)
		} else {
			legacy.RefreshPeers(ctx, q.Refresh)
		}
		h.mu.Lock()
		if ctx.Err() != nil {
			f.canceled = true
			delete(h.refreshes, key)
		} else {
			f.finished = time.Now()
		}
		close(f.done)
		h.mu.Unlock()
		return true, ctx.Err()
	}
}

// filterPeers projects each evidenced path separately so legacy fields also
// describe only the matching addresses and service advertisements.
func (h *Hub) filterPeers(q bridge.ResolveQuery) []bridge.PeerRecord {
	var out []bridge.PeerRecord
	for _, p := range h.buildPeerRecords() {
		if len(p.Paths) == 0 {
			if matchResolveQuery(p, q) {
				out = append(out, p)
			}
			continue
		}
		for _, path := range p.Paths {
			if path.NetworkID == "" {
				continue
			}
			p.Paths = []bridge.PeerPath{path}
			for _, item := range bridge.SplitPeerPaths([]bridge.PeerRecord{p}) {
				if matchResolveQuery(item, q) {
					item.Paths = p.Paths
					out = append(out, item)
				}
			}
		}
	}
	return out
}

// ResolveRefresh implements bridge.RefreshResolver by running an immediate
// bounded on-demand samehost sweep before applying ResolveQuery filters.
func (h *Hub) ResolveRefresh(ctx context.Context, caller bridge.Caller, q bridge.ResolveQuery) ([]bridge.PeerRecord, error) {
	q.Refresh = true
	return h.Resolve(ctx, caller, q)
}

var _ bridge.RefreshResolver = (*Hub)(nil)

// matchResolveQuery reports whether peer record p satisfies every non-empty filter in q.
func matchResolveQuery(p bridge.PeerRecord, q bridge.ResolveQuery) bool {
	if !q.NodeID.IsZero() && p.NodeID != q.NodeID {
		return false
	}
	if pub := strings.TrimSpace(q.PublicNetID); pub != "" {
		if !slices.ContainsFunc(p.PublicNetIDs, func(s string) bool { return strings.EqualFold(s, pub) }) {
			return false
		}
	}
	svc, mk := strings.TrimSpace(q.Service), strings.TrimSpace(q.MetaKey)
	if svc != "" || mk != "" {
		mv := strings.TrimSpace(q.MetaValue)
		matched := false
		for _, s := range p.Services {
			if svc != "" && !strings.EqualFold(s.Service, svc) {
				continue
			}
			if val, ok := s.Meta[mk]; mk == "" || (ok && (mv == "" || val == mv)) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(q.Host)), "."); host != "" {
		matched := strings.EqualFold(p.DisplayName, host) ||
			strings.EqualFold(p.Hostname, host) ||
			strings.EqualFold(strings.TrimSuffix(p.ScopedDomain, "."), host) ||
			slices.Contains(p.IPv4s, host) ||
			slices.Contains(p.IPv6s, host)
		if !matched {
			return false
		}
	}
	return true
}
