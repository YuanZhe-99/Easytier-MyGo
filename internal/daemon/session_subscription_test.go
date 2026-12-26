package daemon

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// TestSessionIdleDelivery checks that idle time cannot produce frames and that
// the last state change in a burst survives throttling.
func TestSessionIdleDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &session{dirty: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
		d := &Daemon{ctx: ctx, changed: make(chan struct{}, 1), sessions: map[string]*session{"s": s}}
		frames := make(chan bool, 4)
		go func() {
			timer := time.NewTimer(time.Hour)
			defer timer.Stop()
			for {
				refresh, ok := d.waitSession(ctx, s, timer, time.Now())
				if !ok {
					return
				}
				frames <- refresh
			}
		}()
		time.Sleep(time.Minute)
		if len(frames) != 0 {
			t.Fatal("idle frame")
		}
		d.notify()
		if !<-frames {
			t.Fatal("missing status refresh")
		}
		for range 1000 {
			d.notify()
		}
		synctest.Wait()
		if len(frames) != 0 {
			t.Fatal("unthrottled frame")
		}
		time.Sleep(pushInterval)
		synctest.Wait()
		if len(frames) != 1 || !<-frames {
			t.Fatal("missing trailing status refresh")
		}
	})
}

// TestTrafficCursorReset checks that replacing a worker restarts its ring cursor.
func TestTrafficCursorReset(t *testing.T) {
	a, b := new(workerEntry), new(workerEntry)
	cursor := trafficCursor{worker: a, seq: 99}
	if cursor.since(a) != 99 || cursor.since(b) != 0 {
		t.Fatal("used another worker's cursor")
	}
}

// TestSessionFanout checks independent, bounded delivery from one host signal.
func TestSessionFanout(t *testing.T) {
	a, b := new(session), new(session)
	d := &Daemon{sessions: map[string]*session{"a": a, "b": b}}
	for _, s := range []*session{a, b} {
		s.dirty = make(chan struct{}, 1)
	}
	for range 1000 {
		d.broadcastSessionChange()
	}
	for _, s := range []*session{a, b} {
		if len(s.dirty) != 1 {
			t.Fatal("missed or unbounded notification")
		}
		<-s.dirty
	}
	delete(d.sessions, "a")
	d.broadcastSessionChange()
	if len(a.dirty) != 0 || len(b.dirty) != 1 {
		t.Fatal("detached observer changed live delivery")
	}
}

// TestSessionTrafficDemand checks idle, active, duplicate and hidden subscriptions.
func TestSessionTrafficDemand(t *testing.T) {
	s := &session{wake: make(chan struct{}, 1)}
	d := &Daemon{sessions: map[string]*session{"s": s}}
	if s.samples() {
		t.Fatal("idle session sampled")
	}
	d.setWatch("s", []string{"a"}, false)
	if !s.samples() || len(s.wake) != 1 {
		t.Fatal("traffic did not start")
	}
	<-s.wake
	d.setWatch("s", []string{"a"}, false)
	if len(s.wake) != 0 {
		t.Fatal("duplicate request woke stream")
	}
	d.setWatch("s", []string{"a"}, true)
	if s.samples() {
		t.Fatal("hidden session still sampled")
	}
}
