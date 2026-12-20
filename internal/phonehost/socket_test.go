//go:build !windows

package phonehost

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestPrivateControlSocket reproduces a permissive files directory inside a private app sandbox.
func TestPrivateControlSocket(t *testing.T) {
	sandbox, err := os.MkdirTemp("", "vpn-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sandbox)
	home := filepath.Join(sandbox, "files")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0777); err != nil {
		t.Fatal(err)
	}
	socket := controlSocket(home)
	ln, err := localapi.Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for p, want := range map[string]os.FileMode{home: 0777, filepath.Dir(socket): 0700, socket: 0600} {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %o want %o", p, fi.Mode().Perm(), want)
		}
	}
}
