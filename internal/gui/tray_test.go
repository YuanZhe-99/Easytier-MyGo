package gui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	sharedtray "github.com/YuanZhe-99/MyGo-UI/tray"
)

func decodePNGImage(t *testing.T, data []byte) *image.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA))
		}
	}
	return out
}

func maxAlpha(img *image.NRGBA) uint8 {
	var best uint8
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] > best {
			best = img.Pix[i]
		}
	}
	return best
}

func makeTestPNG(w, h int, fill color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestRenderTrayIcons(t *testing.T) {
	customFill := color.NRGBA{0x12, 0xab, 0x56, 0xff}
	customPNG := makeTestPNG(64, 64, customFill)

	for _, tc := range []struct {
		name         string
		style        string
		custom       []byte
		tpl          bool
		dark         bool
		wantTpl      bool
		wantRGB      *color.NRGBA // non-nil when every visible pixel must match this RGB
		wantFallback bool
	}{
		{"color light", TrayIconColor, nil, false, false, false, nil, false},
		{"color dark", "", nil, false, true, false, nil, false},
		{"monochrome light", TrayIconMonochrome, nil, false, false, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"monochrome dark", TrayIconMonochrome, nil, false, true, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"white light", TrayIconWhite, nil, false, false, false, &color.NRGBA{0xff, 0xff, 0xff, 0}, false},
		{"white dark", TrayIconWhite, nil, false, true, false, &color.NRGBA{0xff, 0xff, 0xff, 0}, false},
		{"custom colored", TrayIconCustom, customPNG, false, false, false, &customFill, false},
		{"custom template", TrayIconCustom, customPNG, true, true, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"custom empty fallback", TrayIconCustom, nil, true, false, false, nil, true},
		{"custom corrupt fallback", TrayIconCustom, []byte("not-a-png"), false, false, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := renderTrayIcons(tc.style, tc.custom, tc.tpl, tc.dark)
			if set.Template != tc.wantTpl {
				t.Fatalf("template = %v, want %v", set.Template, tc.wantTpl)
			}
			for _, st := range []trayState{trayOff, trayOn, trayWarn} {
				if len(set.Icons[st]) == 0 {
					t.Fatalf("missing icon bytes for state %d", st)
				}
			}
			off := decodePNGImage(t, set.Icons[trayOff])
			on := decodePNGImage(t, set.Icons[trayOn])
			warn := decodePNGImage(t, set.Icons[trayWarn])

			if tc.wantRGB != nil {
				for _, img := range []*image.NRGBA{off, on} {
					for i := 0; i < len(img.Pix); i += 4 {
						if img.Pix[i+3] == 0 {
							continue
						}
						if img.Pix[i] != tc.wantRGB.R || img.Pix[i+1] != tc.wantRGB.G || img.Pix[i+2] != tc.wantRGB.B {
							t.Fatalf("pixel RGB = (%d,%d,%d), want (%d,%d,%d)", img.Pix[i], img.Pix[i+1], img.Pix[i+2], tc.wantRGB.R, tc.wantRGB.G, tc.wantRGB.B)
						}
					}
				}
				if maxAlpha(off) >= maxAlpha(on) {
					t.Fatalf("off alpha %d not dimmed below on alpha %d", maxAlpha(off), maxAlpha(on))
				}
			}
			if bytes.Equal(set.Icons[trayOn], set.Icons[trayWarn]) {
				t.Fatalf("warn icon did not render badge over on icon")
			}
			if tc.style == TrayIconCustom && !tc.tpl && !tc.wantFallback {
				// Bottom-right corner of warn icon carries the red warning dot.
				b := warn.Bounds()
				r := max(b.Dx()/4, 3)
				dot := warn.NRGBAAt(b.Max.X-r-1, b.Max.Y-r-1)
				if dot != (color.NRGBA{0xe5, 0x3e, 0x3e, 0xff}) {
					t.Fatalf("custom warn dot = %+v, want red", dot)
				}
			}
			if tc.wantFallback {
				ref := renderTrayIcons(TrayIconColor, nil, false, tc.dark)
				if !bytes.Equal(set.Icons[trayOn], ref.Icons[trayOn]) {
					t.Fatalf("expected fallback to color tray icon")
				}
			}
		})
	}
}

func TestNormalizeCustomIcon(t *testing.T) {
	// Wide PNG (120x60) -> centered 64x32 inside 64x64 with transparent top/bottom bands.
	wide := makeTestPNG(120, 60, color.NRGBA{0x20, 0x80, 0xf0, 0xff})
	normWide, err := normalizeCustomIcon(wide)
	if err != nil {
		t.Fatalf("normalize wide png: %v", err)
	}
	imgWide := decodePNGImage(t, normWide)
	if imgWide.Bounds().Dx() != customIconSize || imgWide.Bounds().Dy() != customIconSize {
		t.Fatalf("bounds = %v, want %dx%d", imgWide.Bounds(), customIconSize, customIconSize)
	}
	if a := imgWide.NRGBAAt(32, 0).A; a != 0 {
		t.Fatalf("top margin alpha = %d, want 0", a)
	}
	if px := imgWide.NRGBAAt(32, 32); px.A != 255 || px.B < 200 {
		t.Fatalf("center pixel = %+v, want opaque blue", px)
	}

	// Tall JPEG (30x90) -> centered 21x64 inside 64x64 with transparent left/right bands.
	srcTall := image.NewRGBA(image.Rect(0, 0, 30, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 30; x++ {
			srcTall.SetRGBA(x, y, color.RGBA{220, 40, 40, 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, srcTall, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	normTall, err := normalizeCustomIcon(jpgBuf.Bytes())
	if err != nil {
		t.Fatalf("normalize tall jpeg: %v", err)
	}
	imgTall := decodePNGImage(t, normTall)
	if a := imgTall.NRGBAAt(0, 32).A; a != 0 {
		t.Fatalf("left margin alpha = %d, want 0", a)
	}
	if px := imgTall.NRGBAAt(32, 32); px.A != 255 || px.R < 180 {
		t.Fatalf("center pixel = %+v, want opaque red", px)
	}

	// Invalid / empty inputs are rejected.
	for _, bad := range [][]byte{nil, {}, []byte("not an image")} {
		if _, err := normalizeCustomIcon(bad); err == nil {
			t.Fatalf("expected error for invalid image %q", bad)
		}
	}
}

func TestSaveLoadRemoveCustomTrayIcon(t *testing.T) {
	isolateConfig(t)

	srcFile := t.TempDir() + "/icon.png"
	if err := os.WriteFile(srcFile, makeTestPNG(16, 16, color.NRGBA{0xff, 0xff, 0xff, 0xff}), 0o600); err != nil {
		t.Fatal(err)
	}
	saved, err := saveCustomTrayIcon(srcFile)
	if err != nil {
		t.Fatalf("saveCustomTrayIcon: %v", err)
	}
	if _, err := ui.DecodeBitmap(saved); err != nil {
		t.Fatalf("ui.DecodeBitmap: %v", err)
	}
	loaded := loadCustomTrayIcon()
	if !bytes.Equal(loaded, saved) {
		t.Fatalf("loaded custom icon differs from saved bytes")
	}
	if err := removeCustomTrayIcon(); err != nil {
		t.Fatalf("removeCustomTrayIcon: %v", err)
	}
	if got := loadCustomTrayIcon(); len(got) != 0 {
		t.Fatalf("expected empty custom icon after remove, got %d bytes", len(got))
	}
}

// TestTrayClickRouter verifies single-click quick-panel toggle, double-click
// main-window focus (with zero panel flash), macOS popover dismissal
// handling, and right-click cancellation.
func TestTrayClickRouter(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var pending func()
	open := false
	opens, closes, focuses := 0, 0, 0

	r := sharedtray.NewScheduledRouter(
		func() { open = true; opens++ }, func() { open = false; closes++ }, func() { focuses++ }, func() bool { return open }, func() time.Time { return now },
		func(_ time.Duration, fn func()) func() { pending = fn; return func() { pending = nil } },
	)
	fireTimer := func() {
		if pending != nil {
			fn := pending
			pending = nil
			fn()
		}
	}

	// 1. Single click while closed opens the quick panel once the window elapses.
	r.Click()
	if open || opens != 0 || pending == nil {
		t.Fatalf("after click 1: open=%v opens=%d pending=%v", open, opens, pending != nil)
	}
	now = now.Add(300 * time.Millisecond)
	fireTimer()
	if !open || opens != 1 || focuses != 0 {
		t.Fatalf("after single-click timer: open=%v opens=%d focuses=%d", open, opens, focuses)
	}

	// 2. Single click while open closes the panel immediately.
	r.Click()
	if open || closes != 1 || pending != nil {
		t.Fatalf("click while open: open=%v closes=%d pending=%v", open, closes, pending != nil)
	}

	// 3. Double click while closed opens the main window without flashing the panel.
	now = now.Add(time.Second)
	r.Click()
	now = now.Add(120 * time.Millisecond)
	r.Click()
	fireTimer() // must be cancelled
	if open || opens != 1 || focuses != 1 {
		t.Fatalf("double-click while closed: open=%v opens=%d focuses=%d", open, opens, focuses)
	}

	// 4. Double click while panel is open closes it on click 1 and focuses on click 2.
	now = now.Add(time.Second)
	r.Click()
	now = now.Add(300 * time.Millisecond)
	fireTimer()
	if !open {
		t.Fatal("expected panel open")
	}
	r.Click() // closes panel
	now = now.Add(100 * time.Millisecond)
	r.Click() // within window -> focuses main window
	if open || focuses != 2 {
		t.Fatalf("double-click while open: open=%v focuses=%d", open, focuses)
	}

	// 5. macOS Popover dismissal followed by click within window focuses main window.
	now = now.Add(time.Second)
	open = false
	r.PanelClosed()
	now = now.Add(100 * time.Millisecond)
	r.Click()
	if open || focuses != 3 {
		t.Fatalf("popover close + click: open=%v focuses=%d", open, focuses)
	}

	// 6. Right click cancels any pending timer and closes an open panel.
	now = now.Add(time.Second)
	r.Click()
	if pending == nil {
		t.Fatal("expected pending timer")
	}
	r.RightClick()
	if pending != nil {
		t.Fatal("right click did not cancel pending timer")
	}

	// A blocked event loop can deliver both clicks before the first timer.
	now = now.Add(time.Second)
	r.Click()
	stale := pending
	now = now.Add(400 * time.Millisecond)
	r.Click()
	stale()
	if focuses != 3 || open {
		t.Fatalf("two separate clicks focused the main window or left the panel open: focus=%d open=%v", focuses, open)
	}
}

// TestTrayPanelRender renders the desktop tray quick panel across connected,
// Fusion proxy, exit-node, empty, and stale states, verifying zero reactive
// violations and writing light/dark screenshots when SCREENSHOT_DIR is set.
func TestTrayPanelRender(t *testing.T) {
	a := demoApp(t)
	demoTailscale(a)
	a.networks[0].ExitNode = &localapi.ExitNodeStatus{State: localapi.ExitNodeActive, ActiveHostname: "tokyo-exit", ActiveIP: "10.144.9.1"}
	a.info.Fusion = &localapi.FusionStatus{
		Active:    true,
		Mode:      localapi.ModeFusion,
		Ingress:   "proxy",
		ProxyAddr: "127.0.0.1:10808",
	}

	tt := ui.NewTester(a.trayPanelView, trayPanelW, 440)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{appTitle, "Home", "Office lab", "Work tailnet", "127.0.0.1:10808", L.TrayOpenWindow(), L.TrayDisconnectAll(), L.CloseQuit()} {
		if !tt.HasText(want) {
			t.Errorf("tray panel missing %q", want)
		}
	}
	assertCleanUI(t, tt)

	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		save := func(name string, img image.Image) {
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, img)
				f.Close()
			}
		}
		save("tray-panel-light.png", tt.Image())
		ttDark := ui.NewTester(a.trayPanelView, trayPanelW, 440)
		ttDark.SetDark(true)
		ttDark.Frame()
		ttDark.Frame()
		assertCleanUI(t, ttDark)
		save("tray-panel-dark.png", ttDark.Image())
	}

	// Empty state offers Add network.
	aEmpty := demoApp(t)
	aEmpty.networks = nil
	ttEmpty := ui.NewTester(aEmpty.trayPanelView, trayPanelW, 260)
	ttEmpty.Frame()
	ttEmpty.Frame()
	if !ttEmpty.HasText(L.EmptyTitle()) || !ttEmpty.HasText(L.ActionAddNetwork()) {
		t.Errorf("empty tray panel missing empty title or Add network")
	}
	assertCleanUI(t, ttEmpty)

	// Stale state must never show connected rates or green network IPs as current.
	aStale := demoApp(t)
	aStale.lastPush = time.Now().Add(-time.Minute)
	ttStale := ui.NewTester(aStale.trayPanelView, trayPanelW, 360)
	ttStale.Frame()
	ttStale.Frame()
	if !ttStale.HasText(L.NoDataTitle()) {
		t.Errorf("stale tray panel did not show stale title %q", L.NoDataTitle())
	}
	assertCleanUI(t, ttStale)
}

// TestTrayPanelPreservesMainWindowSignals verifies that opening and closing the
// desktop tray quick panel never overwrites or clears the main window's signal
// tree. Regression: trayPanelView called initSignals(), overwriting App.sig and
// clearing it to nil when the flyout closed, leaving every button and toast in
// the main window unresponsive forever.
func TestTrayPanelPreservesMainWindowSignals(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	a := demoApp(t)
	a.prefs.NavLayout = navTop
	mainTT := ui.NewTester(a.view, 1100, 720)
	defer mainTT.Close()
	mainTT.Frame()

	// Show a toast in the main window (e.g. after updating helper or renewing cert).
	a.update(func() { a.setToast(L.ToastCertRenewed(), false) })
	mainTT.Frame()
	if !mainTT.HasText(L.ToastCertRenewed()) {
		t.Fatalf("main window missing initial toast %q", L.ToastCertRenewed())
	}

	// Open the tray quick panel in a separate flyout context while main is mounted.
	trayTT := ui.NewTester(a.trayPanelView, trayPanelW, 440)
	trayTT.Frame()
	trayTT.Frame()
	if !trayTT.HasText("Home") {
		t.Fatalf("tray panel missing network Home")
	}

	// Live updates reach both the main window and the open tray panel.
	a.update(func() {
		a.networks = append(a.networks, localapi.NetworkStatus{
			ID: "n-live", Name: "Live Net", Run: true, State: localapi.StateConnected, VirtualIPv4: "10.99.0.1/24",
		})
	})
	mainTT.Frame()
	trayTT.Frame()
	if !mainTT.HasText("Live Net") {
		t.Fatalf("main window did not receive live update while tray panel open")
	}
	if !trayTT.HasText("Live Net") {
		t.Fatalf("tray panel did not receive live update")
	}
	assertCleanUI(t, trayTT)

	// Close the tray quick panel; the main window's signals must remain attached.
	trayTT.Close()
	a.mu.Lock()
	sigAlive := a.sig != nil && a.uiCtx != nil
	trayCount := len(a.traySigs.Snapshot())
	a.mu.Unlock()
	if !sigAlive || trayCount != 0 {
		t.Fatalf("after tray panel close: sigAlive=%v trayCount=%d, want true and 0", sigAlive, trayCount)
	}

	// Dismissing the toast and clicking buttons in the main window must respond.
	if err := mainTT.Click(L.ActionDismiss()); err != nil {
		t.Fatalf("click Dismiss after tray panel close: %v", err)
	}
	mainTT.Frame()
	if mainTT.HasText(L.ToastCertRenewed()) {
		t.Fatalf("toast stayed stuck after clicking Dismiss")
	}
	if err := mainTT.Click(L.PageSettings()); err != nil {
		t.Fatalf("click Settings after tray panel close: %v", err)
	}
	mainTT.Frame()
	if !mainTT.HasText(L.SettingsGeneral()) {
		t.Fatalf("Settings sheet did not open after tray panel close")
	}
	mainTT.Key(0, ui.KeyEscape)
	mainTT.Frame()

	// Reopening after hide→tray-panel-open/close→show must clear expired toasts
	// and keep the main window responsive.
	a.update(func() { a.setToast(L.ToastHelperUpdated(), false) })
	mainTT.Frame()
	if !mainTT.HasText(L.ToastHelperUpdated()) {
		t.Fatalf("missing helper updated toast")
	}
	a.SetVisible(false)
	mainTT.Advance(6 * time.Second)
	trayTT2 := ui.NewTester(a.trayPanelView, trayPanelW, 440)
	trayTT2.Frame()
	assertCleanUI(t, trayTT2)
	trayTT2.Close()
	a.SetVisible(true)
	mainTT.Frame()
	if mainTT.HasText(L.ToastHelperUpdated()) {
		t.Fatalf("expired toast stayed frozen after hide -> tray panel -> show")
	}
	if err := mainTT.Click(L.PageLogs()); err != nil {
		t.Fatalf("click Activity after hide -> tray panel -> show: %v", err)
	}
	mainTT.Frame()
	if !mainTT.HasText(L.ActionExportDiagnostics()) {
		t.Fatalf("Activity page did not open after hide -> tray panel -> show")
	}
	assertCleanUI(t, mainTT)
}
