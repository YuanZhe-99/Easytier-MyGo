package gui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

// TestUserDaemonStopSendsShutdown guards stopping the user daemon on
// Windows: the Windows child watches the parent PID instead of a lifeline
// pipe, so userDaemon.stop must send RequestShutdown over the socket.
func TestUserDaemonStopSendsShutdown(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "ctl.sock")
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
		sock := filepath.Join(t.TempDir(), "ctl.sock")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h := &shutdownHandler{}
		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			time.Sleep(150 * time.Millisecond)
			ln, err := localapi.Listen(sock)
			if err != nil {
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
