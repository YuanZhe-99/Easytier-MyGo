package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"golang.org/x/sys/windows"
)

// TestLiveOperator exercises the Windows operator path across a real process boundary.
// Inputs: MYGO_TEST_CORE_DIR contains an official core and its matching CLI.
// Side effects: starts an isolated daemon without elevation, service registration or a TUN.
func TestLiveOperator(t *testing.T) {
	bin := os.Getenv("MYGO_TEST_CORE_DIR")
	if bin == "" {
		t.Skip("set MYGO_TEST_CORE_DIR to exercise the live Windows operator path")
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("run the operator test from a regular desktop session")
	}
	if dir := os.Getenv("MYGO_TEST_OPERATOR_CHILD"); dir != "" {
		err := Run(t.Context(), Options{
			Host: localapi.HostHelper, StateDir: filepath.Join(dir, "state"), SocketPath: filepath.Join(dir, "ctl.sock"),
			Authorizer: localapi.Authorizer{OwnerSID: "S-1-5-18", WriteSIDs: []string{localapi.CurrentSID()}, AdminsWrite: true},
			CoreBin:    filepath.Join(bin, "easytier-core.exe"), CLIBin: filepath.Join(bin, "easytier-cli.exe"),
			Policy: health.DefaultPolicy(), Lifeline: os.Stdin, RPCPortBase: 37888,
			Worker: supervisor.Config{FastInterval: 300 * time.Millisecond, SlowInterval: time.Second},
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	dir, err := os.MkdirTemp("", "etop-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLiveOperator$")
	cmd.Env = append(os.Environ(), "MYGO_TEST_OPERATOR_CHILD="+dir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	life, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = life.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	client := localapi.NewClient(filepath.Join(dir, "ctl.sock"))
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		r, err := client.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err == nil {
			if r.Info == nil || r.Info.Access != localapi.AccessWrite || r.Info.Host != localapi.HostHelper {
				t.Fatal("operator did not get helper write access")
			}
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal(err)
		}
	}
	do := func(req localapi.Request) *localapi.Response {
		t.Helper()
		r, err := client.Do(ctx, req)
		if err != nil {
			t.Fatalf("%s failed: %v", req.Type, err)
		}
		return r
	}
	const text = `instance_name = "operator-test"
ipv4 = "10.175.1.1/24"
dhcp = false
listeners = []
stun_servers = []
stun_servers_v6 = []
[network_identity]
network_name = "operator-test"
[flags]
no_tun = true
disable_p2p = true
disable_upnp = true
`
	created := do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: "first", Text: text})
	if len(created.Networks) != 1 {
		t.Fatal("expected one new network")
	}
	id := created.Networks[0].ID
	// An operator can manage the network, but cannot stop the helper itself
	// or exercise the Android host's consent and restoration paths.
	for _, kind := range []localapi.RequestType{localapi.RequestShutdown, localapi.RequestVPNAccess, localapi.RequestNetworkChanged, localapi.RequestRestore} {
		_, err := client.Do(ctx, localapi.Request{Type: kind, Network: id})
		if localapi.CodeOf(err) != localapi.CodeForbidden {
			t.Fatalf("operator %s: got %v, want forbidden", kind, err)
		}
	}
	if n := do(localapi.Request{Type: localapi.RequestNetworks}).Networks[0]; n.Run || n.State != localapi.StateStopped {
		t.Fatalf("denied request changed intent or state: run=%v state=%s", n.Run, n.State)
	}
	do(localapi.Request{Type: localapi.RequestNetworkRename, Network: id, Name: "renamed"})
	setMode := func(background bool) {
		t.Helper()
		s := do(localapi.Request{Type: localapi.RequestSettingsGet}).Settings
		s.Background = background
		do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: s})
		if do(localapi.Request{Type: localapi.RequestSettingsGet}).Settings.Background != background {
			t.Fatal("settings did not survive reconnect")
		}
	}
	wait := func(running, intent bool) {
		t.Helper()
		for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
			n := do(localapi.Request{Type: localapi.RequestNetworks}).Networks[0]
			ready := n.State == localapi.StateStopped && n.VirtualIPv4 == ""
			if running {
				ready = n.State != localapi.StateStopped && n.VirtualIPv4 == "10.175.1.1/24"
			}
			if n.Name == "renamed" && n.Run == intent && ready {
				t.Logf("running=%v intent=%v state=%s", running, intent, n.State)
				return
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("state=%s intent=%v address=%q", n.State, n.Run, n.VirtualIPv4)
			}
		}
	}
	do(localapi.Request{Type: localapi.RequestConnect, Network: id})
	wait(false, true)
	session, detach := context.WithCancel(ctx)
	defer detach()
	ended := make(chan error, 1)
	go func() { ended <- client.Attach(session, []string{id}, func(*localapi.Push) error { return nil }) }()
	wait(true, true)
	detach()
	<-ended
	wait(false, true)
	setMode(true)
	wait(true, true)
	do(localapi.Request{Type: localapi.RequestDisconnect, Network: id})
	wait(false, false)
	do(localapi.Request{Type: localapi.RequestConnect, Network: id})
	wait(true, true)
	setMode(false)
	wait(false, true)
	do(localapi.Request{Type: localapi.RequestNetworkDelete, Network: id})
	if len(do(localapi.Request{Type: localapi.RequestNetworks}).Networks) != 0 {
		t.Fatal("operator could not remove the network")
	}
}
