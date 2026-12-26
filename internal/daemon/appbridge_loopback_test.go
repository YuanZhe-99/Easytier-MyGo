package daemon

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

const loopbackConfig = `socks5_proxy = "socks5://127.0.0.1:9010"
[flags]
no_tun = true
use_smoltcp = true
`

// TestLoopbackTCPPorts exercises the intersection of registered services and the launched policy.
func TestLoopbackTCPPorts(t *testing.T) {
	tcp := []string{"tcp"}
	services := registeredTCPPorts([]samehost.ServiceInfo{
		{Port: 10000, Protos: []string{"udp", " TCP "}},
		{Port: 999, Protos: tcp}, {Port: 999, Protos: tcp},
		{Port: 10001, Protos: []string{"udp"}}, {Port: 10002},
		{Port: 9010, Protos: tcp}, {Port: 9011, Protos: tcp},
		{Port: 9012, Protos: tcp}, {Port: samehost.Port, Protos: tcp},
	})
	for _, tc := range []struct{ name, config, want string }{
		{"unset", loopbackConfig, "999,10000,10002"},
		{"empty", "tcp_whitelist = []\n" + loopbackConfig, "999,10000,10002"},
		{"range edges and unregistered", `tcp_whitelist = ["999-10000", "43210"]` + "\n" + loopbackConfig, "999,10000"},
		{"single", `tcp_whitelist = ["10002"]` + "\n" + loopbackConfig, "10002"},
		{"invalid", `tcp_whitelist = ["999", "4-1"]` + "\n" + loopbackConfig, ""},
		{"acl", loopbackConfig + "[acl.acl_v1]\n", ""},
		{"empty acl", loopbackConfig + "[acl]\n", ""},
		{"invalid proxy", strings.Replace(loopbackConfig, "socks5://", "http://", 1), ""},
		{"tun", strings.Replace(loopbackConfig, "no_tun = true", "no_tun = false", 1), ""},
		{"no stack", strings.Replace(loopbackConfig, "use_smoltcp = true", "", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &workerEntry{port: 9011}
			e.loopbackOfficial.Store(true)
			e.loopback.Store(newLoopbackPolicy(loopbackConfig, tc.config))
			detail := localapi.NetworkDetail{
				Status: localapi.NetworkStatus{
					Run: true, State: localapi.StateConnected, CoreVersion: "2.7.2-2d5d1c9e-20261223",
					Applied: configdoc.Revision(loopbackConfig), StartedAt: time.Now(), VirtualIPv4: "192.0.2.1/24",
				},
				Listeners: []string{"ws://0.0.0.0:9012", "udp://0.0.0.0:999"},
			}
			proxy := parseEasyTierSocks5(loopbackConfig)
			if got := e.loopbackTCPPorts(detail, proxy, services); got != tc.want {
				t.Fatalf("ports = %q, want %q", got, tc.want)
			}
			if got := e.loopbackTCPPorts(detail, proxy, nil); got != "" {
				t.Fatalf("unregistered ports %q", got)
			}
		})
	}
}

// TestLoopbackReadiness rejects an old launch, a draft and incomplete worker observations.
func TestLoopbackReadiness(t *testing.T) {
	e := &workerEntry{port: 9011}
	e.loopback.Store(newLoopbackPolicy(loopbackConfig, loopbackConfig))
	st := localapi.NetworkStatus{
		Run: true, State: localapi.StateConnected, CoreVersion: "2.7.2",
		Applied: configdoc.Revision(loopbackConfig), Saved: "draft", StartedAt: time.Now(), VirtualIPv4: "192.0.2.1",
	}
	ports := func(s localapi.NetworkStatus, proxy netip.AddrPort) string {
		return e.loopbackTCPPorts(localapi.NetworkDetail{Status: s}, proxy, []uint16{999})
	}
	proxy := parseEasyTierSocks5(loopbackConfig)
	if ports(st, proxy) != "" {
		t.Fatal("custom core accepted")
	}
	e.loopbackOfficial.Store(true)
	if ports(st, proxy) != "999" || ports(st, netip.AddrPort{}) != "" {
		t.Fatal("running proxy mismatch")
	}
	for _, change := range []func(*localapi.NetworkStatus){
		func(s *localapi.NetworkStatus) { s.State = localapi.StateStarting },
		func(s *localapi.NetworkStatus) { s.State = localapi.StateDegraded },
		func(s *localapi.NetworkStatus) { s.Run = false },
		func(s *localapi.NetworkStatus) { s.Mini = true },
		func(s *localapi.NetworkStatus) { s.Applied = "draft" },
		func(s *localapi.NetworkStatus) { s.StartedAt = time.Unix(1, 0) },
		func(s *localapi.NetworkStatus) { s.VirtualIPv4 = "" },
		func(s *localapi.NetworkStatus) { s.VirtualIPv4 = "::1" },
		func(s *localapi.NetworkStatus) { s.VirtualIPv4 = "127.0.0.1" },
		func(s *localapi.NetworkStatus) { s.CoreVersion = "2.7.20" },
		func(s *localapi.NetworkStatus) { s.CoreVersion = "2.7.2-rc1" },
	} {
		s := st
		change(&s)
		if ports(s, proxy) != "" {
			t.Errorf("ineligible status accepted: %+v", s)
		}
	}
}

// TestLoopbackRelease requires known full official binaries even when a version string matches.
func TestLoopbackRelease(t *testing.T) {
	core := cores.Core{Source: cores.SourceOfficial, Tag: "v2.7.2"}
	if !loopbackRelease(core) {
		t.Fatal("official release rejected")
	}
	for _, change := range []func(*cores.Core){
		func(c *cores.Core) { c.Source = cores.SourceCustom },
		func(c *cores.Core) { c.Kind = cores.KindMini },
		func(c *cores.Core) { c.Pre = true },
		func(c *cores.Core) { c.Tag = "v2.7.1" },
	} {
		c := core
		change(&c)
		if loopbackRelease(c) {
			t.Fatal("unsupported release accepted")
		}
	}
}

// TestLoopbackPublication covers listener-only changes without refreshing on unrelated samples.
func TestLoopbackPublication(t *testing.T) {
	var previous loopbackObservation
	detail := localapi.NetworkDetail{Status: localapi.NetworkStatus{CoreVersion: "2.7.2"}, Listeners: []string{"tcp://0.0.0.0:9012"}}
	if !previous.changed(detail) || previous.changed(detail) {
		t.Fatal("identical observation invalidated the bridge")
	}
	detail.Status.RxRate++
	if previous.changed(detail) {
		t.Fatal("rate invalidated the bridge")
	}
	detail.Listeners = []string{"tcp://0.0.0.0:9013"}
	if !previous.changed(detail) {
		t.Fatal("changed protected port did not invalidate the bridge")
	}
	detail.Status.CoreVersion = ""
	if !previous.changed(detail) {
		t.Fatal("missing version did not invalidate the bridge")
	}
}

// TestDuplicateBridgeProxy suppresses all owners, including the first and third.
func TestDuplicateBridgeProxy(t *testing.T) {
	var out []appbridge.NetworkSnapshot
	owners := map[netip.AddrPort]int{}
	for range 3 {
		n := appbridge.NetworkSnapshot{ScopedSOCKS5: true, LoopbackTCPPorts: "999"}
		claimBridgeProxy(owners, out, &n, parseEasyTierSocks5(loopbackConfig))
		out = append(out, n)
	}
	for _, n := range out {
		if n.ScopedSOCKS5 || n.LoopbackTCPPorts != "" {
			t.Fatal("ambiguous proxy retained a capability")
		}
	}
}
