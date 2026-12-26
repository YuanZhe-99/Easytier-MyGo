package dnsmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// Linux routes zones through systemd-resolved: a dummy interface (etmdns)
// carries the resolver's address, and per-link DNS settings on it send the
// zones there. Deleting the interface removes every setting, so Clear is
// complete even after a crash.
const (
	linuxLink  = "etmdns"
	linuxAddr  = "169.254.53.53"
	linuxOwner = "EasyTier-MyGo"
)

type resolved struct {
	verify    bool
	linkReady bool
	applied   [][]string
	linkIndex int
	run       runner
	root      string // filesystem root (tests)
}

var linuxUpstreamsCache cachedUpstreams

// DefaultSystem is the platform's adapter (systemd-resolved on Linux).
func DefaultSystem() System { return &resolved{run: execRun} }

// DefaultUpstreams reads this computer's DNS servers without requiring
// administrator rights (systemd-resolved's upstream resolv.conf, falling back
// to /etc/resolv.conf).
func DefaultUpstreams() []netip.AddrPort {
	return linuxUpstreamsCache.get(readLinuxUpstreams)
}

func readLinuxUpstreams() []netip.AddrPort {
	if list := withoutSelf(resolvConfServers("/run/systemd/resolve/resolv.conf"), linuxAddr+":53"); len(list) > 0 {
		return list
	}
	return withoutSelf(resolvConfServers("/etc/resolv.conf"), linuxAddr+":53")
}

// InvalidateUpstreams drops the cached resolv.conf parse so the next lookup
// re-reads systemd-resolved's upstream servers immediately.
func (*resolved) InvalidateUpstreams() { linuxUpstreamsCache.invalidate() }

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

// link checks the owner marker and accepts the exact address of pre-marker installations.
func (r *resolved) link(ctx context.Context) (exists, owned bool, err error) {
	out, err := r.run(ctx, "ip", "-j", "-d", "addr", "show")
	if err != nil {
		return false, false, err
	}
	var links []struct {
		Index int      `json:"ifindex"`
		Name  string   `json:"ifname"`
		Alias string   `json:"ifalias"`
		Flags []string `json:"flags"`
		Info  struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
		Addresses []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err = json.Unmarshal([]byte(out), &links); err != nil {
		return false, false, err
	}
	for _, l := range links {
		if l.Name != linuxLink {
			continue
		}
		if l.Index != r.linkIndex {
			r.applied = nil
			r.linkIndex = l.Index
		}
		if l.Info.Kind != "dummy" {
			return true, false, nil
		}
		addressed := false
		for _, a := range l.Addresses {
			if a.Local == linuxAddr && a.Prefix == 32 {
				addressed = true
				break
			}
		}
		r.linkReady = addressed && slices.Contains(l.Flags, "UP")
		return true, l.Alias == linuxOwner || l.Alias == "" && addressed, nil
	}
	return false, false, nil
}

// Prepare creates the dummy interface with the resolver's address.
func (r *resolved) Prepare() (string, error) {
	r.applied = nil
	ctx := context.Background()
	exists, owned, err := r.link(ctx)
	if err != nil {
		return "", err
	}
	if exists && !owned {
		return "", fmt.Errorf("DNS interface %s is already in use", linuxLink)
	}
	if !exists {
		if _, err := r.run(ctx, "ip", "link", "add", linuxLink, "type", "dummy"); err != nil {
			return "", err
		}
		if _, err := r.run(ctx, "ip", "link", "set", "dev", linuxLink, "alias", linuxOwner); err != nil {
			_, _ = r.run(ctx, "ip", "link", "del", "dev", linuxLink)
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

// verifyNextRoute requests live per-link checks after a host event, including
// a resolver restart that preserves the interface index.
func (r *resolved) verifyNextRoute() { r.verify = true }

// stepMatches reads a single setting without arguments that would mutate it.
// Compare domain sets independent of order and normalize boolean display names.
func (r *resolved) stepMatches(ctx context.Context, step []string) (bool, error) {
	out, err := r.run(ctx, "resolvectl", step[:2]...)
	if err != nil {
		return false, err
	}
	_, value, ok := strings.Cut(out, ":")
	if !ok {
		return false, fmt.Errorf("cannot read link setting %s", step[0])
	}
	got := strings.Fields(value)
	want := step[2:]
	switch step[0] {
	case "domain":
		return slices.Equal(normalizedZones(got), normalizedZones(want)), nil
	case "default-route":
		if len(got) == 1 {
			switch got[0] {
			case "yes":
				got[0] = "true"
			case "no":
				got[0] = "false"
			}
		}
	}
	return slices.Equal(got, want), nil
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
	for _, z := range normalizedZones(zones) {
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
	}
	verify := r.verify
	r.verify = false
	exists, owned, err := r.link(ctx)
	if err != nil {
		return err
	}
	if verify && (!exists || owned && !r.linkReady) {
		// Prepare repeats ownership checks before restoring a missing link or address.
		if _, err := r.Prepare(); err != nil {
			return err
		}
		_, owned, err = r.link(ctx)
		if err != nil {
			return err
		}
	}
	if !owned {
		r.applied = nil
		return fmt.Errorf("DNS interface %s is not owned", linuxLink)
	}
	changed := false
	for i, s := range steps {
		if verify {
			match, err := r.stepMatches(ctx, s)
			if err != nil {
				return err
			}
			if match {
				continue
			}
		} else if i < len(r.applied) && slices.Equal(r.applied[i], s) {
			continue
		}
		if _, err := r.run(ctx, "resolvectl", s...); err != nil {
			r.applied = nil
			return err
		}
		changed = true
	}
	r.applied = steps
	if changed {
		linuxUpstreamsCache.invalidate()
	}
	return nil
}

// Clear deletes the interface, which drops its resolved settings.
func (r *resolved) Clear() error {
	r.applied = nil
	ctx := context.Background()
	if _, owned, err := r.link(ctx); err != nil || !owned {
		return err
	}
	if _, err := r.run(ctx, "ip", "link", "del", "dev", linuxLink); err != nil {
		return err
	}
	linuxUpstreamsCache.invalidate()
	return nil
}

// Upstreams are resolved's own upstream servers. Results on the live host are
// cached for systemUpstreamsTTL.
func (r *resolved) Upstreams() []netip.AddrPort {
	if r.root != "" {
		list := resolvConfServers(r.path("/run/systemd/resolve/resolv.conf"))
		return withoutSelf(list, linuxAddr+":53")
	}
	return linuxUpstreamsCache.get(func() []netip.AddrPort {
		return withoutSelf(resolvConfServers("/run/systemd/resolve/resolv.conf"), linuxAddr+":53")
	})
}
