package dnsmanager

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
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
	verifyStore bool
	storeKnown  bool
	storeAddr   string
	run         runner
	runStdin    stdinRunner
	dir         string
}

var darwinUpstreamsCache cachedUpstreams

// DefaultSystem is the platform's adapter (resolver files on macOS).
func DefaultSystem() System {
	return &resolverFiles{run: execRun, runStdin: execRunWithStdin, dir: resolverDir}
}

// DefaultUpstreams reads this computer's DNS servers from /etc/resolv.conf
// without requiring administrator rights.
func DefaultUpstreams() []netip.AddrPort {
	return (&resolverFiles{run: execRun, runStdin: execRunWithStdin, dir: resolverDir}).Upstreams()
}

// InvalidateUpstreams drops the cached /etc/resolv.conf parse so the next
// lookup re-reads macOS's current resolvers immediately.
func (*resolverFiles) InvalidateUpstreams() { darwinUpstreamsCache.invalidate() }

func (m *resolverFiles) Name() string { return "resolver files" }

func (m *resolverFiles) Supported() error { return nil }

func (m *resolverFiles) Prepare() (string, error) { return macAddr + ":53", nil }

// reconcilesStartup marks Route as able to prune stale files and dynamic state.
func (*resolverFiles) reconcilesStartup() {}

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
		previous, readErr := fsutil.ReadRegularFileInRoot(root, z, 64<<10)
		if readErr == nil && !strings.HasPrefix(string(previous), resolverHeader) {
			return fmt.Errorf("resolver for %s is already in use", z)
		}
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		body := fmt.Sprintf("%snameserver %s\nport %d\n", resolverHeader, ap.Addr(), ap.Port())
		if string(previous) == body {
			continue
		}
		if err := fsutil.WriteFileAtomicInRoot(root, z, []byte(body), 0o644); err != nil {
			return err
		}
	}
	if err := m.removeFiles(func(z string) bool { return !want[z] }); err != nil {
		return err
	}
	if all {
		return m.updateStore(ap.Addr().String())
	}
	return m.updateStore("")
}

// verifyNextRoute asks the next serialized Route to check the live store too.
func (m *resolverFiles) verifyNextRoute() { m.verifyStore = true }

// matchesStore checks both singleton arrays and the order of the owned service.
// scutil prints dictionary keys in arbitrary order and wraps array entries.
func matchesStore(out, addr string) bool {
	fields := strings.Join(strings.Fields(out), " ")
	return strings.Contains(fields, " SearchOrder : 100000 ") &&
		strings.Contains(fields, " ServerAddresses : <array> { 0 : "+addr+" }") &&
		strings.Contains(fields, " SupplementalMatchDomains : <array> { 0 : }")
}

// updateStore reconciles the dedicated service on host changes and avoids
// rewriting an intact store. Failed commands leave the state unknown.
func (m *resolverFiles) updateStore(addr string) error {
	verify := m.verifyStore
	m.verifyStore = false
	if !verify && m.storeKnown && m.storeAddr == addr {
		return nil
	}
	if verify || !m.storeKnown && addr == "" {
		m.storeKnown = false
		out, err := m.runStore("show " + macServiceKey + "\n")
		if err != nil {
			return err
		}
		absent := strings.Contains(out, "No such key") || strings.TrimSpace(out) == ""
		if addr == "" && absent || addr != "" && matchesStore(out, addr) {
			m.storeKnown, m.storeAddr = true, addr
			return nil
		}
	}
	script := "remove " + macServiceKey + "\n"
	if addr != "" {
		script = fmt.Sprintf("d.init\nd.add SearchOrder # 100000\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * \"\"\nset %s\n", addr, macServiceKey)
	}
	_, err := m.runStore(script)
	m.storeKnown, m.storeAddr = err == nil, addr
	darwinUpstreamsCache.invalidate()
	return err
}

// runStore runs /usr/sbin/scutil directly with script piped on stdin (no shell,
// no temporary file in /tmp).
func (m *resolverFiles) runStore(script string) (string, error) {
	if m.runStdin != nil {
		return m.runStdin(context.Background(), script, "/usr/sbin/scutil")
	}
	return execRunWithStdin(context.Background(), script, "/usr/sbin/scutil")
}

// Clear removes our resolver files and the dynamic-store entry.
func (m *resolverFiles) Clear() error {
	return errors.Join(m.removeFiles(func(string) bool { return true }), m.updateStore(""))
}

// removeFiles enumerates the opened directory and only deletes files marked by this resolver.
func (m *resolverFiles) removeFiles(match func(zone string) bool) error {
	if link, err := fsutil.IsReparseOrSymlink(m.dir); err != nil {
		return err
	} else if link {
		return fmt.Errorf("resolver directory: %w", fsutil.ErrSymlink)
	}
	root, err := os.OpenRoot(m.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	var failures []error
	for _, e := range entries {
		name := e.Name()
		if !fsutil.SafePathComponent(name) || !match(name) || !e.Type().IsRegular() {
			continue
		}
		b, err := fsutil.ReadRegularFileInRoot(root, name, 64<<10)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, fsutil.ErrTooLarge) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !strings.HasPrefix(string(b), resolverHeader) {
			continue
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Upstreams are the servers in /etc/resolv.conf, which macOS keeps as the
// primary resolvers. Results are cached for systemUpstreamsTTL.
func (m *resolverFiles) Upstreams() []netip.AddrPort {
	return darwinUpstreamsCache.get(func() []netip.AddrPort {
		return withoutSelf(resolvConfServers("/etc/resolv.conf"), macAddr+":53")
	})
}
