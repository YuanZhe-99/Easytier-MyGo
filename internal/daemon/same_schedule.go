package daemon

import (
	"context"
	"math/rand/v2"
	"net/netip"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// sameActivity obtains the device lookup before taking same.mu.
func (d *Daemon) sameActivity() *netmux.Mux {
	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	return d.fusion.mux
}

// dispatchSame rotates admission across networks and shares capacity with
// explicit recovery. Each turn picks one due task per network before revisiting it.
// Caller holds same.mu. The timer revisits unadmitted work without charging it.
func (d *Daemon) dispatchSame(ctx context.Context, nets []sameNet, due map[string][]sameTask, now time.Time, mux *netmux.Mux) {
	s := &d.same
	if len(nets) == 0 {
		return
	}
	budget := cap(s.sem) - len(s.sem)
	for budget > 0 && len(due) > 0 && ctx.Err() == nil {
		i := s.batchCursor % len(nets)
		id := nets[i].id
		batch := due[id]
		if len(batch) > 0 {
			select {
			case s.sem <- struct{}{}:
			default:
				return
			}
			task := batch[0]
			budget--
			if len(batch) == 1 {
				delete(due, id)
			} else {
				due[id] = batch[1:]
			}
			sp := task.owner
			if sp.dueAsk(now) {
				prev := s.beginAsk(sp, now)
				go d.askPeer(ctx, task.net, task.key, sp, prev)
			} else {
				sp.probing, sp.probed = true, now
				mux.AcknowledgeComputer(sp.found.ID, now)
				go d.probePeer(ctx, task.net, task.key, sp)
			}
		}
		s.batchCursor = (i + 1) % len(nets)
	}
}

// sameGeneration scopes scheduling and cached proof to one running path.
// The engine peer identifier is only an invalidation hint.
type sameGeneration struct {
	worker                   *workerEntry
	started                  time.Time
	revision, publicID, peer string
	own                      netip.Addr
}

// generationFor identifies the running network and peer at this address.
func (n sameNet) generationFor(p localapi.PeerInfo) sameGeneration {
	return sameGeneration{worker: n.worker, started: n.started, revision: n.revision, publicID: n.publicID, peer: p.NodeID, own: n.own}
}

// currentSameNet rejects completions between a worker restart and the next topology pass.
func (d *Daemon) currentSameNet(n sameNet) bool {
	if n.worker == nil {
		return true
	}
	d.mu.Lock()
	current := d.workers[n.id]
	d.mu.Unlock()
	if current != n.worker {
		return false
	}
	st := current.w.Status()
	switch st.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
		return st.StartedAt == n.started && st.Applied == n.revision
	default:
		return false
	}
}

// observePeer replaces the owner before accepting work for a changed path.
// Caller holds same.mu. Late results retain their original owner pointer.
func (s *sameState) observePeer(now time.Time, n sameNet, k samePeerKey, p localapi.PeerInfo) *samePeer {
	g := n.generationFor(p)
	sp := s.peers[k]
	if sp == nil || sp.generation != g {
		sp = &samePeer{generation: g, jitter: time.Duration(rand.Int64N(int64(time.Second)))}
		s.peers[k] = sp
	} else if !sp.seen.IsZero() && sp.relayed != !p.Direct {
		next := *sp
		next.asking, next.probing = false, false
		next.newer = nil
		if sp.asking {
			next.asked = time.Time{}
		}
		sp = &next
		s.peers[k] = sp
	}
	sp.observe(now, n.name, p)
	return sp
}

// probeDemand spends each verified device's activity once per present path
// of a verified, balanced computer. Recognition traffic bypasses mux activity.
// Caller holds same.mu.
func (s *sameState) probeDemand(activity func(string) time.Time, excluded []string) map[*samePeer]bool {
	if activity == nil {
		return nil
	}
	blocked := map[string]bool{}
	for _, id := range excluded {
		blocked[id] = true
		if norm := localapi.NormalizeNodeID(id); norm != "" {
			blocked[norm] = true
		}
	}
	count := map[string]int{}
	latest := map[string]time.Time{}
	for _, sp := range s.peers {
		id := sp.found.ID
		if id == "" || !sp.absentSince.IsZero() || s.id != nil && s.id.ID == id {
			continue
		}
		if sp.found.NodeID != "" && blocked[sp.found.NodeID] {
			blocked[id] = true
		}
		count[id]++
	}
	for id, n := range count {
		if n >= 2 && !blocked[id] {
			latest[id] = activity(id)
		}
	}
	demand := map[*samePeer]bool{}
	for _, sp := range s.peers {
		id := sp.found.ID
		if sp.absentSince.IsZero() && latest[id].After(sp.identitySince) && latest[id].After(sp.probed) {
			demand[sp] = true
		}
	}
	return demand
}
