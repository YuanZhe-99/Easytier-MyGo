package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// SvcEnv overrides where the daemon binary is (development).
const SvcEnv = "EASYTIER_MYGO_SVC"

// svcBinary finds easytier-mygo-svc: $EASYTIER_MYGO_SVC, the app bundle's
// resources, the GUI's own directory, then PATH.
func svcBinary() (string, error) {
	name := "easytier-mygo-svc"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if p := os.Getenv(SvcEnv); p != "" {
		return p, nil
	}
	var dirs []string
	if res, err := mygo.App.Path(mygo.PathResources); err == nil && res != "" {
		dirs = append(dirs, filepath.Join(res, "bin"), res)
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe), filepath.Join(filepath.Dir(exe), "bin"))
	}
	for _, d := range dirs {
		if p := filepath.Join(d, name); fileExists(p) {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New("easytier-mygo-svc not found")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// userDaemon runs the no-privileges daemon as a child tied to this process
// by a lifeline pipe (Unix) or parent-PID watch (Windows): when the GUI
// exits, even by a crash, the daemon stops its networks and exits.
type userDaemon struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	done     chan struct{}
	socket   string
	lifeline *os.File // write end, held for the GUI's lifetime (Unix)
	starts   []time.Time
}

// ensure starts the daemon unless one already answers on the socket, and
// waits until it answers or ctx ends.
func (u *userDaemon) ensure(ctx context.Context, socket string) error {
	if _, err := localapi.NewClient(socket).Do(ctx, localapi.Request{Type: localapi.RequestInfo}); err == nil {
		u.mu.Lock()
		u.socket = socket
		u.mu.Unlock()
		return nil
	}
	u.mu.Lock()
	alreadyStarting := u.cmd != nil && u.done != nil
	if alreadyStarting {
		u.socket = socket
		u.mu.Unlock()
		return waitReady(ctx, socket, 5*time.Second)
	}
	now := time.Now()
	recent := u.starts[:0]
	for _, t := range u.starts {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	u.starts = recent
	if len(u.starts) >= 3 {
		u.mu.Unlock()
		return errors.New("the background process keeps stopping")
	}
	bin, err := svcBinary()
	if err != nil {
		u.mu.Unlock()
		return err
	}
	var cmd *exec.Cmd
	var r, w *os.File
	if runtime.GOOS == "windows" {
		// Windows cannot hand a pipe to a child: watch our process instead.
		cmd = exec.Command(bin, "run", "--host", "user", "--socket", socket, "--parent-pid", strconv.Itoa(os.Getpid()))
		hideWindow(cmd)
	} else {
		r, w, err = os.Pipe()
		if err != nil {
			u.mu.Unlock()
			return err
		}
		cmd = exec.Command(bin, "run", "--host", "user", "--socket", socket, "--lifeline-fd", "3")
		cmd.ExtraFiles = []*os.File{r}
	}
	var logFile *os.File
	if f, err := openDaemonLog(); err == nil {
		logFile = f
		cmd.Stdout, cmd.Stderr = f, f
	}
	if err := cmd.Start(); err != nil {
		if r != nil {
			r.Close()
		}
		if w != nil {
			w.Close()
		}
		if logFile != nil {
			logFile.Close()
		}
		u.mu.Unlock()
		return fmt.Errorf("start background process: %w", err)
	}
	if r != nil {
		r.Close()
	}
	if logFile != nil {
		logFile.Close()
	}
	if u.lifeline != nil {
		u.lifeline.Close()
	}
	done := make(chan struct{})
	u.cmd, u.done, u.socket, u.lifeline = cmd, done, socket, w
	u.starts = append(u.starts, now)
	u.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		u.mu.Lock()
		if u.cmd == cmd {
			u.cmd, u.done = nil, nil
		}
		u.mu.Unlock()
		close(done)
	}()
	// Wait until it answers.
	if err := waitReady(ctx, socket, 5*time.Second); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("the background process did not start")
	}
	return nil
}

// stop asks the user daemon to stop and exit: closes the lifeline pipe on
// Unix and sends RequestShutdown over the socket (required on Windows,
// where the daemon watches our PID instead of a lifeline pipe), falling
// back to killing the child if it does not exit promptly.
func (u *userDaemon) stop() {
	u.mu.Lock()
	lifeline := u.lifeline
	u.lifeline = nil
	sock := u.socket
	cmd := u.cmd
	done := u.done
	u.mu.Unlock()

	if lifeline != nil {
		lifeline.Close()
	}
	if sock != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c := localapi.NewClient(sock)
		c.LongTimeout = 5 * time.Second
		_, _ = c.Do(ctx, localapi.Request{Type: localapi.RequestShutdown})
		cancel()
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// openDaemonLog appends the child's output to the user state directory.
func openDaemonLog() (*os.File, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	dir = filepath.Join(dir, "easytier-mygo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}
