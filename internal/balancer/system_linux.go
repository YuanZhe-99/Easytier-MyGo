package balancer

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

// adapterName is the balancer's adapter.
const adapterName = "mygobal0"

// The balancer's routes live in a table of their own, looked up before
// Tailscale's (5210–5270) and the main table, and only for new connections:
// a socket with no source address yet (its first lookup), or one whose
// source is the adapter's own address (later lookups of a balanced
// connection). Replies to connections that came in over a network carry
// that network's address and are routed as before; so are the daemon's own
// connections, which are bound to a network's address and interface.
const (
	ruleTable    = "5280"
	rulePriority = "5200"
)

type linuxSystem struct{}

func newSystem() system { return linuxSystem{} }

func ip(args ...string) error {
	out, err := exec.Command("ip", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

// cleanup removes the rules and table an earlier run left behind.
func (linuxSystem) cleanup() {
	for range 8 {
		if ip("-4", "rule", "del", "priority", rulePriority, "lookup", ruleTable) != nil {
			break
		}
	}
	_ = ip("-4", "route", "flush", "table", ruleTable)
}

func (linuxSystem) up(name string) error {
	if err := ip("-4", "addr", "replace", adapterAddr+"/32", "dev", name); err != nil {
		return err
	}
	if err := ip("link", "set", "dev", name, "up"); err != nil {
		return err
	}
	for _, from := range []string{"0.0.0.0/32", adapterAddr + "/32"} {
		if err := ip("-4", "rule", "add", "priority", rulePriority, "from", from, "lookup", ruleTable); err != nil {
			return err
		}
	}
	return nil
}

func (linuxSystem) route(add bool, name string, dst netip.Addr) error {
	if add {
		return ip("-4", "route", "replace", dst.String()+"/32", "dev", name, "src", adapterAddr, "table", ruleTable)
	}
	err := ip("-4", "route", "del", dst.String()+"/32", "dev", name, "table", ruleTable)
	if err != nil && strings.Contains(err.Error(), "No such process") {
		return nil
	}
	return err
}

func (linuxSystem) scoped(bool, netip.Addr, string) error { return nil }

func bindInterface(fd uintptr, _ int, ifName string) error {
	if ifName == "" {
		return nil
	}
	return unix.BindToDevice(int(fd), ifName)
}
