//go:build linux

package localapi

import (
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestConnectTimeGroups uses kernel-captured groups without consulting a reusable PID.
func TestConnectTimeGroups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctl")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	p, err := localipc.PeerCredentials(accepted, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.PID != uint32(os.Getpid()) || p.UID != uint32(os.Geteuid()) || p.GID != uint32(os.Getegid()) {
		t.Fatal("wrong peer")
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, gid := range p.Groups {
		if gid != p.GID && !slices.Contains(groups, int(gid)) {
			t.Fatal("unverified supplementary group")
		}
	}
}
