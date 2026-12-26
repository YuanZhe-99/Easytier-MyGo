//go:build linux

package dnsmanager

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestLinuxNetworkChange simulates resolved losing settings on an unchanged link.
func TestLinuxNetworkChange(t *testing.T) {
	state := map[string]string{}
	writes := 0
	linkWrites := 0
	missing := false
	owner := linuxOwner
	r := &resolved{run: func(_ context.Context, name string, args ...string) (string, error) {
		if name == "ip" {
			if args[0] != "-j" {
				if !missing {
					t.Fatal("unexpected link mutation")
				}
				linkWrites++
				if args[len(args)-1] == "up" {
					missing = false
				}
				return "", nil
			}
			if missing {
				return "[]", nil
			}
			return fmt.Sprintf(`[{"ifindex":7,"ifname":%q,"ifalias":%q,"linkinfo":{"info_kind":"dummy"},"flags":["UP"],"addr_info":[{"local":%q,"prefixlen":32}]}]`, linuxLink, owner, linuxAddr), nil
		}
		if name != "resolvectl" || len(args) < 2 || args[1] != linuxLink {
			t.Fatal("unexpected resolver operation")
		}
		key := args[0]
		if len(args) == 2 {
			return fmt.Sprintf("Link 7 (%s): %s\n", linuxLink, state[key]), nil
		}
		writes++
		state[key] = strings.Join(args[2:], " ")
		if key == "default-route" {
			state[key] = "no"
		}
		return "", nil
	}}
	m := New(Options{System: r})
	route := func() error { return m.route(linuxAddr+":53", []string{"zone.example"}, false) }
	if err := route(); err != nil {
		t.Fatal(err)
	}
	initial := writes
	m.NotifyNetworkChange()
	if err := route(); err != nil || writes != initial {
		t.Fatal("unchanged", err, writes)
	}
	delete(state, "domain")
	m.NotifyNetworkChange()
	if err := route(); err != nil || writes != initial+1 || state["domain"] == "" {
		t.Fatal("lost domain", err, writes)
	}
	missing = true
	clear(state)
	m.NotifyNetworkChange()
	if err := route(); err != nil || linkWrites != 4 || writes != 2*initial+1 {
		t.Fatal("missing link", err, linkWrites, writes)
	}
	m.NotifyNetworkChange()
	if err := route(); err != nil || linkWrites != 4 || writes != 2*initial+1 {
		t.Fatal("repeated link repair", err, linkWrites, writes)
	}
	owner = "foreign"
	m.NotifyNetworkChange()
	if err := route(); err == nil || writes != 2*initial+1 {
		t.Fatal("foreign link modified")
	}
}

// TestLinuxScopedUpdates ensures that changing one domain does not reset link settings or flush globally.
func TestLinuxScopedUpdates(t *testing.T) {
	var calls []string
	index := 1
	r := &resolved{run: func(_ context.Context, name string, args ...string) (string, error) {
		if name == "ip" {
			if args[0] == "link" {
				return "", nil
			}
			return fmt.Sprintf(`[{"ifindex":%d,"ifname":%q,"ifalias":%q,"linkinfo":{"info_kind":"dummy"}}]`, index, linuxLink, linuxOwner), nil
		}
		if len(args) < 2 || args[1] != linuxLink {
			t.Fatal(args)
		}
		calls = append(calls, args[0])
		return "", nil
	}}
	for i, z := range []string{"a.example", "a.example", "b.example", "b.example"} {
		calls = nil
		if i == 3 {
			index++
		}
		if err := r.Route(linuxAddr+":53", []string{z}, false); err != nil {
			t.Fatal(err)
		}
		if (i == 1 && len(calls) != 0) || (i == 2 && (len(calls) != 1 || calls[0] != "domain")) || (i == 3 && len(calls) < 2) {
			t.Fatal(i, calls)
		}
	}
	calls = nil
	if err := r.Clear(); err != nil || len(calls) != 0 {
		t.Fatal(err, calls)
	}
}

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
