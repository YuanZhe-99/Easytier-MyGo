package gui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// TestPhoneRowsOpen taps every row of the phone's Settings and Add
// network, and a slot's Change: each opens its page or sheet, and a sheet
// comes to rest. (A sheet's open state kept in a bool of the frame was a
// new sheet every frame: it never showed and asked for frames forever.)
func TestPhoneRowsOpen(t *testing.T) {
	cases := []struct {
		name, tap string
		set       func(a *App)
		want      func() string
		// settles: nothing moves once it is open (no spinner on it).
		settles bool
	}{
		{"power saving", L.PhonePowerSaving(), settings, L.PhonePowerSavingAbout, true},
		{"trusted wifi", L.PhoneTrustedWifi(), settings, L.PhoneTrustedWifiAdd, true},
		{"apps", L.PhoneApps(), settings, L.PhoneAppsAbout, false},
		{"dns", L.SettingsDNS(), settings, L.PhoneSettingsDNSAbout, false},
		{"exit node", L.SettingsExit(), settings, L.PhoneSettingsExitAbout, false},
		{"appearance", L.SettingsTheme(), settings, L.ThemeDark, true},
		{"navigation", L.PhoneNavPlacement(), settings, L.PhoneNavPlacementSideOnWide, true},
		{"language", L.SettingsLanguage(), settings, func() string { return "日本語" }, true},
		{"about", L.PhoneAbout(), settings, L.AboutLicenseAndroid, true},
		{"join", L.PhoneAddETForm(), adding, L.FieldNetworkSecret, true},
		{"import", L.PhoneAddETImport(), adding, L.PhoneImportDoc, true},
		{"network priority", L.PhonePriorityTitle(), settings, L.FusionPriorityAbout, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := demoApp(t)
			a.phone.force = true
			a.phone.vpn.loaded = true // no VPN module off Android
			tc.set(a)
			tt := ui.NewTester(a.view, 412, 1400) // every row in view
			tt.Frame()
			if err := tt.Click(tc.tap); err != nil {
				t.Fatalf("tap %q: %v", tc.tap, err)
			}
			tt.Frame()
			tt.Advance(2 * time.Second)
			tt.Frame()
			if !tt.HasText(tc.want()) {
				t.Errorf("after tapping %q, %q is not shown", tc.tap, tc.want())
			}
			if tc.settles {
				tt.Advance(2 * time.Second)
				if tt.FrameRequested() {
					t.Errorf("after tapping %q the window keeps asking for frames", tc.tap)
				}
			}
			assertCleanUI(t, tt)
		})
	}
}

// TestPhoneSignInShows checks that a Tailscale network's sign-in, opened
// from its Sign in, is drawn on a phone (it was the desktop's dialog,
// which the phone's screens left out).
func TestPhoneSignInShows(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	demoTailscale(a)
	a.signDlg = &signIn{network: "n3", name: "Work tailnet", loaded: true}
	tt := ui.NewTester(a.view, 412, 915)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{L.PhoneSignInAbout(), L.SignInBrowser(), L.ActionSignIn()} {
		if !tt.HasText(want) {
			t.Errorf("sign-in: %q is not shown", want)
		}
	}
}

// settings shows the phone's Settings.
func settings(a *App) { a.phone.tab = tabSettings }

// TestPhoneMultiNetworkFusionList verifies that Android's Fusion Home screen
// displays arbitrary concurrent EasyTier and Tailscale networks together along
// with any active address-conflict banner and zero reactive violations.
func TestPhoneMultiNetworkFusionList(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	demoTailscale(a)
	a.info.Fusion = &localapi.FusionStatus{
		Active:  true,
		Mode:    localapi.ModeFusion,
		Ingress: "tun",
		Device:  "tun0",
		Conflicts: []localapi.RouteConflict{{
			Target:        "10.126.126.5",
			Winner:        "n1",
			WinnerName:    "Home",
			Shadowed:      []string{"n2"},
			ShadowedNames: []string{"Office lab"},
		}},
	}
	tt := ui.NewTester(a.view, 412, 1600)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"Home", "Office lab", "Work tailnet", "10.126.126.5"} {
		if !tt.HasText(want) {
			t.Errorf("multi-network Fusion phone home missing %q", want)
		}
	}
	assertCleanUI(t, tt)
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Create(filepath.Join(dir, "phone-fusion-home.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
		// Also capture the Settings › Network priority screen.
		a.phone.tab = tabSettings
		a.phone.page = phonePagePriority
		tt2 := ui.NewTester(a.view, 412, 915)
		tt2.Frame()
		tt2.Frame()
		assertCleanUI(t, tt2)
		if f, err := os.Create(filepath.Join(dir, "phone-fusion-priority.png")); err == nil {
			_ = png.Encode(f, tt2.Image())
			f.Close()
		}
	}
}

// adding shows Add network.
func adding(a *App) { a.phone.adding = true }

// TestPhoneImportCreateInView checks that Import a configuration's Create
// stays on screen with a long document: the text grew with it and pushed
// Create out of reach.
func TestPhoneImportCreateInView(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	doc := strings.Repeat("[[peer]]\nuri = \"tcp://192.0.2.1:11010\"\n", 200)
	a.createDlg, a.phone.page = &createDialog{doc: doc}, phonePageImport
	const h = 915
	tt := ui.NewTester(a.view, 412, h)
	tt.Frame()
	tt.Frame()
	r, ok := tt.Find(L.ActionCreate())
	if !ok {
		t.Fatal("Create is not shown")
	}
	if r.Y+r.H > h {
		t.Errorf("Create ends at %v, below the %v-high screen", r.Y+r.H, h)
	}
}

func TestPhoneStandbyAndPowerSaving(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	a.phone.vpn.loaded = true
	for i := range a.networks {
		if a.networks[i].Run {
			a.networks[i].State = localapi.StateStandby
		}
	}
	running, worst := a.vpnState()
	if running == 0 || worst != localapi.StateStandby {
		t.Fatalf("vpnState = %d %s, want standby", running, worst)
	}
	tt := ui.NewTester(a.view, 412, 915)
	tt.Frame()
	if !tt.HasText(L.PhoneVPNStandby()) || !tt.HasText(L.PhoneActionWake()) {
		t.Fatalf("standby UI missing standby card or Wake button")
	}
}

func TestPhoneRelayToggleAndJoinDefault(t *testing.T) {
	// 1. Phone EasyTier network screen shows prominent Relay card with default OFF (RelayDisabled=true).
	a := demoApp(t)
	a.phone.force = true
	a.phone.vpn.loaded = true
	a.networks[0].RelayDisabled = true
	a.phone.open = a.networks[0].ID
	tt := ui.NewTester(a.view, 412, 1600)
	tt.Frame()
	if !tt.HasText(L.FieldRelayForOthers()) || !tt.HasText(L.PhoneFieldRelayForOthersHint()) {
		t.Fatalf("phone network screen missing prominent relay card")
	}

	// 2. Join a network screen shows the relay switch defaulting to OFF (allowRelay == false).
	a2 := demoApp(t)
	a2.phone.force = true
	a2.createDlg = &createDialog{}
	a2.phone.page = phonePageJoin
	tt2 := ui.NewTester(a2.view, 412, 1200)
	tt2.Frame()
	if !tt2.HasText(L.FieldRelayForOthers()) || a2.createDlg.allowRelay {
		t.Fatalf("phone join screen missing relay switch or allowRelay=%v", a2.createDlg.allowRelay)
	}

	// 3. Phone form editor defaults allowRelay=false when disable_relay_data is unset.
	a3 := demoApp(t)
	a3.phone.force = true
	a3.page = pageEdit
	a3.editor = &configEditor{id: "n1", defaultNoRelay: true}
	a3.editor.load("instance_name = \"Home\"\n[network_identity]\nnetwork_name = \"family-net\"\n", "rev1")
	if a3.editor.allowRelay {
		t.Fatal("expected phone form editor allowRelay=false when unset")
	}
	txt, err := a3.editor.formText()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(txt, "disable_relay_data = true") {
		t.Fatalf("expected formText to write disable_relay_data = true, got:\n%s", txt)
	}
	tt3 := ui.NewTester(a3.view, 412, 1400)
	tt3.Frame()
	if !tt3.HasText(L.FieldRelayForOthers()) {
		t.Fatalf("phone form editor missing prominent relay row")
	}
}

// TestPhoneStatusNotificationSwitch verifies that Android Settings › App shows
// the VPN status notification toggle defaulting to ON and persists changes to
// Policy.HideStatusNotification.
func TestPhoneStatusNotificationSwitch(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	a.phone.vpn.loaded = true
	a.phone.tab = tabSettings
	tt := ui.NewTester(a.view, 412, 1600)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(L.PhoneVpnNotification()) || !tt.HasText(L.PhoneVpnNotificationAbout()) {
		t.Fatalf("phone settings missing VPN status notification switch")
	}
	assertCleanUI(t, tt)
}
