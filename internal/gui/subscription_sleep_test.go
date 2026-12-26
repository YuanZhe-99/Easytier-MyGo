package gui

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/egoist/mygo"
)

// TestAttachAcrossSleep covers a first response delayed until after resume.
func TestAttachAcrossSleep(t *testing.T) {
	a := &App{visible: true}
	s := newSubscription()
	a.SetSuspended(true)
	a.SetSuspended(false)
	a.sub, a.session = s, "s"
	a.syncWatchLocked()
	if r, pending := s.pending(); !pending || !r.hidden {
		t.Fatal("late attachment skipped withdrawal")
	}
}

// TestWatchSleepOrder holds a write across sleep and changes panel demand before its reply.
func TestWatchSleepOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s := newSubscription()
		a := &App{sub: s, session: "s", visible: true, lastPush: time.Now(), networks: []localapi.NetworkStatus{{ID: "a", Run: true, State: localapi.StateConnected}}}
		var writes []localapi.Request
		unblock := make(chan struct{})
		send := func(ctx context.Context, r localapi.Request) (*localapi.Response, error) {
			writes = append(writes, r)
			if len(writes) == 1 {
				select {
				case <-unblock:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &localapi.Response{OK: true}, nil
		}
		a.syncWatchLocked()
		go a.watchLoop(ctx, stop, send, s)
		synctest.Wait()
		a.setTrayPanel(new(mygo.Window))
		a.SetVisible(false)
		if a.demandLocked().hidden {
			t.Fatal("main minimize hid panel")
		}
		a.SetSuspended(true)
		a.SetSuspended(true)
		a.SetSuspended(false)
		close(unblock)
		synctest.Wait()
		if len(writes) != 3 || !writes[1].Hidden || len(writes[1].Watch) != 0 || writes[2].Hidden || !slices.Equal(writes[2].Watch, []string{"a"}) {
			t.Fatalf("unexpected watch sequence %+v", writes)
		}
		a.SetSuspended(true)
		a.setTrayPanel(nil)
		a.SetSuspended(false)
		synctest.Wait()
		if len(writes) != 4 || !writes[3].Hidden {
			t.Fatal("closed panel revived on resume")
		}
	})
}
