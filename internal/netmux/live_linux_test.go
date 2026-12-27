//go:build linux && !android

package netmux

import (
	"bufio"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestPrivateFusionAdapters runs actual TUN devices, routes and TCP/UDP traffic only in a fresh namespace.
// Set ET_TEST_PRIVATE_NETNS=1 on Linux with unshare, iproute2 and /dev/net/tun.
func TestPrivateFusionAdapters(t *testing.T) {
	const env = "ET_TEST_PRIVATE_NETNS"
	if os.Getenv(env) != "fusion-child" {
		if os.Getenv(env) != "1" {
			t.Skip("requires a private network namespace")
		}
		cmd := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--net", os.Args[0], "-test.run=^TestPrivateFusionAdapters$", "-test.v", "-test.timeout=40s")
		cmd.Env = append(os.Environ(), env+"=fusion-child")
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
	if err := ipCmd("link", "set", "lo", "up"); err != nil {
		t.Fatal(err)
	}
	for _, stack := range append([]string{"native"}, SingStacks()...) {
		t.Run(stack, func(t *testing.T) {
			backend, protocol := "sing-tun", stack
			if stack == "native" {
				backend, protocol = "native", "gvisor"
			}
			a, err := SelectAddresses(Addresses{}, "172.27.249.1", "fd42:1234::1", protocol != "gvisor", nil)
			if err != nil {
				t.Fatal(err)
			}
			m := New(Options{})
			m.SetAddresses(a)
			peer := netip.MustParseAddr("10.47.8.9")
			peer6 := netip.MustParseAddr("fd42:abba::23")
			m.UpsertBackend(BackendSpec{ID: "test", Peers: []netip.Addr{peer, peer6}, UDPAssoc: true, SOCKS5: startFakeBackendSOCKS5(t, "ok")})
			br, err := StartAdapter(m, backend, protocol, t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := br.Close(); err != nil {
					t.Error(err)
				}
				if _, err := net.InterfaceByName(br.Name()); err == nil {
					t.Error("adapter still exists")
				}
			})
			if err = br.SyncRoutes(m.Config().Routes); err != nil {
				t.Fatal(err)
			}
			for _, network := range []string{"tcp4", "udp4", "tcp6", "udp6"} {
				dst := peer
				if strings.HasSuffix(network, "6") {
					dst = peer6
				}
				conn, err := net.DialTimeout(network, netip.AddrPortFrom(dst, 7777).String(), 3*time.Second)
				if err != nil {
					t.Error(err)
					continue
				}
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				if strings.HasPrefix(network, "tcp") {
					line, err := bufio.NewReader(conn).ReadString('\n')
					if err != nil || !strings.HasPrefix(line, "ok:"+dst.String()+":") {
						t.Errorf("%s: %q %v", network, line, err)
					}
				} else {
					_, err = conn.Write([]byte("hello"))
					if err != nil {
						t.Error(err)
					}
					buf := make([]byte, 128)
					n, err := conn.Read(buf)
					if err != nil || string(buf[:n]) != "ok:hello" {
						t.Errorf("%s: %q %v", network, buf[:n], err)
					}
				}
				_ = conn.Close()
			}
		})
	}
}
