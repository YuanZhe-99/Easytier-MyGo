package gui

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// viewDemand lists the consumers of the summary, rate and peer feeds.
type viewDemand struct {
	hidden           bool
	traffic, details []string
}

// demandLocked projects the active route and the independent tray totals.
// A retained selection behind a different page does not consume data.
func (a *App) demandLocked() viewDemand {
	d := viewDemand{hidden: a.suspended || !a.visible && a.trayPanel == nil}
	if d.hidden {
		return d
	}
	var chart, peer string
	var charts, peers bool
	if a.visible && a.signDlg == nil && a.page != pageEdit {
		if a.phoneLayout() {
			switch {
			case a.phone.page != "" || a.phone.adding:
			case !a.split && a.phone.open != "":
				chart, peer = a.phone.open, a.phone.open
			case a.phone.tab == tabDevices:
				peers = true
			case a.phone.tab == tabNetworks:
				charts = true
				if a.split {
					peer = a.selected
				}
			}
		} else if a.page == pageNetwork && !a.settingsOpen && a.tour == nil && a.createDlg == nil {
			chart = a.selected
			if a.netTab == 0 {
				peer = chart
			}
		}
	}
	for _, n := range a.networks {
		if n.ID == "" || !n.Run || n.State == localapi.StateStopped || n.State == localapi.StateStandby {
			continue
		}
		if charts || n.ID == chart || a.trayPanel != nil && n.State == localapi.StateConnected {
			d.traffic = append(d.traffic, n.ID)
		}
		if peers || n.ID == peer {
			d.details = append(d.details, n.ID)
		}
	}
	slices.Sort(d.traffic)
	slices.Sort(d.details)
	return d
}

// watchRevision ties an immutable request to its session and local generation.
type watchRevision struct {
	session string
	version uint64
	hidden  bool
	traffic []string
}

// watchState keeps one outstanding desired value and its last confirmed version.
type watchState struct {
	desired   watchRevision
	confirmed uint64
}

// set replaces superseded work without queueing intermediate routes.
func (w *watchState) set(session string, d viewDemand) bool {
	old := w.desired
	if old.session == session && old.hidden == d.hidden && slices.Equal(old.traffic, d.traffic) {
		return false
	}
	w.desired = watchRevision{session, old.version + 1, d.hidden, d.traffic}
	return true
}

// pending snapshots the next write under App.mu.
func (w *watchState) pending() (watchRevision, bool) {
	return w.desired, w.desired.version != w.confirmed
}

// ack confirms only the exact revision whose synchronous request succeeded.
func (w *watchState) ack(r watchRevision) {
	if r.session == w.desired.session && r.version == w.desired.version {
		w.confirmed = r.version
	}
}

// subscription belongs to one attach stream. App.mu protects its mutable fields.
type subscription struct {
	watchState
	suspends      uint64
	withdrawing   bool
	write, read   chan struct{}
	details       []string
	cancelDetails context.CancelFunc
}

// newSubscription isolates wakeups across reconnects.
func newSubscription() *subscription {
	return &subscription{write: make(chan struct{}, 1), read: make(chan struct{}, 1)}
}

// syncWatchLocked publishes demand changes without posting a redraw or doing IPC.
func (a *App) syncWatchLocked() {
	s := a.sub
	if s == nil {
		return
	}
	// Keep the hidden request current until acknowledged, even when resume
	// beats the writer or the first attach response. Recompute all surfaces
	// after the reply so a temporary panel cannot be restored from a snapshot.
	if s.suspends != a.suspends {
		s.suspends = a.suspends
		s.withdrawing = !s.desired.hidden || s.desired.version != s.confirmed || s.desired.session != a.session
	}
	d := viewDemand{hidden: true}
	if !s.withdrawing {
		d = a.demandLocked()
	}
	if s.set(a.session, d) {
		select {
		case s.write <- struct{}{}:
		default:
		}
	}
	if !slices.Equal(s.details, d.details) {
		s.details = d.details
		if s.cancelDetails != nil {
			s.cancelDetails()
		}
		select {
		case s.read <- struct{}{}:
		default:
		}
	}
}

// sessionRequest sends a single cancellable local API request.
type sessionRequest func(context.Context, localapi.Request) (*localapi.Response, error)

// watchLoop serializes requests on the existing protocol. An uncertain write
// retires the session so a delayed handler cannot overwrite its replacement.
// A silent visible stream confirms liveness before the stale deadline.
func (a *App) watchLoop(ctx context.Context, stop context.CancelFunc, send sessionRequest, s *subscription) {
	const quiet = staleAfter * 2 / 3
	timer := time.NewTimer(quiet)
	defer timer.Stop()
	var check <-chan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-s.write:
		case <-check:
		}
		a.mu.Lock()
		r, pending := s.pending()
		elapsed := time.Since(a.lastPush)
		a.mu.Unlock()
		timer.Stop()
		check = nil
		if pending || !r.hidden && elapsed >= quiet {
			request, cancel := context.WithTimeout(ctx, staleAfter-quiet)
			resp, err := send(request, localapi.Request{Type: localapi.RequestSessionWatch, Session: r.session, Hidden: r.hidden, Watch: r.traffic})
			cancel()
			if err != nil || resp == nil || !resp.OK {
				stop()
				return
			}
			a.mu.Lock()
			if a.sub != s || ctx.Err() != nil {
				a.mu.Unlock()
				return
			}
			s.ack(r)
			if s.withdrawing && r.hidden && s.confirmed == r.version {
				s.withdrawing = false
				a.syncWatchLocked()
			}
			if !pending && !r.hidden && r.version == s.desired.version {
				a.lastPush = time.Now()
			}
			// A visibility change wakes the stream independently of the reply.
			// Allow that snapshot to arrive before probing a long-hidden session.
			elapsed = 0
			a.mu.Unlock()
		}
		if !r.hidden {
			timer.Reset(max(quiet-elapsed, 0))
			check = timer.C
		}
	}
}

// detailLoop batches the visible peer lists into one UI update per round.
// Navigation cancels in-flight reads and invalidates their results immediately.
func (a *App) detailLoop(ctx context.Context, read sessionRequest, s *subscription) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var tick <-chan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-s.read:
		case <-tick:
		}
		timer.Stop()
		tick = nil
		a.mu.Lock()
		ids := s.details
		if len(ids) == 0 {
			a.mu.Unlock()
			continue
		}
		round, cancel := context.WithCancel(ctx)
		s.cancelDetails = cancel
		a.mu.Unlock()
		results := make(map[string]*localapi.NetworkDetail, len(ids))
		for _, id := range ids {
			if round.Err() != nil {
				break
			}
			if r, err := read(round, localapi.Request{Type: localapi.RequestDetail, Network: id}); err == nil {
				results[id] = r.Detail
			}
		}
		a.updateIf(func() bool {
			s.cancelDetails = nil
			if round.Err() != nil || s != a.sub {
				return false
			}
			changed := false
			for id, v := range results {
				// Peer rows only consume the status ID and peers. Poll timestamps
				// and the independent summary feed must not invalidate the list.
				old := a.details[id]
				if old == v || old != nil && v != nil && old.Status.ID == v.Status.ID && reflect.DeepEqual(old.Peers, v.Peers) {
					continue
				}
				a.details[id] = v
				changed = true
			}
			return changed
		})
		cancel()
		timer.Reset(2 * time.Second)
		tick = timer.C
	}
}
