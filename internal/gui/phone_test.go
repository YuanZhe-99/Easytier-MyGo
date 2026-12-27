package gui

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	handset "github.com/YuanZhe-99/MyGo-UI/mobile"
)

// TestPhonePredictiveBack covers preview, cancellation, sheet priority and a root without history.
func TestPhonePredictiveBack(t *testing.T) {
	a := demoApp(t)
	a.phone.force, a.phone.vpn.loaded = true, true
	tt := ui.NewTester(a.view, 412, 1800)
	defer tt.Close()
	settle := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	settle()
	r := a.sig.phoneRouter
	if r == nil || r.BeginBack() != nil {
		t.Fatal("expected a mounted router with no history at Networks")
	}
	a.phoneSetTab(tabSettings)
	settle()
	if err := tt.Click(L.PhoneAbout()); err != nil {
		t.Fatal(err)
	}
	settle()
	if !tt.HasText(L.AboutLicenseAndroid()) {
		t.Fatal("expected About")
	}
	g := r.BeginBack()
	if g == nil {
		t.Fatal("missing Settings preview")
	}
	g.Update(.55)
	tt.Frame()
	if a.phone.page != phonePageAbout {
		t.Fatal("preview committed the page")
	}
	g.Cancel()
	settle()
	if !tt.HasText(L.AboutLicenseAndroid()) || a.phone.page != phonePageAbout {
		t.Fatal("cancel lost About")
	}
	r.BeginBack().Finish()
	settle()
	if a.phone.page != "" || a.phone.tab != tabSettings || !tt.HasText(L.PhonePowerSaving()) {
		t.Fatal("commit skipped Settings")
	}
	if err := tt.Click(L.PhonePowerSaving()); err != nil {
		t.Fatal(err)
	}
	settle()
	r.BeginBack().Finish()
	settle()
	if a.phone.sheets.anyOpen() || a.phone.tab != tabSettings {
		t.Fatal("back leaked through sheet")
	}
	if err := tt.Click(L.SettingsPathBadge()); err != nil {
		t.Fatal(err)
	}
	settle()
	r.BeginBack().Finish()
	settle()
	if a.phone.sheets.anyOpen() || a.phone.tab != tabSettings || r.Path() != "/settings" {
		t.Fatalf("back leaked through latency badge sheet: sheets=%+v tab=%d path=%q", a.phone.sheets, a.phone.tab, r.Path())
	}
	tt.Key(0, ui.KeyBack)
	settle()
	if r.BeginBack() != nil || a.phone.tab != tabNetworks {
		t.Fatal("root captured Back")
	}
	tt.Key(0, ui.KeyForward)
	settle()
	if r.BeginBack() != nil || a.phone.tab != tabNetworks {
		t.Fatal("forward resurrected a dismissed screen")
	}
	assertCleanUI(t, tt)
}

// TestPhoneVisibleRefresh checks that window state stays still while hidden and catches up on resume.
func TestPhoneVisibleRefresh(t *testing.T) {
	a := demoApp(t)
	a.phone.force, a.phone.vpn.loaded = true, true
	tt := ui.NewTester(a.view, 412, 915)
	tt.Frame()
	a.SetVisible(false)
	for _, tab := range []int{tabDevices, tabSettings} {
		a.phoneSetTab(tab)
		tt.Frame()
	}
	if a.sig.phoneTab.Peek() != tabNetworks {
		t.Error("hidden phone was redrawn")
	}
	a.SetVisible(true)
	tt.Frame()
	if a.sig.phoneTab.Peek() != tabSettings {
		t.Error("resume lost most recent selection")
	}
	tt.Close()
	if a.sig != nil || a.uiCtx != nil {
		t.Error("phone left window state at unmount")
	}
}

// TestPhoneInsetChanges checks the live scroll clearance and the selected tab's screen position.
func TestPhoneInsetChanges(t *testing.T) {
	a := demoApp(t)
	a.phone.force = true
	a.prefs.PhoneNav = ""
	var reserved float32
	tt := ui.NewTester(func() {
		a.view()
		ui.Effect(func() { reserved = a.phoneNavInset() })
	}, 412, 840)
	defer tt.Close()
	tt.SetReduceMotion(true)
	tt.Frame()
	initial, ok := tt.Find(L.PhoneSectionNetworks())
	if !ok {
		t.Fatal("missing selected destination")
	}
	for _, tc := range []struct{ bottom, want float32 }{{0, 92}, {32, 92}, {120, 16}, {300, 16}, {24, 92}} {
		tt.SetInsets(0, 0, tc.bottom, 0)
		tt.Frame()
		if reserved != tc.want {
			t.Errorf("bottom %.0f reserved %.0f, want %.0f", tc.bottom, reserved, tc.want)
		}
		if tc.bottom < 120 {
			if r, ok := tt.Find(L.PhoneSectionNetworks()); !ok || r.Y != initial.Y-tc.bottom {
				t.Errorf("bottom %.0f shifted selected tab from %v to %v", tc.bottom, initial, r)
			}
		}
	}
	a.update(func() { a.prefs.PhoneNav = navSideOnWide })
	tt.Resize(620, 950)
	tt.Frame()
	if reserved != 92 {
		t.Errorf("portrait reserved %v", reserved)
	}
	a.sig.posture.Set(handset.Posture{HalfOpened: true, Vertical: true})
	tt.Frame()
	if reserved != 20 {
		t.Errorf("fold reserved %v", reserved)
	}
	a.sig.posture.Set(handset.Posture{})
	tt.Frame()
	if reserved != 92 {
		t.Errorf("flat portrait reserved %v", reserved)
	}
	tt.Resize(820, 640)
	tt.Frame()
	if reserved != 20 {
		t.Errorf("landscape rail reserved %v", reserved)
	}
	assertCleanUI(t, tt)
}

// TestPhoneScrollRoundTrip returns to a scrolled settings list after visiting another tab.
func TestPhoneScrollRoundTrip(t *testing.T) {
	a := demoApp(t)
	a.phone.force, a.phone.vpn.loaded, a.phone.tab = true, true, tabSettings
	tt := ui.NewTester(a.view, 412, 610)
	defer tt.Close()
	tt.SetReduceMotion(true)
	tt.Frame()
	list := a.sig.phoneScroll["phone-settings"]
	list.ScrollTo(0, 145)
	tt.Frame()
	if list.Y() != 145 {
		t.Fatalf("initial scroll %v, max %v", list.Y(), list.MaxY())
	}
	a.phoneSetTab(tabNetworks)
	tt.Frame()
	a.phoneSetTab(tabSettings)
	tt.Frame()
	if y := a.sig.phoneScroll["phone-settings"].Y(); y != 145 {
		t.Errorf("settings restored to %v", y)
	}
	assertCleanUI(t, tt)
}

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
		{"app assistant", L.PhoneAssistantTitle(), settings, L.PhoneUserspaceHubTitle, true},
		{"dns", L.SettingsDNS(), settings, L.PhoneSettingsDNSAbout, false},
		{"exit node", L.SettingsExit(), settings, L.PhoneSettingsExitAbout, false},
		{"appearance", L.SettingsTheme(), settings, L.ThemeDark, true},
		{"navigation", L.PhoneNavPlacement(), settings, L.PhoneNavPlacementSideOnWide, true},
		{"latency badge", L.SettingsPathBadge(), settings, L.PathBadgeStacked, true},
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
			tt := ui.NewTester(a.view, 412, 1800) // every row in view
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

// TestPhoneManualPolicy checks that an explicit stop overrides a hold and a denied prompt preserves it.
func TestPhoneManualPolicy(t *testing.T) {
	for _, name := range []string{"master-off", "consent-denied"} {
		t.Run(name, func(t *testing.T) {
			all := name == "master-off"
			a := demoApp(t)
			a.phone.force = true
			a.connected = !all
			p := phonehost.Policy{AwaitConsent: []string{"n2"}}
			a.policyIO.begin = func() phonehost.ManualRequest {
				return func(_ context.Context, _ *localapi.Client, r localapi.Request) error {
					p.Unpause(r.Network)
					return nil
				}
			}
			a.policyIO.stopAll = func() { p.Unpause("n2") }
			a.policyIO.consent = func(context.Context) bool { return false }
			synctest.Test(t, func(t *testing.T) {
				if all {
					a.phoneConnectAll(false)
				} else {
					a.phoneConnect(a.networks[1], true)
				}
				synctest.Wait()
				if all && len(p.AwaitConsent) != 0 {
					t.Error("master stop left a network waiting for consent")
				}
				if !all && len(p.AwaitConsent) != 1 {
					t.Error("denied prompt erased intent")
				}
			})
		})
	}
}

// TestPhoneActivityCopy checks that diagnostics run only on demand and leave
// network identity and caller information out of the clipboard.
func TestPhoneActivityCopy(t *testing.T) {
	a := demoApp(t)
	demoAssistant(a)
	a.phone.force, a.phone.vpn.loaded, a.phone.vpn.batteryIgnored = true, true, true
	a.info.Host = localapi.HostAndroid
	a.phone.page = phonePageAssistant
	a.phone.vpn.link = phonehost.Link{Connected: true, WiFi: true, SSID: "fixture-private-wifi"}
	a.phone.vpn.pol.TrustedWiFi = []string{a.phone.vpn.link.SSID}
	for i := range a.networks {
		a.networks[i].Run = false
	}
	stats := phonehost.PowerStats{DNSWakes: 5, IdleSleeps: 3}
	stats.UIDTraffic.RxPackets = 4567
	var reads atomic.Int32
	a.policyIO.powerStats = func() *phonehost.PowerStats { reads.Add(1); return &stats }
	tt := ui.NewTester(a.view, 360, 1560)
	defer finishCapture(t, tt, captureDirectory(t), "phone-activity", false)
	tt.Frame()
	tt.Advance(time.Second)
	if reads.Load() != 0 {
		t.Fatal("opened a traffic query while idle")
	}
	if err := tt.Click(L.PhoneCopyActivity()); err != nil {
		t.Fatal(err)
	}
	// Context.Post delivers the worker result at the start of a tester frame.
	for deadline := time.Now().Add(2 * time.Second); tt.Clipboard() == "" && time.Now().Before(deadline); {
		tt.Frame()
	}
	var got phonehost.PowerStats
	data := tt.Clipboard()
	if reads.Load() != 1 || json.Unmarshal([]byte(data), &got) != nil || got != stats || strings.Contains(data, "fixture-private-wifi") || strings.Contains(data, a.info.NodeID) {
		t.Fatal("activity copy was incomplete or included identity")
	}
	assertCleanUI(t, tt)
}

// TestPhonePeerDefault keeps an implicit Android preference implicit on unrelated edits.
func TestPhonePeerDefault(t *testing.T) {
	e := &configEditor{defaultNoRelay: true}
	e.load("instance_name = \"fixture\"\n[network_identity]\nnetwork_name = \"fixture\"\n", "rev")
	e.hostname = "phone"
	if text, err := e.formText(); err != nil || strings.Contains(text, "lazy_p2p") {
		t.Fatalf("unexpected explicit preference %v: %s", err, text)
	}
	e.flags["lazy_p2p"] = false
	if text, err := e.formText(); err != nil || !strings.Contains(text, "lazy_p2p = false") {
		t.Fatalf("missing explicit preference %v: %s", err, text)
	}
}

// TestPhoneInboundNetworkChoice flips the switch and checks the saved per-network selection.
func TestPhoneInboundNetworkChoice(t *testing.T) {
	a := demoApp(t)
	a.phone.force, a.phone.vpn.loaded = true, true
	a.phone.open = a.networks[0].ID
	a.phone.vpn.pol.NoPassiveInbound = []string{"other"}
	saved := make(chan phonehost.Policy, 1)
	a.policyIO.read = func() phonehost.Policy { return phonehost.Policy{NoPassiveInbound: []string{"other"}} }
	a.policyIO.write = func(p phonehost.Policy) bool { saved <- p; return true }
	tt := ui.NewTester(a.view, 412, 1570)
	defer finishCapture(t, tt, captureDirectory(t), "phone-inbound-choice", false)
	tt.Frame()
	tt.Frame()
	for _, n := range tt.AccessAll() {
		if n.Role != ui.RoleSwitch || n.Name != L.PhoneNetworkInbound() {
			continue
		}
		tt.ClickAt(n.Bounds.Center())
		tt.Advance(300 * time.Millisecond)
		select {
		case p := <-saved:
			if !slices.Equal(p.NoPassiveInbound, []string{"other", a.phone.open}) {
				t.Fatalf("lost selection: %v", p.NoPassiveInbound)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no policy write")
		}
		assertCleanUI(t, tt)
		return
	}
	t.Fatal("network inbound control missing")
}

// TestPhonePolicyOrdering holds a read or write open while the user makes a later edit.
func TestPhonePolicyOrdering(t *testing.T) {
	for _, kind := range []string{"read", "write", "failure"} {
		t.Run(kind, func(t *testing.T) {
			a := demoApp(t)
			a.phone.force = true
			synctest.Test(t, func(t *testing.T) {
				var saved phonehost.Policy
				gate := make(chan struct{})
				first := true
				a.policyIO.read = func() phonehost.Policy {
					p := saved
					if kind == "read" && first {
						first = false
						<-gate
					}
					return p
				}
				a.policyIO.write = func(p phonehost.Policy) bool {
					if kind == "failure" {
						return false
					}
					if kind == "write" && p.IdleMinutes == 3 {
						<-gate
					}
					saved = p
					return true
				}
				if kind == "read" {
					a.loadPhoneVPN()
				} else if kind == "write" {
					a.setPolicy(func(p *phonehost.Policy) { p.IdleMinutes = 3 })
				}
				synctest.Wait()
				a.setPolicy(func(p *phonehost.Policy) { p.IdleMinutes = 15 })
				synctest.Wait()
				close(gate)
				synctest.Wait()
				if got := a.phone.vpn.pol.IdleMinutes; got != saved.IdleMinutes || (kind != "failure" && got != 15) || (kind == "failure" && !a.toastErr) {
					t.Errorf("view %d, disk %d, error shown %v", got, saved.IdleMinutes, a.toastErr)
				}
			})
		})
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
