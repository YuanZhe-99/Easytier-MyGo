package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// session is one attached GUI. While any session exists, networks the user
// wants connected run; its watch list selects the fast check cadence.
type session struct {
	id     string
	owner  string // caller account key (sid:... or uid:...)
	watch  []string
	hidden bool
	wake   chan struct{}
	dirty  chan struct{}
	mu     sync.Mutex
}

// callerIdentity returns the peer's account key and whether it is an admin.
func callerIdentity(ctx context.Context) (key string, isAdmin bool) {
	if p, ok := localapi.PeerFromContext(ctx); ok {
		return p.CallerKey(), p.IsAdmin()
	}
	return "", false
}

// isHidden reads visibility independently of the host registry.
func (s *session) isHidden() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hidden
}

// samples reports whether a foreground consumer requested traffic.
func (s *session) samples() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.hidden && len(s.watch) > 0
}

// broadcastSessionChange fans out one shared edge to every visible stream.
// The receiver takes the host lock here, so notify can run under that lock.
func (d *Daemon) broadcastSessionChange() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.sessions {
		if !s.isHidden() {
			select {
			case s.dirty <- struct{}{}:
			default:
			}
		}
	}
}

// pushInterval caps how often a session receives frames.
const pushInterval = 500 * time.Millisecond

// Stream serves a session (localapi.Handler): it registers the session,
// pushes the initial state, then pushes changes until the client leaves.
func (d *Daemon) Stream(ctx context.Context, req localapi.Request, access localapi.Access, send func(localapi.Response) error) {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	owner, _ := callerIdentity(ctx)
	s := &session{id: hex.EncodeToString(raw[:]), owner: owner, watch: slices.Clone(req.Watch), hidden: req.Hidden, wake: make(chan struct{}, 1), dirty: make(chan struct{}, 1)}
	d.mu.Lock()
	d.sessions[s.id] = s
	d.mu.Unlock()
	d.applyWatch()
	d.wakeSame()
	d.reconcile()
	defer func() {
		d.mu.Lock()
		delete(d.sessions, s.id)
		d.mu.Unlock()
		d.applyWatch()
		d.wakeSame()
		d.reconcile() // in Follow GUI mode the networks stop with the last session
		d.touch()
	}()

	view := sessionView{seqs: map[string]trafficCursor{}}
	timer := time.NewTimer(pushInterval)
	timer.Stop()
	defer timer.Stop()
	var last time.Time
	for refresh, ok := true, true; ok; refresh, ok = d.waitSession(ctx, s, timer, last) {
		if !last.IsZero() && s.isHidden() {
			continue
		}
		push := view.project(d, s, refresh, last.IsZero())
		if push == nil {
			continue
		}
		if err := send(localapi.Response{OK: true, Push: push}); err != nil {
			return
		}
		last = time.Now()
	}
}

// sessionView owns the projection and cursors of exactly one stream goroutine.
type sessionView struct {
	summary  localapi.Push
	eventSeq uint64
	seqs     map[string]trafficCursor
}

// project builds a full compatible frame only for a state edge or a new point.
// Event history and its cursor share a snapshot so reconnect cannot repeat events.
func (v *sessionView) project(d *Daemon, s *session, refresh, first bool) *localapi.Push {
	traffic := d.sessionTraffic(s, v.seqs)
	if refresh {
		v.summary = localapi.Push{NodeID: d.localNodeID(), Networks: d.statuses(), Fusion: d.fusionStatus(), AppAssistant: d.appAssistantStatus()}
		d.mu.Lock()
		for id, cursor := range v.seqs {
			if d.workers[id] != cursor.worker {
				delete(v.seqs, id)
			}
		}
		d.mu.Unlock()
	} else if len(traffic) == 0 {
		return nil
	} else {
		// Keep previously delivered slices immutable and avoid host projections on samples.
		v.summary.Networks = slices.Clone(v.summary.Networks)
		for i := range v.summary.Networks {
			n := &v.summary.Networks[i]
			if len(traffic[n.ID]) == 0 {
				continue
			}
			current := v.seqs[n.ID].worker.w.Status()
			n.RxRate, n.TxRate, n.LastSeq, n.CheckedAt = current.RxRate, current.TxRate, current.LastSeq, current.CheckedAt
		}
	}
	push := v.summary
	push.Traffic = traffic
	if first {
		push.Session = s.id
		d.events.mu.Lock()
		push.Events = slices.Clone(d.events.ring[max(0, len(d.events.ring)-50):])
		v.eventSeq = d.events.seq
		d.events.mu.Unlock()
	} else {
		push.Events, v.eventSeq = d.events.since(v.eventSeq)
	}
	return &push
}

// waitSession waits for a demand change, coalesced state update or traffic tick.
// Only traffic has a recurring deadline. It returns refresh=false for a sample
// and ok=false when the session or daemon has ended.
func (d *Daemon) waitSession(ctx context.Context, s *session, timer *time.Timer, last time.Time) (refresh, ok bool) {
	var tick <-chan time.Time
	timer.Stop()
	if s.samples() {
		timer.Reset(time.Second)
		tick = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return false, false
		case <-d.ctx.Done():
			return false, false
		case <-s.wake:
			return true, true
		case <-d.changed:
			d.broadcastSessionChange()
		case <-s.dirty:
			if !refresh && !s.isHidden() {
				refresh = true
				remaining := pushInterval - time.Since(last)
				if remaining <= 0 {
					return true, true
				}
				timer.Reset(remaining)
				tick = timer.C
			}
		case <-tick:
			return refresh, true
		}
	}
}

// trafficCursor scopes ring sequence numbers to one worker generation.
type trafficCursor struct {
	worker *workerEntry
	seq    uint64
}

// since resets delivery when a replacement worker starts a fresh ring.
func (c trafficCursor) since(e *workerEntry) uint64 {
	if c.worker != e {
		return 0
	}
	return c.seq
}

// sessionTraffic reads only requested rings, outside the host lock.
func (d *Daemon) sessionTraffic(s *session, seqs map[string]trafficCursor) map[string][]localapi.TrafficPoint {
	s.mu.Lock()
	watch, hidden := s.watch, s.hidden // watch is replaced atomically and never mutated
	s.mu.Unlock()
	if hidden || len(watch) == 0 {
		return nil
	}
	var out map[string][]localapi.TrafficPoint
	for _, id := range watch {
		d.mu.Lock()
		e := d.workers[id]
		d.mu.Unlock()
		if e == nil {
			delete(seqs, id)
			continue
		}
		if pts := e.w.Traffic(seqs[id].since(e)); len(pts) > 0 {
			if out == nil {
				out = make(map[string][]localapi.TrafficPoint)
			}
			out[id] = pts
			seqs[id] = trafficCursor{e, pts[len(pts)-1].Seq}
		}
	}
	return out
}

// setWatch replaces a session's watch list and visibility hint (internal/tests).
func (d *Daemon) setWatch(id string, watch []string, hidden bool) {
	d.setWatchFor(id, watch, hidden, "", true)
}

// setWatchFor replaces a session's watch list and visibility hint when the
// caller owns that session (or holds administrator rights).
// Returns: false if the session exists and belongs to a different account.
func (d *Daemon) setWatchFor(id string, watch []string, hidden bool, caller string, isAdmin bool) bool {
	d.mu.Lock()
	s := d.sessions[id]
	var wake, changed bool
	if s != nil {
		if s.owner != "" && caller != "" && s.owner != caller && !isAdmin {
			d.mu.Unlock()
			return false
		}
		s.mu.Lock()
		wasHidden := s.hidden
		changed = wasHidden != hidden || !slices.Equal(watch, s.watch)
		if changed {
			s.watch = slices.Clone(watch)
		}
		s.hidden = hidden
		s.mu.Unlock()
		wake = wasHidden != hidden
	}
	d.mu.Unlock()
	if !changed {
		return true
	}
	d.applyWatch()
	if wake {
		d.wakeSame()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return true
}

// hasVisibleSession reports whether at least one attached GUI session is
// currently visible (foreground).
func (d *Daemon) hasVisibleSession() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.sessions {
		if !s.isHidden() {
			return true
		}
	}
	return false
}

// applyWatch gives watched networks the fast cadence when their session is
// visible, slows background polling to IdleInterval when all sessions are
// hidden (tray) or detached (headless background service), and pauses periodic
// Android worker status/FFI polling completely when backgrounded with zero
// visible UI sessions, zero bridge watch streams, and zero active wake leases.
func (d *Daemon) applyWatch() {
	anyBridgeWatch := d.appBridge != nil && d.appBridge.HasWatchers()
	var demand appbridge.WakeDemand
	if d.appBridge != nil && d.opts.Host == localapi.HostAndroid {
		demand = d.appBridge.WakeDemand()
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	anyVisible := false
	for _, s := range d.sessions {
		if !s.isHidden() {
			anyVisible = true
			break
		}
	}
	pausePoll := d.opts.Host == localapi.HostAndroid && !anyVisible && !anyBridgeWatch
	for id, e := range d.workers {
		fast := false
		for _, s := range d.sessions {
			fast = fast || (!s.isHidden() && slices.Contains(s.watch, id))
		}
		e.w.SetFast(fast)
		e.w.SetIdle(!anyVisible)
		lease, _ := demand.ForNetwork(id)
		e.w.SetPausePoll(pausePoll && !lease)
	}
}
