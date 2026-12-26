package daemon

import (
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

// liveServices returns an immutable path snapshot while its proof is usable.
// Caller holds same.mu. Reads also enforce expiry while periodic work is suspended.
func (sp *samePeer) liveServices(id string, now time.Time) []samehost.ServiceInfo {
	if sp == nil || id == "" || sp.found.ID != id || !sp.up || !sp.absentSince.IsZero() || !now.Before(sp.serviceUntil) {
		return nil
	}
	return sp.found.Services
}

// clearServices revokes a path without discarding its computer identity.
func (sp *samePeer) clearServices() {
	sp.found.Services = nil
	sp.serviceUntil = time.Time{}
}

// matchingListeners keeps only previously proven listeners still in the newer snapshot.
// Published slices and their metadata are immutable across concurrent bridge reads.
func matchingListeners(old, current []samehost.ServiceInfo) []samehost.ServiceInfo {
	var kept []samehost.ServiceInfo
	for i := range old {
		for j := range current {
			if sameServicesEqual(old[i:i+1], current[j:j+1]) {
				kept = append(kept, old[i])
				break
			}
		}
	}
	return kept
}

// acceptServices orders complete signed snapshots by local request admission.
// Each older outstanding request remembers newer evidence even if its source
// path disappears. A newer proof can retire a listener on another path, but
// only a proof on that path may add a listener or renew its lease.
func (s *sameState) acceptServices(sp *samePeer, f *samehost.Found, newer map[string][]samehost.ServiceInfo, now time.Time) bool {
	sp.serviceUntil = time.Time{}
	if !f.Extended || !now.Before(sp.asked.Add(serviceLease)) || (!sp.renewBy.IsZero() && !now.Before(sp.renewBy)) {
		f.Services = nil
		return false
	}
	changed := false
	if latest, ok := newer[f.ID]; ok {
		f.Services = matchingListeners(f.Services, latest)
	} else {
		for _, other := range s.peers {
			if other == sp {
				continue
			}
			if other.asking && other.askOrder < sp.askOrder {
				if other.newer == nil {
					other.newer = make(map[string][]samehost.ServiceInfo)
				}
				// A withdrawal breaks continuity even if the same port returns.
				if prior, ok := other.newer[f.ID]; ok {
					other.newer[f.ID] = matchingListeners(prior, f.Services)
				} else {
					other.newer[f.ID] = f.Services
				}
			}
			if other.found.ID != f.ID || len(other.found.Services) == 0 {
				continue
			}
			kept := matchingListeners(other.found.Services, f.Services)
			if len(kept) != len(other.found.Services) {
				other.found.Services = kept
				if len(kept) == 0 {
					other.clearServices()
				}
				changed = true
			}
		}
	}
	if len(f.Services) > 0 {
		sp.serviceUntil = sp.asked.Add(serviceLease)
	}
	return changed
}
