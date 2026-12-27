//go:build linux && !android

package daemon

import (
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// TestPrivateFusionReaddress drives actual route notifications and replacement in a disposable namespace.
func TestPrivateFusionReaddress(t *testing.T) {
	const env = "ET_TEST_PRIVATE_NETNS"
	if os.Getenv(env) != "readdress-child" {
		if os.Getenv(env) != "1" {
			t.Skip("requires a private network namespace")
		}
		cmd := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--net", os.Args[0], "-test.run=^TestPrivateFusionReaddress$", "-test.v", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), env+"=readdress-child")
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	ifs, err := net.Interfaces()
	if err != nil || len(ifs) != 1 || ifs[0].Name != "lo" || ifs[0].Flags&net.FlagUp != 0 {
		t.Fatal("expected an isolated namespace")
	}
	ip := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "ip", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	ip("link", "set", "lo", "up")
	ip("link", "add", "lan0", "type", "dummy")
	ip("link", "set", "lan0", "up")
	d := storeDaemon(t)
	d.opts.Privileged = true
	d.opts.Host = localapi.HostHelper
	d.ctx = t.Context()
	d.exitBackend = exitroute.DefaultBackend()
	d.settings.NetworkMode = localapi.ModeFusion
	d.changed = make(chan struct{}, 1)
	d.initFusion()
	defer func() { d.lifecycle.Lock(); defer d.lifecycle.Unlock(); d.stopFusion() }()
	before := d.fusionStatus()
	if before.IPv4 != netmux.DefaultAddresses().IPv4.String() {
		t.Fatalf("start: %+v", before)
	}
	ip("addr", "add", "100.100.100.14/24", "dev", "lan0")
	select {
	case <-d.changed:
	case <-time.After(7 * time.Second):
		t.Fatal("no address update")
	}
	after := d.fusionStatus()
	if after.IPv4 == before.IPv4 || after.IPv6 != before.IPv6 || after.Error != "" || after.Warning != "" {
		t.Fatalf("address conflict: %+v", after)
	}
	ip("addr", "del", "100.100.100.14/24", "dev", "lan0")
	d.lifecycle.Lock()
	err = d.replaceAdapter(localapi.FusionAdapter{Backend: "sing-tun", Stack: "system"})
	d.lifecycle.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	st := d.fusionStatus()
	if st.Stack != "system" || netip.MustParsePrefix(st.IPv4).Addr() != netip.MustParsePrefix(after.IPv4).Addr() {
		t.Fatalf("unstable lease: %+v", st)
	}
	// Allow the monitor to process the adapter's own route additions. None should trigger a new installation.
	for len(d.changed) > 0 {
		<-d.changed
	}
	select {
	case <-d.changed:
		t.Fatalf("unnecessary reconnect: %+v", d.fusionStatus())
	case <-time.After(1500 * time.Millisecond):
	}
}
