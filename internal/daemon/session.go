package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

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
	mu     sync.Mutex
}

// callerIdentity returns the peer's account key and whether it is an admin.
func callerIdentity(ctx context.Context) (key string, isAdmin bool) {
	if p, ok := localapi.PeerFromContext(ctx); ok {
		return p.CallerKey(), p.IsAdmin()
	}
	return "", false
}

func (s *session) isHidden() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hidden
}

// pushInterval caps how often a session receives frames.
const pushInterval = 500 * time.Millisecond

// Stream serves a session (localapi.Handler): it registers the session,
// pushes the initial state, then pushes changes until the client leaves.
func (d *Daemon) Stream(ctx context.Context, req localapi.Request, access localapi.Access, send func(localapi.Response) error) {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	owner, _ := callerIdentity(ctx)
	s := &session{id: hex.EncodeToString(raw[:]), owner: owner, watch: req.Watch, hidden: req.Hidden, wake: make(chan struct{}, 1)}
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

	seqs := map[string]uint64{}
	_, eventSeq := d.events.since(^uint64(0))
	first := true
	ticker := time.NewTicker(pushInterval)
	defer ticker.Stop()
	for {
		hidden := s.isHidden()
		if hidden {
			ticker.Stop()
		} else {
			ticker.Reset(pushInterval)
		}
		if first || !hidden {
			push := &localapi.Push{
				NodeID:       d.localNodeID(),
				Networks:     d.statuses(),
				Traffic:      map[string][]localapi.TrafficPoint{},
				Fusion:       d.fusionStatus(),
				AppAssistant: d.appAssistantStatus(),
			}
			if first {
				push.Session = s.id
				push.Events = d.events.recent(50)
			} else {
				push.Events, eventSeq = d.events.since(eventSeq)
			}
			d.mu.Lock()
			for id, e := range d.workers {
				if pts := e.w.Traffic(seqs[id]); len(pts) > 0 {
					push.Traffic[id] = pts
					seqs[id] = pts[len(pts)-1].Seq
				}
			}
			d.mu.Unlock()
			if err := send(localapi.Response{OK: true, Push: push}); err != nil {
				return
			}
			first = false
		}
		select {
		case <-ctx.Done():
			return
		case <-d.ctx.Done():
			return
		case <-s.wake:
			// Visibility changed; send a fresh snapshot right away if visible.
		case <-d.changed:
			if s.isHidden() {
				continue
			}
			// Coalesce bursts of changes into at most one frame per interval.
			select {
			case <-ticker.C:
			case <-s.wake:
			case <-ctx.Done():
				return
			}
		case <-ticker.C:
		}
	}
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
	var wake bool
	if s != nil {
		if s.owner != "" && caller != "" && s.owner != caller && !isAdmin {
			d.mu.Unlock()
			return false
		}
		s.watch = slices.Clone(watch)
		s.mu.Lock()
		wasHidden := s.hidden
		s.hidden = hidden
		s.mu.Unlock()
		wake = wasHidden != hidden
	}
	d.mu.Unlock()
	d.applyWatch()
	if wake && s != nil {
		d.wakeSame()
		select {
		case s.wake <- struct{}{}:
		default:
		}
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
	hasActiveLeases := d.appBridge != nil && d.appBridge.HasActiveLeases()

	d.mu.Lock()
	defer d.mu.Unlock()
	anyVisible := false
	for _, s := range d.sessions {
		if !s.isHidden() {
			anyVisible = true
			break
		}
	}
	pausePoll := d.opts.Host == localapi.HostAndroid && !anyVisible && !anyBridgeWatch && !hasActiveLeases
	for id, e := range d.workers {
		fast := false
		for _, s := range d.sessions {
			fast = fast || (!s.isHidden() && slices.Contains(s.watch, id))
		}
		e.w.SetFast(fast)
		e.w.SetIdle(!anyVisible)
		e.w.SetPausePoll(pausePoll)
	}
}
