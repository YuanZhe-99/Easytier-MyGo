//go:build linux || darwin

package daemon

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// fakeDNSSystem records what the helper routes.
type fakeDNSSystem struct {
	mu    sync.Mutex
	zones []string
}

func (f *fakeDNSSystem) Name() string             { return "fake" }
func (f *fakeDNSSystem) Supported() error         { return nil }
func (f *fakeDNSSystem) Prepare() (string, error) { return "127.0.0.1:0", nil }
func (f *fakeDNSSystem) Route(_ string, zones []string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zones = slices.Clone(zones)
	return nil
}
func (f *fakeDNSSystem) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zones = nil
	return nil
}
func (f *fakeDNSSystem) Upstreams() []netip.AddrPort { return nil }
func (f *fakeDNSSystem) routed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.zones)
}

// TestDNSReplacesMagicDNS: in the helper, a network whose document turns
// EasyTier's MagicDNS on runs with it off while MyGo DNS answers its
// MyGo and legacy names; the user's document keeps accept_dns; turning
// MyGo DNS off gives the core its MagicDNS back; stopping the network
// clears the routing.
func TestDNSReplacesMagicDNS(t *testing.T) {
	sys := &fakeDNSSystem{}
	h := start(t, func(o *Options) { o.Host = localapi.HostHelper; o.Privileged = true; o.DNSSystem = sys })
	doc := "instance_name = \"t\"\n[network_identity]\nnetwork_name = \"n\"\nnetwork_secret = \"s\"\n[flags]\naccept_dns = true # keep me\n"
	id := h.create(doc)
	h.do(localapi.Request{Type: localapi.RequestConnect, Network: id})
	detach := h.attach(id)
	h.eventually("connected", func() bool { return h.status(id).State == localapi.StateConnected })
	dnsStatus := func() *dnsmanager.Status { return h.do(localapi.Request{Type: localapi.RequestDNSStatus}).DNS }
	h.eventually("dns active", func() bool { return dnsStatus().State == dnsmanager.StateActive })
	if z := sys.routed(); !slices.Equal(z, []string{"mygo.internal", "et.net", "0.9.10.in-addr.arpa"}) {
		t.Fatalf("routed %v", z)
	}

	run := filepath.Join(h.dir, "state", "run", id, "core.toml")
	b, err := os.ReadFile(run)
	if err != nil || !strings.Contains(string(b), "accept_dns = false # keep me") {
		t.Fatalf("core.toml: %v %q", err, b)
	}
	saved := h.do(localapi.Request{Type: localapi.RequestConfigGet, Network: id}).Config.Text
	if saved != doc {
		t.Fatalf("the user's document changed: %q", saved)
	}

	for name, want := range map[string]string{"peer.net.mygo.internal": "10.9.0.2", "me.net.mygo.internal": "10.9.0.1", "peer.et.net": "10.9.0.2"} {
		q := h.do(localapi.Request{Type: localapi.RequestDNSQuery, DNS: &localapi.DNSRequest{Name: name}}).DNSQuery
		if !slices.Equal(q.Answers, []string{want}) {
			t.Errorf("%s: %+v", name, q)
		}
	}
	det := h.do(localapi.Request{Type: localapi.RequestDetail, Network: id}).Detail
	if det.Status.DNSZone != "net.mygo.internal" || !slices.ContainsFunc(det.Peers, func(p localapi.PeerInfo) bool { return p.DNSName == "peer.net.mygo.internal" }) {
		t.Errorf("detail: zone %q peers %+v", det.Status.DNSZone, det.Peers)
	}

	h.do(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &dnsmanager.Settings{Off: true}}})
	h.eventually("core restarted with its own MagicDNS", func() bool {
		_, err := os.Stat(run)
		return os.IsNotExist(err) && h.status(id).State == localapi.StateConnected
	})
	if z := sys.routed(); z != nil {
		t.Errorf("still routed %v with MyGo DNS off", z)
	}

	h.do(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &dnsmanager.Settings{}}})
	h.eventually("dns active again", func() bool { return dnsStatus().State == dnsmanager.StateActive })
	detach()
	h.eventually("idle", func() bool { return dnsStatus().State == dnsmanager.StateIdle })
	if z := sys.routed(); z != nil {
		t.Errorf("still routed %v with no network running", z)
	}
}

// TestDNSLabels: networks get unique labels from their names, and a label
// change moves their names.
func TestDNSLabels(t *testing.T) {
	h := start(t, nil)
	a, b := h.create(noTUN), h.create(noTUN)
	_ = a
	_, err := h.client.Do(t.Context(), localapi.Request{Type: localapi.RequestDNSLabel, Network: b, DNS: &localapi.DNSRequest{Label: "net"}})
	if localapi.CodeOf(err) != localapi.CodeConflict {
		t.Fatalf("taken label: %v", err)
	}
	h.do(localapi.Request{Type: localapi.RequestDNSLabel, Network: b, DNS: &localapi.DNSRequest{Label: "lab"}})
	h.do(localapi.Request{Type: localapi.RequestConnect, Network: b})
	detach := h.attach(b)
	defer detach()
	h.eventually("lab names", func() bool {
		q := h.do(localapi.Request{Type: localapi.RequestDNSQuery, DNS: &localapi.DNSRequest{Name: "peer.lab.mygo.internal"}}).DNSQuery
		return slices.Equal(q.Answers, []string{"10.9.0.2"})
	})
	if _, err := h.client.Do(t.Context(), localapi.Request{Type: localapi.RequestDNSLabel, Network: b, DNS: &localapi.DNSRequest{Label: "Bad Label"}}); localapi.CodeOf(err) != localapi.CodeInvalidConfig {
		t.Errorf("invalid label: %v", err)
	}
}
