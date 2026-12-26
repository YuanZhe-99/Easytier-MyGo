package daemon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// beginAsk reserves the path and saves the previous schedule for cancellation.
func (s *sameState) beginAsk(sp *samePeer, now time.Time) time.Time {
	prev := sp.asked
	s.askOrder++
	sp.askOrder, sp.newer = s.askOrder, nil
	sp.renewBy = time.Time{}
	if sp.serviceUntil.After(now) {
		sp.renewBy = sp.serviceUntil
	}
	sp.asking, sp.asked = true, now
	return prev
}

// askPeer asks one peer over its active network transport which computer it is.
func (d *Daemon) askPeer(ctx context.Context, n sameNet, k samePeerKey, owner *samePeer, prev time.Time) {
	found, err := samehost.Ask(ctx, d.sameDial(n), k.addr, n.key)
	<-d.same.sem
	d.finishAsk(k, owner, prev, found, err, !d.currentSameNet(n) || ctx.Err() != nil)
}

// finishAsk applies only current results. The transport can mask cancellation as a dial error.
func (d *Daemon) finishAsk(k samePeerKey, owner *samePeer, prev time.Time, found samehost.Found, err error, canceled bool) {
	s := &d.same
	s.mu.Lock()
	sp := s.peers[k]
	if sp != owner || !sp.asking {
		s.mu.Unlock()
		return
	}
	sp.asking = false
	newer := sp.newer
	sp.newer = nil
	if canceled {
		sp.asked = prev
		s.mu.Unlock()
		return
	}
	if sp.probing {
		// An older latency measurement cannot revise a newer proof or denial.
		current := *sp
		current.probing = false
		sp = &current
		s.peers[k] = sp
	}
	now := time.Now()
	hadServices := len(sp.found.Services) > 0
	changed := false
	reschedule := false
	switch {
	case err == nil:
		sp.verifiedAt = now
		if s.acceptServices(sp, &found, newer, now) {
			changed = true
			s.servicesChanged = true
		}
		if !sp.up {
			changed = true
		}
		if sp.found.ID != found.ID {
			sp.identitySince = now
			sp.fails, sp.reportedKnown = 0, false
			sp.rtt, sp.probed = 0, time.Time{}
			changed = true
		} else if sp.found.NodeID != found.NodeID || !sameServicesEqual(sp.found.Services, found.Services) {
			changed = true
		}
		sp.askFails = 0
		sp.found, sp.up = found, true
	case errors.Is(err, samehost.ErrNoProof) || sp.found.ID != "" && time.Since(sp.verifiedAt) >= keepGone:
		if sp.found.ID != "" {
			changed = true
		}
		sp.found, sp.up = samehost.Found{}, false
		sp.clearServices()
		sp.askFails++
		sp.asked = time.Now()
		reschedule = sp.askFails <= len(unverifiedBackoffs)
	default:
		if hadServices {
			if until := now.Add(serviceGrace); until.Before(sp.serviceUntil) {
				sp.serviceUntil = until
			}
			reschedule = true
		}
		if sp.found.ID == "" {
			sp.askFails++
			sp.asked = time.Now()
			reschedule = sp.askFails <= len(unverifiedBackoffs)
		}
	}
	if changed && (hadServices || len(sp.found.Services) > 0) {
		s.servicesChanged = true
	}
	s.mu.Unlock()
	if changed || reschedule {
		d.wakeSame()
	}
}

// sameServicesEqual reports whether two samehost service lists carry identical
// AppID, AppName, Service, Port, Protos, and Meta entries.
func sameServicesEqual(a, b []samehost.ServiceInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].AppID != b[i].AppID ||
			a[i].AppName != b[i].AppName ||
			a[i].Service != b[i].Service ||
			a[i].Port != b[i].Port ||
			!slices.Equal(a[i].Protos, b[i].Protos) ||
			!maps.Equal(a[i].Meta, b[i].Meta) {
			return false
		}
	}
	return true
}

// probePeer measures one path's round trip over its active network transport.
func (d *Daemon) probePeer(ctx context.Context, n sameNet, k samePeerKey, owner *samePeer) {
	rtt, err := samehost.Probe(ctx, d.sameDial(n), k.addr)
	s := &d.same
	<-s.sem
	current := d.currentSameNet(n)
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.peers[k]
	if sp != owner {
		return
	}
	sp.probing = false
	if !current || ctx.Err() != nil || sp.found.ID == "" {
		return
	}
	wasUp := sp.up
	oldWeight := weight(sp)
	defer func() {
		if w := weight(sp); sp.up != wasUp || w < oldWeight*0.95 || w > oldWeight*1.05 {
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}
	}()
	if err == nil {
		sp.fails, sp.up, sp.rtt = 0, true, rtt
		return
	}
	sp.fails++
	if sp.fails >= downAfter {
		sp.up = false
		sp.clearServices()
	}
}
