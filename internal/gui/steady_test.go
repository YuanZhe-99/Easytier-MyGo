package gui

import (
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// colorFar reports whether two pixels differ visibly.
func colorFar(x, y color.RGBA) bool {
	d := func(u, v uint8) int { return max(int(u)-int(v), int(v)-int(u)) }
	return d(x.R, y.R)+d(x.G, y.G)+d(x.B, y.B) > 30
}

// setPeer changes peer host of network n1 in the demo app and lets the view
// see the new frame.
func setPeer(a *App, host string, fn func(p *localapi.PeerInfo)) {
	a.update(func() {
		d := *a.details["n1"]
		d.Peers = append([]localapi.PeerInfo(nil), d.Peers...)
		for i := range d.Peers {
			if d.Peers[i].Hostname == host {
				fn(&d.Peers[i])
			}
		}
		a.details["n1"] = &d
	})
}

// TestToastAboveSettings: a message that comes while Settings is open
// shows above the sheet in its own color, not dimmed by the sheet's scrim
// or covered by it. Regression: the toast was drawn at the pane's foot,
// under the sheet that had asked for it ("EasyTier is up to date").
func TestToastAboveSettings(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	tt := ui.NewTester(a.view, 1100, 720)
	tt.Frame()
	const msg = "The disk is full"
	at := func() color.RGBA {
		t.Helper()
		r := find(t, tt, msg)
		// Inside the card, before the text: the card's own color.
		return tt.Image().RGBAAt(int(r.X)-6, int(r.Y+r.H/2))
	}

	a.update(func() { a.setToast(msg, true) })
	tt.Frame()
	plain := at()
	if plain.R < 150 || plain.R < plain.G+60 {
		t.Fatalf("the error toast is %v, want the danger color", plain)
	}
	a.update(func() { a.toast = "" })
	tt.Frame()

	a.openSettings(setGeneral)
	tt.Frame()
	a.update(func() { a.setToast(msg, true) })
	tt.Frame()
	if got := at(); colorFar(got, plain) {
		t.Fatalf("with Settings open the toast is %v, want %v as without it (dimmed or covered)", got, plain)
	}
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "toast-over-settings.png"))
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(f, tt.Image())
		f.Close()
	}
	// Clicks around the card reach the sheet.
	if err := tt.Click(L.NavTopTabs()); err != nil {
		t.Fatalf("the sheet under the toast's row: %v", err)
	}
	assertCleanUI(t, tt)
}

// TestTooltipsStayOpen: a tooltip on a top tab, on a peer and on its path
// chip stays open while new frames change the rates, the latency and the
// state it reads, and says what changed. Regression: those rows were made
// anew with every frame, several times a second, and their tooltips
// blinked.
func TestTooltipsStayOpen(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	a.prefs.NavLayout = navTop
	tt := ui.NewTester(a.view, 1200, 1400)
	tt.Frame()

	hover := func(label, tip string) {
		t.Helper()
		if err := tt.Hover(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		if !tt.HasText(tip) {
			t.Fatalf("hovering %q shows no %q", label, tip)
		}
	}

	// A top tab, as the network's rates change.
	hover("Home", "Home — "+L.StateConnected())
	for i := range 3 {
		a.update(func() {
			a.networks[0].RxRate += float64(i+1) * 4096
			a.networks[0].TxRate += 512
		})
		tt.Advance(300 * time.Millisecond)
		if !tt.HasText("Home — " + L.StateConnected()) {
			t.Fatalf("the tab's tooltip went with frame %d of rates", i+1)
		}
	}
	a.update(func() { a.networks[0].State = localapi.StateDegraded })
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Home — " + L.StateDegraded()) {
		t.Fatalf("the tab's tooltip does not follow the state: %q", tt.Texts())
	}
	a.update(func() { a.networks[0].State = localapi.StateConnected })
	tt.Frame()

	// A peer's path chip, as its latency changes.
	chip := L.PeerDirect() + " 12.5 ms"
	hover(chip, L.PeerPathLatency("12.5 ms"))
	for i, ms := range []float64{13.1, 14.8, 1234} {
		setPeer(a, "macbook-pro", func(p *localapi.PeerInfo) { p.LatencyMS = ms })
		tt.Advance(300 * time.Millisecond)
		if want := L.PeerPathLatency(formatLatency(ms)); !tt.HasText(want) {
			t.Fatalf("frame %d: the chip's tooltip shows no %q: %q", i+1, want, tt.Texts())
		}
	}
	assertCleanUI(t, tt)
}

// TestSteadyWidths: what changes as the network runs keeps its width, so
// that nothing beside it moves: the status pill as the state changes, the
// download rate as it grows, a peer's path chip as its latency and loss
// change, and the run mode's chip as the background service comes and goes.
func TestSteadyWidths(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	a.prefs.NavLayout = navTop
	tt := ui.NewTester(a.view, 1200, 1400)
	tt.Frame()
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "steady-top-tabs.png"))
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(f, tt.Image())
		f.Close()
	}

	same := func(what string, before, after ui.Rect) {
		t.Helper()
		if before.X != after.X || before.W != after.W {
			t.Errorf("%s moved or changed width: %+v → %+v", what, before, after)
		}
	}

	pill := find(t, tt, L.StateConnected())
	a.update(func() { a.networks[0].State = localapi.StateFailed })
	tt.Frame()
	same("the status pill", pill, find(t, tt, L.StateFailed()))
	a.update(func() { a.networks[0].State = localapi.StateConnected })
	tt.Frame()

	up := find(t, tt, L.TrafficUpload())
	a.update(func() { a.networks[0].RxRate = 1000 * 1024 * 1024 })
	tt.Frame()
	same("Upload beside a growing download rate", up, find(t, tt, L.TrafficUpload()))

	chip := find(t, tt, L.PeerDirect()+" 12.5 ms")
	setPeer(a, "macbook-pro", func(p *localapi.PeerInfo) { p.LatencyMS, p.LossRate = 1234, 0.25 })
	tt.Frame()
	same("the path chip", chip, find(t, tt, L.PeerDirect()+" 1.2 s"))
	if !tt.HasText("25%") {
		t.Error("the loss does not show")
	}

	// The slots' room is laid out, never read out.
	for _, n := range tt.AccessAll() {
		if n.Name == "0000 TB/s" || n.Name == "000.0 ms" {
			t.Errorf("assistive technology reads a slot's room %q", n.Name)
		}
	}

	run := find(t, tt, L.ModeFollowTitle())
	a.update(func() { a.connected = false })
	tt.Frame()
	same("the run mode's chip", run, find(t, tt, L.RunConnecting()))
}

// TestViewPeerPath: a peer's path chip carries the path in its light alone
// — green direct, orange relayed, red offline — with a short word, and
// the detail (hops, DERP region, latency, loss) in its tooltip.
func TestViewPeerPath(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	k := tok()
	tests := []struct {
		name     string
		p        localapi.PeerInfo
		ts       bool
		dot      style.Color
		word     string
		tipHas   []string
		tipLacks []string
	}{
		{"direct", localapi.PeerInfo{Direct: true, LatencyMS: 3.4}, false, k.good, L.PeerDirect(),
			[]string{L.PeerPathDirectHint(), L.PeerPathLatency("3.4 ms")}, []string{"loss"}},
		{"relayed", localapi.PeerInfo{Cost: 3, LatencyMS: 128.6, LossRate: 0.04}, false, k.warn, L.PeerPathRelay(),
			[]string{L.PeerPathRelayHint(3), L.PeerPathLoss("4%")}, nil},
		{"tailnet direct", localapi.PeerInfo{Direct: true, Tunnel: "direct"}, true, k.good, L.PeerDirect(),
			[]string{L.PeerPathDirectHint()}, []string{"Latency"}},
		{"DERP", localapi.PeerInfo{Tunnel: "derp-nyc"}, true, k.warn, L.PeerPathRelay(),
			[]string{L.PeerPathDERPHint("nyc")}, nil},
		{"peer relay", localapi.PeerInfo{Tunnel: "peer-relay"}, true, k.warn, L.PeerPathRelay(),
			[]string{L.PeerPathPeerRelayHint()}, nil},
		{"offline", localapi.PeerInfo{Offline: true, Tunnel: "derp-nyc"}, true, k.bad, L.PeerOffline(),
			[]string{L.PeerPathOfflineHint()}, nil},
		{"idle", localapi.PeerInfo{}, true, k.muted, L.PeerPathIdle(), []string{L.PeerPathIdleHint()}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := viewPeerPath(tc.p, tc.ts)
			if v.dot != tc.dot || v.word != tc.word {
				t.Errorf("light %v word %q, want %v %q", v.dot, v.word, tc.dot, tc.word)
			}
			for _, s := range tc.tipHas {
				if !strings.Contains(v.tip, s) {
					t.Errorf("tooltip %q lacks %q", v.tip, s)
				}
			}
			for _, s := range tc.tipLacks {
				if strings.Contains(v.tip, s) {
					t.Errorf("tooltip %q has %q", v.tip, s)
				}
			}
		})
	}
}

// TestFormatLatencyFitsRoom: every latency fits the slot latencyRoom
// makes: one decimal in milliseconds below a second, then seconds.
func TestFormatLatencyFitsRoom(t *testing.T) {
	for _, tc := range []struct {
		ms   float64
		want string
	}{
		{0, "–"}, {3.44, "3.4 ms"}, {128.6, "128.6 ms"}, {999.94, "999.9 ms"},
		{999.96, "1.0 s"}, {1234, "1.2 s"}, {99940, "99.9 s"}, {150000, "150 s"},
	} {
		if got := formatLatency(tc.ms); got != tc.want {
			t.Errorf("formatLatency(%v) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

// TestPathBadgeLayoutAndPreview verifies that peer path badges default to the
// single-line horizontal layout, render live previews in desktop and mobile
// Settings, switch immediately between Horizontal and Stacked with persistence
// in gui.json, and keep steady widths across latency updates in both layouts.
func TestPathBadgeLayoutAndPreview(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	t.Run("desktop", func(t *testing.T) {
		a := demoApp(t)
		tt := ui.NewTester(a.view, 1280, 1400)
		tt.Frame()
		tt.Frame()

		// Default layout is horizontal (single-line height pathChipH1).
		peerInline := find(t, tt, L.PeerDirect()+" 12.5 ms")
		if peerInline.H != pathChipH1 {
			t.Fatalf("default peer chip height = %v, want horizontal %v (%+v)", peerInline.H, pathChipH1, peerInline)
		}

		// Open Settings › General and verify live preview chips.
		a.openSettings(setGeneral)
		tt.Frame()
		tt.Frame()
		if !tt.HasText(L.PathBadgePreview()) {
			t.Fatal("Settings › General missing path badge preview label")
		}
		directPrevInline := find(t, tt, L.PeerDirect()+" 13.9 ms")
		relayPrevInline := find(t, tt, L.PeerPathRelay()+" 68.4 ms")
		if directPrevInline.H != pathChipH1 || relayPrevInline.H != pathChipH1 {
			t.Fatalf("preview inline heights = (%v, %v), want %v", directPrevInline.H, relayPrevInline.H, pathChipH1)
		}

		// Switch to Stacked in Settings and verify persistence + live preview update.
		if err := tt.Click(L.PathBadgeStacked()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		if got := loadPrefs().PathBadge; got != badgeStacked {
			t.Fatalf("gui.json PathBadge = %q, want %q", got, badgeStacked)
		}
		directPrevStacked := find(t, tt, L.PeerDirect()+" 13.9 ms")
		relayPrevStacked := find(t, tt, L.PeerPathRelay()+" 68.4 ms")
		if directPrevStacked.H != pathChipH || relayPrevStacked.H != pathChipH {
			t.Fatalf("preview stacked heights = (%v, %v), want %v", directPrevStacked.H, relayPrevStacked.H, pathChipH)
		}
		if directPrevStacked.W >= directPrevInline.W {
			t.Fatalf("stacked preview width %v should be narrower than horizontal width %v", directPrevStacked.W, directPrevInline.W)
		}

		// Close Settings and verify peer list switched to stacked and stays steady-width.
		a.update(func() { a.settingsOpen = false })
		tt.Frame()
		tt.Frame()
		peerStacked := find(t, tt, L.PeerDirect()+" 12.5 ms")
		if peerStacked.H != pathChipH || peerStacked.W >= peerInline.W {
			t.Fatalf("peer stacked chip = %+v, want height %v and width < %v", peerStacked, pathChipH, peerInline.W)
		}
		setPeer(a, "macbook-pro", func(p *localapi.PeerInfo) { p.LatencyMS = 1234 })
		tt.Frame()
		after := find(t, tt, L.PeerDirect()+" 1.2 s")
		if after.X != peerStacked.X || after.W != peerStacked.W {
			t.Fatalf("stacked peer chip shifted on latency update: %+v -> %+v", peerStacked, after)
		}

		// Switch back to Horizontal.
		a.openSettings(setGeneral)
		tt.Frame()
		if err := tt.Click(L.PathBadgeInline()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if got := loadPrefs().PathBadge; got != badgeInline {
			t.Fatalf("gui.json PathBadge = %q, want %q", got, badgeInline)
		}
		if r := find(t, tt, L.PeerDirect()+" 13.9 ms"); r.H != pathChipH1 {
			t.Fatalf("preview height after switching back to Horizontal = %v, want %v", r.H, pathChipH1)
		}
		assertCleanUI(t, tt)
	})

	t.Run("phone", func(t *testing.T) {
		a := demoApp(t)
		a.phone.force = true
		a.phone.tab = tabSettings
		tt := ui.NewTester(a.view, 412, 1800)
		tt.Frame()
		tt.Frame()
		if r := find(t, tt, L.PeerDirect()+" 13.9 ms"); r.H != pathChipH1 {
			t.Fatalf("phone preview default height = %v, want %v", r.H, pathChipH1)
		}
		if err := tt.Click(L.SettingsPathBadge()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click(L.PathBadgeStacked()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if got := loadPrefs().PathBadge; got != badgeStacked {
			t.Fatalf("phone gui.json PathBadge = %q, want %q", got, badgeStacked)
		}
		if r := find(t, tt, L.PeerDirect()+" 13.9 ms"); r.H != pathChipH {
			t.Fatalf("phone preview stacked height = %v, want %v", r.H, pathChipH)
		}
		assertCleanUI(t, tt)
	})
}
