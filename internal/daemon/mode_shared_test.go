package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

// stopTestWorker waits for the last observation and engine shutdown before
// the fixture closes its server, removes its state or releases the test logger.
func stopTestWorker(w *supervisor.Worker, cancel context.CancelFunc) {
	cancel()
	<-w.Done()
}

// TestValidateModeSettings verifies safe validation of NetworkMode, loopback
// restriction on FusionProxy, Android Fusion lock-in, and priority deduplication.
func TestValidateModeSettings(t *testing.T) {
	bad := []struct {
		host localapi.Host
		s    localapi.Settings
	}{
		{localapi.HostUser, localapi.Settings{NetworkMode: "bogus"}},
		{localapi.HostAndroid, localapi.Settings{NetworkMode: localapi.ModeIndependent}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "0.0.0.0:10808"}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "192.168.1.5:10808"}},
		{localapi.HostUser, localapi.Settings{FusionProxy: "not-a-host-port"}},
	}
	for _, tc := range bad {
		s := tc.s
		if err := validateModeSettings(tc.host, &s); err == nil {
			t.Errorf("validateModeSettings(%s, %+v) succeeded, want error", tc.host, tc.s)
		}
	}

	good := localapi.Settings{
		NetworkMode:     localapi.ModeFusion,
		FusionProxy:     "127.0.0.1:10809",
		NetworkPriority: []string{"b", "a", "b", " ", "c"},
	}
	if err := validateModeSettings(localapi.HostUser, &good); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(good.NetworkPriority, []string{"b", "a", "c"}) {
		t.Fatalf("deduplicated priority = %v, want [b a c]", good.NetworkPriority)
	}
}

// TestUnderlayForKeepsBypassDuringStarting verifies that when a running
// EasyTier network transiently enters StateStarting (e.g. a single rpc-timeout),
// underlayFor still retains its peer URIs so exitroute never drops its /32
// physical bypass routes and traps underlay traffic in the Fusion TUN.
func TestUnderlayForKeepsBypassDuringStarting(t *testing.T) {
	d := storeDaemon(t)
	etProf, err := d.store.Create("EasyTier", "[[peer]]\nuri = \"tcp://203.0.113.50:11010\"\n")
	if err != nil {
		t.Fatal(err)
	}
	revPath, rev, err := d.store.Freeze(etProf.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := supervisor.Config{
		ID:                etProf.ID,
		Dir:               filepath.Join(d.opts.StateDir, "run", etProf.ID),
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	}
	cfg.Engine = supervisor.NewEasyTierLib(cfg, fakeDaemonEasyTierLib{}, nil)
	w := supervisor.New(cfg)
	wctx, wcancel := context.WithCancel(context.Background())
	defer stopTestWorker(w, wcancel)
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, rev); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := w.Status(); st.Run && st.State == localapi.StateStarting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := w.Status(); !st.Run || st.State != localapi.StateStarting {
		t.Fatalf("worker state = (run=%v state=%s), want (true, starting)", st.Run, st.State)
	}
	d.workers = map[string]*workerEntry{
		etProf.ID: {w: w, cancel: wcancel, engine: profiles.EngineEasyTier, running: true},
	}

	uris, _ := d.underlayFor("")
	if !slices.Contains(uris, "tcp://203.0.113.50:11010") {
		t.Fatalf("underlayFor dropped EasyTier peer URI during StateStarting: uris=%v", uris)
	}
}
