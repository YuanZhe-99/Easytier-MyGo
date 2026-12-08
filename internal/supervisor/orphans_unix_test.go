//go:build !windows

package supervisor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOrphanCoreMatching(t *testing.T) {
	macState := "/Library/Application Support/EasyTier MyGo/state"
	cases := []struct {
		name string
		args string
		want bool
	}{
		{
			name: "macOS helper easytier-core with spaces in path",
			args: "/Library/Application Support/EasyTier MyGo/state/cores/v2.7.1/easytier-core -c /Library/Application Support/EasyTier MyGo/state/run/abc/core.toml --rpc-portal 127.0.0.1:25888",
			want: true,
		},
		{
			name: "macOS helper tailscaled with spaces in path",
			args: "/Library/Application Support/EasyTier MyGo/state/cores/tailscale/1.106.4/tailscaled --state=/Library/Application Support/EasyTier MyGo/state/identities/abc/tailscaled.state --socket=/Library/Application Support/EasyTier MyGo/state/run/abc/tailscaled.sock",
			want: true,
		},
		{
			name: "system tailscaled must never match",
			args: "/Applications/Tailscale.app/Contents/MacOS/Tailscale --socket=/var/run/tailscale/tailscaled.sock",
			want: false,
		},
		{
			name: "homebrew tailscaled must never match",
			args: "/opt/homebrew/sbin/tailscaled --socket=/var/run/tailscale/tailscaled.sock",
			want: false,
		},
		{
			name: "helper daemon itself must never match",
			args: "/Library/Application Support/EasyTier MyGo/bin/easytier-mygo-svc run --host helper --state-dir /Library/Application Support/EasyTier MyGo/state",
			want: false,
		},
		{
			name: "unrelated easytier-core in another directory must never match",
			args: "/usr/local/bin/easytier-core -c /etc/easytier/other.toml",
			want: false,
		},
	}
	for _, tc := range cases {
		if got := isOrphanCoreForState(tc.args, macState); got != tc.want {
			t.Errorf("%s: isOrphanCoreForState = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCleanupOrphansStopsRecordedCore verifies that coreProcess writes core.pid
// and CleanupOrphans terminates an orphaned child process and removes core.pid.
func TestCleanupOrphansStopsRecordedCore(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	runDir := filepath.Join(stateDir, "run", "net1")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := newCoreProcess(bin, filepath.Join(runDir, "core.log"), nil)
	p.env = []string{"MYGO_TEST_SLEEP=1"}
	if err := p.Start([]string{"-test.run=^$"}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop(2 * time.Second) }()

	pidPath := filepath.Join(runDir, corePIDFile)
	if _, err := os.Stat(pidPath); err != nil {
		t.Fatalf("core.pid was not created: %v", err)
	}

	CleanupOrphans(stateDir, t.Logf)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if alive, _ := p.Alive(); !alive {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if alive, _ := p.Alive(); alive {
		t.Fatal("CleanupOrphans left orphaned core process alive")
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("core.pid was not removed after cleanup: err=%v", err)
	}
}
