package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"net"
)

func shortDaemonDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "etd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestDaemonAppBridgeIntegration verifies end-to-end daemon integration of the
// unified NodeID, App Network Assistant (bridge.sock), RequestAppAssistant,
// Info.NodeID / Info.AppAssistant, live Settings.AppBridge toggle, and
// automatic cleanup on sibling app disconnect.
func TestDaemonAppBridgeIntegration(t *testing.T) {
	dir := shortDaemonDir(t)
	stateDir := filepath.Join(dir, "state")
	ctlSock := filepath.Join(dir, "ctl.sock")
	bridgeSock := filepath.Join(dir, "bridge.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Host:             localapi.HostUser,
			Version:          "0.7.3-test",
			StateDir:         stateDir,
			SocketPath:       ctlSock,
			BridgeSocketPath: bridgeSock,
			Authorizer:       localapi.Authorizer{OwnerUID: uint32(os.Getuid()), OwnerSID: localapi.CurrentSID(), Private: true},
			Logf:             t.Logf,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	ctl := localapi.NewClient(ctlSock)
	var info *localapi.Info
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err == nil && r.Info != nil {
			info = r.Info
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if info == nil {
		t.Fatal("daemon did not become ready in time")
	}
	if localapi.NormalizeNodeID(info.NodeID) == "" {
		t.Fatalf("Info.NodeID is not a valid 16-hex NodeID: %q", info.NodeID)
	}
	if info.AppAssistant == nil || !info.AppAssistant.Enabled || !info.AppAssistant.Ready {
		t.Fatalf("unexpected Info.AppAssistant: %+v", info.AppAssistant)
	}

	// Computers.Self must align 1:1 with Info.NodeID.
	compResp, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestComputers})
	if err != nil {
		t.Fatalf("RequestComputers: %v", err)
	}
	if compResp.Computers.Self != info.NodeID {
		t.Fatalf("Computers.Self = %q, want Info.NodeID = %q", compResp.Computers.Self, info.NodeID)
	}

	// Sibling app connects over bridge.sock, registers a service and acquires a lease.
	bcli := bridge.NewSocketClient(bridgeSock)
	bst, err := bcli.Status(ctx)
	if err != nil {
		t.Fatalf("bridge.Status: %v", err)
	}
	if bst.NodeID.Hex() != info.NodeID {
		t.Fatalf("bridge NodeID = %q, want %q", bst.NodeID.Hex(), info.NodeID)
	}

	svcSess, err := bcli.RegisterServiceSession(ctx, bridge.ServiceRegistration{
		AppID:   "com.yuanzhe.kyokai",
		AppName: "Kyokai",
		Service: "kyokai",
		Port:    47310,
		Protos:  []string{"tcp", "udp"},
	})
	if err != nil {
		t.Fatalf("RegisterServiceSession: %v", err)
	}
	leaseSess, err := bcli.AcquireLease(ctx, bridge.LeaseRequest{
		AppID:   "com.yuanzhe.kyokai",
		AppName: "Kyokai",
		Reason:  "remote-session",
	})
	if err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	ar, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
	if err != nil {
		t.Fatalf("RequestAppAssistant: %v", err)
	}
	if ar.AppAssistant.ConnectedCount != 1 || ar.AppAssistant.ActiveLeases != 1 || len(ar.AppAssistant.Apps) != 1 {
		t.Fatalf("unexpected RequestAppAssistant: %+v", ar.AppAssistant)
	}
	if ar.AppAssistant.Apps[0].AppID != "com.yuanzhe.kyokai" || len(ar.AppAssistant.Apps[0].Services) != 1 {
		t.Fatalf("unexpected connected app entry: %+v", ar.AppAssistant.Apps[0])
	}

	// Closing sibling app sessions clears ConnectedCount and ActiveLeases automatically.
	_ = svcSess.Close()
	_ = leaseSess.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ar, err = ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
		if err == nil && ar.AppAssistant.ConnectedCount == 0 && ar.AppAssistant.ActiveLeases == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ar.AppAssistant.ConnectedCount != 0 || ar.AppAssistant.ActiveLeases != 0 {
		t.Fatalf("expected cleanup on disconnect, got %+v", ar.AppAssistant)
	}

	// Toggling Settings.AppBridge off stops bridge.sock live and reports DataplaneOff.
	sr, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsGet})
	if err != nil {
		t.Fatalf("SettingsGet: %v", err)
	}
	if !sr.Settings.AppBridgeEnabled() {
		t.Fatal("expected AppBridgeEnabled() == true by default")
	}
	s := *sr.Settings
	s.SetAppBridge(false)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}); err != nil {
		t.Fatalf("SettingsSet AppBridge=false: %v", err)
	}
	ar, err = ctl.Do(ctx, localapi.Request{Type: localapi.RequestAppAssistant})
	if err != nil || ar.AppAssistant.Enabled || ar.AppAssistant.Dataplane != localapi.DataplaneOff {
		t.Fatalf("after disabling AppBridge: (%+v, %v)", ar.AppAssistant, err)
	}
	if _, err := bcli.Status(ctx); err == nil {
		t.Fatal("bridge.sock remained reachable after Settings.AppBridge=false")
	}

	// Re-enabling brings bridge.sock right back online.
	s.SetAppBridge(true)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s}); err != nil {
		t.Fatalf("SettingsSet AppBridge=true: %v", err)
	}
	if _, err := bcli.Status(ctx); err != nil {
		t.Fatalf("bridge.sock did not recover after re-enabling: %v", err)
	}

	// Non-Android hosts must reject RequestNodeIDChanged.
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestNodeIDChanged, Text: "0011223344556677"}); localapi.CodeOf(err) != localapi.CodeForbidden {
		t.Fatalf("HostUser RequestNodeIDChanged err = %v, want CodeForbidden", err)
	}
}

// TestDaemonLiveNodeIDHotUpdate verifies that when Android NodeID consensus
// converges to an earlier NodeID without restarting the daemon, Info.NodeID,
// Computers.Self, active GUI Push streams, and BridgeService Status/Watch all
// reflect the converged 4x4 NodeID immediately.
func TestDaemonLiveNodeIDHotUpdate(t *testing.T) {
	dir := shortDaemonDir(t)
	stateDir := filepath.Join(dir, "state")
	ctlSock := filepath.Join(dir, "ctl.sock")

	var liveID atomic.Value
	liveID.Store("1111222233334444")

	hubCh := make(chan *appbridge.Hub, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Host:          localapi.HostAndroid,
			Version:       "0.8.1-test",
			StateDir:      stateDir,
			SocketPath:    ctlSock,
			Authorizer:    localapi.Authorizer{OwnerUID: uint32(os.Getuid()), OwnerSID: localapi.CurrentSID(), Private: true},
			AndroidReady:  func() bool { return false },
			AndroidNodeID: func() string { s, _ := liveID.Load().(string); return s },
			OnBridgeReady: func(h *appbridge.Hub) { hubCh <- h },
			Logf:          t.Logf,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	var hub *appbridge.Hub
	select {
	case hub = <-hubCh:
	case <-time.After(5 * time.Second):
		t.Fatal("appbridge hub not ready in time")
	}

	ctl := localapi.NewClient(ctlSock)
	var info *localapi.Info
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err == nil && r.Info != nil {
			info = r.Info
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if info == nil || info.NodeID != "1111222233334444" {
		t.Fatalf("initial Info.NodeID = %+v, want 1111222233334444", info)
	}

	// Start GUI session stream and BridgeService watch stream concurrently.
	pushCh := make(chan string, 16)
	go func() {
		_ = ctl.Attach(ctx, nil, func(p *localapi.Push) error {
			select {
			case pushCh <- p.NodeID:
			default:
			}
			return nil
		})
	}()

	bcli := bridge.NewClient(func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go hub.ServeConn(ctx, c2, bridge.Caller{UID: 10200, AppID: "com.yuanzhe.kyokai", TrustedAndroid: true})
		return c1, nil
	})
	watchCh := make(chan string, 16)
	go func() {
		_ = bcli.Watch(ctx, func(ev bridge.WatchEvent) {
			if ev.Status != nil {
				select {
				case watchCh <- ev.Status.NodeID.Hex():
				default:
				}
			}
		})
	}()

	waitFor := func(name string, ch <-chan string, want string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case got := <-ch:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for %s to deliver %s", name, want)
			}
		}
	}

	waitFor("initial GUI push", pushCh, "1111222233334444")
	waitFor("initial bridge watch", watchCh, "1111222233334444")

	// Simulate Android MyGoIdentityConsensus converging to an earlier NodeID.
	const converged = "0000111122223333"
	liveID.Store(converged)
	if _, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestNodeIDChanged, Text: converged}); err != nil {
		t.Fatalf("RequestNodeIDChanged: %v", err)
	}

	if r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestInfo}); err != nil || r.Info.NodeID != converged {
		t.Fatalf("updated Info.NodeID = (%+v, %v), want %s", r, err, converged)
	}
	if r, err := ctl.Do(ctx, localapi.Request{Type: localapi.RequestComputers}); err != nil || r.Computers.Self != converged {
		t.Fatalf("updated Computers.Self = (%+v, %v), want %s", r, err, converged)
	}
	if bst, err := bcli.Status(ctx); err != nil || bst.NodeID.Hex() != converged || bst.NodeIDFormatted != "0000 1111 2222 3333" {
		t.Fatalf("updated bridge.Status = (%+v, %v), want %s", bst, err, converged)
	}
	waitFor("converged GUI push", pushCh, converged)
	waitFor("converged bridge watch", watchCh, converged)
}
