//go:build !android

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// TestFusionTUNDiagnosticRetry checks diagnostic ordering and the one-retry limit.
func TestFusionTUNDiagnosticRetry(t *testing.T) {
	var calls, logs []string

	d := &Daemon{
		opts: Options{
			Host:       localapi.HostHelper,
			Privileged: true,
			Logf:       func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
		},
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion},
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      context.Background(),
	}
	d.fusion.hooks.diagnoseWintun = func(privileged, failed bool, _ func(string, ...any)) {
		if !privileged {
			t.Error("expected privileged Fusion TUN diagnostics")
		}
		calls = append(calls, fmt.Sprintf("diagnose(%t)", failed))
	}
	d.fusion.hooks.startTUN = func(mux *netmux.Mux, logf func(string, ...any)) (*netmux.TUNBridge, error) {
		calls = append(calls, "open")
		if len(calls) > 4 {
			t.Fatal("repeated Wintun setup failure exceeded the retry limit")
		}
		return nil, errors.New("WinTun: Failed to setup adapter")
	}

	d.fusion.mu.Lock()
	defer d.fusion.mu.Unlock()
	d.startFusionTUNLocked()

	if strings.Join(calls, " ") != "diagnose(false) open diagnose(true) open" {
		t.Fatalf("unexpected diagnostic and retry sequence: %v", calls)
	}
	log := strings.ToLower(strings.Join(logs, "\n"))
	if strings.Count(log, "retry") != 1 || strings.Contains(log, "self-heal") || strings.Contains(log, "repair") || strings.Contains(log, "driverstore") {
		t.Fatalf("retry log misrepresents diagnostic-only behavior: %s", log)
	}
}

// TestFusionHelperSelfUpdateDrainClosesFusionAndRestoresOnRollback verifies
// that RequestHelperUpdate's drain callback closes Desktop Fusion ingress
// cleanly BEFORE SelfUpdate's os.Exit(3), and restores Fusion if SelfUpdate
// fails after draining.
func TestFusionHelperSelfUpdateDrainClosesFusionAndRestoresOnRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var startCount atomic.Int32
	var muxWasNilDuringUpdate bool

	d := &Daemon{
		opts: Options{
			Host:       localapi.HostHelper,
			Privileged: false, // use loopback proxy ingress so test runs cleanly without root
			StateDir:   dir,
			Logf:       t.Logf,
			OnSelfUpdate: func(_ string, drain func() error) error {
				if err := drain(); err != nil {
					return err
				}
				return nil
			},
		},
		store:    store,
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion, FusionProxy: "127.0.0.1:0"},
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      context.Background(),
	}
	d.initFusion()
	defer d.stopFusion()

	d.fusion.mu.Lock()
	if d.fusion.mux == nil || d.fusion.proxy == nil {
		d.fusion.mu.Unlock()
		t.Fatal("expected Fusion mux and proxy active before SelfUpdate")
	}
	d.fusion.mu.Unlock()

	// 1. Failing SelfUpdate after drain must close Fusion during drain and restore it on rollback.
	d.opts.OnSelfUpdate = func(_ string, drain func() error) error {
		if err := drain(); err != nil {
			return err
		}
		d.fusion.mu.Lock()
		muxWasNilDuringUpdate = d.fusion.mux == nil && d.fusion.proxy == nil && d.fusion.tun == nil
		d.fusion.mu.Unlock()
		return errors.New("simulated update failure")
	}
	resp := d.Handle(context.Background(), localapi.Request{Type: localapi.RequestHelperUpdate, Text: dir}, localapi.AccessWrite)
	if resp.OK {
		t.Fatal("expected update failure response")
	}
	if !muxWasNilDuringUpdate {
		t.Fatal("RequestHelperUpdate drain did not close Fusion ingress before OnSelfUpdate")
	}
	d.fusion.mu.Lock()
	restored := d.fusion.mux != nil && d.fusion.proxy != nil
	d.fusion.mu.Unlock()
	if !restored {
		t.Fatal("Fusion ingress was not restored after failed SelfUpdate rollback")
	}

	// 2. Successful SelfUpdate leaves Fusion closed cleanly before helper os.Exit(3).
	d.opts.OnSelfUpdate = func(_ string, drain func() error) error {
		startCount.Add(1)
		return drain()
	}
	resp = d.Handle(context.Background(), localapi.Request{Type: localapi.RequestHelperUpdate, Text: dir}, localapi.AccessWrite)
	if !resp.OK {
		t.Fatalf("expected OK on successful SelfUpdate, got %+v", resp)
	}
	d.fusion.mu.Lock()
	closedCleanly := d.fusion.mux == nil && d.fusion.proxy == nil && d.fusion.tun == nil
	d.fusion.mu.Unlock()
	if !closedCleanly || startCount.Load() != 1 {
		t.Fatalf("expected Fusion closed cleanly after SelfUpdate (closed=%v calls=%d)", closedCleanly, startCount.Load())
	}
}

// TestRequestCoreLogsAuthAndRedaction verifies RequestCoreLogs returns
// scrubbed core.log tails (retaining Wintun fatal lines and stripping secrets)
// and enforces AccessWrite authorization.
func TestRequestCoreLogsAuthAndRedaction(t *testing.T) {
	dir := t.TempDir()
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.Create("Home", "instance_name = \"home\"\n[network_identity]\nnetwork_name = \"home\"\nnetwork_secret = \"top-secret\"\n")
	if err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "run", p.ID)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logBody := strings.Join([]string{
		`network_secret = "top-secret-leaked-in-log"`,
		`2026-12-26T07:44:00Z ERROR wintun::log: WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0)`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "core.log"), []byte(logBody), 0o600); err != nil {
		t.Fatal(err)
	}

	d := &Daemon{
		opts:     Options{StateDir: dir, Logf: t.Logf},
		store:    store,
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      context.Background(),
	}

	// Read-only callers must be denied.
	denied := d.Handle(context.Background(), localapi.Request{Type: localapi.RequestCoreLogs}, localapi.AccessRead)
	if denied.OK || denied.Code != localapi.CodeForbidden {
		t.Fatalf("AccessRead to core.logs = %+v, want forbidden", denied)
	}

	// Authorized operator gets redacted tail containing the Wintun error.
	ok := d.Handle(context.Background(), localapi.Request{Type: localapi.RequestCoreLogs}, localapi.AccessWrite)
	if !ok.OK {
		t.Fatalf("AccessWrite to core.logs failed: %+v", ok)
	}
	lines := ok.CoreLogs[p.ID]
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "WinTun: Failed to setup adapter") {
		t.Fatalf("expected Wintun error in core_logs, got %v", lines)
	}
	if strings.Contains(joined, "top-secret") {
		t.Fatalf("core_logs leaked network_secret: %v", lines)
	}
}
