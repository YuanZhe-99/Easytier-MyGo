package gui

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/egoist/mygo"
)

// TestPageSubscriptions checks the data consumed by each foreground surface.
func TestPageSubscriptions(t *testing.T) {
	for _, tc := range []struct {
		name             string
		setup            func(*App)
		traffic, details []string
		hidden           bool
	}{
		{"network", func(*App) {}, []string{"a"}, []string{"a"}, false},
		{"events", func(a *App) { a.netTab = 1 }, []string{"a"}, nil, false},
		{"logs", func(a *App) { a.page = pageLogs }, nil, nil, false},
		{"editor", func(a *App) { a.page = pageEdit }, nil, nil, false},
		{"settings", func(a *App) { a.settingsOpen = true }, nil, nil, false},
		{"hidden", func(a *App) { a.visible = false }, nil, nil, true},
		{"panel only", func(a *App) { a.visible = false; a.trayPanel = new(mygo.Window) }, []string{"a", "b"}, nil, false},
		{"suspended panel", func(a *App) { a.suspended = true; a.trayPanel = new(mygo.Window) }, nil, nil, true},
		{"phone home", func(a *App) { a.phone.force = true }, []string{"a", "b"}, nil, false},
		{"phone detail", func(a *App) { a.phone.force = true; a.phone.open = "b" }, []string{"b"}, []string{"b"}, false},
		{"split", func(a *App) { a.phone.force = true; a.split = true }, []string{"a", "b"}, []string{"a"}, false},
		{"devices", func(a *App) { a.phone.force = true; a.phone.tab = tabDevices }, nil, []string{"a", "b"}, false},
		{"phone settings", func(a *App) { a.phone.force = true; a.phone.tab = tabSettings }, nil, nil, false},
	} {
		a := &App{visible: true, selected: "a", networks: []localapi.NetworkStatus{{ID: "b", Run: true, State: localapi.StateConnected}, {ID: "a", Run: true, State: localapi.StateConnected}, {ID: "c", Run: true, State: localapi.StateStandby}}}
		tc.setup(a)
		got := a.demandLocked()
		if got.hidden != tc.hidden || !slices.Equal(got.traffic, tc.traffic) || !slices.Equal(got.details, tc.details) {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

// TestWatchDelivery checks that slow writes coalesce, silence needs no UI
// frame, hidden sessions stay idle, and failed delivery retires the stream.
func TestWatchDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s := newSubscription()
		a := &App{sub: s, session: "s", visible: true, lastPush: time.Now()}
		calls := make(chan localapi.Request, 10)
		replies := make(chan error, 10)
		send := func(ctx context.Context, r localapi.Request) (*localapi.Response, error) {
			calls <- r
			select {
			case err := <-replies:
				return &localapi.Response{OK: err == nil}, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		a.syncWatchLocked()
		go a.watchLoop(ctx, stop, send, s)
		if (<-calls).Hidden {
			t.Fatal("initial subscription hidden")
		}
		for range 51 {
			a.SetVisible(!a.visible)
		}
		synctest.Wait()
		if len(calls) != 0 {
			t.Fatal("concurrent watch write")
		}
		replies <- nil
		if !(<-calls).Hidden {
			t.Fatal("lost final hide")
		}
		replies <- nil
		synctest.Wait()
		time.Sleep(2 * staleAfter)
		if len(calls) != 0 {
			t.Fatal("hidden session polled")
		}
		a.SetVisible(true)
		if (<-calls).Hidden {
			t.Fatal("restore hidden")
		}
		a.mu.Lock()
		a.lastPush = time.Now()
		a.mu.Unlock()
		replies <- nil
		synctest.Wait()
		time.Sleep(staleAfter * 2 / 3)
		if (<-calls).Hidden {
			t.Fatal("invalid liveness request")
		}
		replies <- errors.New("disconnected")
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("uncertain write left session alive")
		}
	})
}

// TestDetailWithdrawal checks that leaving the peer list cancels the active
// request and drops a late successful reply without scheduling more reads.
func TestDetailWithdrawal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s := newSubscription()
		a := &App{sub: s, session: "s", visible: true, selected: "a", details: make(map[string]*localapi.NetworkDetail), networks: []localapi.NetworkStatus{{ID: "a", Run: true, State: localapi.StateConnected}}}
		calls := make(chan context.Context, 2)
		read := func(ctx context.Context, r localapi.Request) (*localapi.Response, error) {
			calls <- ctx
			<-ctx.Done()
			return &localapi.Response{OK: true, Detail: &localapi.NetworkDetail{}}, nil
		}
		a.syncWatchLocked()
		go a.detailLoop(ctx, read, s)
		request := <-calls
		a.update(func() { a.page = pageLogs })
		synctest.Wait()
		time.Sleep(time.Minute)
		if request.Err() == nil || len(calls) != 0 || len(a.details) != 0 {
			t.Fatal("off-page detail still active")
		}
	})
}

// TestWatchRevision checks coalescing, delayed acknowledgments and reconnect replay.
func TestWatchRevision(t *testing.T) {
	var w watchState
	w.set("first", viewDemand{})
	old, ok := w.pending()
	if !ok {
		t.Fatal("missing initial replay")
	}
	w.set("first", viewDemand{hidden: true})
	w.ack(old)
	next, ok := w.pending()
	if !ok || !next.hidden {
		t.Fatal("lost hide during write")
	}
	w.ack(next)
	w.set("first", viewDemand{hidden: true})
	if _, ok := w.pending(); ok {
		t.Fatal("duplicate write")
	}
	w.set("next", viewDemand{hidden: true})
	if r, ok := w.pending(); !ok || r.session != "next" {
		t.Fatal("missing reconnect replay")
	}
}
