package gui

import (
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/helper"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/systs"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/MyGo-UI/uitest"
)

// isolateConfig points os.UserConfigDir, and so gui.json and the custom
// tray icon, at a folder of the test's own on every system: XDG_CONFIG_HOME
// on Linux, HOME on macOS, AppData on Windows. It fails the test when
// prefsPath still leads elsewhere, so that no test overwrites the real
// preferences of the person running it (regression: on Windows the tests
// set only HOME and XDG_CONFIG_HOME and rewrote %AppData%'s gui.json).
func isolateConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("AppData", dir)
	if !strings.HasPrefix(prefsPath(), dir) {
		t.Fatalf("gui.json at %s, outside the test's folder %s", prefsPath(), dir)
	}
}

// demoApp is an App with the state a connected daemon would push: one
// connected network with traffic and peers, one stopped.
func demoApp(t *testing.T) *App {
	isolateConfig(t)
	a := New()
	a.prefs.Mode = ModeHelper
	a.page = pageNetwork
	a.connected, a.lastPush = true, time.Now()
	a.info.NodeID = "e4a91c087b3d2f10"
	a.info.AppAssistant = &localapi.AppAssistantStatus{
		Enabled:   true,
		Ready:     true,
		Dataplane: localapi.DataplaneTUN,
	}
	now := time.Now()
	a.networks = []localapi.NetworkStatus{
		{ID: "n1", Name: "Home", Run: true, State: localapi.StateConnected, Level: health.LevelHealthy,
			NetworkName: "family-net", VirtualIPv4: "10.144.144.2/24", PeerCount: 3, NATType: "Symmetric",
			CoreVersion: "2.7.1-0d9c52b1", StartedAt: now.Add(-95 * time.Minute), RxRate: 312 * 1024, TxRate: 48 * 1024},
		{ID: "n2", Name: "Office lab", State: localapi.StateStopped, NetworkName: "lab", NoTUN: true},
	}
	var pts []localapi.TrafficPoint
	for i := 0; i < 300; i++ {
		ts := now.Add(time.Duration(i-299) * time.Second)
		gapPt := i > 120 && i < 128
		rx := 200*1024 + 150*1024*math.Sin(float64(i)/17) + float64(i%7)*9000
		tx := 40*1024 + 25*1024*math.Cos(float64(i)/11)
		pts = append(pts, localapi.TrafficPoint{Seq: uint64(i + 1), Time: ts, Rx: rx, Tx: tx, Gap: gapPt})
	}
	a.traffic["n1"] = pts
	a.selected = "n1"
	a.expanded["/nas/10.144.144.1/24"] = true
	a.coreUpdate = "v2.7.2"
	a.details["n1"] = &localapi.NetworkDetail{Peers: []localapi.PeerInfo{
		{Hostname: "Windows-Dev-Kit", IPv4: "10.144.144.2/24", Local: true, NATType: "Symmetric"},
		{Hostname: "nas", IPv4: "10.144.144.1/24", Direct: true, Cost: 1, LatencyMS: 3.4, Tunnel: "udp", NATType: "FullCone", Version: "2.6.4",
			Conns: []localapi.ConnInfo{{Tunnel: "udp", Local: "udp://192.0.2.10:11010", Remote: "udp://198.51.100.7:11010", LatencyMS: 3.4, RxBytes: 48 << 20, TxBytes: 9 << 20},
				{Tunnel: "tcp", Local: "tcp://192.0.2.10:51234", Remote: "tcp://198.51.100.7:11010", LatencyMS: 5.1, LossRate: 0.03, RxBytes: 2 << 20, TxBytes: 1 << 20}}},
		{Hostname: "phone", IPv4: "10.144.144.7/24", Direct: false, Cost: 2, LatencyMS: 128.6, LossRate: 0.04, NATType: "Symmetric", Version: "2.6.4"},
		{Hostname: "macbook-pro", IPv4: "10.144.144.5/24", Direct: true, Cost: 1, LatencyMS: 12.5, Tunnel: "udp", NATType: "PortRestricted", Version: "2.6.4"},
		{Hostname: "Intel-NUC8i5BEH", IPv4: "10.144.144.9/24", Direct: true, Cost: 1, LatencyMS: 231, Tunnel: "tcp", NATType: "OpenInternet", Version: "2.7.1"},
	}}
	a.certsView = certsState{loaded: true, loadedAt: now, status: demoCerts(now)}
	a.dnsView = dnsState{loaded: true, loadedAt: now}
	a.dnsView.setStatus(demoDNS(now))
	a.events = []health.Event{
		{Time: now.Add(-90 * time.Minute), Component: health.Component{Kind: health.KindInstance, ID: "n1"}, Kind: health.EventLevelChanged, To: health.LevelHealthy},
		{Time: now.Add(-30 * time.Minute), Component: health.Component{Kind: health.KindCore, ID: "n1"}, Kind: health.EventLevelChanged, To: health.LevelFailed, Reason: "process-exited"},
		{Time: now.Add(-29 * time.Minute), Component: health.Component{Kind: health.KindCore, ID: "n1"}, Kind: health.EventRecoveryFinished},
	}
	return a
}

// demoCerts is the certificate state of a daemon with a CA this computer
// does not trust yet and three certificates: current, waiting for its
// network, and one whose command after renewal failed.
func demoCerts(now time.Time) *certmanager.Status {
	dir := "/home/me/.local/state/easytier-mygo/certs"
	until := now.AddDate(0, 0, 83)
	return &certmanager.Status{
		CA: &certmanager.CAStatus{Name: "Home CA", NotAfter: now.AddDate(10, 0, 0), Usable: true, Path: dir + "/ca.crt"},
		Trust: certmanager.TrustStatus{Supported: true, Store: "linux-debian",
			InstallCommand: "sudo install -m 0644 " + dir + "/ca.crt /usr/local/share/ca-certificates/easytier-mygo-ca-1cb9f544.crt && sudo update-ca-certificates"},
		Jobs: []certmanager.JobStatus{
			{Job: certmanager.Job{ID: "web", Name: "Web server", Network: "n1", DNSNames: []string{"*.laptop.et.net"}},
				Phase: certmanager.PhaseOK, Dir: "/srv/certs/web",
				Cert:     &certmanager.LeafStatus{SANs: certmanager.SANs{DNS: []string{"*.laptop.et.net", "laptop", "laptop.et.net"}, IPs: []string{"10.144.144.2"}}, NotAfter: until},
				JobState: certmanager.JobState{LastIssued: now.AddDate(0, 0, -7), LastCheck: now, Hook: &certmanager.HookResult{OK: true}}},
			{Job: certmanager.Job{ID: "lab", Network: "n2"}, Phase: certmanager.PhaseWaiting, Dir: dir + "/out/lab",
				JobState: certmanager.JobState{LastCheck: now}},
			{Job: certmanager.Job{ID: "nas", Name: "NAS", IPs: []string{"192.168.1.20"}, Hook: certmanager.Hook{Enabled: true, Command: "docker restart caddy"}},
				Phase: certmanager.PhaseOK, Dir: "/srv/certs/nas", HookWarning: true,
				Cert: &certmanager.LeafStatus{SANs: certmanager.SANs{IPs: []string{"192.168.1.20"}}, NotAfter: until},
				JobState: certmanager.JobState{LastCheck: now, Hook: &certmanager.HookResult{ExitCode: 1, PermissionDenied: true, Error: "exit status 1",
					Output: "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock"}}},
		},
	}
}

// demoDNS is MyGo DNS answering one network (with its older et.net names)
// on systemd-resolved, with a duplicated name, a forwarding rule and a
// recent query.
func demoDNS(now time.Time) *dnsmanager.Status {
	return &dnsmanager.Status{
		Settings: dnsmanager.Settings{Rules: []dnsmanager.ForwardRule{{Suffix: "corp.example", Servers: []string{"10.8.0.53"}}},
			Aliases: map[string]string{"files.mygo.internal": "nas.home.mygo.internal"}},
		State: dnsmanager.StateActive, System: "systemd-resolved", Listen: "169.254.53.53:53",
		Zones:           []string{"mygo.internal", "et.net", "144.144.10.in-addr.arpa"},
		Upstreams:       []string{"192.168.1.1:53"},
		SystemUpstreams: []string{"192.168.1.1:53"},
		UpstreamStates:  []dnsmanager.UpstreamState{{Kind: dnsmanager.UpstreamSystem}},
		ExitCandidates: []dnsmanager.DNSExitCandidate{
			{Network: "n1", NetworkName: "Home", Engine: "easytier", Node: "10.144.144.1", Hostname: "nas", Addr: "10.144.144.1", Online: true, Selectable: true},
		},
		Networks:  []dnsmanager.NetworkInfo{{ID: "n1", Title: "Home", Zone: "home.mygo.internal", LegacyZone: "et.net", Records: 8}},
		Records:   []dnsmanager.Record{{Name: "nas.home.mygo.internal", Addrs: []string{"10.144.144.1"}, Network: "n1", Host: "nas"}},
		Conflicts: []dnsmanager.Conflict{{Name: "pc.et.net", Networks: []string{"n1", "n1"}, Hosts: []string{"pc", "PC"}, Legacy: true}},
		Recent:    []dnsmanager.QueryLog{{Time: now, Name: "nas.home.mygo.internal", Type: "A", Rule: dnsmanager.RuleNetwork, Network: "n1", RCode: "ok"}},
	}
}

// tsDemoDoc is a Tailscale network's document as the editor shows it.
const tsDemoDoc = "mode = \"userspace\"\nhostname = \"laptop\"\nport = 0\nsocks5 = \"127.0.0.1:1055\"\nhttp_proxy = \"\"\naccept_routes = true\nadvertise_routes = [\"192.168.1.0/24\"]\nadvertise_exit_node = false\nshields_up = false\ncontrol_url = \"\"\n"

// demoTailscale adds a signed-in, proxy-only Tailscale network ("n3") with
// peers reached directly, through a peer relay and through DERP, and
// selects it.
func demoTailscale(a *App) {
	now := time.Now()
	expiry := now.AddDate(0, 0, 12)
	a.networks = append(a.networks, localapi.NetworkStatus{ID: "n3", Name: "Work tailnet", Engine: engineTailscale, Run: true,
		State: localapi.StateConnected, Level: health.LevelHealthy, NetworkName: "example-corp.ts.net", Hostname: "laptop",
		VirtualIPv4: "100.101.102.103/32", PeerCount: 4, NoTUN: true, CoreVersion: "1.106.3", CoreRelease: "1.106.3",
		StartedAt: now.Add(-3 * time.Hour),
		Tailscale: &localapi.TailscaleAccount{State: "Running", LoginName: "alex@example.com", DisplayName: "Alex",
			Tailnet: "example-corp.ts.net", NodeName: "laptop.example-corp.ts.net", CertDomain: "laptop.example-corp.ts.net", KeyExpiry: &expiry}})
	a.details["n3"] = &localapi.NetworkDetail{Peers: []localapi.PeerInfo{
		{Hostname: "laptop", IPv4: "100.101.102.103/32", Local: true, OS: "linux", NodeName: "laptop.example-corp.ts.net"},
		{Hostname: "build-server", IPv4: "100.64.0.7/32", Direct: true, Tunnel: "direct", LatencyMS: 4.2, OS: "linux",
			NodeName: "build-server.example-corp.ts.net", NodeID: "nBS1", ExitOption: true},
		{Hostname: "alex-phone", IPv4: "100.64.0.9/32", Tunnel: "derp-fra", LatencyMS: 41, OS: "iOS", NodeName: "alex-phone.example-corp.ts.net"},
		{Hostname: "office-nas", IPv4: "100.64.0.12/32", Tunnel: "peer-relay", LatencyMS: 18, OS: "linux",
			NodeName: "office-nas.example-corp.ts.net", Subnets: []string{"10.20.0.0/16"}},
		{Hostname: "old-mac", IPv4: "100.64.0.20/32", Offline: true, OS: "macOS", NodeName: "old-mac.example-corp.ts.net"},
	}}
	a.selected = "n3"
	a.tsView = tsState{loaded: true, checked: true,
		cores:    []localapi.CoreInfo{{Engine: engineTailscale, Tag: "1.106.3", Source: "official", InUse: true}},
		releases: []localapi.ReleaseInfo{{Engine: engineTailscale, Tag: "1.106.3", Installed: true}, {Engine: engineTailscale, Tag: "1.104.7"}}}
	a.exitView = exitState{loaded: true, loadedAt: now, page: &localapi.ExitPage{
		Choice: localapi.ExitChoice{Network: "n1", Node: "10.144.144.1", Name: "nas"},
		Candidates: []localapi.ExitCandidate{
			{Network: "n1", NetworkName: "Home", Engine: "easytier", Hostname: "10.144.144.1", Online: true, Capability: "list", Selectable: true},
			{Network: "n1", NetworkName: "Home", Engine: "easytier", Node: "10.144.144.1", Hostname: "nas", Addr: "10.144.144.1",
				Online: true, Capability: "unknown", Selectable: true, Chosen: true, Active: true},
			{Network: "n3", NetworkName: "Work tailnet", Engine: engineTailscale, Node: "nBS1", Hostname: "build-server",
				Addr: "100.64.0.7", Online: true, Capability: "offered", Reason: "proxy-only"},
		}}}
}

// tourPage shows the first-run tour at a step, with the computer of a
// system in its illustrations.
func tourPage(tr tour, goos string) func(a *App) {
	return func(a *App) {
		artPlatform = goos
		a.page, a.prefs.Mode = pageWelcome, ModeUnset
		a.tour = &tr
	}
}

// TestViewsRender renders every page in each language and theme; it fails
// on a panic. With SCREENSHOT_DIR set it writes PNGs for review.
func TestViewsRender(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	defer func(goos string) { artPlatform = goos }(artPlatform)
	own := ownWindowButtons
	defer func() { ownWindowButtons = own }()
	dir := captureDirectory(t)
	pages := map[string]func(a *App){
		"network":         func(a *App) {},
		"network-stacked": func(a *App) { a.prefs.PathBadge = badgeStacked },
		"stopped": func(a *App) {
			a.selected = "n2"
			a.summaries["n2"] = summaryOf("dhcp = true\nlisteners = [\"tcp://0.0.0.0:11010\"]\n\n[network_identity]\nnetwork_name = \"lab\"\n\n[[peer]]\nuri = \"tcp://public.easytier.cn:11010\"\n", "")
		},
		"rail":     func(a *App) { a.prefs.SidebarRail = true },
		"top-tabs": func(a *App) { a.prefs.NavLayout = navTop },
		"top-tabs-many": func(a *App) {
			a.prefs.NavLayout = navTop
			for i := range 12 {
				id := fmt.Sprint("x", i)
				a.networks = append(a.networks, localapi.NetworkStatus{ID: id, Name: "Lab network " + fmt.Sprint(i+1), State: localapi.StateStopped})
			}
		},
		"top-tabs-settings": func(a *App) { a.prefs.NavLayout = navTop; a.settingsOpen, a.settingsAt = true, setGeneral },
		// Under the title bar macOS 26 and 27 report (macTitleBar).
		"mac-sidebar":  func(a *App) {},
		"mac-rail":     func(a *App) { a.prefs.SidebarRail = true },
		"mac-top-tabs": func(a *App) { a.prefs.NavLayout = navTop },
		"mac-welcome":  func(a *App) { a.page, a.prefs.Mode = pageWelcome, ModeUnset },
		"stale":        func(a *App) { a.lastPush = time.Now().Add(-time.Minute) },
		"empty":        func(a *App) { a.networks, a.selected = nil, "" },
		"settings":     func(a *App) { a.settingsOpen, a.settingsAt = true, setGeneral },
		"settings-tray-custom": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setGeneral
			a.prefs.TrayIcon, a.prefs.TrayIconTemplate = TrayIconCustom, true
			pngBytes := renderTrayIcons(TrayIconWhite, nil, false, true).Icons[trayOn]
			a.customTrayPNG = pngBytes
			a.customTrayBmp, _ = ui.DecodeBitmap(pngBytes)
		},
		"settings-mode":    func(a *App) { a.settingsOpen, a.settingsAt = true, setRunMode },
		"settings-core":    func(a *App) { a.settingsOpen, a.settingsAt = true, setCore },
		"settings-about":   func(a *App) { a.settingsOpen, a.settingsAt = true, setAbout },
		"settings-search":  func(a *App) { a.settingsOpen, a.settingsQuery = true, "update" },
		"logs":             func(a *App) { a.page = pageLogs },
		"welcome":          func(a *App) { a.page, a.prefs.Mode = pageWelcome, ModeUnset },
		"tour-device":      tourPage(tour{step: tourDevice}, "linux"),
		"tour-device-off":  tourPage(tour{step: tourDevice, noTUN: true}, "linux"),
		"tour-modes":       tourPage(tour{step: tourModes, mode: choiceFollow}, "linux"),
		"tour-startup":     tourPage(tour{step: tourStartup}, "linux"),
		"tour-startup-svc": tourPage(tour{step: tourStartup, mode: choiceBackground}, "linux"),
		"tour-awake":       tourPage(tour{step: tourAwake}, "linux"),
		"tour-ready":       tourPage(tour{step: tourReady, mode: choiceFollow}, "linux"),
		"tour-skip":        tourPage(tour{step: tourModes, askSkip: true}, "linux"),
		"tour-windows":     tourPage(tour{}, "windows"),
		"tour-macos":       tourPage(tour{}, "darwin"),
		"tour-replay": func(a *App) {
			artPlatform = "linux"
			a.tour = &tour{replay: true, step: tourReady, mode: choiceBackground}
		},
		"edit-toml": func(a *App) {
			a.page = pageEdit
			a.editor = &configEditor{id: "n1", name: "Home"}
			a.editor.load("instance_name = \"home\"\n", "rev1")
			a.editor.tab = 1
		},
		"edit": func(a *App) {
			a.page = pageEdit
			a.editor = &configEditor{id: "n1", name: "Home"}
			a.editor.load("instance_name = \"home\"\nhostname = \"laptop\"\ndhcp = true\nlisteners = [\"tcp://0.0.0.0:11010\"]\n\n[network_identity]\nnetwork_name = \"family-net\"\nnetwork_secret = \"s3cret\"\n\n[[peer]]\nuri = \"tcp://public.easytier.cn:11010\"\n\n[flags]\nno_tun = false\n", "rev1")
		},
		"edit-mini": func(a *App) {
			a.page = pageEdit
			a.editor = &configEditor{id: "n2", name: "Office lab (mini)", mini: true, release: "v2.7.0"}
			a.editor.load("listeners = [\"tcp://0.0.0.0:11010\", \"quic://0.0.0.0:11012\"]\n\n[network_identity]\nnetwork_name = \"lab\"\n\n[flags]\naccept_dns = true\n", "rev1")
		},
		"edit-v26": func(a *App) {
			a.page = pageEdit
			a.editor = &configEditor{id: "n1", name: "Home", release: "v2.6.4"}
			a.editor.load("tcp_stun_servers = [\"stun.example:3478\"]\n\n[network_identity]\nnetwork_name = \"family-net\"\n\n[flags]\nsocket_mark = 7\n", "rev1")
		},
		"settings-core-mini": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCore
			a.coresView = coresState{loaded: true, miniChecked: true,
				cores: []localapi.CoreInfo{{Tag: "bundled", Source: "bundled", Tested: new(true), Selected: true},
					{Tag: "mini-v2.7.0", Source: "official", Pre: true, Mini: true, InUse: true}},
				mini: []localapi.ReleaseInfo{{Tag: "v2.7.0", Prerelease: true, Published: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), Size: 2395328, Installed: true},
					{Tag: "v2.7.0-preview.2", Published: time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC), Size: 2301000}}}
		},
		"create":         func(a *App) { a.createDlg = &createDialog{name: "Office"} },
		"settings-certs": func(a *App) { a.settingsOpen, a.settingsAt = true, setCerts },
		"certs-helper": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			a.certsView.helper = true
		},
		"settings-certs-empty": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			a.certsView.status = &certmanager.Status{Trust: certmanager.TrustStatus{Supported: true}}
		},
		"settings-certs-helper": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			a.certsView.status.Restricted, a.certsView.status.Trust.Installed = true, true
		},
		"cert-job": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			a.selected = "n1"
			a.openCertJob(&a.certsView.status.Jobs[0].Job)
		},
		"cert-job-letsencrypt": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			demoTailscale(a)
			a.openCertJob(nil)
		},
		"settings-certs-tailscale": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			demoTailscale(a)
			now := time.Now()
			a.certsView.status = &certmanager.Status{Trust: certmanager.TrustStatus{Supported: true}, Jobs: []certmanager.JobStatus{
				{Job: certmanager.Job{ID: "le", Network: "n3", Issuer: certmanager.IssuerTailscale}, Phase: certmanager.PhaseOK, Dir: "/srv/certs/le",
					Cert: &certmanager.LeafStatus{SANs: certmanager.SANs{DNS: []string{"laptop.example-corp.ts.net"}}, Issuer: "Let's Encrypt", NotAfter: now.AddDate(0, 0, 80)}},
				{Job: certmanager.Job{ID: "le2", Name: "Rate limited", Network: "n3", Issuer: certmanager.IssuerTailscale}, Phase: certmanager.PhaseFailed, Dir: "/srv/certs/le2",
					JobState: certmanager.JobState{LastError: "too many certificates already issued", Failures: 2, RetryAt: now.Add(2 * time.Hour)}},
			}}
		},
		"cert-job-helper": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCerts
			a.certsView.status.Restricted = true
			a.openCertJob(nil)
		},
		"settings-dns": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			a.dnsView.result = &dnsmanager.QueryLog{Name: "www.et.net", Answers: []string{"203.0.113.9"}, Rule: dnsmanager.RuleUpstream, Upstream: "192.168.1.1:53", RCode: "ok"}
		},
		"settings-dns-all-paused": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			st := demoDNS(time.Now())
			st.Settings.All, st.AllPaused = true, dnsmanager.PauseUnreachable
			a.dnsView.setStatus(st)
		},
		"settings-dns-custom": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			a.settingsFocus = settingsFocus{title: L.SectionDNSForwarding(), until: time.Now().Add(time.Minute)}
			st := demoDNS(time.Now())
			st.Conflicts = nil
			st.Settings.All = true
			st.Settings.UpstreamStrategy = dnsmanager.StrategyParallel
			st.Settings.UpstreamList = []dnsmanager.UpstreamEntry{
				{Kind: dnsmanager.UpstreamSystem},
				{Kind: dnsmanager.UpstreamCustom, Address: "https://1.1.1.1/dns-query", Route: dnsmanager.RouteDirect},
				{Kind: dnsmanager.UpstreamCustom, Address: "tls://dns.google", Bootstrap: "8.8.8.8", Route: dnsmanager.RouteExit, ExitNetwork: "n1", ExitNode: "10.144.144.1", ExitName: "Home · nas"},
				{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Route: dnsmanager.RouteExit},
			}
			st.UpstreamStates = []dnsmanager.UpstreamState{
				{Kind: dnsmanager.UpstreamSystem},
				{Kind: dnsmanager.UpstreamCustom, Address: "https://1.1.1.1/dns-query", Proto: dnsmanager.ProtoDoH, Route: dnsmanager.RouteDirect},
				{Kind: dnsmanager.UpstreamCustom, Address: "tls://dns.google", Proto: dnsmanager.ProtoDoT, Route: dnsmanager.RouteExit},
				{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Proto: dnsmanager.ProtoUDP, Route: dnsmanager.RouteExit, DirectFallback: true, Reason: "no-global-exit"},
			}
			a.dnsView.setStatus(st)
		},
		"settings-dns-all-loop": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			st := demoDNS(time.Now())
			st.Settings.All, st.AllPaused = true, dnsmanager.PauseLoop
			a.dnsView.setStatus(st)
		},
		"settings-dns-user": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			a.dnsView.status = &dnsmanager.Status{State: dnsmanager.StateUnavailable, SystemUpstreams: []string{"192.168.1.1:53"}}
		},
		"settings-dns-unsupported": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			a.dnsView.status = &dnsmanager.Status{State: dnsmanager.StateUnsupported, System: "systemd-resolved",
				Error: "this computer's DNS setup is not supported: /etc/resolv.conf does not use systemd-resolved"}
		},
		"dns-label": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			a.dnsDlg = &dnsDialog{network: "n1", title: "Home", auto: "home"}
		},
		"dns-upstream": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setDNS
			st := demoDNS(time.Now())
			opts, _ := buildDNSExitOptions(st, "n1", "10.144.144.1", "Home · nas")
			a.dnsDlg = &dnsDialog{
				upstream: true, editIdx: -1, address: "https://dns.google/dns-query",
				bootstrap: "8.8.8.8", routeIdx: 1, exitLabel: opts[1].label, exitOptions: opts,
			}
		},
		"dns-rule":   func(a *App) { a.settingsOpen, a.settingsAt = true, setDNS; a.dnsDlg = &dnsDialog{} },
		"dns-alias":  func(a *App) { a.settingsOpen, a.settingsAt = true, setDNS; a.dnsDlg = &dnsDialog{alias: true} },
		"ca-create":  func(a *App) { a.settingsOpen, a.settingsAt = true, setCerts; a.openCA(0, false) },
		"ca-replace": func(a *App) { a.settingsOpen, a.settingsAt = true, setCerts; a.openCA(1, true) },
		"helper-stopped": func(a *App) {
			a.connected, a.connErr, a.prefs.Mode = false, "daemon not running", ModeHelper
			a.helperSt = helper.Status{Installed: true}
		},
		"route-overlap": func(a *App) {
			a.networks[0].Overlaps = []localapi.RouteOverlap{
				{Range: "192.168.1.0/24", Node: "nas", Kind: "lan", With: "192.168.1.0/24", Other: "Wi-Fi"},
				{Range: "10.144.144.0/24", Kind: "network", With: "10.144.0.0/16", Other: "Office"},
			}
		},
		"exit-active": func(a *App) {
			a.info.Privileged = true
			a.networks[0].ExitNode = &localapi.ExitNodeStatus{
				Configured:     []string{"10.144.144.1"},
				ActingAsExit:   true,
				AutoRoute:      true,
				State:          localapi.ExitNodeActive,
				ActiveIP:       "10.144.144.1",
				ActiveHostname: "nas",
				ActivePublicIP: "203.0.113.5",
				SystemRouted:   true,
				IPv6Bypassed:   true,
			}
			a.details["n1"].Peers[1].ExitNode = true
			a.exitTests["n1"] = &localapi.ExitTestResult{OK: true, PublicIP: "203.0.113.5", LatencyMS: 38}
		},
		"exit-offline": func(a *App) {
			a.networks[0].ExitNode = &localapi.ExitNodeStatus{
				Configured: []string{"10.144.144.88"},
				AutoRoute:  true,
				State:      localapi.ExitNodePeerOffline,
			}
		},
		"exit-no-route": func(a *App) {
			a.networks[0].ExitNode = &localapi.ExitNodeStatus{
				Configured:     []string{"10.144.144.1"},
				AutoRoute:      false,
				State:          localapi.ExitNodeNoRoute,
				ActiveIP:       "10.144.144.1",
				ActiveHostname: "nas",
			}
			a.details["n1"].Peers[1].ExitNode = true
		},
		"exit-conflict": func(a *App) {
			a.networks[0].ExitNode = &localapi.ExitNodeStatus{
				Configured:     []string{"10.144.144.1"},
				AutoRoute:      true,
				State:          localapi.ExitNodeConflict,
				ActiveIP:       "10.144.144.1",
				ActiveHostname: "nas",
			}
		},
		"settings-core-auto": func(a *App) {
			a.settingsOpen, a.settingsAt = true, setCore
			a.settings.EasyTierUpdates = localapi.CoreUpdatePolicy{Auto: true}
			now := time.Now()
			a.updView = updatesState{loaded: true, loadedAt: now, list: []localapi.CoreUpdateStatus{
				{Engine: "easytier", Checked: now, Failed: "v2.7.2", Error: "Home did not come up again within 2 minutes"}}}
		},
		"settings-tailscale-auto": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setTailscale
			a.settings.TailscaleUpdates = localapi.CoreUpdatePolicy{Auto: true, PreRelease: true, Daily: true, Hour: 3}
			now := time.Now()
			a.updView = updatesState{loaded: true, loadedAt: now, list: []localapi.CoreUpdateStatus{
				{Engine: engineTailscale, Checked: now, Running: true}}}
		},
		// Tailscale's own app runs with its device; an older release is
		// offered below the version in use.
		"settings-tailscale-system": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setTailscale
			a.tsView.system = systs.Info{Installed: true, Version: "1.106.3", Running: true, TUN: true}
			a.tsView.sysAt = time.Now()
		},
		// macOS: one version of each source, releases to download or build
		// here, and Homebrew's newer Tailscale offered.
		"settings-tailscale-macos": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setTailscale
			a.tsView.mac, a.tsView.sysAt = true, time.Now()
			a.tsView.brewDir, a.tsView.brewVersion = "/opt/homebrew/Cellar/tailscale/1.106.4/bin", "1.106.4"
			a.tsView.loaded, a.tsView.checked = true, true
			a.tsView.cores = []localapi.CoreInfo{
				{Tag: "1.106.3", Source: "mygo-build", InUse: true, Engine: engineTailscale},
				{Tag: "1.106.2", Source: "built-here", Engine: engineTailscale},
				{Tag: "1.104.7", Source: "homebrew", Engine: engineTailscale},
			}
			a.tsView.releases = []localapi.ReleaseInfo{{Tag: "1.108.0", Engine: engineTailscale}, {Tag: "1.104.8", Engine: engineTailscale}}
			a.settings.TailscaleUpdates = localapi.CoreUpdatePolicy{Auto: true, Build: true}
			a.settings.KeepTailscaleBuild, a.tsView.buildTools = true, 1300<<20
		},
		"ts-network": demoTailscale,
		// A personal tailnet named by a long login, nodes by status with
		// offline ones hidden.
		"ts-network-sorted": func(a *App) {
			demoTailscale(a)
			a.networks[len(a.networks)-1].Tailscale.Tailnet = "alexander.longname1999@example.com"
			a.prefs.PeerSort, a.prefs.HideOffline = peerSortStatus, true
		},
		"ts-signin-needed": func(a *App) {
			demoTailscale(a)
			n := &a.networks[2]
			n.State, n.Level, n.Reason, n.VirtualIPv4, n.PeerCount = localapi.StateConnecting, health.LevelDegraded, "needs-login", "", 0
			n.Tailscale = &localapi.TailscaleAccount{State: "NeedsLogin", ControlHost: "headscale.example.org"}
			a.details["n3"] = &localapi.NetworkDetail{}
		},
		"ts-stopped": func(a *App) {
			demoTailscale(a)
			n := &a.networks[2]
			n.Run, n.State, n.Tailscale = false, localapi.StateStopped, nil
			a.summaries["n3"] = summaryOfEngine(true, tsDemoDoc, "")
		},
		"settings-tailscale": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setTailscale
		},
		"settings-exit": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setExit
		},
		"settings-assistant": func(a *App) {
			demoTailscale(a)
			demoAssistant(a)
			a.settingsOpen, a.settingsAt = true, setAssistant
		},
		"settings-computers": func(a *App) {
			demoTailscale(a)
			a.settings.NetworkMode = localapi.ModeFusion
			a.settings.NoBalance = false
			a.settingsOpen, a.settingsAt = true, setComputers
			a.compView = computersState{loaded: true, loadedAt: time.Now(), view: &localapi.Computers{Self: "1a2b3c4d5e6f7081", Balance: localapi.BalanceOn, Open: 3,
				List: []localapi.ComputerInfo{{ID: "9f8e7d6c5b4a3921", Name: "nas", Balanced: true, Paths: []localapi.ComputerPath{
					{Network: "n1", NetworkName: "Home", Addr: "10.126.126.2", Up: true, RTTMS: 4.2, Connections: 12},
					{Network: "n3", NetworkName: "Work tailnet", Addr: "100.101.102.103", Up: true, RTTMS: 38, Relayed: true, Connections: 3},
				}}}}}
		},
		"signin": func(a *App) {
			demoTailscale(a)
			a.signDlg = &signIn{network: "n3", name: "Work tailnet", loaded: true, host: "laptop", savedHost: "laptop",
				control: "headscale.example.org"}
		},
		"signin-browser": func(a *App) {
			demoTailscale(a)
			a.networks[2].Tailscale = &localapi.TailscaleAccount{State: "NeedsLogin"}
			a.signDlg = &signIn{network: "n3", name: "Work tailnet", loaded: true, phase: signBrowser,
				url: "https://login.tailscale.com/a/0123456789abc"}
		},
		"signin-done": func(a *App) {
			demoTailscale(a)
			a.signDlg = &signIn{network: "n3", name: "Work tailnet", loaded: true, phase: signDone}
		},
		// Signed in before the status carries the account (seen with Headscale).
		"signin-finishing": func(a *App) {
			demoTailscale(a)
			a.networks[2].Tailscale = &localapi.TailscaleAccount{State: "NoState"}
			a.signDlg = &signIn{network: "n3", loaded: true, phase: signDone}
		},
		"create-ts": func(a *App) { a.createDlg = &createDialog{engine: 1, name: "Work tailnet", host: "laptop"} },
		"edit-ts": func(a *App) {
			demoTailscale(a)
			a.page = pageEdit
			a.editor = &configEditor{id: "n3", name: "Work tailnet", tailscale: true}
			a.editor.load(tsDemoDoc, "rev1")
		},
		"settings-fusion": func(a *App) {
			demoTailscale(a)
			a.settingsOpen, a.settingsAt = true, setRunMode
			a.settings.NetworkMode = localapi.ModeFusion
			a.settings.FusionProxy = "127.0.0.1:10808"
			a.settings.NetworkPriority = []string{"n1", "n3", "n2"}
			a.info.Fusion = &localapi.FusionStatus{
				Active:    true,
				Mode:      localapi.ModeFusion,
				Ingress:   "proxy",
				ProxyAddr: "127.0.0.1:10808",
				Conflicts: []localapi.RouteConflict{{
					Target:        "10.126.126.5",
					Winner:        "n1",
					WinnerName:    "Home",
					Shadowed:      []string{"n2"},
					ShadowedNames: []string{"Office lab"},
				}},
			}
		},
		"edit-exit-warn": func(a *App) {
			a.page = pageEdit
			a.editor = &configEditor{id: "n1", name: "Home", exitAutoRoute: true}
			a.editor.load("instance_name = \"home\"\nexit_nodes = [\"10.144.144.1/24\"]\n\n[network_identity]\nnetwork_name = \"family-net\"\n\n[flags]\nno_tun = false\n", "rev1")
		},
	}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ja"} {
		i18n.SetLocaleFunc(func() string { return lang })
		for name, setup := range pages {
			t.Log(lang, name)
			for _, dark := range []bool{false, true} {
				mac := strings.HasPrefix(name, "mac-")
				ownWindowButtons = own && !mac
				a := demoApp(t)
				setup(a)
				tt := ui.NewTester(a.view, 1100, 720)
				tt.SetDark(dark)
				if mac {
					tt.SetTitleBar(macTitleBar)
				}
				tt.Frame()
				assertCleanUI(t, tt)
				finishCapture(t, tt, dir, lang+"-"+name, dark)
			}
		}
	}
}

// captureDirectory creates an optional output folder even for a single selected test.
func captureDirectory(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("SCREENSHOT_DIR")
	if dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// finishCapture releases the window and all its subscriptions after an optional PNG export.
func finishCapture(t *testing.T, tt *ui.Tester, dir, name string, dark bool) {
	t.Helper()
	defer tt.Close()
	if dir == "" {
		return
	}
	if dark {
		name += "-dark"
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	writeErr := png.Encode(f, tt.Image())
	closeErr := f.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}

// TestSettingsHitsShow: every setting the Settings search finds shows on
// the page it leads to, in each language.
func TestSettingsHitsShow(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ja"} {
		t.Run(lang, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return lang })
			uitest.AssertAllSettingsHitsShow(t, settingsHits(), func(h settingsHit) (string, func()) {
				a := demoApp(t)
				a.settingsOpen, a.settingsAt = true, h.page
				return h.title, a.view
			}, 1280, 4000)
		})
	}
}

// TestSearchSettings: every word must match, and titles that match come
// before settings found by their other words.
func TestSearchSettings(t *testing.T) {
	all := []settingsHit{
		{setAbout, "Logs", "open the log folder"},
		{setCore, "Check for releases daily", "nothing is downloaded"},
		{setGeneral, "Language", "follows the system"},
	}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"log", []string{"Logs"}},
		{"SYSTEM", []string{"Language"}},
		{"check daily", []string{"Check for releases daily"}},
		{"daily folder", nil},
		{"o", []string{"Logs", "Check for releases daily", "Language"}},
	} {
		var got []string
		for _, h := range searchSettings(all, tc.q) {
			got = append(got, h.title)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %v, want %v", tc.q, got, tc.want)
		}
	}
}

// TestDayName: Activity's days are Today, Yesterday, else the date.
func TestDayName(t *testing.T) {
	now := time.Date(2026, 10, 24, 0, 30, 0, 0, time.Local)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{now.Add(-10 * time.Minute), L.DayToday()},
		{now.Add(-40 * time.Minute), L.DayYesterday()},
		{now.Add(-25 * time.Hour), "2026-10-22"},
	} {
		if got := dayName(tc.at, now); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.at, got, tc.want)
		}
	}
}

func TestNewerTag(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"v2.7.0", "v2.6.4", true}, {"v2.6.4", "v2.6.4", false}, {"v2.6.10", "v2.6.9", true}, {"v2.6.4", "v2.7.0", false}, {"v3.0.0-rc1", "v2.9.9", true}} {
		if got := newerTag(tc.a, tc.b); got != tc.want {
			t.Errorf("newerTag(%s, %s) = %v", tc.a, tc.b, got)
		}
	}
}

// TestHideDockDefaultsOn: a preferences file written before the Dock
// setting existed hides the Dock icon on close; an explicit off is kept.
func TestHideDockDefaultsOn(t *testing.T) {
	for _, tc := range []struct {
		file string
		want bool
	}{
		{`{"mode":"helper","start_hidden":true}`, true},
		{`{"mode":"helper","hide_dock_on_close":false}`, false},
	} {
		isolateConfig(t)
		if err := os.MkdirAll(filepath.Dir(prefsPath()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prefsPath(), []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := loadPrefs().HideDock; got != tc.want {
			t.Errorf("%s: HideDock = %v, want %v", tc.file, got, tc.want)
		}
	}
}

// TestShownStatusStale checks that the network page never shows a last
// reported state as current once the daemon's data is stale.
func TestShownStatusStale(t *testing.T) {
	n := localapi.NetworkStatus{Run: true, State: localapi.StateConnected, Error: "x", Reason: "no-peers"}
	cases := []struct {
		stale bool
		want  localapi.State
	}{
		{false, localapi.StateConnected},
		{true, localapi.StateUnknown},
	}
	for _, c := range cases {
		got := shownStatus(n, c.stale)
		if got.State != c.want || c.stale && (got.Error != "" || got.Reason != "") {
			t.Errorf("stale=%v: got %+v, want state %s", c.stale, got, c.want)
		}
	}
}

// TestAutoInstallDue: an automatic install starts only in its mode's
// window, and a failed attempt does not repeat right away.
func TestAutoInstallDue(t *testing.T) {
	at3 := time.Date(2026, 10, 28, 3, 20, 0, 0, time.Local)
	for _, tc := range []struct {
		name    string
		mode    string
		hour    int
		now     time.Time
		idle    time.Duration
		lastTry time.Time
		want    bool
	}{
		{"off", "", 3, at3, time.Hour, time.Time{}, false},
		{"daily in its hour", autoInstallDaily, 3, at3, 0, time.Time{}, true},
		{"daily outside its hour", autoInstallDaily, 4, at3, time.Hour, time.Time{}, false},
		{"daily at midnight", autoInstallDaily, 0, at3.Add(-3 * time.Hour), 0, time.Time{}, true},
		{"idle long enough", autoInstallIdle, 3, at3, autoIdleAfter, time.Time{}, true},
		{"in use", autoInstallIdle, 3, at3, time.Minute, time.Time{}, false},
		{"idle unknown", autoInstallIdle, 3, at3, 0, time.Time{}, false},
		{"tried recently", autoInstallDaily, 3, at3, 0, at3.Add(-10 * time.Minute), false},
		{"tried long ago", autoInstallIdle, 3, at3, time.Hour, at3.Add(-autoRetryAfter), true},
	} {
		if got := autoInstallDue(tc.mode, tc.hour, tc.now, tc.idle, tc.lastTry); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCoresHold: the app's automatic install waits while a core update
// runs or is due within coreHoldAhead, so a restart never cuts one short.
func TestCoresHold(t *testing.T) {
	now := time.Date(2026, 12, 3, 3, 5, 0, 0, time.Local)
	for _, tc := range []struct {
		name string
		list []localapi.CoreUpdateStatus
		want bool
	}{
		{"none", nil, false},
		{"automatic installs off", []localapi.CoreUpdateStatus{{Engine: "easytier"}}, false},
		{"running", []localapi.CoreUpdateStatus{{Engine: "easytier", Running: true, Next: now.Add(24 * time.Hour)}}, true},
		{"due now", []localapi.CoreUpdateStatus{{Engine: "easytier"}, {Engine: engineTailscale, Next: now}}, true},
		{"due soon", []localapi.CoreUpdateStatus{{Engine: "easytier", Next: now.Add(10 * time.Minute)}}, true},
		{"due tomorrow", []localapi.CoreUpdateStatus{{Engine: "easytier", Next: now.Add(24 * time.Hour)}}, false},
	} {
		if got := coresHold(tc.list, now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestApplyPushReplacesOnNewSession checks that reconnecting to a daemon
// replaces prior events and traffic points instead of duplicating them.
func TestApplyPushReplacesOnNewSession(t *testing.T) {
	isolateConfig(t)
	a := New()
	ev := health.Event{Reason: "no-peers"}
	net := []localapi.NetworkStatus{{ID: "n1", Name: "N1", Run: true, State: localapi.StateConnected}}
	pt := localapi.TrafficPoint{Seq: 1, Rx: 10, Tx: 20}
	a.applyPush(&localapi.Push{
		Session:  "s1",
		Networks: net,
		Traffic:  map[string][]localapi.TrafficPoint{"n1": {pt}},
		Events:   []health.Event{ev},
	})
	a.applyPush(&localapi.Push{
		Session:  "s2",
		Networks: net,
		Traffic:  map[string][]localapi.TrafficPoint{"n1": {pt}},
		Events:   []health.Event{ev},
	})
	if len(a.events) != 1 || len(a.traffic["n1"]) != 1 {
		t.Fatalf("reconnect duplicated history: events=%d traffic=%d", len(a.events), len(a.traffic["n1"]))
	}
}

func TestExitNodeViews(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	// Active exit node + acting as exit + test result + sidebar tag.
	a := demoApp(t)
	a.prefs.SidebarRail = false
	a.info.Privileged = true
	a.networks[0].ExitNode = &localapi.ExitNodeStatus{
		Configured:     []string{"10.144.144.1"},
		ActingAsExit:   true,
		AutoRoute:      true,
		State:          localapi.ExitNodeActive,
		ActiveIP:       "10.144.144.1",
		ActiveHostname: "nas",
		ActivePublicIP: "203.0.113.5",
		SystemRouted:   true,
		IPv6Bypassed:   true,
	}
	a.details["n1"].Peers[1].ExitNode = true
	a.exitTests["n1"] = &localapi.ExitTestResult{OK: true, PublicIP: "203.0.113.5", LatencyMS: 38}
	tt := ui.NewTester(a.view, 1200, 1400)
	tt.Frame()
	for _, want := range []string{
		L.ExitActivePublic("NAS", "10.144.144.1", "203.0.113.5"),
		L.ExitTestOK("203.0.113.5", "38"),
		L.ExitIPv6Note(),
		L.ExitActingNote(),
		L.PeerActingExitBadge(),
		L.PeerExitNodeBadge(),
		"10.144.144.2 · " + L.SidebarExitTag(),
	} {
		if !tt.HasText(want) {
			t.Errorf("active view missing %q", want)
		}
	}

	// Editor inline validation and auto-route row.
	a = demoApp(t)
	a.page = pageEdit
	a.editor = &configEditor{id: "n1", name: "Home", exitAutoRoute: true}
	a.editor.load("instance_name = \"home\"\nexit_nodes = [\"10.144.144.1/24\"]\n\n[network_identity]\nnetwork_name = \"family-net\"\n", "rev1")
	tt = ui.NewTester(a.view, 1100, 2200)
	tt.Frame()
	for _, want := range []string{L.EditExitBadIP(), L.FieldExitAutoRoute()} {
		if !tt.HasText(want) {
			t.Errorf("edit view missing %q", want)
		}
	}

	// Stopped summary shows exit nodes when configured.
	a = demoApp(t)
	a.selected = "n2"
	a.summaries["n2"] = summaryOf("dhcp = true\nexit_nodes = [\"10.144.144.1\"]\n\n[network_identity]\nnetwork_name = \"lab\"\n", "")
	tt = ui.NewTester(a.view, 1100, 1200)
	tt.Frame()
	if !tt.HasText("10.144.144.1") {
		t.Errorf("stopped summary missing configured exit node")
	}
}

// TestTailscaleMacSources: on macOS the Tailscale page says where each
// installed version came from, offers Build here for stable releases only
// and Homebrew's Tailscale until it is copied in; elsewhere none of that
// shows.
func TestTailscaleMacSources(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	setup := func(mac bool) *ui.Tester {
		a := demoApp(t)
		demoTailscale(a)
		a.settingsOpen, a.settingsAt = true, setTailscale
		a.tsView.mac, a.tsView.sysAt = mac, time.Now()
		a.tsView.brewDir, a.tsView.brewVersion = "/opt/homebrew/Cellar/tailscale/1.106.4/bin", "1.106.4"
		a.tsView.loaded, a.tsView.checked = true, true
		a.tsView.cores = []localapi.CoreInfo{
			{Tag: "1.106.3", Source: "mygo-build", InUse: true, Engine: engineTailscale},
			{Tag: "1.106.2", Source: "built-here", Engine: engineTailscale},
		}
		a.tsView.releases = []localapi.ReleaseInfo{{Tag: "1.108.0", Engine: engineTailscale}, {Tag: "1.109.5", Prerelease: true, Engine: engineTailscale}}
		a.settings.TailscaleUpdates = localapi.CoreUpdatePolicy{Auto: true, Build: true}
		a.settings.KeepTailscaleBuild, a.tsView.buildTools = true, 1300<<20
		tt := ui.NewTester(a.view, 1100, 2400)
		tt.Frame()
		if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" && mac {
			f, err := os.Create(filepath.Join(dir, "en-settings-tailscale-macos-tall.png"))
			if err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
		return tt
	}
	mac := setup(true)
	for _, want := range []string{L.TSSourceMyGoBuild(), L.TSSourceBuiltHere(), L.TSHomebrewTitle("1.106.4"), L.ActionBuildHere(), L.TSVersionsAboutMac(), L.TSKeepTools(), L.TSAutoBuild()} {
		if !mac.HasText(want) {
			t.Errorf("macOS page lacks %q", want)
		}
	}
	if n := countText(mac, L.ActionBuildHere()); n != 1 {
		t.Errorf("Build here offered %d times; only the stable release builds", n)
	}
	other := setup(false)
	for _, absent := range []string{L.TSHomebrewTitle("1.106.4"), L.ActionBuildHere(), L.TSVersionsAboutMac(), L.TSKeepTools(), L.TSAutoBuild()} {
		if other.HasText(absent) {
			t.Errorf("non-macOS page shows %q", absent)
		}
	}
}

// countText counts the texts on screen equal to s.
func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, t := range tt.Texts() {
		if t == s {
			n++
		}
	}
	return n
}

// TestPhoneRender renders the phone's screens (doc/en-us/gui.md, "Phones")
// at a phone's size and, for the wide layout, an unfolded foldable's; it
// fails on a panic. With SCREENSHOT_DIR set it writes PNGs for review.
func TestPhoneRender(t *testing.T) {
	defer i18n.SetLocaleFunc(nil)
	dir := captureDirectory(t)
	off := func(a *App) {
		for i := range a.networks {
			a.networks[i].Run, a.networks[i].State = false, localapi.StateStopped
		}
	}
	edit := func(a *App) {
		a.page = pageEdit
		a.editor = &configEditor{id: "n1", name: "Home"}
		a.editor.load(`instance_name = "home"
hostname = "phone"
dhcp = true

[network_identity]
network_name = "family-net"
network_secret = "s3cret"

[[peer]]
uri = "tcp://public.easytier.cn:11010"
`, "rev1")
	}
	pages := []struct {
		name string
		w, h int
		set  func(a *App)
	}{
		{"home", 412, 915, demoTailscale},
		{"home-off", 412, 915, func(a *App) { demoTailscale(a); off(a) }},
		{"home-empty", 412, 915, func(a *App) { a.networks = nil }},
		{"network", 412, 915, func(a *App) { demoTailscale(a); a.phone.open = "n1" }},
		{"network-ts", 412, 915, func(a *App) { demoTailscale(a); a.phone.open = "n3" }},
		{"devices", 412, 915, func(a *App) { demoTailscale(a); a.phone.tab = tabDevices }},
		{"settings", 412, 915, func(a *App) { a.phone.tab = tabSettings }},
		{"about", 412, 915, func(a *App) { a.phone.tab, a.phone.page = tabSettings, phonePageAbout }},
		{"add", 412, 915, func(a *App) { a.phone.adding = true }},
		{"edit", 412, 915, edit},
		{"wide", 904, 1060, func(a *App) { demoTailscale(a); a.selected = "n1" }},
		{"wide-rail", 904, 1060, func(a *App) { demoTailscale(a); a.selected = "n1"; a.prefs.PhoneNav = navSideOnWide }},
		{"wide-rail-right", 904, 1060, func(a *App) {
			demoTailscale(a)
			a.selected, a.phone.tab = "n1", tabSettings
			a.prefs.PhoneNav, a.prefs.PhoneRailRight = navSide, true
		}},
	}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ja"} {
		i18n.SetLocaleFunc(func() string { return lang })
		for _, pg := range pages {
			for _, dark := range []bool{false, true} {
				a := demoApp(t)
				a.phone.force = true
				pg.set(a)
				tt := ui.NewTester(a.view, float32(pg.w), float32(pg.h))
				tt.SetDark(dark)
				tt.Frame()
				tt.Frame()
				assertCleanUI(t, tt)
				finishCapture(t, tt, dir, "phone-"+lang+"-"+pg.name, dark)
			}
		}
	}
}

// assertCleanUI fails t if any reactive read occurred outside a binding, any
// Watch/Effect read no signals on its first run, or any signal was written inside
// a reactive scope.
func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	uitest.AssertReactive(t, tt)
}

// TestFusionAdapterControls switches transport and address modes before applying the draft.
func TestFusionAdapterControls(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "zh-Hans" })
	defer i18n.SetLocaleFunc(nil)
	a := demoApp(t)
	st := &localapi.FusionStatus{Active: true, Mode: localapi.ModeFusion, Ingress: "tun", Device: "EasyTier MyGo", SingStacks: []string{"gvisor", "system", "mixed"}, FusionAdapter: localapi.FusionAdapter{Backend: "native", Stack: "gvisor", IPv4: "100.100.100.2/32", IPv6: "fd4d:7947:6f00::1/128"}}
	var draft *adapterDraft
	tt := ui.NewTester(func() {
		draft = newAdapterDraft(localapi.FusionAdapter{})
		ui.Column().Children(func() { a.fusionAdapterRows(&rows{}, draft, st, false) })
	}, 700, 760)
	tt.Frame()
	for _, label := range []string{L.FusionSing(), L.FusionMixed(), L.FusionManual()} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if got := draft.selection(st.SingStacks); got.Backend != "sing-tun" || got.Stack != "mixed" {
		t.Fatalf("selection: %+v", got)
	}
	assertCleanUI(t, tt)
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "fusion-adapter.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click(L.FusionNative()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := draft.selection(st.SingStacks); got.Stack != "gvisor" || got.Backend != "native" {
		t.Fatalf("native selection: %+v", got)
	}
	assertCleanUI(t, tt)
}

// TestDesktopFusionModeView verifies Settings › Run mode in Fusion Mode
// (ingress status, proxy input, priority ordering, conflict display) plus
// macOS exit-guard copy and Same-computer Fusion-required copy.
func TestDesktopFusionModeView(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setRunMode
	a.settings.NetworkMode = localapi.ModeFusion
	a.settings.FusionProxy = "127.0.0.1:10808"
	a.settings.NetworkPriority = []string{"n2", "n1"}
	a.info.Privileged = false
	a.info.Fusion = &localapi.FusionStatus{
		Active:    true,
		Mode:      localapi.ModeFusion,
		Ingress:   "proxy",
		ProxyAddr: "127.0.0.1:10808",
		Conflicts: []localapi.RouteConflict{{
			Target:        "10.126.126.5",
			Winner:        "n2",
			WinnerName:    "Office lab",
			Shadowed:      []string{"n1"},
			ShadowedNames: []string{"Home"},
		}},
	}
	tt := ui.NewTester(a.view, 1100, 1800)
	tt.Frame()
	for _, want := range []string{
		L.SectionNetworkMode(),
		L.NetworkModeFusion(),
		L.FusionIngressProxy("127.0.0.1:10808"),
		L.FusionProxyLabel(),
		L.FusionPrioritySection(),
		L.FusionConflictsSection(),
		"10.126.126.5",
	} {
		if !tt.HasText(want) {
			t.Errorf("Desktop Fusion settings view missing %q", want)
		}
	}
	assertCleanUI(t, tt)
	if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Create(filepath.Join(dir, "desktop-fusion-full.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}

	if got := exitReason("macos-fusion-required"); got != L.ExitReasonMacOSFusion() {
		t.Errorf("exitReason(macos-fusion-required) = %q, want %q", got, L.ExitReasonMacOSFusion())
	}
	if got := balanceMessage(&localapi.Computers{Balance: localapi.BalanceNeedsFusion}); got != L.BalanceNeedsFusion() {
		t.Errorf("balanceMessage(BalanceNeedsFusion) = %q, want %q", got, L.BalanceNeedsFusion())
	}
}

// TestSameComputerRequiresFusionInUI verifies that Settings › Same computer
// always shows the Fusion-required callout and disables balancing switches in
// Independent Mode (even when NoBalance is already true), offers a shortcut to
// Settings › Run mode, and enables controls once Fusion Mode is active.
func TestSameComputerRequiresFusionInUI(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	defer i18n.SetLocaleFunc(nil)

	a := demoApp(t)
	a.settingsOpen, a.settingsAt = true, setComputers
	a.settings.NetworkMode = localapi.ModeIndependent
	a.settings.NoBalance = true
	a.compView = computersState{
		loaded:   true,
		loadedAt: time.Now(),
		view:     &localapi.Computers{Self: "1a2b3c4d5e6f7081", Balance: localapi.BalanceOff},
	}

	tt := ui.NewTester(a.view, 1100, 720)
	tt.Frame()
	if !tt.HasText(L.BalanceNeedsFusion()) {
		t.Fatalf("Independent Mode Same computer view missing %q", L.BalanceNeedsFusion())
	}
	sw, ok := tt.AccessByRole(ui.RoleSwitch, L.BalanceSwitch())
	if !ok {
		t.Fatalf("switch %q not found", L.BalanceSwitch())
	}
	if !sw.Disabled {
		t.Fatal("comp-balance-sw must be disabled in Independent Mode")
	}
	if sw.Checked {
		t.Fatal("comp-balance-sw must be unchecked in Independent Mode")
	}
	if err := tt.Click(L.ActionOpenRunMode()); err != nil {
		t.Fatalf("clicking %q failed: %v", L.ActionOpenRunMode(), err)
	}
	tt.Frame()
	if a.settingsAt != setRunMode {
		t.Fatalf("clicking %q moved settingsAt to %v, want setRunMode", L.ActionOpenRunMode(), a.settingsAt)
	}
	assertCleanUI(t, tt)

	// Switch to Fusion Mode and return to Same computer: switch must be enabled.
	a.update(func() {
		a.settings.NetworkMode = localapi.ModeFusion
		a.settingsAt = setComputers
	})
	tt.Frame()
	if tt.HasText(L.BalanceNeedsFusion()) {
		t.Fatal("Fusion Mode should not show Fusion-required callout")
	}
	sw, ok = tt.AccessByRole(ui.RoleSwitch, L.BalanceSwitch())
	if !ok || sw.Disabled {
		t.Fatalf("comp-balance-sw in Fusion Mode: ok=%v disabled=%v, want enabled", ok, sw.Disabled)
	}
	assertCleanUI(t, tt)
}

// TestDesktopDNSCustomUpstreamsView verifies the upgraded Settings › DNS page
// (query strategy, dynamic system DNS placeholder, custom DoH/DoT/UDP entries
// with direct vs. exit-node routing and direct-fallback warning, plus the
// Add DNS dialog with conditional Bootstrap IP and exit-node picker) with zero
// reactive violations.
func TestDesktopDNSCustomUpstreamsView(t *testing.T) {
	for _, loc := range []string{"en", "zh-Hans"} {
		t.Run(loc, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return loc })
			defer i18n.SetLocaleFunc(nil)

			a := demoApp(t)
			a.settingsOpen, a.settingsAt = true, setDNS
			st := demoDNS(time.Now())
			st.Conflicts = nil
			st.Settings.All = true
			st.Settings.UpstreamStrategy = dnsmanager.StrategyParallel
			st.Settings.UpstreamList = []dnsmanager.UpstreamEntry{
				{Kind: dnsmanager.UpstreamSystem},
				{Kind: dnsmanager.UpstreamCustom, Address: "https://1.1.1.1/dns-query", Route: dnsmanager.RouteDirect},
				{Kind: dnsmanager.UpstreamCustom, Address: "tls://dns.google", Bootstrap: "8.8.8.8", Route: dnsmanager.RouteExit, ExitNetwork: "n1", ExitNode: "10.144.144.1", ExitName: "Home · nas"},
				{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Route: dnsmanager.RouteExit},
			}
			st.UpstreamStates = []dnsmanager.UpstreamState{
				{Kind: dnsmanager.UpstreamSystem},
				{Kind: dnsmanager.UpstreamCustom, Address: "https://1.1.1.1/dns-query", Proto: dnsmanager.ProtoDoH, Route: dnsmanager.RouteDirect},
				{Kind: dnsmanager.UpstreamCustom, Address: "tls://dns.google", Proto: dnsmanager.ProtoDoT, Route: dnsmanager.RouteExit},
				{Kind: dnsmanager.UpstreamCustom, Address: "8.8.8.8", Proto: dnsmanager.ProtoUDP, Route: dnsmanager.RouteExit, DirectFallback: true, Reason: "no-global-exit"},
			}
			a.dnsView.setStatus(st)

			tt := ui.NewTester(a.view, 1100, 1500)
			tt.Frame()
			for _, want := range []string{
				L.DNSStrategyTitle(),
				L.ActionAddDNS(),
				"1. " + L.DNSSystemDefault(),
				"2. https://1.1.1.1/dns-query · DoH",
				"3. tls://dns.google · DoT",
				"4. 8.8.8.8",
				L.DNSStrategyParallelMixedHint(),
			} {
				if !tt.HasText(want) {
					t.Errorf("Settings › DNS (%s) missing %q", loc, want)
				}
			}
			assertCleanUI(t, tt)
			if dir := os.Getenv("SCREENSHOT_DIR"); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if f, err := os.Create(filepath.Join(dir, loc+"-dns-custom-full.png")); err == nil {
					_ = png.Encode(f, tt.Image())
					f.Close()
				}
			}

			// Clicking "Add DNS" opens the custom DNS dialog with Direct selected by default.
			if err := tt.Click(L.ActionAddDNS()); err != nil {
				t.Fatalf("clicking %q failed: %v", L.ActionAddDNS(), err)
			}
			tt.Frame()
			if !tt.HasText(L.DNSUpstreamAddTitle()) || !tt.HasText(L.FieldDNSRoute()) {
				t.Fatalf("Add DNS dialog did not open cleanly")
			}
			assertCleanUI(t, tt)
		})
	}
}
