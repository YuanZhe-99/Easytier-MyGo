package dnsmanager

import (
	"bufio"
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// System routes this computer's DNS queries for some zones (or all of
// them) to MyGo's resolver, and undoes it. Implementations change only
// what they created themselves.
type System interface {
	// Name names the mechanism ("systemd-resolved", "NRPT", "resolver files").
	Name() string
	// Supported reports why this computer's DNS cannot be routed (nil when
	// it can).
	Supported() error
	// Prepare readies the address the resolver serves on and returns it
	// ("ip:port").
	Prepare() (string, error)
	// Route sends zones (every name when all) to the resolver at addr.
	// Idempotent; replaces the previous routing.
	Route(addr string, zones []string, all bool) error
	// Clear removes everything this adapter set, including what a crashed
	// daemon left behind.
	Clear() error
	// Upstreams are this computer's own DNS servers, without the resolver.
	Upstreams() []netip.AddrPort
}

// normalizedZones returns a stable, unique namespace set without changing the registry snapshot.
func normalizedZones(zones []string) []string {
	out := make([]string, 0, len(zones))
	for _, z := range zones {
		out = append(out, Canonical(z))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Prober is a System that can ask this computer's resolver for a name the
// way programs do (the DNS Client on Windows), so the manager can tell
// whether routed names actually reach MyGo's resolver.
type Prober interface {
	// Probe asks for name (an A query) and returns when the system answered
	// or gave up; the answer does not matter. It may outlive ctx.
	Probe(ctx context.Context, name string)
}

// upstreamsInvalidator is an optional interface implemented by OS System
// adapters that cache host DNS server lookups for a short TTL.
type upstreamsInvalidator interface {
	InvalidateUpstreams()
}

// systemUpstreamsTTL bounds how long OS adapter DNS server scans are reused
// across DNS queries before refreshing automatically.
const systemUpstreamsTTL = 2 * time.Second

// cachedUpstreams caches OS DNS server lookups for systemUpstreamsTTL and
// serializes refreshes so query bursts never pile up concurrent OS table scans.
type cachedUpstreams struct {
	mu      sync.Mutex
	at      time.Time
	servers []netip.AddrPort
	now     func() time.Time
}

// get returns the cached upstream slice when still fresh, otherwise invokes
// fetch under the mutex and caches a cloned copy.
func (c *cachedUpstreams) get(fetch func() []netip.AddrPort) []netip.AddrPort {
	c.mu.Lock()
	defer c.mu.Unlock()
	nowFn := c.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	if !c.at.IsZero() && now.Sub(c.at) < systemUpstreamsTTL {
		return slices.Clone(c.servers)
	}
	servers := fetch()
	c.servers = slices.Clone(servers)
	c.at = now
	return slices.Clone(c.servers)
}

// invalidate forces the next get call to re-read OS DNS servers immediately.
func (c *cachedUpstreams) invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.servers = nil
	c.mu.Unlock()
}

// ErrUnsupported reports a computer whose DNS setup the app cannot route.
var ErrUnsupported = errors.New("this computer's DNS setup is not supported")

// unsupported wraps ErrUnsupported with the reason.
type unsupported struct{ why string }

func (u unsupported) Error() string { return ErrUnsupported.Error() + ": " + u.why }
func (u unsupported) Unwrap() error { return ErrUnsupported }

// runner runs a command and returns its combined output (tests replace it).
type runner func(ctx context.Context, name string, args ...string) (string, error)

func execRun(ctx context.Context, name string, args ...string) (string, error) {
	return execRunWithStdin(ctx, "", name, args...)
}

func execRunWithStdin(ctx context.Context, stdin, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin := name
	if !filepath.IsAbs(name) {
		var err error
		bin, err = fsutil.SystemBin(name)
		if err != nil {
			return "", err
		}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return string(out), errors.New(name + " " + strings.Join(args, " ") + ": " + firstLine(msg))
	}
	return string(out), nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// resolvConfServers reads the nameserver lines of a resolv.conf file.
func resolvConfServers(path string) []netip.AddrPort {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []netip.AddrPort
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "nameserver" {
			if a, err := netip.ParseAddr(strings.Split(fields[1], "%")[0]); err == nil {
				out = append(out, netip.AddrPortFrom(a.Unmap(), 53))
			}
		}
	}
	return out
}

// coreDNS are the cores' own resolvers (Tailscale's 100.100.100.100,
// EasyTier's MagicDNS 100.100.100.101): never an upstream, so the computer
// does not depend on them through this resolver.
var coreDNS = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.100"): true,
	netip.MustParseAddr("100.100.100.101"): true,
}

// withoutSelf drops the resolver's own address, the cores' resolvers and
// loopback servers that would send a query back into this computer's stub
// resolver.
func withoutSelf(list []netip.AddrPort, self string) []netip.AddrPort {
	own, _ := netip.ParseAddrPort(self)
	var out []netip.AddrPort
	for _, s := range list {
		if s.Addr() == own.Addr() || s.Addr().IsLoopback() || s.Addr().IsUnspecified() || coreDNS[s.Addr()] {
			continue
		}
		out = append(out, s)
	}
	return out
}
