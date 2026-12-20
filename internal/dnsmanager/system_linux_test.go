//go:build linux

package dnsmanager

import (
	"context"
	"net"
	"os"
	"os/exec"
	"testing"
)

// TestLinuxDNSOwnership checks real dummy interfaces in a private namespace with no system DNS service.
func TestLinuxDNSOwnership(t *testing.T) {
	const env = "ET_TEST_PRIVATE_NETNS"
	if os.Getenv(env) != "dns-child" {
		if os.Getenv(env) != "1" {
			t.Skip("opt in to a private Linux network namespace")
		}
		cmd := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--net", os.Args[0], "-test.run=^TestLinuxDNSOwnership$", "-test.v")
		cmd.Env = append(os.Environ(), env+"=dns-child")
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("isolated DNS: %v\n%s", e, out)
		} else {
			t.Log(string(out))
		}
		return
	}
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Name != "lo" {
		t.Fatal("expected a fresh network namespace")
	}
	ip := func(args ...string) {
		t.Helper()
		if out, e := exec.CommandContext(t.Context(), "ip", args...).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	r := &resolved{run: func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "resolvectl" {
			return "", nil
		}
		return execRun(ctx, name, args...)
	}}
	ip("link", "add", linuxLink, "type", "dummy")
	if _, err := r.Prepare(); err == nil {
		t.Error("adopted unrelated interface")
	}
	if e := r.Clear(); e != nil {
		t.Error(e)
	}
	if _, e := net.InterfaceByName(linuxLink); e != nil {
		t.Fatal("removed unrelated interface", e)
	}
	ip("addr", "add", linuxAddr+"/32", "dev", linuxLink)
	if e := r.Clear(); e != nil {
		t.Fatal(e)
	}
	if _, e := net.InterfaceByName(linuxLink); e == nil {
		t.Fatal("legacy dummy not cleared")
	}
	for range 2 {
		if _, e := r.Prepare(); e != nil {
			t.Fatal("current dummy", e)
		}
	}
	ip("addr", "flush", "dev", linuxLink)
	if e := r.Clear(); e != nil {
		t.Fatal(e)
	}
	if _, e := net.InterfaceByName(linuxLink); e == nil {
		t.Fatal("lost track after address removal")
	}
}

// TestLinuxResolvedRejectsInvalidZones verifies Route refuses malformed zone
// names before passing them to resolvectl.
func TestLinuxResolvedRejectsInvalidZones(t *testing.T) {
	called := false
	r := &resolved{
		run: func(_ context.Context, _ string, _ ...string) (string, error) {
			called = true
			return "", nil
		},
	}
	for _, bad := range []string{"--evil", "../etc", "a/b", "bad space"} {
		if err := r.Route("169.254.53.53:53", []string{bad}, false); err == nil {
			t.Errorf("Route accepted invalid zone %q", bad)
		}
	}
	if called {
		t.Fatal("resolvectl was invoked for invalid zone names")
	}
}
