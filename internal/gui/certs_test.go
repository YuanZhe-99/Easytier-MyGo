package gui

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// TestJobFromDialog: the dialog changes only what it shows; settings made
// in the CLI (file names, modes, an argument-list command, a lifetime the
// dialog does not offer) survive an edit.
func TestJobFromDialog(t *testing.T) {
	nets := []localapi.NetworkStatus{{ID: "n1", Name: "Home"}, {ID: "n2", Name: "Lab"}, {ID: "n3", Name: "Work", Engine: engineTailscale},
		{ID: "n4", Name: "Headscale", Engine: engineTailscale, Tailscale: &localapi.TailscaleAccount{ControlHost: "hs.example"}}}
	cli := certmanager.Job{ID: "web", KeyFile: "web.key", KeyMode: "0640", ValidityDays: 60,
		Hook: certmanager.Hook{Enabled: true, Args: []string{"systemctl", "reload", "nginx"}}}
	cases := []struct {
		name string
		d    certJobDialog
		ok   bool
		want func(j certmanager.Job) bool
	}{
		{"network and names", certJobDialog{network: "Lab", dns: "a.et.net, *.b.et.net", ips: "10.0.0.1 10.0.0.2", days: L.CertDays("180")}, true,
			func(j certmanager.Job) bool {
				return j.Network == "n2" && slices.Equal(j.DNSNames, []string{"a.et.net", "*.b.et.net"}) &&
					slices.Equal(j.IPs, []string{"10.0.0.1", "10.0.0.2"}) && j.ValidityDays == 180 && !j.Hook.Enabled
			}},
		{"nothing to name", certJobDialog{network: L.CertNetworkNone(), days: L.CertDays("90")}, false, nil},
		{"edit keeps the CLI's settings", certJobDialog{job: cli, editing: true, network: "Home", days: L.CertDays("60")}, true,
			func(j certmanager.Job) bool {
				return j.ID == "web" && j.Network == "n1" && j.KeyFile == "web.key" && j.KeyMode == "0640" &&
					j.ValidityDays == 60 && slices.Equal(j.Hook.Args, cli.Hook.Args)
			}},
		{"a typed command replaces arguments", certJobDialog{job: cli, editing: true, network: "Home", days: L.CertDays("90"), hook: " caddy reload "}, true,
			func(j certmanager.Job) bool {
				return j.Hook.Enabled && j.Hook.Command == "caddy reload" && j.Hook.Args == nil && j.ValidityDays == 90
			}},
		{"clearing the command turns it off", certJobDialog{job: certmanager.Job{DNSNames: []string{"x.et.net"},
			Hook: certmanager.Hook{Enabled: true, Command: "caddy reload"}}, editing: true, dns: "x.et.net", network: L.CertNetworkNone(), days: L.CertDays("90")}, true,
			func(j certmanager.Job) bool { return !j.Hook.Enabled && j.Hook.Command == "" && j.Network == "" }},
		// Let's Encrypt takes nothing Tailscale and Let's Encrypt decide,
		// even what an earlier private certificate had.
		{"Let's Encrypt", certJobDialog{job: cli, editing: true, network: "Work", issuer: L.CertIssuerLetsEncrypt(),
			dns: "x.et.net", ips: "10.0.0.1", days: L.CertDays("180")}, true,
			func(j certmanager.Job) bool {
				return j.Issuer == certmanager.IssuerTailscale && j.Network == "n3" && j.DNSNames == nil && j.IPs == nil &&
					j.ValidityDays == 0 && j.KeyFile == "web.key" && slices.Equal(j.Hook.Args, cli.Hook.Args)
			}},
		{"a Tailscale network with this computer's authority", certJobDialog{network: "Work", issuer: L.CertIssuerCA(), dns: "x.et.net", days: L.CertDays("90")}, true,
			func(j certmanager.Job) bool {
				return j.Issuer == certmanager.IssuerCA && j.Network == "n3" && slices.Equal(j.DNSNames, []string{"x.et.net"}) && j.ValidityDays == 90
			}},
		{"Let's Encrypt is not for EasyTier", certJobDialog{network: "Home", issuer: L.CertIssuerLetsEncrypt(), days: L.CertDays("90")}, true,
			func(j certmanager.Job) bool { return j.Issuer == certmanager.IssuerCA && j.ValidityDays == 90 }},
		{"nor for a custom control server", certJobDialog{network: "Headscale", issuer: L.CertIssuerLetsEncrypt(), days: L.CertDays("90")}, true,
			func(j certmanager.Job) bool { return j.Issuer == certmanager.IssuerCA }},
		{"switching back from Let's Encrypt", certJobDialog{job: certmanager.Job{Issuer: certmanager.IssuerTailscale, Network: "n3"}, editing: true,
			network: "Work", issuer: L.CertIssuerCA(), days: L.CertDays("90")}, true,
			func(j certmanager.Job) bool { return j.Issuer == certmanager.IssuerCA && j.ValidityDays == 90 }},
		{"inline script mode replaces command", certJobDialog{job: certmanager.Job{DNSNames: []string{"x.et.net"},
			Hook: certmanager.Hook{Enabled: true, Command: "caddy reload"}}, editing: true, dns: "x.et.net",
			network: L.CertNetworkNone(), days: L.CertDays("90"), hookMode: 1, script: "echo reloaded\n"}, true,
			func(j certmanager.Job) bool {
				return j.Hook.Enabled && j.Hook.Script == "echo reloaded\n" && j.Hook.Command == "" && j.Hook.Args == nil
			}},
	}
	for _, c := range cases {
		j, ok := jobFromDialog(&c.d, nets)
		if ok != c.ok || (ok && !c.want(j)) {
			t.Errorf("%s: ok=%v %+v", c.name, ok, j)
		}
	}
}

// TestCertHookScriptToggleAndApproveButton renders the Settings › Certificates
// page with a job needing re-approval and the Add/Edit certificate dialog in
// inline-script mode, verifying clean reactive bindings and layout.
func TestCertHookScriptToggleAndApproveButton(t *testing.T) {
	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setCerts
	a.certsView.loaded = true
	a.certsView.loadedAt = time.Now()
	a.certsView.status = &certmanager.Status{
		Restricted: true,
		CA:         &certmanager.CAStatus{Name: "EasyTier MyGo Local CA", NotAfter: time.Now().AddDate(10, 0, 0), Usable: true},
		Trust:      certmanager.TrustStatus{Supported: true, Installed: true},
		Jobs: []certmanager.JobStatus{{
			Job:           certmanager.Job{ID: "j1", Name: "Web", Network: "n1", OutDir: "/srv/certs"},
			Phase:         certmanager.PhaseFailed,
			Dir:           "/srv/certs",
			NeedsApproval: true,
			JobState:      certmanager.JobState{LastError: "hook script was modified since approval"},
		}},
	}
	tt := ui.NewTester(a.view, 1100, 720)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(L.ActionApproveRenew()) {
		t.Fatalf("missing %q button for NeedsApproval job", L.ActionApproveRenew())
	}
	assertCleanUI(t, tt)

	// Open the certificate job dialog in inline script mode.
	a.certDlg = &certJobDialog{
		job:      certmanager.Job{ID: "j1", Name: "Web", OutDir: "/srv/certs"},
		editing:  true,
		network:  "Home",
		days:     L.CertDays("90"),
		hookMode: 1,
		script:   "caddy reload --config /etc/caddy/Caddyfile\n",
	}
	tt2 := ui.NewTester(a.view, 1100, 760)
	tt2.Frame()
	tt2.Frame()
	if !tt2.HasText(L.CertHookModeCommand()) || !tt2.HasText(hookScriptLabel()) {
		t.Fatalf("cert dialog missing hook mode toggle (%q / %q)", L.CertHookModeCommand(), hookScriptLabel())
	}
	assertCleanUI(t, tt2)
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "cert-job-inline-script.png")); err == nil {
			_ = png.Encode(f, tt2.Image())
			f.Close()
		}
	}
}
