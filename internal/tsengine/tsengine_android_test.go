//go:build android

package tsengine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"tailscale.com/tsnet"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// These tests run on a device or emulator: build them with
// `go test -c` for android/arm64 and run the binary there (see
// doc/en-us/android.md, "Build").

// TestStartFailureClosesOnce fails a node's start and checks that its
// packet socket is closed once: the device's file closed the number again
// later, by then another file's, and Android aborted the app for it.
func TestStartFailureClosesOnce(t *testing.T) {
	old := startServer
	startServer = func(*tsnet.Server) error { return errors.New("start fails") }
	t.Cleanup(func() { startServer = old })

	dir := t.TempDir()
	h := New(func() string { return "mygo-test" }, nil)
	if _, _, err := h.Start("n1", filepath.Join(dir, "state"), filepath.Join(dir, "data"), tsdoc.Settings{}); err == nil {
		t.Fatal("start succeeded")
	}
	// Files opened now take the numbers the socket had; a second close
	// of those numbers would close them.
	var files []*os.File
	for i := 0; i < 4; i++ {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		files = append(files, f)
	}
	for i := 0; i < 3; i++ {
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
	}
	for _, f := range files {
		var st syscall.Stat_t
		if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
			t.Errorf("file %d was closed by someone else: %v", f.Fd(), err)
		}
	}
}
