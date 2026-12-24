package daemon

import (
	"slices"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/routemap"
)

// Only networks that install system routes take part in the overlap
// check: EasyTier with a TUN (its range and its remote nodes' subnets;
// mini without subnets), a signed-in Tailscale TUN instance (Tailscale's
// ranges, other nodes' subnets only with accept_routes). Userspace and
// no_tun networks never do.
func TestRouteNetwork(t *testing.T) {
	store, err := profiles.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{store: store}
	mk := func(name, text string, engine profiles.Engine) profiles.Profile {
		t.Helper()
		var p profiles.Profile
		var err error
		if engine == profiles.EngineTailscale {
			p, err = store.CreateEngine(name, text, engine)
		} else {
			p, err = store.Create(name, text)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	etDetail := localapi.NetworkDetail{Peers: []localapi.PeerInfo{
		{Hostname: "me", IPv4: "10.144.144.1/24", Local: true, Subnets: []string{"192.168.1.0/24"}},
		{Hostname: "nas", IPv4: "10.144.144.2/24", Subnets: []string{"192.168.50.0/24"}},
	}}
	tsDetail := localapi.NetworkDetail{Peers: []localapi.PeerInfo{
		{Hostname: "me", IPv4: "100.101.1.1", IPv6: "fd7a:115c:a1e0::1", Local: true},
		{Hostname: "router", IPv4: "100.101.1.2", Subnets: []string{"10.20.0.0/16"}},
		{Hostname: "gone", IPv4: "100.101.1.3", Subnets: []string{"10.30.0.0/16"}, Offline: true},
	}}
	running := localapi.NetworkStatus{State: localapi.StateConnected, VirtualIPv4: "10.144.144.1/24"}
	signedIn := localapi.NetworkStatus{State: localapi.StateConnected, Tailscale: &localapi.TailscaleAccount{State: "Running"}}
	mini := mk("Mini", "", profiles.EngineEasyTier)
	mini.Mini = true
	cases := []struct {
		name   string
		p      profiles.Profile
		st     localapi.NetworkStatus
		detail localapi.NetworkDetail
		ok     bool
		claims []string
	}{
		{"easytier tun", mk("ET", "", profiles.EngineEasyTier), running, etDetail, true, []string{"10.144.144.0/24", "192.168.50.0/24"}},
		{"easytier no_tun", mk("NoTUN", "[flags]\nno_tun = true\n", profiles.EngineEasyTier), running, etDetail, false, nil},
		{"mini", mini, running, etDetail, true, []string{"10.144.144.0/24"}},
		{"stopped", mk("Off", "", profiles.EngineEasyTier), localapi.NetworkStatus{State: localapi.StateStopped}, etDetail, false, nil},
		{"tailscale userspace", mk("TSU", "", profiles.EngineTailscale), signedIn, tsDetail, false, nil},
		{"tailscale tun", mk("TST", "mode = \"tun\"\n", profiles.EngineTailscale), signedIn, tsDetail, true,
			[]string{routemap.TailscaleIPv4.String(), routemap.TailscaleIPv6.String()}},
		{"tailscale tun accept_routes", mk("TSR", "mode = \"tun\"\naccept_routes = true\n", profiles.EngineTailscale), signedIn, tsDetail, true,
			[]string{routemap.TailscaleIPv4.String(), routemap.TailscaleIPv6.String(), "10.20.0.0/16"}},
		{"tailscale tun signed out", mk("TSO", "mode = \"tun\"\n", profiles.EngineTailscale),
			localapi.NetworkStatus{State: localapi.StateConnecting, Tailscale: &localapi.TailscaleAccount{State: "NeedsLogin"}}, tsDetail, false, nil},
	}
	for _, c := range cases {
		n, own, ok := d.routeNetwork(c.p, c.st, c.detail)
		var got []string
		for _, cl := range n.Claims {
			got = append(got, cl.Prefix.String())
		}
		if ok != c.ok || ok && !slices.Equal(got, c.claims) {
			t.Errorf("%s: ok %v claims %v, want %v %v", c.name, ok, got, c.ok, c.claims)
		}
		if c.st.State != localapi.StateStopped && len(own) == 0 {
			t.Errorf("%s: no own address", c.name)
		}
	}

	// Privileged Fusion Mode claims exact online remote peer /32+/128 routes
	// and accepted shared subnets instead of blanket /24 or /10 ranges.
	fd := &Daemon{store: store}
	fd.opts.Privileged = true
	fd.settings.NetworkMode = localapi.ModeFusion
	nET, _, okET := fd.routeNetwork(mk("ETF", "", profiles.EngineEasyTier), running, etDetail)
	var etClaims []string
	for _, cl := range nET.Claims {
		etClaims = append(etClaims, cl.Prefix.String())
	}
	if !okET || !slices.Equal(etClaims, []string{"10.144.144.2/32", "192.168.50.0/24"}) {
		t.Errorf("fusion easytier claims = (ok=%v, %v), want [10.144.144.2/32 192.168.50.0/24]", okET, etClaims)
	}
	nTS, _, okTS := fd.routeNetwork(mk("TSF", "", profiles.EngineTailscale), signedIn, tsDetail)
	var tsClaims []string
	for _, cl := range nTS.Claims {
		tsClaims = append(tsClaims, cl.Prefix.String())
	}
	if !okTS || !slices.Equal(tsClaims, []string{"100.101.1.2/32"}) {
		t.Errorf("fusion tailscale accept_routes=false claims = (ok=%v, %v), want [100.101.1.2/32]", okTS, tsClaims)
	}
}
