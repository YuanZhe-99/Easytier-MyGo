package gui

import (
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
		{"trusted wifi", L.PhoneTrustedWifi(), settings, L.PhoneTrustedWifiAdd, true},
		{"apps", L.PhoneApps(), settings, L.PhoneAppsAbout, false},
		{"dns", L.SettingsDNS(), settings, L.SettingsDNSAbout, false},
		{"exit node", L.SettingsExit(), settings, L.SettingsExitAbout, false},
		{"appearance", L.SettingsTheme(), settings, L.ThemeDark, true},
		{"navigation", L.PhoneNavPlacement(), settings, L.PhoneNavPlacementSideOnWide, true},
		{"language", L.SettingsLanguage(), settings, func() string { return "日本語" }, true},
		{"about", L.PhoneAbout(), settings, L.AboutLicenseAndroid, true},
		{"join", L.PhoneAddETForm(), adding, L.FieldNetworkSecret, true},
		{"import", L.PhoneAddETImport(), adding, L.PhoneImportDoc, true},
		{"change", L.PhoneChange(), func(a *App) {
			for i := range a.networks {
				a.networks[i].Run, a.networks[i].State = false, localapi.StateStopped
			}
		}, L.PhoneChooseNetwork, true},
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
				if tt.FramePending() {
					t.Errorf("after tapping %q the window keeps asking for frames", tc.tap)
				}
			}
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
	for _, want := range []string{L.SignInAbout(), L.SignInBrowser(), L.ActionSignIn()} {
		if !tt.HasText(want) {
			t.Errorf("sign-in: %q is not shown", want)
		}
	}
}

// settings shows the phone's Settings.
func settings(a *App) { a.phone.tab = tabSettings }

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
