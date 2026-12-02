package tsdoc

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
)

func TestTemplateParses(t *testing.T) {
	s, err := Parse(Template())
	if err != nil {
		t.Fatal(err)
	}
	if s.Mode != ModeUserspace || s.SOCKS5.IsValid() || len(s.AdvertiseRoutes) != 0 {
		t.Fatalf("template: %+v", s)
	}
}

// The document refuses what tailscaled would reject or what would expose
// the tailnet beyond this computer, naming the setting.
func TestParseRefuses(t *testing.T) {
	cases := []struct{ doc, field string }{
		{`mode = "kernel"`, "mode"},
		{`port = 70000`, "port"},
		{`socks5 = "0.0.0.0:1055"`, "socks5"},
		{`socks5 = "localhost:1055"`, "socks5"},
		{"mode = \"tun\"\nsocks5 = \"127.0.0.1:1055\"", "socks5"},
		{"socks5 = \"127.0.0.1:1055\"\nhttp_proxy = \"127.0.0.1:1055\"", "http_proxy"},
		{`advertise_routes = ["192.168.1.1/24"]`, "advertise_routes"},
		{`advertise_routes = ["0.0.0.0/0"]`, "advertise_routes"},
		{`advertise_routes = ["lan"]`, "advertise_routes"},
		{`hostname = "a` + strings.Repeat("b", 63) + `"`, "hostname"},
		{`exit_node = "x"`, "exit_node"},
		{`network_secret = "x"`, "network_secret"},
	}
	for _, tc := range cases {
		_, err := Parse(tc.doc)
		var ve *configdoc.ValidateError
		if err == nil || !configdoc.IsInvalid(err) {
			t.Errorf("%q: err = %v, want a validation error", tc.doc, err)
			continue
		}
		if ok := asValidate(err, &ve); !ok || ve.Field != tc.field {
			t.Errorf("%q: field = %q, want %q (%v)", tc.doc, ve.Field, tc.field, err)
		}
	}
	if _, err := Parse("mode = "); err == nil || !configdoc.IsInvalid(err) {
		t.Errorf("broken TOML: %v", err)
	}
}

func asValidate(err error, ve **configdoc.ValidateError) bool {
	v, ok := err.(*configdoc.ValidateError)
	*ve = v
	return ok
}

// Enforced preferences follow the document; offering an exit node adds the
// default routes, and MagicDNS stays inside tailscaled only in userspace
// mode (PLAN.md D5). Tailscale's own updater is always off.
func TestPrefs(t *testing.T) {
	s, err := Parse("mode = \"tun\"\nhostname = \"nas\"\nadvertise_routes = [\"10.1.0.0/16\", \"10.1.0.0/16\"]\nadvertise_exit_node = true\naccept_routes = true")
	if err != nil {
		t.Fatal(err)
	}
	p := Prefs(s)
	want := []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16"), netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
	if !sameRoutes(p.AdvertiseRoutes, want) || len(p.AdvertiseRoutes) != 3 || p.CorpDNS || !p.RouteAll || p.Hostname != "nas" {
		t.Fatalf("prefs: %+v", p.Prefs)
	}
	if p.AutoUpdate.Check || p.AutoUpdate.Apply == nil || *p.AutoUpdate.Apply || !p.AutoUpdateSet.ApplySet || !p.CorpDNSSet ||
		!p.ForceDaemon || !p.ForceDaemonSet {
		t.Fatalf("managed prefs: %+v %+v", p.AutoUpdate, p.AutoUpdateSet)
	}
	if !Holds(p.Prefs, p) {
		t.Fatal("prefs equal to the enforced ones must hold")
	}
	drift := p.Prefs
	drift.AutoUpdate.Check = true
	if Holds(drift, p) {
		t.Fatal("a re-enabled updater must be corrected")
	}
	u, _ := Parse(Template())
	if up := Prefs(u); !up.CorpDNS || up.AdvertiseRoutes == nil {
		t.Fatalf("userspace prefs: %+v", up.Prefs)
	}
}
