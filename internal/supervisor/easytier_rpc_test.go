package supervisor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
)

// TestLiveObserverWithoutCLI exercises the supervisor with an isolated managed core.
// Disabling the CLI path after selection makes a silent fallback fail immediately.
func TestLiveObserverWithoutCLI(t *testing.T) {
	root, rpc := os.Getenv("EASYTIER_TEST_MANAGED_DIR"), os.Getenv("EASYTIER_RPC")
	if root == "" || rpc == "" {
		t.Skip("requires an isolated managed v2.7.2 instance")
	}
	core, cli := cores.Binaries(filepath.Join(root, "cores", "v2.7.2"))
	e := newEasyTier(Config{Dir: filepath.Join(root, "run", "test"), CoreBin: core, CLIBin: cli, RPC: rpc})
	for range 2 {
		e.cli.Bin = cli
		e.Started("")
		if e.observer == nil {
			t.Fatal("managed observer not selected")
		}
		e.cli.Bin = filepath.Join(t.TempDir(), "unavailable")
		for range 10 {
			node, pairs, err, peerErr := e.collect(t.Context())
			if err != nil || peerErr != nil || node == nil || node.Config != "" || len(pairs) == 0 || e.observer == nil {
				t.Fatal("live collection required a CLI or lost its peer")
			}
		}
		e.observer.Close()
	}
}

// TestObserverRelease requires a matching managed pair and rejects a custom build with a release-like name.
func TestObserverRelease(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cores", "v2.7.2")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	core, cli := cores.Binaries(dir)
	for _, p := range []string{core, cli} {
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := newEasyTier(Config{Dir: filepath.Join(root, "run", "test"), CoreBin: core, CLIBin: cli})
	for _, tc := range []struct{ meta, want string }{
		{`{"source":"custom","tag":"v2.7.2"}`, ""},
		{`{"source":"official","tag":"v2.7.1"}`, ""},
		{`{"source":"official","tag":"v2.7.2","pre":true}`, ""},
		{`{"source":"official","tag":"v2.7.2"}`, "v2.7.2"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "core.json"), []byte(tc.meta), 0600); err != nil {
			t.Fatal(err)
		}
		if e.observerRelease() != tc.want {
			t.Fatal("incorrect source selection")
		}
	}
	e.cli.Bin = filepath.Join(root, filepath.Base(cli))
	if e.observerRelease() != "" {
		t.Fatal("mixed release pair")
	}
}

// TestMiniObserverLifecycle checks the fixed portal and detaches old collectors on replacement.
func TestMiniObserverLifecycle(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cores", cores.MiniPrefix+"v2.7.2")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	meta := cores.Core{Dir: dir, Kind: cores.KindMini}
	core, cli := meta.Binaries()
	for _, p := range []string{core, cli} {
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "core.json"), []byte(`{"source":"official","tag":"mini-v2.7.2","kind":"mini"}`), 0600); err != nil {
		t.Fatal(err)
	}
	e := newEasyTier(Config{Dir: filepath.Join(root, "run", "test"), CoreBin: core, CLIBin: cli, Mini: true, RPC: cores.MiniRPC})
	e.Started("")
	if e.observer == nil {
		t.Fatal("missing mini observer")
	}
	if err := e.SetBinaries("", ""); err != nil || e.observer != nil {
		t.Fatal("collector survived replacement")
	}
	e.Started("")
	if e.observer != nil {
		t.Fatal("unknown binary selected RPC")
	}
}

// TestRPCCollectorHealth keeps protocol failures outside automatic recovery.
func TestRPCCollectorHealth(t *testing.T) {
	for _, starting := range []bool{false, true} {
		var r Round
		observeCore(&r.Core, &r.Instance, nil, nil, coreadapter.ErrRPCVersion, starting)
		if r.Core.Cause != health.CauseCollector || r.Core.Level != health.LevelUnknown {
			t.Fatal("protocol error attributed to core")
		}
	}
}
