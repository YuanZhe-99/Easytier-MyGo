//go:build android && cgo

package etffi

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestNativeSnapshot checks the library's result capacity and ownership of borrowed packet sockets.
// Inputs: MYGO_TEST_ETFFI points to the app's native library in an isolated Android test process.
func TestNativeSnapshot(t *testing.T) {
	path := os.Getenv("MYGO_TEST_ETFFI")
	if path == "" {
		t.Skip("set MYGO_TEST_ETFFI to the packaged library")
	}
	lib, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const count = 17
	defer lib.Retain()
	for i := 1; i <= count; i++ {
		doc := fmt.Sprintf(`instance_name = "snapshot-%d"
ipv4 = "10.175.%d.1/24"
dhcp = false
listeners = []
stun_servers = []
stun_servers_v6 = []
[network_identity]
network_name = "snapshot-%d"
[flags]
disable_p2p = true
disable_upnp = true
`, i, i, i)
		if err := lib.Run(doc); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	infos, err := lib.Collect()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); len(infos) < count && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		infos, err = lib.Collect()
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(infos) != count {
		t.Errorf("received %d of %d instances", len(infos), count)
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pair[0])
	defer syscall.Close(pair[1])
	var before, after syscall.Stat_t
	if err := syscall.Fstat(pair[1], &before); err != nil {
		t.Fatal(err)
	}
	if err := lib.SetTunFD("snapshot-1", pair[1]); err != nil {
		t.Fatal(err)
	}
	if err := lib.Retain(); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Fstat(pair[1], &after); err != nil || before.Ino != after.Ino {
		t.Fatalf("library lost caller's descriptor: %v", err)
	}
}
