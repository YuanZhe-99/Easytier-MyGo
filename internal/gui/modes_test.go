package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestWindowsArg guards the helper install on Windows: the bundle path
// contains "EasyTier MyGo", and an unquoted space split it in two.
func TestWindowsArg(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`install`, `install`},
		{`S-1-5-21-1-2-3-1001`, `S-1-5-21-1-2-3-1001`},
		{`C:\Users\a\AppData\Local\Programs\EasyTier MyGo\bin`, `"C:\Users\a\AppData\Local\Programs\EasyTier MyGo\bin"`},
		{`C:\dir with space\`, `"C:\dir with space\\"`},
		{`say "hi"`, `"say \"hi\""`},
		{`a\"b`, `"a\\\"b"`},
		{``, `""`},
	} {
		if got := windowsArg(tc.in); got != tc.want {
			t.Errorf("windowsArg(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

type shutdownHandler struct {
	shutdowns atomic.Int32
}

func (h *shutdownHandler) Handle(_ context.Context, req localapi.Request, _ localapi.Access) localapi.Response {
	switch req.Type {
	case localapi.RequestInfo:
		return localapi.Response{OK: true, Info: &localapi.Info{Version: "test", Host: localapi.HostUser}}
	case localapi.RequestShutdown:
		h.shutdowns.Add(1)
		return localapi.Response{OK: true}
	default:
		return localapi.Fail("", "unexpected %q", req.Type)
	}
}

func (h *shutdownHandler) Stream(context.Context, localapi.Request, localapi.Access, func(localapi.Response) error) {
}

func testAuthorizer() localapi.Authorizer {
	return localapi.Authorizer{OwnerUID: uint32(os.Getuid()), Private: true, OwnerSID: localapi.CurrentSID()}
}

// testUserSocket keeps the private runtime directory short enough for the
// 103-byte macOS socket limit even when the test has a long name.
func testUserSocket(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return filepath.Join(t.TempDir(), "run", "ctl.sock")
	}
	dir, err := os.MkdirTemp("/tmp", "etm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return filepath.Join(dir, "run", "ctl.sock")
}

// TestUserDaemonStopSendsShutdown guards stopping the user daemon on
// Windows: the Windows child watches the parent PID instead of a lifeline
// pipe, so userDaemon.stop must send RequestShutdown over the socket.
func TestUserDaemonStopSendsShutdown(t *testing.T) {
	sock := testUserSocket(t)
	ln, err := localapi.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &shutdownHandler{}
	done := make(chan error, 1)
	go func() { done <- localapi.ServeWith(ctx, ln, h, testAuthorizer()) }()

	u := &userDaemon{socket: sock}
	u.stop()
	cancel()
	<-done

	if got := h.shutdowns.Load(); got != 1 {
		t.Fatalf("RequestShutdown count = %d, want 1", got)
	}
}

// TestWaitReady guards waiting for a helper service whose socket appears
// shortly after start, and aborting promptly when ctx is cancelled.
func TestWaitReady(t *testing.T) {
	t.Run("becomes ready", func(t *testing.T) {
		sock := testUserSocket(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h := &shutdownHandler{}
		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			time.Sleep(150 * time.Millisecond)
			ln, err := localapi.Listen(sock)
			if err != nil {
				t.Errorf("start test daemon: %v", err)
				cancel()
				return
			}
			_ = localapi.ServeWith(ctx, ln, h, testAuthorizer())
		}()
		if err := waitReady(ctx, sock, 5*time.Second); err != nil {
			t.Fatalf("waitReady = %v, want nil", err)
		}
		cancel()
		<-serveDone
	})

	t.Run("honors cancellation", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "missing.sock")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := waitReady(ctx, sock, 5*time.Second); err != context.Canceled {
			t.Fatalf("waitReady(canceled) = %v, want context.Canceled", err)
		}
	})
}

// TestRunModeErrorShownInSheet guards displaying mode-switch failures
// inline on Settings › Run mode so they are not hidden behind the sheet
// scrim (regression: toasts render inside the pane underneath Settings).
func TestRunModeErrorShownInSheet(t *testing.T) {
	if runtime.GOOS == "" {
		t.Skip()
	}
	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setRunMode
	a.modeErr = "Authorization was cancelled."
	ts := ui.NewTester(a.View, 1100, 720)
	ts.Frame()
	if !ts.HasText("Authorization was cancelled.") {
		t.Fatal("Settings › Run mode did not render modeErr inline")
	}
}

// fakeDaemon holds networks in memory for run-mode moves.
type fakeDaemon struct {
	mu   sync.Mutex
	nets []localapi.NetworkStatus
	docs map[string]string
	ids  map[string][]byte // Tailscale identities
}

func (f *fakeDaemon) Handle(_ context.Context, req localapi.Request, _ localapi.Access) localapi.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.Type {
	case localapi.RequestNetworks:
		return localapi.Response{OK: true, Networks: slices.Clone(f.nets)}
	case localapi.RequestConfigGet:
		return localapi.Response{OK: true, Config: &localapi.ConfigDoc{Text: f.docs[req.Network]}}
	case localapi.RequestDisconnect:
		for i := range f.nets {
			if f.nets[i].ID == req.Network {
				f.nets[i].Run = false
			}
		}
		return localapi.Response{OK: true}
	case localapi.RequestIdentity:
		return localapi.Response{OK: true, Identity: f.ids[req.Network]}
	case localapi.RequestNetworkCreate:
		id := fmt.Sprintf("new%d", len(f.nets))
		f.nets = append(f.nets, localapi.NetworkStatus{ID: id, Name: req.Name, Engine: req.Engine})
		f.docs[id] = req.Text
		if req.Identity != nil {
			f.ids[id] = req.Identity
		}
		return localapi.Response{OK: true, Networks: slices.Clone(f.nets)}
	case localapi.RequestNetworkDelete:
		f.nets = slices.DeleteFunc(f.nets, func(n localapi.NetworkStatus) bool { return n.ID == req.Network })
		delete(f.ids, req.Network)
		return localapi.Response{OK: true}
	}
	return localapi.Fail("", "unexpected %q", req.Type)
}

func (f *fakeDaemon) Stream(context.Context, localapi.Request, localapi.Access, func(localapi.Response) error) {
}

func serveFake(t *testing.T, f *fakeDaemon) string {
	t.Helper()
	sock := testUserSocket(t)
	ln, err := localapi.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go localapi.ServeWith(ctx, ln, f, testAuthorizer())
	return sock
}

// A run-mode change back to No privileges moves a Tailscale network with
// its identity even when the user daemon still has the EasyTier networks a
// move to the helper left behind (regression: it was left in the helper,
// where removing the helper with --purge deleted the device).
func TestMoveTailscaleNets(t *testing.T) {
	helperD := &fakeDaemon{
		nets: []localapi.NetworkStatus{
			{ID: "h1", Name: "Home", Engine: "easytier", Run: true},
			{ID: "h2", Name: "Work tailnet", Engine: "tailscale", Run: true},
		},
		docs: map[string]string{"h1": "et", "h2": "ts"},
		ids:  map[string][]byte{"h2": []byte(`{"_machinekey":"YQ=="}`)},
	}
	userD := &fakeDaemon{
		nets: []localapi.NetworkStatus{{ID: "u1", Name: "Home", Engine: "easytier"}},
		docs: map[string]string{"u1": "et"},
		ids:  map[string][]byte{},
	}
	ids, err := copyNetworks(context.Background(), serveFake(t, helperD), serveFake(t, userD))
	if err != nil {
		t.Fatal(err)
	}
	if len(userD.nets) != 2 || userD.nets[1].Engine != "tailscale" || string(userD.ids[userD.nets[1].ID]) != `{"_machinekey":"YQ=="}` {
		t.Fatalf("user daemon after the move: %+v %q", userD.nets, userD.ids)
	}
	if len(helperD.nets) != 1 || len(helperD.ids) != 0 {
		t.Fatalf("helper kept the Tailscale network: %+v", helperD.nets)
	}
	if !slices.Equal(ids, []string{"u1", userD.nets[1].ID}) {
		t.Fatalf("connect %v", ids)
	}
}
