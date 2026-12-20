//go:build linux && !android

package supervisor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// TestLiveTailscaleEngine runs a real user-mode daemon with a fresh identity, without signing in.
// Inputs: MYGO_TEST_TAILSCALED must name a verified executable. No system socket is used.
func TestLiveTailscaleEngine(t *testing.T) {
	bin := os.Getenv("MYGO_TEST_TAILSCALED")
	if bin == "" {
		t.Skip("set MYGO_TEST_TAILSCALED to the verified executable")
	}
	root := t.TempDir()
	doc := filepath.Join(root, "network.toml")
	if err := os.WriteFile(doc, []byte(tsdoc.Template()), 0600); err != nil {
		t.Fatal(err)
	}
	e := NewTailscale(TailscaleConfig{ID: "test", Daemon: bin, Socket: filepath.Join(root, "api.sock"), Identity: tsstate.Identity{Root: filepath.Join(root, "node")}}).(*tailscale)
	if err := e.Prepare(doc); err != nil {
		t.Fatal(err)
	}
	args := e.Args(doc)
	if !slices.Contains(args, "--tun=userspace-networking") {
		t.Fatal("expected userspace")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(args, "--no-logs-no-support")...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), e.env()...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() }()
	e.Started(doc)
	defer e.Stopped()
	for {
		r := e.Observe(ctx, true)
		if r.Answered && r.Instance.Reason == "needs-login" {
			if r.Core.Level != health.LevelHealthy || r.Instance.Cause != health.CauseAwaiting {
				t.Fatal("unsigned-in core triggered recovery")
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no answer, reason %s", r.Core.Reason)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := e.Prepare(doc); !errors.Is(err, errStillRunning) {
		t.Fatalf("second start: %v", err)
	}
}
