package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

// TestRejectedCoreChange checks that an unacknowledged switch cannot pass unattended verification.
func TestRejectedCoreChange(t *testing.T) {
	d := storeDaemon(t)
	w := supervisor.New(supervisor.Config{ID: "offline", Dir: t.TempDir(), Logf: t.Logf})
	d.workers = map[string]*workerEntry{"offline": {w: w}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.selectCore(ctx, "new", false); !errors.Is(err, context.Canceled) {
		t.Errorf("worker rejection lost: %v", err)
	}
}

// transitionLib records native instance lifetime while a stop is rejected.
type transitionLib struct {
	fakeDaemonEasyTierLib
	live, refuse atomic.Bool
}

// Run marks one native instance active.
func (l *transitionLib) Run(string) error {
	l.live.Store(true)
	return nil
}

// Retain keeps using the interface on failure.
func (l *transitionLib) Retain(...string) error {
	if l.refuse.Load() {
		return os.ErrPermission
	}
	l.live.Store(false)
	return nil
}

// TestRejectedModeSwitch leaves the original worker and mode usable after a failed withdrawal.
func TestRejectedModeSwitch(t *testing.T) {
	for _, kind := range []localapi.RequestType{localapi.RequestSettingsSet, localapi.RequestHelperUpdate} {
		t.Run(string(kind), func(t *testing.T) {
			d := storeDaemon(t)
			d.ctx, d.cancel = context.WithCancel(t.Context())
			d.docMeta = map[string]docSummary{}
			d.opts.Host = localapi.HostHelper
			d.targetOS = "windows"
			d.settings.Background = true
			d.openDNS()
			d.ports = map[int]string{}
			defer func() { d.cancel(); d.wg.Wait(); d.stopFusion() }()
			p, err := d.store.Create("n", withoutExits+"\n[flags]\nno_tun = true\n")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = d.store.SetRun(p.ID, true); err != nil {
				t.Fatal(err)
			}
			lib := &transitionLib{}
			cfg := supervisor.Config{ID: p.ID, Dir: filepath.Join(d.opts.StateDir, "run", p.ID), Logf: t.Logf}
			cfg.Engine = supervisor.NewEasyTierLib(cfg, lib, nil)
			w := supervisor.New(cfg)
			workerCtx, cancel := context.WithCancel(d.ctx)
			defer cancel()
			d.workers = map[string]*workerEntry{p.ID: {w: w, cancel: cancel}}
			d.wg.Go(func() { w.Run(workerCtx) })
			d.reconcile()
			if !lib.live.Load() {
				t.Fatal("setup: worker inactive")
			}
			lib.refuse.Store(true)
			defer lib.refuse.Store(false)
			updated := false
			d.opts.OnSelfUpdate = func(_ string, drain func() error) error {
				if err := drain(); err != nil {
					return err
				}
				updated = true
				return nil
			}
			s := d.settings
			s.NetworkMode = localapi.ModeFusion
			r := d.Handle(d.ctx, localapi.Request{Type: kind, Settings: &s}, localapi.AccessWrite)
			if r.OK || updated || d.isFusion() || workerCtx.Err() != nil || !lib.live.Load() {
				t.Errorf("rejected stop committed transition: ok=%v update=%v mode=%v cancelled=%v", r.OK, updated, d.effectiveNetworkMode(), workerCtx.Err())
			}
		})
	}
}

// TestPinFailure preserves the previous user choice after the worker rejects the new pair.
func TestPinFailure(t *testing.T) {
	d := storeDaemon(t)
	d.opts.Cores = &cores.Manager{Dir: t.TempDir()}
	c := cores.TailscaleCore{Version: "1.106.6", Dir: filepath.Join(d.opts.Cores.Dir, cores.TailscaleDir, "1.106.6")}
	if err := os.MkdirAll(c.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin, cli := c.Binaries()
	for path, data := range map[string]string{bin: "bin", cli: "cli", filepath.Join(c.Dir, "core.json"): `{"version":"1.106.6"}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := d.opts.Cores.FindTailscale(c.Version); !ok {
		t.Fatal("fixture missing")
	}
	p, err := d.store.CreateEngine("test", "", profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	w := supervisor.New(supervisor.Config{ID: p.ID, Dir: t.TempDir()})
	d.workers = map[string]*workerEntry{p.ID: {w: w, engine: profiles.EngineTailscale}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.pinTailscale(ctx, p.ID, c.Version); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := d.store.Get(p.ID); err != nil || got.TailscaleCore != "" {
		t.Errorf("failed pin persisted: %q, %v", got.TailscaleCore, err)
	}
}

// TestCoreUpdateIsolation checks that an update cannot race identity changes or worker replacement.
func TestCoreUpdateIsolation(t *testing.T) {
	d := storeDaemon(t)
	d.upd.run.Lock()
	defer d.upd.run.Unlock()
	for _, kind := range []localapi.RequestType{localapi.RequestNetworkCreate, localapi.RequestNetworkDelete, localapi.RequestIdentity, localapi.RequestTSLogin, localapi.RequestTSLogout} {
		r := d.Handle(t.Context(), localapi.Request{Type: kind, Engine: string(profiles.EngineTailscale), Network: "absent", Text: "[invalid"}, localapi.AccessWrite)
		if r.Code != localapi.CodeBusy {
			t.Errorf("%s continued during a core transaction: %s", kind, r.Code)
		}
	}
}

// TestTailscaleContract separates the adapter contract from arbitrary package
// versions and keeps EasyTier's explicit negative compatibility result on the wire.
func TestTailscaleContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Version":"1.108.10"}`)
	}))
	defer srv.Close()
	d := storeDaemon(t)
	d.opts.Cores = &cores.Manager{Dir: t.TempDir(), GOOS: "linux", GOARCH: "amd64", TailscalePkgs: srv.URL}
	d.loadUpdates()
	for _, kind := range []localapi.RequestType{localapi.RequestCores, localapi.RequestReleases, localapi.RequestCoreUpdates} {
		r := d.Handle(t.Context(), localapi.Request{Type: kind, Engine: "tailscale"}, localapi.AccessWrite)
		if !r.OK || r.TailscaleAPI.Version != "v0" || r.TailscaleAPI.Reference == "" || r.TailscaleAPI.Reference == "1.108.10" {
			t.Fatalf("%s: %+v, %s", kind, r.TailscaleAPI, r.Error)
		}
		if kind == localapi.RequestReleases && (len(r.Releases) == 0 || r.Releases[0].Tag != "1.108.10") {
			t.Fatal("missing new stable release", r.Releases)
		}
		wire, err := json.Marshal(r)
		if err != nil || !strings.Contains(string(wire), `"tailscale_api"`) || strings.Contains(string(wire), `"tested"`) || strings.Contains(string(wire), `"untested"`) {
			t.Fatalf("%s: %s, %v", kind, wire, err)
		}
	}
	et, err := json.Marshal(localapi.ReleaseInfo{Tag: "v2.7.1", Tested: new(false)})
	if err != nil || !strings.Contains(string(et), `"tested":false`) {
		t.Fatalf("lost EasyTier result: %s, %v", et, err)
	}
}

// TestTailscaleInUse protects both an explicit pin and the worker's actual executable after a failed change.
func TestTailscaleInUse(t *testing.T) {
	for _, kind := range []string{"prefixed-pin", "old-worker", "failed-rollback"} {
		t.Run(kind, func(t *testing.T) {
			d := storeDaemon(t)
			d.opts.Cores = &cores.Manager{Dir: t.TempDir()}
			var actual string
			for _, v := range []string{"1.106.5", "1.106.6"} {
				c := cores.TailscaleCore{Version: v, Dir: filepath.Join(d.opts.Cores.Dir, cores.TailscaleDir, v)}
				if err := os.MkdirAll(c.Dir, 0700); err != nil {
					t.Fatal(err)
				}
				bin, cli := c.Binaries()
				for path, data := range map[string]string{bin: "core", cli: "cli", filepath.Join(c.Dir, "core.json"): `{"version":"` + v + `"}`} {
					if err := os.WriteFile(path, []byte(data), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if v == "1.106.5" || kind != "old-worker" {
					actual = bin
				}
			}
			p, err := d.store.CreateEngine("test", "", profiles.EngineTailscale)
			if err != nil {
				t.Fatal(err)
			}
			tag := "1.106.6"
			switch kind {
			case "prefixed-pin":
				tag = "v1.106.6"
				if _, err := d.store.SetTailscaleCore(p.ID, tag); err != nil {
					t.Fatal(err)
				}
			case "old-worker":
				tag = "1.106.5"
			case "failed-rollback":
				d.upd.state.Tailscale.Failed = tag
			}
			w := supervisor.New(supervisor.Config{ID: p.ID, Dir: t.TempDir(), Engine: supervisor.NewTailscale(supervisor.TailscaleConfig{ID: p.ID, Daemon: actual})})
			d.workers = map[string]*workerEntry{p.ID: {w: w, engine: profiles.EngineTailscale}}
			if len(d.opts.Cores.TailscaleCores()) != 2 {
				t.Fatal("invalid fixture")
			}
			for _, core := range d.tailscaleCoreList() {
				if core.Tested != nil {
					t.Fatal("unexpected release classification", core.Tag)
				}
			}
			r := d.Handle(t.Context(), localapi.Request{Type: localapi.RequestCoreRemove, Tag: tag, Engine: string(profiles.EngineTailscale)}, localapi.AccessWrite)
			if r.OK || len(d.opts.Cores.TailscaleCores()) != 2 {
				t.Fatal("removed the worker's executable")
			}
		})
	}
}

// TestPartialSwitchCancellation interrupts a change after the first worker acknowledged it.
func TestPartialSwitchCancellation(t *testing.T) {
	d := storeDaemon(t)
	d.ctx, d.cancel = context.WithCancel(t.Context())
	defer func() { d.cancel(); d.wg.Wait() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.workers = map[string]*workerEntry{}
	var changed atomic.Int32
	for _, id := range []string{"a", "b", "c"} {
		eng := &interruptEngine{cancel: cancel, changed: &changed}
		w := supervisor.New(supervisor.Config{ID: id, Dir: t.TempDir(), Engine: eng})
		d.workers[id] = &workerEntry{w: w}
		d.wg.Go(func() { w.Run(d.ctx) })
	}
	if err := d.selectCore(ctx, "next", false); !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation: %v", err)
	}
	barrier, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	for _, e := range d.workers {
		if err := e.w.Disconnect(barrier); err != nil {
			t.Fatal(err)
		}
	}
	if changed.Load() != 0 || d.settings.Core != "" {
		t.Errorf("cancel left %d workers on new version, selection %q", changed.Load(), d.settings.Core)
	}
}

// interruptEngine cancels the request while accepting its first core switch.
type interruptEngine struct {
	fakeWorkerEngine
	cancel  context.CancelFunc
	changed *atomic.Int32
	moved   bool
}

// SetBinaries records which worker has moved.
func (e *interruptEngine) SetBinaries(string, string) error {
	if !e.moved {
		e.moved = true
		e.changed.Add(1)
		e.cancel()
	}
	return nil
}

// RollBack records a return to the original version.
func (e *interruptEngine) RollBack(string, string) error {
	if e.moved {
		e.moved = false
		e.changed.Add(-1)
	}
	return nil
}

// TestRejectedWorkerStop verifies that repeated policy requests reach a still-live instance.
func TestRejectedWorkerStop(t *testing.T) {
	for _, kind := range []localapi.RequestType{localapi.RequestSleep, localapi.RequestVPNAccess, localapi.RequestDisconnect, localapi.RequestNetworkDelete} {
		t.Run(string(kind), func(t *testing.T) {
			d := storeDaemon(t)
			ready := true
			d.opts.Host = localapi.HostAndroid
			d.opts.AndroidReady = func() bool { return ready }
			d.ctx, d.cancel = context.WithCancel(t.Context())
			d.docMeta = map[string]docSummary{}
			d.openDNS()
			p, err := d.store.Create("n", withoutExits)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = d.store.SetRun(p.ID, true); err != nil {
				t.Fatal(err)
			}
			lib := &transitionLib{}
			cfg := supervisor.Config{ID: p.ID, Dir: filepath.Join(d.opts.StateDir, "run", p.ID), Logf: t.Logf}
			cfg.Engine = supervisor.NewEasyTierLib(cfg, lib, nil)
			w := supervisor.New(cfg)
			d.workers = map[string]*workerEntry{p.ID: {w: w, cancel: d.cancel}}
			done := make(chan struct{})
			go func() { defer close(done); w.Run(d.ctx) }()
			defer func() { lib.refuse.Store(false); d.cancel(); <-done }()
			d.reconcile()
			if !lib.live.Load() {
				t.Fatal("setup: no running network")
			}
			lib.refuse.Store(true)
			if kind == localapi.RequestVPNAccess {
				ready = false
			}
			req := localapi.Request{Type: kind, Network: p.ID}
			if r := d.Handle(d.ctx, req, localapi.AccessWrite); r.OK || !lib.live.Load() {
				t.Error("failed stop acknowledged")
			}
			if _, err := d.store.Get(p.ID); err != nil {
				t.Fatalf("lost profile after failed stop: %v", err)
			}
			lib.refuse.Store(false)
			if kind == localapi.RequestDisconnect {
				req.Type = localapi.RequestVPNAccess
			}
			if r := d.Handle(d.ctx, req, localapi.AccessWrite); !r.OK || lib.live.Load() {
				t.Errorf("worker still running after retry, error %q", r.Error)
			}
		})
	}
}

// TestSettingsWriteFailure checks both the live run mode and the service setting after a failed save.
func TestSettingsWriteFailure(t *testing.T) {
	d := storeDaemon(t)
	d.opts.Host = localapi.HostHelper
	background := false
	d.opts.OnBackground = func(on bool) error { background = on; return nil }
	if err := os.Mkdir(d.settingsPath(), 0700); err != nil {
		t.Fatal(err)
	}
	r := d.Handle(t.Context(), localapi.Request{Type: localapi.RequestSettingsSet, Settings: &localapi.Settings{Background: true}}, localapi.AccessWrite)
	if r.OK {
		t.Fatal("unexpected success")
	}
	if background || d.settings.Background {
		t.Errorf("failed save enabled background mode: system=%v daemon=%v", background, d.settings.Background)
	}
	if err := d.selectCore(t.Context(), "new", false); err == nil || d.settings.Core != "" {
		t.Error("failed save changed the active core")
	}
}
