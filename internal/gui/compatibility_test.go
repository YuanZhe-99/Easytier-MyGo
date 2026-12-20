package gui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// TestComputerHeadings checks that presentation preserves path ownership and distinguishes namesakes.
func TestComputerHeadings(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setComputers
	a.settings.NetworkMode, a.settings.NoBalance = localapi.ModeFusion, false
	computer := func(id, name, addr string) localapi.ComputerInfo {
		return localapi.ComputerInfo{ID: id, Name: name, Balanced: true, Paths: []localapi.ComputerPath{
			{Network: "n1", NetworkName: "Home", Addr: "10.0.0." + addr, Up: true, RTTMS: 4.2},
			{Network: "n2", NetworkName: "Work", Addr: "100.64.0." + addr, Up: true, RTTMS: 17},
		}}
	}
	list := []localapi.ComputerInfo{computer("a", "Mac-mini.local", "2"), computer("b", "MacBook-Pro.local", "3"), computer("c", "Razer Blade 14", "4")}
	a.compView = computersState{loaded: true, loadedAt: time.Now(), view: &localapi.Computers{Balance: localapi.BalanceOn, List: list}}
	tt := ui.NewTester(a.view, 1120, 1050)
	tt.Frame()
	assertCleanUI(t, tt)
	for _, title := range []string{"Mac mini", "MacBook Pro", "Razer Blade 14"} {
		if countText(tt, title) == 0 {
			t.Errorf("missing computer heading %q", title)
		}
	}
	finishCapture(t, tt, captureDirectory(t), "en-computer-headings", false)
	if list[1].Name != "MacBook-Pro.local" || list[1].ID != "b" || list[1].Paths[0].Addr != "10.0.0.3" {
		t.Fatal("showing a title mutated the daemon snapshot")
	}
}

// TestComputerNamesakes protects custom names and handles colliding virtual networks.
func TestComputerNamesakes(t *testing.T) {
	for _, tc := range []struct{ host, display, want string }{
		{"macbook-pro.LOCAL.", "", "MacBook Pro"}, {"mac-mini.local", "lab-Mac", "lab-Mac"},
		{"Alice's Mac.local", "", "Alice's Mac.local"}, {"Mac.office.local", "", "Mac.office.local"},
		{"studio__mac.local", "", "studio__mac.local"}, {"x--y.local", "", "x--y.local"},
		{"NAS.local", "小林的电脑", "小林的电脑"}, {"home.example.org", "", "home.example.org"},
		{"192.0.2.1", "", "192.0.2.1"}, {"", "atelier-1", "atelier-1"},
	} {
		if got := computerTitle(localapi.ComputerInfo{Name: tc.host, DisplayName: tc.display}); got != tc.want {
			t.Errorf("%q (%q) displayed as %q, want %q", tc.host, tc.display, got, tc.want)
		}
	}
	list := []localapi.ComputerInfo{
		{ID: "a", Name: "Mac-mini.local", Paths: []localapi.ComputerPath{{Addr: "10.0.0.1"}}},
		{ID: "b", DisplayName: "Mac mini", Paths: []localapi.ComputerPath{{Addr: "10.0.0.2"}}},
		{ID: "c", Name: "macmini", Paths: []localapi.ComputerPath{{Addr: "10.0.0.2"}}},
		{ID: "d", Paths: []localapi.ComputerPath{{Addr: "10.0.0.4"}}},
	}
	got := computerTitles(list)
	if got[0] != "Mac mini · 10.0.0.1" || got[1] != "Mac mini · 10.0.0.2" || got[2] == got[1] || got[3] != "10.0.0.4" {
		t.Fatal(got)
	}
}

// TestTailscaleInterfaceView exercises installed, available and legacy update metadata together.
func TestTailscaleInterfaceView(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ja"} {
		i18n.SetLocaleFunc(func() string { return lang })
		a := demoApp(t)
		demoTailscale(a)
		a.settingsOpen, a.settingsAt = true, setTailscale
		a.tsView.sysAt = time.Now()
		a.updView.loaded, a.updView.loadedAt = true, time.Now()
		a.tsView.cores[0].Tested = new(true) // A version 2 daemon from before 0.7.0.
		a.tsView.cores = append(a.tsView.cores, localapi.CoreInfo{Tag: "1.108.2", Engine: engineTailscale, Source: "official"})
		a.updView.list = []localapi.CoreUpdateStatus{{Engine: engineTailscale, Installed: "1.108.2", InstalledAt: time.Now(), Untested: true}}
		tt := ui.NewTester(a.view, 1120, 1260)
		tt.Frame()
		assertCleanUI(t, tt)
		all := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(all, "LocalAPI v0") || !strings.Contains(all, localapi.TailscaleContract().Reference) ||
			countText(tt, L.CoreTested()) != 0 || countText(tt, L.CoreUntested()) != 0 {
			t.Errorf("%s: expected adapter contract instead of per-release badges", lang)
		}
		finishCapture(t, tt, captureDirectory(t), lang+"-tailscale-api", false)
	}
}

// firstInstallDaemon serves a mix of old and new release metadata without downloading a core.
type firstInstallDaemon struct {
	shutdownHandler
	installed chan string
}

// Handle records the version the GUI actually asks the daemon to install.
func (d *firstInstallDaemon) Handle(_ context.Context, req localapi.Request, _ localapi.Access) localapi.Response {
	switch req.Type {
	case localapi.RequestCores:
		return localapi.Response{OK: true}
	case localapi.RequestReleases:
		var r localapi.Response
		if err := json.Unmarshal([]byte(`{"ok":true,"releases":[{"tag":"1.111.0","prerelease":true},{"tag":"1.110.0","not_built":true},{"tag":"1.104.7","tested":true},{"tag":"1.108.10"},{"tag":"1.108.9"}]}`), &r); err != nil {
			return localapi.Fail("", "%v", err)
		}
		return r
	case localapi.RequestCoreInstall:
		d.installed <- req.Tag
		return localapi.Response{OK: true}
	}
	return localapi.Fail("", "unexpected request")
}

// TestTailscaleFirstInstall chooses the newest downloadable stable version even with an older daemon.
func TestTailscaleFirstInstall(t *testing.T) {
	sock := testUserSocket(t)
	ln, err := localapi.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	h := &firstInstallDaemon{installed: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- localapi.ServeWith(ctx, ln, h, testAuthorizer()) }()
	defer func() { cancel(); <-done }()
	a := demoApp(t)
	a.ctx = ctx
	if err := a.installTailscaleIfNone(localapi.NewClient(sock)); err != nil {
		t.Fatal(err)
	}
	select {
	case tag := <-h.installed:
		if tag != "1.108.10" {
			t.Fatalf("installed %q, want newest downloadable stable", tag)
		}
	default:
		t.Fatal("no installation requested")
	}
}
