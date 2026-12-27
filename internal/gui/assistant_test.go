package gui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// demoAssistant populates a demo App with a unified 4x4 NodeID, verified
// single-network and multi-network peers carrying MyGo app service badges,
// and live connected sibling MyGo apps (Kyokai, AndroFuse).
func demoAssistant(a *App) {
	now := time.Now()
	a.info.NodeID = "e4a91c087b3d2f10"
	a.info.AppAssistant = &localapi.AppAssistantStatus{
		Enabled:        true,
		Ready:          true,
		Dataplane:      localapi.DataplaneTUN,
		SocketPath:     "/var/run/easytier-mygo/secret-internal-bridge.sock",
		ConnectedCount: 2,
		ActiveLeases:   1,
		Apps: []localapi.ConnectedApp{
			{
				AppID:       "com.yuanzhe.kyokai",
				AppName:     "Kyokai",
				PID:         4242,
				UID:         1000,
				ActiveLease: true,
				LeaseReason: "remote-desktop-standby",
				ConnectedAt: now.Add(-15 * time.Minute),
				Services: []localapi.PeerService{
					{AppID: "com.yuanzhe.kyokai", AppName: "Kyokai", Service: "kyokai", Port: 25900, Protos: []string{"tcp", "udp"}},
				},
			},
			{
				AppID:       "com.yuanzhe.androfuse",
				AppName:     "AndroFuse",
				PID:         5151,
				UID:         1000,
				ConnectedAt: now.Add(-4 * time.Minute),
				Services: []localapi.PeerService{
					{AppID: "com.yuanzhe.androfuse", AppName: "AndroFuse", Service: "androfuse", Port: 2222, Protos: []string{"tcp"}},
				},
			},
		},
	}
	if d := a.details["n1"]; d != nil && len(d.Peers) >= 4 {
		d.Peers[0].Computer = &localapi.PeerComputer{
			ID:     "selfkey123456789",
			NodeID: "e4a91c087b3d2f10",
			Name:   "Windows-Dev-Kit",
		}
		d.Peers[1].Computer = &localapi.PeerComputer{
			ID:       "9f8e7d6c5b4a3921",
			NodeID:   "a1b2c3d4e5f60718",
			Name:     "nas",
			Others:   []string{"Work tailnet"},
			Balanced: true,
			Services: []localapi.PeerService{
				{AppName: "Kyokai", Service: "kyokai", Port: 25900, Protos: []string{"tcp"}},
				{AppName: "AndroFuse", Service: "androfuse", Port: 2222, Protos: []string{"tcp"}},
			},
		}
		// Single-network verified MyGo peer (Others empty, NodeID + AndroFuse badge shown).
		d.Peers[2].Computer = &localapi.PeerComputer{
			ID:     "1122334455667788",
			NodeID: "778899aabbccdde0",
			Name:   "phone",
			Services: []localapi.PeerService{
				{AppName: "AndroFuse", Service: "androfuse", Port: 2222, Protos: []string{"tcp"}},
			},
		}
	}
	a.compView = computersState{
		loaded:   true,
		loadedAt: now,
		view: &localapi.Computers{
			Self:    "e4a91c087b3d2f10",
			KeyID:   "selfkey123456789",
			Balance: localapi.BalanceOn,
			Open:    3,
			List: []localapi.ComputerInfo{
				{
					ID:       "9f8e7d6c5b4a3921",
					NodeID:   "a1b2c3d4e5f60718",
					Name:     "nas",
					Balanced: true,
					Services: []localapi.PeerService{
						{AppName: "Kyokai", Service: "kyokai", Port: 25900},
						{AppName: "AndroFuse", Service: "androfuse", Port: 2222},
					},
					Paths: []localapi.ComputerPath{
						{Network: "n1", NetworkName: "Home", Addr: "10.144.144.1", Up: true, RTTMS: 3.4, Connections: 12},
						{Network: "n3", NetworkName: "Work tailnet", Addr: "100.64.0.12", Up: true, RTTMS: 18, Relayed: true, Connections: 3},
					},
				},
			},
			Peers: []localapi.ComputerInfo{
				{
					ID:     "9f8e7d6c5b4a3921",
					NodeID: "a1b2c3d4e5f60718",
					Name:   "nas",
					Paths:  []localapi.ComputerPath{{Network: "n1", NetworkName: "Home", Addr: "10.144.144.1", Up: true}},
				},
				{
					ID:     "1122334455667788",
					NodeID: "778899aabbccdde0",
					Name:   "phone",
					Services: []localapi.PeerService{
						{AppName: "AndroFuse", Service: "androfuse", Port: 2222},
					},
					Paths: []localapi.ComputerPath{{Network: "n1", NetworkName: "Home", Addr: "10.144.144.7", Up: true}},
				},
			},
		},
	}
}

func saveTestPNG(t *testing.T, tt *ui.Tester, dir, name string) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestDesktopNodeIDAndAppAssistant verifies the Desktop unified 4x4 Node ID
// display, one-click Copy + toast confirmation, peer Node ID & service badges,
// sidebar/rail/top-tabs App Network Assistant indicators, Settings › App
// Network Assistant page, Settings › Same computer page, and Tray Quick Panel
// attached-apps summary, ensuring zero internal socket paths or hashes leak.
func TestDesktopNodeIDAndAppAssistant(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	dir := captureDirectory(t)

	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return lang })
			a := demoApp(t)
			demoTailscale(a)
			a.selected = "n1"
			demoAssistant(a)
			a.settings.NetworkMode = localapi.ModeFusion
			a.settings.NoBalance = false

			tt := ui.NewTester(a.view, 1200, 800)
			defer tt.Close()
			tt.Frame()
			tt.Frame()

			// 1. Main network view: sidebar assistant badge + local & remote peer 4x4 Node IDs + service badges.
			for _, want := range []string{
				L.AssistantShort(),
				L.AssistantStatusConnected(2),
				"e4a9 1c08 7b3d 2f10",
				"a1b2 c3d4 e5f6 0718",
				"7788 99aa bbcc dde0",
				"Kyokai",
				"AndroFuse",
			} {
				if !tt.HasText(want) {
					t.Errorf("desktop main view (%s) missing %q", lang, want)
				}
			}
			// Must never leak raw socket path or internal key ID.
			for _, secret := range []string{"secret-internal-bridge.sock", "selfkey123456789"} {
				if tt.HasText(secret) {
					t.Errorf("desktop main view (%s) leaked internal string %q", lang, secret)
				}
			}
			// Single-network peer ("phone") must not show multi-network Same computer subtitle.
			if d := a.details["n1"]; d != nil && sameComputerText(d.Peers[2]) != "" {
				t.Errorf("single-network peer showed unexpected multi-network subtitle %q", sameComputerText(d.Peers[2]))
			}
			saveTestPNG(t, tt, dir, lang+"-desktop-network-assistant.png")

			// 2. Clicking the sidebar App Assistant badge opens Settings › App Network Assistant.
			if err := tt.Click(L.SettingsAssistant()); err != nil {
				t.Fatalf("click sidebar assistant badge: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !a.settingsOpen || a.settingsAt != setAssistant {
				t.Fatalf("expected Settings › App Network Assistant open, got open=%v at=%v", a.settingsOpen, a.settingsAt)
			}
			for _, want := range []string{
				L.SettingsAssistant(),
				L.NodeIDLabel(),
				"e4a9 1c08 7b3d 2f10",
				L.AssistantEnableTitle(),
				L.AssistantModeTUN(),
				L.SectionConnectedApps(),
				"Kyokai",
				"AndroFuse",
				L.AssistantAppLease(),
				L.AssistantAppAttached(),
			} {
				if !tt.HasText(want) {
					t.Errorf("Settings › App Network Assistant (%s) missing %q", lang, want)
				}
			}
			if tt.HasText("secret-internal-bridge.sock") {
				t.Errorf("Settings › App Network Assistant leaked SocketPath")
			}
			saveTestPNG(t, tt, dir, lang+"-desktop-settings-assistant-light.png")

			// Dark theme screenshot of Settings › App Network Assistant.
			tt.SetDark(true)
			tt.Frame()
			saveTestPNG(t, tt, dir, lang+"-desktop-settings-assistant-dark.png")
			tt.SetDark(false)
			tt.Frame()

			// 3. One-click Copy on Node ID shows toast confirmation.
			if err := tt.Click(L.ActionCopy()); err != nil {
				t.Fatalf("click Copy Node ID: %v", err)
			}
			tt.Frame()
			if !tt.HasText(L.NodeIDCopied()) || tt.Clipboard() != "e4a9 1c08 7b3d 2f10" {
				t.Error("copy did not place the formatted node ID on the clipboard and confirm the action")
			}

			// 4. Settings › Same computer shows this device's Node ID, multi-net peer Node ID + badges, and single-net peer.
			// Rendering can take longer than a daemon refresh interval. Model a
			// fresh push and list response before opening each new surface.
			a.update(func() {
				a.toast = ""
				a.lastPush = time.Now()
				a.compView.loadedAt = a.lastPush
			})
			a.openSettings(setComputers)
			tt.Frame()
			tt.Frame()
			for _, want := range []string{
				L.SectionThisDevice(),
				"e4a9 1c08 7b3d 2f10",
				"a1b2 c3d4 e5f6 0718",
				L.SectionRecognizedPeers(),
				L.PeerNodeID("7788 99aa bbcc dde0"),
				"AndroFuse",
			} {
				if !tt.HasText(want) {
					t.Errorf("Settings › Same computer (%s) missing %q", lang, want)
				}
			}
			if lang == "zh-Hans" {
				saveTestPNG(t, tt, dir, "zh-Hans-desktop-computers-nodeid.png")
			}
			assertCleanUI(t, tt)

			// 5. Desktop Tray Quick Panel shows App Network Assistant summary when apps are attached.
			a.update(func() { a.lastPush = time.Now() })
			trayTT := ui.NewTester(a.trayPanelView, trayPanelW, 480)
			defer trayTT.Close()
			trayTT.Frame()
			trayTT.Frame()
			if !trayTT.HasText(L.TrayAssistantSummary(2)) || !trayTT.HasText("Kyokai · AndroFuse") {
				t.Errorf("tray quick panel (%s) missing assistant summary; texts=%v", lang, trayTT.Texts())
			}
			assertCleanUI(t, trayTT)
			if lang == "zh-Hans" {
				saveTestPNG(t, trayTT, dir, "zh-Hans-tray-assistant-light.png")
			}
		})
	}
}

// TestDesktopAssistantEmptyAndOff verifies clean empty-state and disabled
// rendering in Settings › App Network Assistant and Sidebar badge.
func TestDesktopAssistantEmptyAndOff(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	a := demoApp(t)
	a.info.NodeID = "e4a91c087b3d2f10"
	a.info.AppAssistant = &localapi.AppAssistantStatus{
		Enabled:   true,
		Ready:     true,
		Dataplane: localapi.DataplaneUserspaceSOCKS5,
	}
	a.settingsOpen, a.settingsAt = true, setAssistant
	tt := ui.NewTester(a.view, 1100, 760)
	defer tt.Close()
	tt.Frame()
	for _, want := range []string{L.AssistantStatusReady(), L.AssistantModeProxy(), L.AssistantNoAppsTitle()} {
		if !tt.HasText(want) {
			t.Errorf("empty assistant state missing %q", want)
		}
	}

	// Switch off: status updates to Off cleanly.
	a.update(func() {
		a.settings.SetAppBridge(false)
		a.info.AppAssistant = &localapi.AppAssistantStatus{Enabled: false, Dataplane: localapi.DataplaneOff}
	})
	tt.Frame()
	if !tt.HasText(L.AssistantStatusOff()) {
		t.Errorf("disabled assistant state missing %q", L.AssistantStatusOff())
	}
	assertCleanUI(t, tt)
}

// TestPhoneNodeIDAndAppAssistant verifies Android Phone Material 3 views on
// narrow viewports (360dp and 412dp): 4x4 Node ID card + one-click copy toast,
// live App Network Assistant badge, non-VPN coexistence mode toggle & Clash
// VPN-revoked fallback banner, connected sibling apps, and predictive-back
// navigation from the App Network Assistant screen.
func TestPhoneNodeIDAndAppAssistant(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	dir := captureDirectory(t)

	for _, tc := range []struct {
		name string
		lang string
		w    float32
	}{
		{"narrow-360-zh", "zh-Hans", 360},
		{"phone-412-zh", "zh-Hans", 412},
		{"phone-412-en", "en", 412},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return tc.lang })
			a := demoApp(t)
			a.phone.force, a.phone.vpn.loaded = true, true
			demoTailscale(a)
			demoAssistant(a)
			a.info.Host = localapi.HostAndroid
			a.settings.AndroidUserspaceHub = true
			a.info.AppAssistant.Dataplane = localapi.DataplaneAndroidUserspace
			a.info.AppAssistant.AndroidUserspaceHub = true
			a.info.AppAssistant.VPNRevokedFallback = true

			tt := ui.NewTester(a.view, tc.w, 915)
			defer tt.Close()
			settle := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
			settle()

			// 1. Home screen: Assistant mode VPN card, Clash fallback banner, Node ID + Assistant status card.
			for _, want := range []string{
				L.PhoneVPNUserspaceTitle(),
				L.PhoneUserspaceFallbackBanner(),
				L.PhoneAssistantTitle(),
				L.AssistantStatusConnected(2),
				L.PhoneAssistantBadgeUserspace(),
				"e4a9 1c08 7b3d 2f10",
			} {
				if !tt.HasText(want) {
					t.Errorf("phone home (%s) missing %q", tc.name, want)
				}
			}
			// Verify Node ID and assistant card do not overflow viewport width.
			for _, lbl := range []string{"e4a9 1c08 7b3d 2f10", L.PhoneAssistantTitle()} {
				r := find(t, tt, lbl)
				if r.X < 0 || r.X+r.W > tc.w+1 {
					t.Errorf("phone home (%s) element %q overflows viewport %.0f: %+v", tc.name, lbl, tc.w, r)
				}
			}
			if tc.name == "phone-412-zh" {
				saveTestPNG(t, tt, dir, "zh-Hans-phone-home-assistant-light.png")
				tt.SetDark(true)
				tt.Frame()
				saveTestPNG(t, tt, dir, "zh-Hans-phone-home-assistant-dark.png")
				tt.SetDark(false)
				tt.Frame()
			}

			// 2. Tap one-click Copy Node ID on Home and confirm toast.
			if err := tt.Click(L.ActionCopyNodeID()); err != nil {
				t.Fatalf("tap copy Node ID on phone home: %v", err)
			}
			tt.Frame()
			if !tt.HasText(L.NodeIDCopied()) || tt.Clipboard() != "e4a9 1c08 7b3d 2f10" {
				t.Error("phone copy did not place the formatted node ID on the clipboard and confirm the action")
			}
			a.update(func() { a.toast = "" })
			tt.Frame()

			// 3. Open App Network Assistant screen and check controls + connected apps + predictive back.
			a.update(func() { a.phone.page = phonePageAssistant })
			settle()
			for _, want := range []string{
				L.NodeIDLabel(),
				"e4a9 1c08 7b3d 2f10",
				L.PhoneUserspaceFallbackBanner(),
				L.AssistantEnableTitle(),
				L.PhoneUserspaceHubTitle(),
				L.SectionConnectedApps(),
				"Kyokai",
				"AndroFuse",
				L.AssistantAppLease(),
			} {
				if !tt.HasText(want) {
					t.Errorf("phone assistant page (%s) missing %q", tc.name, want)
				}
			}
			if tt.HasText("secret-internal-bridge.sock") {
				t.Errorf("phone assistant page leaked SocketPath")
			}
			if tc.name == "phone-412-zh" || tc.name == "phone-412-en" {
				saveTestPNG(t, tt, dir, tc.lang+"-phone-assistant-page-light.png")
				if tc.name == "phone-412-zh" {
					tt.SetDark(true)
					tt.Frame()
					saveTestPNG(t, tt, dir, "zh-Hans-phone-assistant-page-dark.png")
					tt.SetDark(false)
					tt.Frame()
				}
			}

			// Predictive back returns cleanly from phonePageAssistant to Home.
			r := a.sig.phoneRouter
			if r == nil {
				t.Fatal("missing phoneRouter")
			}
			g := r.BeginBack()
			if g == nil {
				t.Fatal("expected back gesture from phonePageAssistant")
			}
			g.Finish()
			settle()
			if a.phone.page != "" || a.phone.tab != tabNetworks {
				t.Fatalf("back from phonePageAssistant landed on page=%q tab=%d, want home", a.phone.page, a.phone.tab)
			}

			// 4. Devices tab shows this phone's Node ID card plus peer Node IDs & service badges.
			a.phoneSetTab(tabDevices)
			settle()
			for _, want := range []string{
				L.NodeIDLabel(),
				"e4a9 1c08 7b3d 2f10",
				"a1b2 c3d4 e5f6 0718",
				"AndroFuse",
			} {
				if !tt.HasText(want) {
					t.Errorf("phone devices (%s) missing %q", tc.name, want)
				}
			}
			assertCleanUI(t, tt)
		})
	}
}

// TestPhoneSettingsAssistantRow verifies that tapping the App Network Assistant
// row in Phone Settings opens the full assistant screen and that tapping Back
// returns cleanly to Settings.
func TestPhoneSettingsAssistantRow(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	a := demoApp(t)
	a.phone.force, a.phone.vpn.loaded = true, true
	demoAssistant(a)
	a.phone.tab = tabSettings
	tt := ui.NewTester(a.view, 412, 1800)
	defer tt.Close()
	settle := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	settle()

	if err := tt.Click(L.PhoneAssistantTitle()); err != nil {
		t.Fatalf("tap App Network Assistant row: %v", err)
	}
	settle()
	if a.phone.page != phonePageAssistant {
		t.Fatalf("phone.page = %q, want %q", a.phone.page, phonePageAssistant)
	}
	if !tt.HasText(L.PhoneUserspaceHubTitle()) || !tt.HasText("e4a9 1c08 7b3d 2f10") {
		t.Fatalf("phone assistant screen missing expected controls/NodeID")
	}
	a.sig.phoneRouter.BeginBack().Finish()
	settle()
	if a.phone.page != "" || a.phone.tab != tabSettings {
		t.Fatalf("back returned to page=%q tab=%d, want Settings", a.phone.page, a.phone.tab)
	}
	assertCleanUI(t, tt)
}

// TestPhoneAssistantBatteryOptimizationAndLiveNodeID verifies the Android
// App Network Assistant battery optimization warning & one-tap action (when
// restricted), OEM associated-launch reassurance card (when unrestricted),
// and live 4x4 Node ID hot-update via Push.NodeID without app restart.
func TestPhoneAssistantBatteryOptimizationAndLiveNodeID(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)

	for _, tc := range []struct {
		name string
		lang string
		w    float32
	}{
		{"narrow-360-zh", "zh-Hans", 360},
		{"phone-412-en", "en", 412},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return tc.lang })
			a := demoApp(t)
			a.phone.force, a.phone.vpn.loaded = true, true
			a.phone.vpn.batteryIgnored = false
			demoAssistant(a)
			a.info.Host = localapi.HostAndroid

			requested := make(chan struct{}, 1)
			a.policyIO.batteryIgnored = func() bool { return false }
			a.policyIO.requestBattery = func() {
				select {
				case requested <- struct{}{}:
				default:
				}
			}

			tt := ui.NewTester(a.view, tc.w, 1200)
			defer tt.Close()
			settle := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
			settle()

			// 1. Restricted state: Home shows compact Battery restricted chip.
			if !tt.HasText(L.PhoneAssistantBatteryBadge()) {
				t.Errorf("phone home (%s) missing %q", tc.name, L.PhoneAssistantBatteryBadge())
			}

			// 2. Open App Network Assistant page: warning card + one-tap action shown.
			a.update(func() { a.phone.page = phonePageAssistant })
			settle()
			for _, want := range []string{
				L.PhoneAssistantBatteryWarnTitle(),
				L.PhoneAssistantBatteryWarnBody(),
				L.PhoneAssistantBatteryAction(),
			} {
				if !tt.HasText(want) {
					t.Errorf("phone assistant restricted (%s) missing %q", tc.name, want)
				}
			}
			if tt.HasText(L.PhoneAssistantBatteryOkTitle()) {
				t.Errorf("phone assistant restricted (%s) unexpectedly showed unrestricted card", tc.name)
			}

			// Tapping one-tap button invokes RequestIgnoreBatteryOptimizations().
			if err := tt.Click(L.PhoneAssistantBatteryAction()); err != nil {
				t.Fatalf("tap battery exemption button (%s): %v", tc.name, err)
			}
			select {
			case <-requested:
			case <-time.After(2 * time.Second):
				t.Fatalf("tapping %q did not invoke requestBattery", L.PhoneAssistantBatteryAction())
			}

			// 3. Unrestricted state: warning card disappears, OEM associated-launch tip appears.
			a.update(func() {
				a.phone.vpn.loaded = true
				a.phone.vpn.batteryIgnored = true
				a.phoneVPNVer++
			})
			settle()
			for _, want := range []string{
				L.PhoneAssistantBatteryOkTitle(),
				L.PhoneAssistantBatteryOkBody(),
			} {
				if !tt.HasText(want) {
					t.Errorf("phone assistant unrestricted (%s) missing %q", tc.name, want)
				}
			}
			if tt.HasText(L.PhoneAssistantBatteryWarnTitle()) {
				t.Errorf("phone assistant unrestricted (%s) still showed warning card", tc.name)
			}

			// 4. Live NodeID hot-update via Push.NodeID reflects immediately in UI.
			a.update(func() {
				a.applyPush(&localapi.Push{
					NodeID:       "0011223344556677",
					Networks:     a.networks,
					AppAssistant: a.info.AppAssistant,
				})
			})
			settle()
			if !tt.HasText("0011 2233 4455 6677") {
				t.Errorf("phone assistant (%s) did not hot-update NodeID to 0011 2233 4455 6677; texts=%v", tc.name, tt.Texts())
			}
			assertCleanUI(t, tt)
		})
	}
}

// TestPhonePowerTierAndInboundPolicyUI verifies that Android Settings › App
// Network Assistant renders the live 3-tier power status card (Active /
// Passive Inbound / Deep Standby) and the Background inbound power policy
// selector sheet cleanly across English and Simplified Chinese on narrow
// 360dp and 412dp phone viewports.
func TestPhonePowerTierAndInboundPolicyUI(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)

	for _, tc := range []struct {
		name string
		lang string
		w    float32
	}{
		{"narrow-360-zh", "zh-Hans", 360},
		{"phone-412-en", "en", 412},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return tc.lang })
			a := demoApp(t)
			a.phone.force, a.phone.vpn.loaded = true, true
			a.phone.vpn.batteryIgnored = true
			a.phone.vpn.link = phonehost.Link{Connected: true, WiFi: true, SSID: "Home"}
			demoAssistant(a)
			a.info.Host = localapi.HostAndroid
			a.phone.page = phonePageAssistant

			stored := phonehost.Policy{}
			a.policyIO.read = func() phonehost.Policy { return stored }
			a.policyIO.write = func(p phonehost.Policy) bool { stored = p; return true }

			tt := ui.NewTester(a.view, tc.w, 1200)
			defer tt.Close()
			settle := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
			settle()

			// 1. Active lease -> Tier 1 · Active.
			for _, want := range []string{
				L.PhonePowerTierSection(),
				L.PhonePowerTier1Label(),
				L.PhonePowerReasonActiveLease(),
				L.PhoneInboundPowerTitle(),
				L.PhoneInboundPowerWiFiOrCharging(),
			} {
				if !tt.HasText(want) {
					t.Errorf("Tier 1 (%s) missing %q", tc.name, want)
				}
			}

			// 2. Release lease while on Wi-Fi with registered service -> Tier 2 · Passive Inbound.
			a.update(func() {
				a.info.AppAssistant.ActiveLeases = 0
				for i := range a.info.AppAssistant.Apps {
					a.info.AppAssistant.Apps[i].ActiveLease = false
				}
			})
			settle()
			for _, want := range []string{L.PhonePowerTier2Label(), L.PhonePowerReasonPassiveWiFi()} {
				if !tt.HasText(want) {
					t.Errorf("Tier 2 (%s) missing %q", tc.name, want)
				}
			}

			// 3. Cellular + unplugged with networks in StateStandby -> Tier 3 · Deep Standby.
			a.update(func() {
				a.phone.vpn.link = phonehost.Link{Connected: true, WiFi: false, Charging: false}
				for i := range a.networks {
					if a.networks[i].Run {
						a.networks[i].State = localapi.StateStandby
					}
				}
				a.phoneVPNVer++
			})
			settle()
			for _, want := range []string{L.PhonePowerTier3Label(), L.PhonePowerReasonStandbyCellular()} {
				if !tt.HasText(want) {
					t.Errorf("Tier 3 (%s) missing %q", tc.name, want)
				}
			}

			// 4. Tap Background inbound power row -> sheet shows all 3 options with subtitles.
			if err := tt.Click(L.PhoneInboundPowerTitle()); err != nil {
				t.Fatalf("tap inbound power row (%s): %v", tc.name, err)
			}
			settle()
			for _, want := range []string{
				L.PhoneInboundPowerWiFiOrCharging(),
				L.PhoneInboundPowerWiFiOrChargingAbout(),
				L.PhoneInboundPowerAlways(),
				L.PhoneInboundPowerAlwaysAbout(),
				L.PhoneInboundPowerSleep(),
				L.PhoneInboundPowerSleepAbout(),
			} {
				if !tt.HasText(want) {
					t.Errorf("inbound power sheet (%s) missing %q", tc.name, want)
				}
			}

			// 5. Select "Always sleep when idle" -> policy persists and sheet closes.
			if err := tt.Click(L.PhoneInboundPowerSleep()); err != nil {
				t.Fatalf("tap sleep option (%s): %v", tc.name, err)
			}
			settle()
			if a.phone.vpn.pol.EffectiveInboundPower() != phonehost.InboundPowerSleep {
				t.Fatalf("policy after selecting sleep = %q, want %q", a.phone.vpn.pol.InboundPower, phonehost.InboundPowerSleep)
			}
			if !tt.HasText(L.PhonePowerReasonStandbyPolicySleep()) {
				t.Errorf("expected sleep policy standby reason after selecting sleep (%s)", tc.name)
			}
			assertCleanUI(t, tt)
		})
	}
}
