package daemon

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// TestDNSExitDecoupledFromGlobalExit verifies that in Fusion mode a custom DNS
// entry can select an EasyTier exit node independently of the computer's
// global exit choice:
//   - projectExit projects exit_nodes into the EasyTier core's started copy;
//   - the global exit choice remains empty (no global OS default routes);
//   - same-network conflicts (two different exit nodes on one network) and
//     IPv6-literal DNS on EasyTier exit nodes are rejected;
//   - switching to Independent mode disables DNS-only exit projection and
//     reports direct fallback with reason "needs-fusion".
func TestDNSExitDecoupledFromGlobalExit(t *testing.T) {
	store, err := profiles.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	etDoc := "instance_name = \"home\"\n[network_identity]\nnetwork_name = \"home\"\nnetwork_secret = \"s\"\n"
	pET, err := store.Create("HomeMesh", etDoc)
	if err != nil {
		t.Fatal(err)
	}
	pTS, err := store.CreateEngine("WorkTS", "mode = \"userspace\"\n", profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}

	d := &Daemon{
		opts:     Options{Host: localapi.HostHelper, Privileged: true, StateDir: t.TempDir(), Logf: t.Logf},
		store:    store,
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion},
		workers:  map[string]*workerEntry{},
	}
	d.openDNS()

	// 1) Configure custom DNS 8.8.8.8 routed via EasyTier peer 10.126.126.5 while global exit is OFF.
	s := dnsmanager.Settings{
		All:              true,
		UpstreamStrategy: dnsmanager.StrategyStrict,
		UpstreamList: []dnsmanager.UpstreamEntry{
			{Kind: dnsmanager.UpstreamSystem},
			{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Route: dnsmanager.RouteExit, ExitNetwork: pET.ID, ExitNode: "10.126.126.5"},
		},
	}
	if err := d.checkDNSExitConflicts(d.exitChoice(), s); err != nil {
		t.Fatalf("valid decoupled DNS exit rejected: %v", err)
	}
	if err := d.dns.SetSettings(s); err != nil {
		t.Fatal(err)
	}

	// Global exit is still empty, yet Fusion EasyTier gets exit_nodes = ["10.126.126.5"].
	if ch := d.exitChoice(); ch.Network != "" {
		t.Fatalf("global exit changed unexpectedly: %+v", ch)
	}
	proj, changed, err := d.projectExit(pET.ID, etDoc)
	if err != nil || !changed {
		t.Fatalf("projectExit(Fusion DNS-only): changed=%v err=%v", changed, err)
	}
	sum, err := configdoc.Parse(proj)
	if err != nil || !slices.Equal(sum.ExitNodes, []string{"10.126.126.5"}) {
		t.Fatalf("projected exit_nodes = %v (err=%v), want [10.126.126.5]", sum.ExitNodes, err)
	}

	// 2) Conflict: setting global exit to a DIFFERENT peer on the SAME EasyTier network fails.
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{Network: pET.ID, Node: "10.126.126.9"}, s); err == nil {
		t.Fatal("expected conflict error for two different exit nodes on the same network")
	}
	// Using the SAME peer on the same network, or a DIFFERENT network (Tailscale), succeeds.
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{Network: pET.ID, Node: "10.126.126.5"}, s); err != nil {
		t.Fatalf("same exit node on same network rejected: %v", err)
	}
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{Network: pTS.ID, Node: "nTS1"}, s); err != nil {
		t.Fatalf("different network global exit rejected: %v", err)
	}

	// 3) Conflict: two custom DNS entries requesting two different nodes on the same network.
	twoSameNet := dnsmanager.Settings{
		UpstreamList: []dnsmanager.UpstreamEntry{
			{Kind: dnsmanager.UpstreamCustom, Address: "1.1.1.1", Route: dnsmanager.RouteExit, ExitNetwork: pET.ID, ExitNode: "10.126.126.5"},
			{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Route: dnsmanager.RouteExit, ExitNetwork: pET.ID, ExitNode: "10.126.126.6"},
		},
	}
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{}, twoSameNet); err == nil {
		t.Fatal("expected conflict error when two custom DNS entries use different peers on one network")
	}

	// 4) EasyTier exit rejects IPv6-literal custom DNS (upstream #2464), while Tailscale allows it.
	v6OnET := dnsmanager.Settings{
		UpstreamList: []dnsmanager.UpstreamEntry{
			{Kind: dnsmanager.UpstreamCustom, Address: "[2606:4700:4700::1111]:53", Route: dnsmanager.RouteExit, ExitNetwork: pET.ID, ExitNode: "10.126.126.5"},
		},
	}
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{}, v6OnET); err == nil {
		t.Fatal("expected EasyTier exit to reject IPv6-literal DNS server")
	}
	v6OnTS := dnsmanager.Settings{
		UpstreamList: []dnsmanager.UpstreamEntry{
			{Kind: dnsmanager.UpstreamCustom, Address: "[2606:4700:4700::1111]:53", Route: dnsmanager.RouteExit, ExitNetwork: pTS.ID, ExitNode: "nTS1"},
		},
	}
	if err := d.checkDNSExitConflicts(localapi.ExitChoice{}, v6OnTS); err != nil {
		t.Fatalf("Tailscale exit rejected IPv6 DNS server: %v", err)
	}

	// 5) In Independent mode, DNS-only exit projection does NOT activate for EasyTier TUN
	// and DialExit cleanly returns ErrExitUnavailable (triggering direct fallback).
	d.settings.NetworkMode = localapi.ModeIndependent
	if _, changed, err := d.projectExit(pET.ID, etDoc); err != nil || changed {
		t.Fatalf("projectExit(Independent DNS-only): changed=%v err=%v, want false", changed, err)
	}
	if _, _, err := (daemonDNSExitDialer{d: d}).DialExit(context.Background(), pET.ID, "10.126.126.5", "udp", "8.8.8.8:53"); err != dnsmanager.ErrExitUnavailable {
		t.Fatalf("DialExit(Independent stopped/no-fusion) = %v, want ErrExitUnavailable", err)
	}
}

// TestNoPrivilegesReadOnlySystemUpstreams verifies that in No privileges mode
// (HostUser) the daemon never touches OS DNS (StateUnavailable) yet still
// surfaces read-only SystemUpstreams so Fusion proxy and Look up work.
func TestNoPrivilegesReadOnlySystemUpstreams(t *testing.T) {
	store, err := profiles.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stubSys := &stubReadOnlyDNS{upstreams: []netip.AddrPort{netip.MustParseAddrPort("192.168.50.1:53")}}
	d := &Daemon{
		opts:     Options{Host: localapi.HostUser, Privileged: false, StateDir: t.TempDir(), DNSSystem: stubSys, Logf: t.Logf},
		store:    store,
		settings: localapi.Settings{NetworkMode: localapi.ModeFusion},
		workers:  map[string]*workerEntry{},
	}
	d.openDNS()
	d.dns.SetSettings(dnsmanager.Settings{All: true})

	st := d.dns.Status()
	if st.State != dnsmanager.StateUnavailable {
		t.Fatalf("State in No privileges mode = %s, want %s", st.State, dnsmanager.StateUnavailable)
	}
	if !slices.Equal(st.SystemUpstreams, []string{"192.168.50.1:53"}) {
		t.Fatalf("SystemUpstreams = %v, want [192.168.50.1:53]", st.SystemUpstreams)
	}
	if stubSys.routed {
		t.Fatal("No privileges mode must never call System.Route")
	}

	// Follow-global-exit custom entry reports direct fallback ("no-global-exit") when no global exit is active.
	fb, reason := d.dnsUpstreamState(dnsmanager.UpstreamEntry{
		Kind:    dnsmanager.UpstreamCustom,
		Address: "1.1.1.1",
		Route:   dnsmanager.RouteExit,
	})
	if !fb || reason != "no-global-exit" {
		t.Fatalf("dnsUpstreamState(follow global, none active) = (%v, %q), want (true, no-global-exit)", fb, reason)
	}
	if got := strings.Join(st.Upstreams, ","); got != "192.168.50.1:53" {
		t.Fatalf("flattened Upstreams = %q, want 192.168.50.1:53", got)
	}
}

type stubReadOnlyDNS struct {
	upstreams []netip.AddrPort
	routed    bool
}

func (s *stubReadOnlyDNS) Name() string             { return "stub" }
func (s *stubReadOnlyDNS) Supported() error         { return nil }
func (s *stubReadOnlyDNS) Prepare() (string, error) { return "", nil }
func (s *stubReadOnlyDNS) Route(string, []string, bool) error {
	s.routed = true
	return nil
}
func (s *stubReadOnlyDNS) Clear() error                { return nil }
func (s *stubReadOnlyDNS) Upstreams() []netip.AddrPort { return s.upstreams }
