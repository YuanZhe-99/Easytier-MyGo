package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

func TestDaemonExitAutoRouteAndTestHandler(t *testing.T) {
	stateDir := t.TempDir()
	store, err := profiles.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.Create("Home", "instance_name = \"home\"\nexit_nodes = [\"10.144.144.1\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	events, err := newEventStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &Daemon{
		opts:        Options{StateDir: stateDir, Privileged: true},
		store:       store,
		events:      events,
		workers:     map[string]*workerEntry{},
		sessions:    map[string]*session{},
		changed:     make(chan struct{}, 1),
		ctx:         ctx,
		cancel:      cancel,
		ports:       map[int]string{},
		exitBackend: exitroute.DefaultBackend(),
	}
	w := supervisor.New(supervisor.Config{
		ID:            p.ID,
		Dir:           filepath.Join(stateDir, "run", p.ID),
		ExitAutoRoute: !p.ExitAutoRouteOff,
		ExitLease:     &d.exitLease,
	})
	wctx, wcancel := context.WithCancel(ctx)
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel}
	d.wg.Add(1)
	go func() { defer d.wg.Done(); w.Run(wctx) }()
	defer func() {
		wcancel()
		d.wg.Wait()
	}()

	// Default ExitAutoRoute is true.
	resp := d.Handle(ctx, localapi.Request{Type: localapi.RequestNetworks}, localapi.AccessWrite)
	if !resp.OK || len(resp.Networks) != 1 || !resp.Networks[0].ExitAutoRoute {
		t.Fatalf("expected ExitAutoRoute=true by default, got %+v", resp)
	}

	// Toggle off.
	resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestExitAutoRoute, Network: p.ID, AutoRoute: false}, localapi.AccessWrite)
	if !resp.OK || resp.Networks[0].ExitAutoRoute {
		t.Fatalf("expected ExitAutoRoute=false after toggle, got %+v", resp)
	}

	// Stopped network refuses RequestExitNodeTest cleanly.
	resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestExitNodeTest, Network: p.ID}, localapi.AccessWrite)
	if resp.OK {
		t.Fatalf("expected RequestExitNodeTest on stopped network to fail")
	}

	// Read-only peer is forbidden from toggling or testing.
	if resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestExitAutoRoute, Network: p.ID, AutoRoute: true}, localapi.AccessRead); resp.OK || resp.Code != localapi.CodeForbidden {
		t.Fatalf("expected forbidden for read-only peer, got %+v", resp)
	}
	if resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestExitNodeTest, Network: p.ID}, localapi.AccessRead); resp.OK || resp.Code != localapi.CodeForbidden {
		t.Fatalf("expected forbidden for read-only peer on exit-test, got %+v", resp)
	}
}
