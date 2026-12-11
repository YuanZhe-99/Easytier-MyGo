package dnsmanager

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// macOS routes zones through /etc/resolver files (one per zone, marked
// with our header) and, for every name, a supplemental DNS entry in the
// dynamic store under a service ID of our own (gone after a reboot).
// Clear removes only files carrying the header and that one entry.
const (
	resolverDir    = "/etc/resolver"
	resolverHeader = "# Added by EasyTier MyGo; removed when it stops.\n"
	macAddr        = "127.0.0.1"
	// macServiceKey holds the "every name" entry.
	macServiceKey = "State:/Network/Service/6D3C8E1A-5B7F-4E2A-9C1D-E7A5EA5E7DE5/DNS"
)

type stdinRunner func(ctx context.Context, stdin, name string, args ...string) (string, error)

type resolverFiles struct {
	run      runner
	runStdin stdinRunner
	dir      string
}

// DefaultSystem is the platform's adapter (resolver files on macOS).
func DefaultSystem() System {
	return &resolverFiles{run: execRun, runStdin: execRunWithStdin, dir: resolverDir}
}

// DefaultUpstreams reads this computer's DNS servers from /etc/resolv.conf
// without requiring administrator rights.
func DefaultUpstreams() []netip.AddrPort {
	return (&resolverFiles{run: execRun, runStdin: execRunWithStdin, dir: resolverDir}).Upstreams()
}

func (m *resolverFiles) Name() string { return "resolver files" }

func (m *resolverFiles) Supported() error { return nil }

func (m *resolverFiles) Prepare() (string, error) { return macAddr + ":53", nil }

// Route writes one resolver file per zone inside m.dir using os.OpenRoot so
// path traversal and symlinks can never escape /etc/resolver, and removes stale ones.
func (m *resolverFiles) Route(addr string, zones []string, all bool) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return err
	}
	if rp, err := fsutil.IsReparseOrSymlink(m.dir); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("resolver directory %s: %w", m.dir, fsutil.ErrSymlink)
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	want := map[string]bool{}
	for _, z := range zones {
		z = Canonical(z)
		if !ValidZone(z) || !fsutil.SafePathComponent(z) {
			return fmt.Errorf("invalid DNS zone %q", z)
		}
		want[z] = true
		body := fmt.Sprintf("%snameserver %s\nport %d\n", resolverHeader, ap.Addr(), ap.Port())
		if err := fsutil.WriteFileAtomicInRoot(root, z, []byte(body), 0o644); err != nil {
			return err
		}
	}
	if err := m.removeFiles(func(z string) bool { return !want[z] }); err != nil {
		return err
	}
	if all {
		script := fmt.Sprintf("d.init\nd.add SearchOrder # 100000\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * \"\"\nset %s\n", ap.Addr(), macServiceKey)
		return m.scutil(script)
	}
	return m.scutil("remove " + macServiceKey + "\n")
}

// scutil runs /usr/sbin/scutil directly with script piped on stdin (no shell,
// no temporary file in /tmp).
func (m *resolverFiles) scutil(script string) error {
	if m.runStdin != nil {
		_, err := m.runStdin(context.Background(), script, "/usr/sbin/scutil")
		return err
	}
	_, err := execRunWithStdin(context.Background(), script, "/usr/sbin/scutil")
	return err
}

// Clear removes our resolver files and the dynamic-store entry.
func (m *resolverFiles) Clear() error {
	if err := m.removeFiles(func(string) bool { return true }); err != nil {
		return err
	}
	return m.scutil("remove " + macServiceKey + "\n")
}

func (m *resolverFiles) removeFiles(match func(zone string) bool) error {
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		name := e.Name()
		if !fsutil.SafePathComponent(name) {
			continue
		}
		b, err := fsutil.ReadRegularFileInRoot(root, name, 64<<10)
		if err != nil || !strings.HasPrefix(string(b), resolverHeader) || !match(name) {
			continue
		}
		if err := root.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// Upstreams are the servers in /etc/resolv.conf, which macOS keeps as the
// primary resolvers.
func (m *resolverFiles) Upstreams() []netip.AddrPort {
	return withoutSelf(resolvConfServers("/etc/resolv.conf"), macAddr+":53")
}
