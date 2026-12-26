package daemon

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/peerdisc"
)

// RefreshTarget prioritizes known paths and permits a bounded explicit lookup.
func (p *daemonBridgeProvider) RefreshTarget(ctx context.Context, q bridge.ResolveQuery) {
	q.Refresh = true
	p.d.refreshSame(ctx, q, true)
}

// RefreshMiss restricts implicit discovery to due paths with target evidence.
func (p *daemonBridgeProvider) RefreshMiss(ctx context.Context, q bridge.ResolveQuery) {
	q.Refresh = false
	p.d.refreshSame(ctx, q, false)
}

// RefreshPeers retains the legacy bounded sweep. Unknown hosts respect their retry budget.
func (d *Daemon) RefreshPeers(ctx context.Context, force bool) {
	d.refreshSame(ctx, bridge.ResolveQuery{}, force)
}

// sameTarget limits recovery to concrete evidence. A stale or unknown address cannot
// be assigned to a device merely because it belongs to the same network.
func sameTarget(q bridge.ResolveQuery, n sameNet, k samePeerKey, sp *samePeer, hostname string) bool {
	if q.PublicNetID != "" && !strings.EqualFold(n.publicID, q.PublicNetID) {
		return false
	}
	if q.Host != "" && !strings.EqualFold(q.Host, strings.TrimSuffix(hostname, ".")) && q.Host != k.addr.String() && !strings.EqualFold(q.Host, sp.found.Name) && !strings.EqualFold(q.Host, sp.label) {
		return false
	}
	if !q.NodeID.IsZero() {
		if sp.found.NodeID != "" {
			return strings.EqualFold(sp.found.NodeID, q.NodeID.Hex())
		}
		hi, ok := peerdisc.ParseMeshHostname(hostname)
		if ok {
			return hi.NodeID == q.NodeID
		}
		return q.Host != ""
	}
	if q.Host != "" {
		return true
	}
	if q.Service != "" {
		for _, svc := range sp.found.Services {
			if strings.EqualFold(svc.Service, q.Service) {
				return true
			}
		}
		return false
	}
	return true
}

// sameTask binds a queued request to the path generation selected at admission.
type sameTask struct {
	net   sameNet
	key   samePeerKey
	owner *samePeer
	scan  *sameScan
}

// sameScan shares one admission across a fallback batch. Caller holds same.mu.
type sameScan struct {
	admitted bool
	next     int
}

// admitScan charges the scan only when its first live worker dispatches.
func (s *sameState) admitScan(scan *sameScan, now time.Time) bool {
	if scan == nil || scan.admitted {
		return true
	}
	if now.Sub(s.lastScan) < refreshMinAgeImplicit {
		return false
	}
	scan.admitted = true
	s.lastScan, s.scanCursor = now, scan.next
	return true
}

// refreshTasks runs under same.mu. Only a concrete host or node can bypass
// backoff directly. Unresolved explicit queries share one rotating scan budget.
func (s *sameState) refreshTasks(now time.Time, nets []sameNet, q bridge.ResolveQuery, force bool) []sameTask {
	var direct, candidates []sameTask
	matched := false
	concrete := q.Host != "" || !q.NodeID.IsZero()
	explicit := force && q.Refresh
	_, addrErr := netip.ParseAddr(q.Host)
	allowScan := explicit && (concrete || q.Service != "") && addrErr != nil
	if !force && !concrete && q.Service == "" {
		return nil
	}
	for _, n := range nets {
		if q.PublicNetID != "" && !strings.EqualFold(n.publicID, q.PublicNetID) {
			continue
		}
		for _, peer := range n.peers {
			a, ok := peerIPv4(peer)
			if peer.Local || peer.PublicServer || peer.Offline || !ok || a == n.own {
				continue
			}
			k := samePeerKey{n.id, a}
			sp := s.peers[k]
			if sp == nil {
				sp = &samePeer{generation: n.generationFor(peer)}
				sp.observe(now, n.name, peer)
			} else {
				sp = s.observePeer(now, n, k, peer)
			}
			match := sameTarget(q, n, k, sp, peer.Hostname)
			if match {
				matched = true
			}
			if sp.asking || !force && sp.found.ID != "" {
				continue
			}
			age := now.Sub(sp.asked)
			if !sp.asked.IsZero() && (age < refreshMinAgeForce || !force && age < refreshMinAgeImplicit) {
				continue
			}
			task := sameTask{net: n, key: k, owner: sp}
			if match {
				if sp.dueAsk(now) || force && (sp.found.ID != "" || explicit && concrete) {
					direct = append(direct, task)
				}
				continue
			}
			if !allowScan {
				continue
			}
			if !q.NodeID.IsZero() && sp.found.NodeID != "" {
				continue
			}
			if !sp.asked.IsZero() && age < refreshMinAgeImplicit {
				continue
			}
			candidates = append(candidates, task)
		}
	}
	// An explicit discovery request without a host, node or service is itself
	// a scan. It shares the fallback cap and never overrides silence.
	if explicit && !concrete && q.Service == "" {
		candidates, direct, matched = direct, nil, false
	}
	if !matched && len(candidates) > 0 && now.Sub(s.lastScan) >= refreshMinAgeImplicit {
		scan := &sameScan{next: s.scanCursor}
		for range min(len(candidates), refreshSweepConcurrency) {
			scan.next %= len(candidates)
			task := candidates[scan.next]
			task.scan = scan
			direct = append(direct, task)
			scan.next++
		}
	}
	for i := range direct {
		t := &direct[i]
		if s.peers[t.key] == nil {
			s.peers[t.key] = t.owner
		}
	}
	return direct
}

// refreshSame bounds queueing, uses the same admission slots as background detection
// and records attempts only when they are dispatched. Sessions own their cancellation.
func (d *Daemon) refreshSame(ctx context.Context, q bridge.ResolveQuery, force bool) {
	if d.store == nil || ctx.Err() != nil || d.isAndroidPassiveInbound() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, refreshSweepTimeout)
	defer cancel()
	s := &d.same
	s.roundMu.Lock()
	nets := d.sameNets()
	eligible := nets[:0]
	for _, n := range nets {
		if d.recognizesOn(n) {
			eligible = append(eligible, n)
		}
	}
	s.mu.Lock()
	if s.peers == nil {
		s.peers = map[samePeerKey]*samePeer{}
	}
	if s.sem == nil {
		s.sem = make(chan struct{}, 8)
	}
	now := time.Now()
	var tasks []sameTask
	if ctx.Err() == nil {
		tasks = s.refreshTasks(now, eligible, q, force)
	}
	s.mu.Unlock()
	s.roundMu.Unlock()
	if len(tasks) == 0 {
		return
	}
	queue := make(chan sameTask, len(tasks))
	for _, t := range tasks {
		queue <- t
	}
	close(queue)
	var wg sync.WaitGroup
	for range min(refreshSweepConcurrency, len(tasks)) {
		wg.Go(func() {
			for t := range queue {
				select {
				case <-ctx.Done():
					return
				case s.sem <- struct{}{}:
				}
				if !d.currentSameNet(t.net) {
					<-s.sem
					continue
				}
				s.mu.Lock()
				sp := s.peers[t.key]
				if sp != t.owner || sp.asking || sp.asked.After(now) || ctx.Err() != nil || !s.admitScan(t.scan, time.Now()) {
					s.mu.Unlock()
					<-s.sem
					continue
				}
				prev := s.beginAsk(sp, time.Now())
				s.mu.Unlock()
				d.askPeer(ctx, t.net, t.key, t.owner, prev)
			}
		})
	}
	wg.Wait()
	d.setSameView()
}

// verifiedServices copies only the services proven on the selected network path.
func (d *Daemon) verifiedServices(k samePeerKey, id string) []bridge.ServiceRegistration {
	s := &d.same
	s.mu.Lock()
	services := s.peers[k].liveServices(id, time.Now())
	s.mu.Unlock()
	out := make([]bridge.ServiceRegistration, 0, len(services))
	for _, svc := range mergePeerServices(nil, services) {
		out = append(out, bridge.ServiceRegistration{AppID: svc.AppID, AppName: svc.AppName, Service: svc.Service, Port: svc.Port, Protos: svc.Protos, Meta: svc.Meta})
	}
	return out
}
