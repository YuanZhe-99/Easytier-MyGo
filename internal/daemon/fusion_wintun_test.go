//go:build !android

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// TestFusionTUNSelfHealRetry verifies that Desktop Privileged Fusion Mode runs
// the Windows Wintun self-healer before opening the TUN adapter and retries
// once with forceDriverStore=true when TUN creation fails with a Wintun setup
// error (problem code 0x1F / ntstatus 0xC00002F0 / ERROR_FILE_NOT_FOUND).
func TestFusionTUNSelfHealRetry(t *testing.T) {
	var healCalls []bool
	var startAttempts int

	d := &Daemon{
		opts: Options{
			Host:       localapi.HostHelper,
			Privileged: true,
			Logf:       t.Logf,
		},
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion},
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      context.Background(),
	}
	d.fusion.hooks.healWintun = func(privileged, forceDriverStore bool, _ func(string, ...any)) {
		if !privileged {
			t.Error("expected privileged=true for Fusion TUN heal")
		}
		healCalls = append(healCalls, forceDriverStore)
	}
	d.fusion.hooks.startTUN = func(mux *netmux.Mux, logf func(string, ...any)) (*netmux.TUNBridge, error) {
		startAttempts++
		if startAttempts == 1 {
			return nil, errors.New("create Fusion TUN: WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0): The system cannot find the file specified. (Code 0x00000002)")
		}
		return nil, errors.New("simulated second-attempt stop")
	}

	d.ensureFusionMux(nil)

	if startAttempts != 2 {
		t.Fatalf("startFusionTUN attempts = %d, want 2 (initial + 1 retry after Wintun heal)", startAttempts)
	}
	if len(healCalls) != 2 || healCalls[0] != false || healCalls[1] != true {
		t.Fatalf("healCalls = %v, want [false true]", healCalls)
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
