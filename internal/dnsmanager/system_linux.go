package dnsmanager

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Linux routes zones through systemd-resolved: a dummy interface (etmdns)
// carries the resolver's address, and per-link DNS settings on it send the
// zones there. Deleting the interface removes every setting, so Clear is
// complete even after a crash.
const (
	linuxLink = "etmdns"
	linuxAddr = "169.254.53.53"
)

type resolved struct {
	run  runner
	root string // filesystem root (tests)
}

// DefaultSystem is the platform's adapter (systemd-resolved on Linux).
func DefaultSystem() System { return &resolved{run: execRun} }

// DefaultUpstreams reads this computer's DNS servers without requiring
// administrator rights (systemd-resolved's upstream resolv.conf, falling back
// to /etc/resolv.conf).
func DefaultUpstreams() []netip.AddrPort {
	r := &resolved{run: execRun}
	if list := r.Upstreams(); len(list) > 0 {
		return list
	}
	return withoutSelf(resolvConfServers("/etc/resolv.conf"), linuxAddr+":53")
}

func (r *resolved) Name() string { return "systemd-resolved" }

func (r *resolved) path(p string) string { return r.root + p }

// Supported: /etc/resolv.conf points at resolved's stub (or nsswitch asks
// resolve first), resolved runs, and resolvectl and ip exist in trusted OS dirs.
func (r *resolved) Supported() error {
	for _, tool := range []string{"resolvectl", "ip"} {
		if r.root == "" {
			if _, err := fsutil.SystemBin(tool); err != nil {
				return unsupported{tool + " is not installed (systemd-resolved is needed)"}
			}
		}
	}
	servers := resolvConfServers(r.path("/etc/resolv.conf"))
	stub := len(servers) > 0
	for _, s := range servers {
		if a := s.Addr().String(); a != "127.0.0.53" && a != "127.0.0.54" {
			stub = false
		}
	}
	if !stub && !nssResolveFirst(r.path("/etc/nsswitch.conf")) {
		return unsupported{"/etc/resolv.conf does not use systemd-resolved"}
	}
	if _, err := r.run(context.Background(), "resolvectl", "status", "--no-pager"); err != nil {
		return unsupported{"systemd-resolved is not running"}
	}
	return nil
}

// nssResolveFirst reports whether the hosts line lists resolve before dns.
func nssResolveFirst(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "hosts:" {
			continue
		}
		for _, w := range f[1:] {
			switch w {
			case "resolve":
				return true
			case "dns":
				return false
			}
		}
	}
	return false
}

// Prepare creates the dummy interface with the resolver's address.
func (r *resolved) Prepare() (string, error) {
	ctx := context.Background()
	if _, err := r.run(ctx, "ip", "link", "show", "dev", linuxLink); err != nil {
		if _, err := r.run(ctx, "ip", "link", "add", linuxLink, "type", "dummy"); err != nil {
			return "", err
		}
	}
	if _, err := r.run(ctx, "ip", "addr", "replace", linuxAddr+"/32", "dev", linuxLink, "scope", "global"); err != nil {
		return "", err
	}
	if _, err := r.run(ctx, "ip", "link", "set", "dev", linuxLink, "up"); err != nil {
		return "", err
	}
	return linuxAddr + ":53", nil
}

// Route sets the link's DNS server and routing domains.
func (r *resolved) Route(addr string, zones []string, all bool) error {
	ctx := context.Background()
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return err
	}
	server := ap.Addr().String()
	if ap.Port() != 53 {
		server = ap.String()
	}
	domains := []string{"domain", linuxLink}
	for _, z := range zones {
		if !ValidZone(z) {
			return fmt.Errorf("invalid DNS zone %q", z)
		}
		domains = append(domains, "~"+Canonical(z))
	}
	if all {
		domains = append(domains, "~.")
	}
	defaultRoute := "false"
	if all {
		defaultRoute = "true"
	}
	steps := [][]string{
		{"dns", linuxLink, server},
		domains,
		{"default-route", linuxLink, defaultRoute},
		{"llmnr", linuxLink, "no"},
		{"mdns", linuxLink, "no"},
		{"dnssec", linuxLink, "no"},
		{"dnsovertls", linuxLink, "no"},
		{"flush-caches"},
	}
	for _, s := range steps {
		if _, err := r.run(ctx, "resolvectl", s...); err != nil {
			return err
		}
	}
	return nil
}

// Clear deletes the interface, which drops its resolved settings.
func (r *resolved) Clear() error {
	ctx := context.Background()
	if _, err := r.run(ctx, "ip", "link", "show", "dev", linuxLink); err != nil {
		return nil // not there
	}
	if _, err := r.run(ctx, "ip", "link", "del", "dev", linuxLink); err != nil {
		return err
	}
	_, _ = r.run(ctx, "resolvectl", "flush-caches")
	return nil
}

// Upstreams are resolved's own upstream servers.
func (r *resolved) Upstreams() []netip.AddrPort {
	list := resolvConfServers(r.path("/run/systemd/resolve/resolv.conf"))
	return withoutSelf(list, linuxAddr+":53")
}
