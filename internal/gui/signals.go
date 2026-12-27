package gui

import (
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/helper"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-UI/forms"
	handset "github.com/YuanZhe-99/MyGo-UI/mobile"
	"github.com/YuanZhe-99/MyGo-UI/reactive"
)

// connSnap snapshots connection, mode, helper, and stale status for reactive
// chrome and network views without exposing App.mu to signal listeners.
type connSnap struct {
	connected      bool
	stale          bool
	connErr        string
	socket         string
	info           localapi.Info
	helperSt       helper.Status
	helperOutdated bool
	modeErr        string
}

func connSnapEqual(a, b connSnap) bool {
	return a.connected == b.connected &&
		a.stale == b.stale &&
		a.connErr == b.connErr &&
		a.socket == b.socket &&
		a.helperOutdated == b.helperOutdated &&
		a.modeErr == b.modeErr &&
		reflect.DeepEqual(a.info, b.info) &&
		reflect.DeepEqual(a.helperSt, b.helperSt)
}

// toastSnap snapshots the visible toast message.
type toastSnap struct {
	text string
	err  bool
	at   time.Time
}

func toastSnapEqual(a, b toastSnap) bool {
	return a.text == b.text && a.err == b.err && a.at.Equal(b.at)
}

func focusSnapEqual(a, b settingsFocus) bool {
	return a.title == b.title && a.until.Equal(b.until)
}

// tourSnap snapshots App.tour so the welcome tour and replay sheet follow
// step, direction, and choice transitions reactively.
type tourSnap struct {
	active  bool
	step    tourStep
	dir     int
	mode    runChoice
	noTUN   bool
	replay  bool
	askSkip bool
}

func tourSnapOf(t *tour) tourSnap {
	if t == nil {
		return tourSnap{}
	}
	return tourSnap{
		active:  true,
		step:    t.step,
		dir:     t.dir,
		mode:    t.mode,
		noTUN:   t.noTUN,
		replay:  t.replay,
		askSkip: t.askSkip,
	}
}

// appUpdSnap snapshots app update availability, progress, and core update tag.
type appUpdSnap struct {
	available      bool
	version        string
	notes          string
	updating       bool
	progress       float64
	coreUpdate     string
	helperOutdated bool
}

// phoneSheetsSignals holds the per-sheet signals backing mobile.Sheet.
type phoneSheetsSignals struct {
	nav, rail, theme, badge, lang, wifi, apps, power, inboundPower *ui.Signal[bool]
	wifiName                                                       *ui.Signal[string]
}

// trayPanelSignals holds the reactive signal subset for one open desktop tray
// quick panel flyout so opening or closing the panel never overwrites or
// clears the main window's App.sig or App.uiCtx.
type trayPanelSignals struct {
	ctx      *ui.Context
	prefs    *ui.Signal[Prefs]
	conn     *ui.Signal[connSnap]
	busy     *ui.Signal[map[string]bool]
	networks *ui.Signal[[]localapi.NetworkStatus]
	settings *ui.Signal[localapi.Settings]
}

// appSignals holds the retained UI's domain signals synced from App on state
// changes without ever writing signals inside a view build or holding App.mu.
type appSignals struct {
	page          *ui.Signal[page]
	selected      *ui.Signal[string]
	fullScreen    *ui.Signal[bool]
	prefs         *ui.Signal[Prefs]
	openAtLogin   *ui.Signal[bool]
	customTrayGen *ui.Signal[uint64]

	conn     *ui.Signal[connSnap]
	busy     *ui.Signal[map[string]bool]
	toast    *ui.Signal[toastSnap]
	networks *ui.Signal[[]localapi.NetworkStatus]

	trafficVer   *ui.Signal[uint64]
	detailsVer   *ui.Signal[uint64]
	eventsVer    *ui.Signal[uint64]
	settings     *ui.Signal[localapi.Settings]
	summariesVer *ui.Signal[uint64]
	exitTestsVer *ui.Signal[uint64]
	expandedVer  *ui.Signal[uint64]

	netTab   *ui.Signal[int]
	window5m *ui.Signal[int]
	chartSel *ui.Signal[int]

	settingsOpen  *ui.Signal[bool]
	settingsAt    *ui.Signal[settingsPage]
	settingsQuery *ui.Signal[string]
	settingsFocus *ui.Signal[settingsFocus]

	tourSheetOpen *ui.Signal[bool]
	tourState     *ui.Signal[tourSnap]

	createOpen *ui.Signal[bool]
	createVer  *ui.Signal[uint64]
	editorVer  *ui.Signal[uint64]

	certDlgOpen *ui.Signal[bool]
	certDlgVer  *ui.Signal[uint64]
	caDlgOpen   *ui.Signal[bool]
	caDlgVer    *ui.Signal[uint64]
	dnsDlgOpen  *ui.Signal[bool]
	dnsDlgVer   *ui.Signal[uint64]
	signDlgOpen *ui.Signal[bool]
	signDlgVer  *ui.Signal[uint64]

	coresVer *ui.Signal[uint64]
	certsVer *ui.Signal[uint64]
	dnsVer   *ui.Signal[uint64]
	tsVer    *ui.Signal[uint64]
	exitVer  *ui.Signal[uint64]
	compVer  *ui.Signal[uint64]
	updVer   *ui.Signal[uint64]
	appUpd   *ui.Signal[appUpdSnap]

	phoneTab    *ui.Signal[int]
	phoneRouter *ui.Router
	posture     *ui.Signal[handset.Posture]
	phoneScroll reactive.ScrollRegistry
	phoneOpen   *ui.Signal[string]
	phoneAdding *ui.Signal[bool]
	phonePage   *ui.Signal[string]
	phoneVPNVer *ui.Signal[uint64]
	phoneSheets phoneSheetsSignals

	// Cached change-detection snapshots updated by syncSignals so post-mount
	// mutations via App.update never miss a bump.
	lastTraffic   map[string][]localapi.TrafficPoint
	lastDetails   map[string]*localapi.NetworkDetail
	lastEvents    []health.Event
	lastSummaries map[string]netSummary
	lastExitTests map[string]*localapi.ExitTestResult
	lastExpanded  map[string]bool

	lastCreatePtr  *createDialog
	lastCreateVer  uint64
	lastEditorPtr  *configEditor
	lastEditorVer  uint64
	lastCertDlgPtr *certJobDialog
	lastCertDlgVer uint64
	lastCaDlgPtr   *caDialog
	lastCaDlgVer   uint64
	lastDnsDlgPtr  *dnsDialog
	lastDnsDlgVer  uint64
	lastSignDlgPtr *signIn
	lastSignDlgVer uint64

	lastCores    coresState
	lastCoresVer uint64
	lastCerts    certsState
	lastCertsVer uint64
	lastDNS      dnsState
	lastDNSVer   uint64
	lastTS       tsState
	lastTSVer    uint64
	lastExit     exitState
	lastExitVer  uint64
	lastComp     computersState
	lastCompVer  uint64
	lastUpd      updatesState
	lastUpdVer   uint64
	lastPhoneVPN phoneVPN
	lastPVPNVer  uint64
}

func cloneTraffic(m map[string][]localapi.TrafficPoint) map[string][]localapi.TrafficPoint {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string][]localapi.TrafficPoint, len(m))
	for k, v := range m {
		out[k] = slices.Clone(v)
	}
	return out
}

// clonePeerServices returns a deep copy of peer service records so signal
// snapshots never alias slices or metadata maps mutated in App.
func clonePeerServices(svcs []localapi.PeerService) []localapi.PeerService {
	if len(svcs) == 0 {
		return nil
	}
	out := make([]localapi.PeerService, len(svcs))
	for i, sv := range svcs {
		sv.Protos = slices.Clone(sv.Protos)
		sv.Meta = maps.Clone(sv.Meta)
		out[i] = sv
	}
	return out
}

// cloneInfo returns a deep copy of daemon Info, including Fusion conflicts
// and AppAssistant connected app slices, for safe signal change detection.
func cloneInfo(in localapi.Info) localapi.Info {
	cp := in
	if in.Fusion != nil {
		f := *in.Fusion
		if len(in.Fusion.Conflicts) > 0 {
			f.Conflicts = make([]localapi.RouteConflict, len(in.Fusion.Conflicts))
			for i, cf := range in.Fusion.Conflicts {
				cf.Shadowed = slices.Clone(cf.Shadowed)
				cf.ShadowedNames = slices.Clone(cf.ShadowedNames)
				f.Conflicts[i] = cf
			}
		}
		cp.Fusion = &f
	}
	if in.AppAssistant != nil {
		as := *in.AppAssistant
		if len(in.AppAssistant.Apps) > 0 {
			as.Apps = make([]localapi.ConnectedApp, len(in.AppAssistant.Apps))
			for i, ap := range in.AppAssistant.Apps {
				ap.Services = clonePeerServices(ap.Services)
				as.Apps[i] = ap
			}
		}
		cp.AppAssistant = &as
	}
	return cp
}

// cloneSettings returns a deep copy of daemon Settings, cloning slice fields
// and the optional AppBridge pointer so edits never alias cached state.
func cloneSettings(in localapi.Settings) localapi.Settings {
	cp := in
	cp.NoBalanceComputers = slices.Clone(in.NoBalanceComputers)
	cp.NetworkPriority = slices.Clone(in.NetworkPriority)
	if in.AppBridge != nil {
		v := *in.AppBridge
		cp.AppBridge = &v
	}
	return cp
}

func cloneDetails(m map[string]*localapi.NetworkDetail) map[string]*localapi.NetworkDetail {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]*localapi.NetworkDetail, len(m))
	for k, v := range m {
		if v != nil {
			cp := *v
			cp.Peers = slices.Clone(v.Peers)
			for i := range cp.Peers {
				cp.Peers[i].Subnets = slices.Clone(cp.Peers[i].Subnets)
				cp.Peers[i].Conns = slices.Clone(cp.Peers[i].Conns)
				if cp.Peers[i].Computer != nil {
					pc := *cp.Peers[i].Computer
					pc.Others = slices.Clone(pc.Others)
					pc.Services = clonePeerServices(pc.Services)
					cp.Peers[i].Computer = &pc
				}
			}
			cp.Listeners = slices.Clone(v.Listeners)
			cp.ProxyCIDRs = slices.Clone(v.ProxyCIDRs)
			cp.PublicIPs = slices.Clone(v.PublicIPs)
			out[k] = &cp
		} else {
			out[k] = nil
		}
	}
	return out
}

func cloneExitTests(m map[string]*localapi.ExitTestResult) map[string]*localapi.ExitTestResult {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]*localapi.ExitTestResult, len(m))
	for k, v := range m {
		if v != nil {
			cp := *v
			out[k] = &cp
		} else {
			out[k] = nil
		}
	}
	return out
}

func cloneCertsState(st certsState) certsState {
	cp := st
	if st.status != nil {
		s := *st.status
		s.Jobs = slices.Clone(st.status.Jobs)
		cp.status = &s
	}
	return cp
}

func cloneDNSState(st dnsState) dnsState {
	cp := st
	if st.status != nil {
		s := *st.status
		s.Zones = slices.Clone(st.status.Zones)
		s.Upstreams = slices.Clone(st.status.Upstreams)
		s.Networks = slices.Clone(st.status.Networks)
		s.Records = slices.Clone(st.status.Records)
		s.Conflicts = slices.Clone(st.status.Conflicts)
		s.Recent = slices.Clone(st.status.Recent)
		cp.status = &s
	}
	if st.result != nil {
		r := *st.result
		cp.result = &r
	}
	return cp
}

func cloneExitState(st exitState) exitState {
	cp := st
	if st.page != nil {
		p := *st.page
		p.Candidates = slices.Clone(st.page.Candidates)
		cp.page = &p
	}
	return cp
}

// cloneCompList returns a deep copy of recognized computer entries including
// their path and advertised service slices.
func cloneCompList(list []localapi.ComputerInfo) []localapi.ComputerInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]localapi.ComputerInfo, len(list))
	for i, pc := range list {
		pc.Paths = slices.Clone(pc.Paths)
		pc.Services = clonePeerServices(pc.Services)
		out[i] = pc
	}
	return out
}

func cloneCompState(st computersState) computersState {
	cp := st
	if st.view != nil {
		v := *st.view
		v.List = cloneCompList(st.view.List)
		v.Peers = cloneCompList(st.view.Peers)
		cp.view = &v
	}
	return cp
}

func clonePhoneVPN(v phoneVPN) phoneVPN {
	cp := v
	cp.pol.TrustedWiFi = slices.Clone(v.pol.TrustedWiFi)
	cp.pol.WiFiOnly = slices.Clone(v.pol.WiFiOnly)
	cp.pol.NoPassiveInbound = slices.Clone(v.pol.NoPassiveInbound)
	cp.pol.Outside = slices.Clone(v.pol.Outside)
	cp.apps = slices.Clone(v.apps)
	return cp
}

// initSignals creates the signal tree for the current reactive root and wires
// cleanup when that root unmounts.
// Returns: the initialized appSignals bound to the current UI context's reactive owner.
// Side effects: stores sig and uiCtx on App and registers ui.OnCleanup.
// Notes: performs no signal writes during view mount so OwnedWrites stays zero.
func (a *App) initSignals() *appSignals {
	c := ui.Current()
	a.mu.Lock()
	if a.page == pageWelcome && a.tour == nil {
		a.tour = &tour{}
	}
	pg := a.page
	sel := a.selected
	fs := a.fullScreen
	prefs := a.prefs
	login := a.openAtLogin
	trayGen := a.trayGen
	conn := connSnap{
		connected:      a.connected,
		stale:          a.stale(),
		connErr:        a.connErr,
		socket:         a.socket,
		info:           cloneInfo(a.info),
		helperSt:       a.helperSt,
		helperOutdated: a.helperOutdated,
		modeErr:        a.modeErr,
	}
	busy := maps.Clone(a.busy)
	toast := toastSnap{text: a.toast, err: a.toastErr, at: a.toastAt}
	nets := slices.Clone(a.networks)
	tVer := a.trafficVer
	dVer := a.detailsVer
	eVer := a.eventsVer
	settings := cloneSettings(a.settings)
	sVer := a.summariesVer
	etVer := a.exitTestsVer
	exVer := a.expandedVer
	netTab := a.netTab
	w5 := a.window5m
	cSel := a.chartSel
	setOpen := a.settingsOpen
	setAt := a.settingsAt
	setQuery := a.settingsQuery
	setFocus := a.settingsFocus
	tSnap := tourSnapOf(a.tour)
	tSheetOpen := a.tour != nil && a.tour.replay && a.page != pageWelcome
	createOpen := a.createDlg != nil && !a.phoneLayout()
	createVer := a.createVer
	edVer := a.editorVer
	certOpen := a.certDlg != nil
	certDlgVer := a.certDlgVer
	caOpen := a.caDlg != nil
	caDlgVer := a.caDlgVer
	dnsOpen := a.dnsDlg != nil
	dnsDlgVer := a.dnsDlgVer
	signOpen := a.signDlg != nil
	signDlgVer := a.signDlgVer
	coresV := a.coresVer
	certsV := a.certsVer
	dnsV := a.dnsVer
	tsV := a.tsVer
	exitV := a.exitVer
	compV := a.compVer
	updV := a.updVer
	updSnap := appUpdSnap{
		available:      a.appUpdate != nil,
		updating:       a.updating,
		progress:       a.updateProgress,
		coreUpdate:     a.coreUpdate,
		helperOutdated: a.helperOutdated,
	}
	if a.appUpdate != nil {
		updSnap.version = a.appUpdate.Version
		updSnap.notes = a.appUpdate.Notes
	}
	pTab := a.phone.tab
	pOpen := a.phone.open
	pAdding := a.phone.adding
	pPage := a.phone.page
	pVPNV := a.phoneVPNVer
	pSheets := a.phone.sheets

	lastTraffic := cloneTraffic(a.traffic)
	lastDetails := cloneDetails(a.details)
	lastEvents := slices.Clone(a.events)
	lastSummaries := maps.Clone(a.summaries)
	lastExitTests := cloneExitTests(a.exitTests)
	lastExpanded := maps.Clone(a.expanded)
	lastCreatePtr, lastEditorPtr := a.createDlg, a.editor
	lastCertDlgPtr, lastCaDlgPtr := a.certDlg, a.caDlg
	lastDnsDlgPtr, lastSignDlgPtr := a.dnsDlg, a.signDlg
	lastCores := coresState{
		loaded:      a.coresView.loaded,
		cores:       slices.Clone(a.coresView.cores),
		releases:    slices.Clone(a.coresView.releases),
		checked:     a.coresView.checked,
		mini:        slices.Clone(a.coresView.mini),
		miniChecked: a.coresView.miniChecked,
	}
	lastCerts := cloneCertsState(a.certsView)
	lastDNS := cloneDNSState(a.dnsView)
	lastTS := tsState{
		loaded:      a.tsView.loaded,
		api:         a.tsView.api,
		cores:       slices.Clone(a.tsView.cores),
		releases:    slices.Clone(a.tsView.releases),
		checked:     a.tsView.checked,
		unstable:    a.tsView.unstable,
		system:      a.tsView.system,
		sysAt:       a.tsView.sysAt,
		brewDir:     a.tsView.brewDir,
		brewVersion: a.tsView.brewVersion,
		building:    a.tsView.building,
		buildTools:  a.tsView.buildTools,
		mac:         a.tsView.mac,
	}
	lastExit := cloneExitState(a.exitView)
	lastComp := cloneCompState(a.compView)
	lastUpd := updatesState{
		loaded:   a.updView.loaded,
		loadedAt: a.updView.loadedAt,
		list:     slices.Clone(a.updView.list),
	}
	lastPVPN := clonePhoneVPN(a.phone.vpn)
	a.mu.Unlock()

	sig := &appSignals{
		page:          ui.NewSignal(pg),
		selected:      ui.NewSignal(sel),
		fullScreen:    ui.NewSignal(fs),
		prefs:         ui.NewSignalFunc(prefs, func(x, y Prefs) bool { return reflect.DeepEqual(x, y) }),
		openAtLogin:   ui.NewSignal(login),
		customTrayGen: ui.NewSignal(trayGen),

		conn:     ui.NewSignalFunc(conn, connSnapEqual),
		busy:     ui.NewSignalFunc(busy, maps.Equal[map[string]bool]),
		toast:    ui.NewSignalFunc(toast, toastSnapEqual),
		networks: ui.NewSignalFunc(nets, func(x, y []localapi.NetworkStatus) bool { return reflect.DeepEqual(x, y) }),

		trafficVer:   ui.NewSignal(tVer),
		detailsVer:   ui.NewSignal(dVer),
		eventsVer:    ui.NewSignal(eVer),
		settings:     ui.NewSignalFunc(settings, func(x, y localapi.Settings) bool { return reflect.DeepEqual(x, y) }),
		summariesVer: ui.NewSignal(sVer),
		exitTestsVer: ui.NewSignal(etVer),
		expandedVer:  ui.NewSignal(exVer),

		netTab:   ui.NewSignal(netTab),
		window5m: ui.NewSignal(w5),
		chartSel: ui.NewSignal(cSel),

		settingsOpen:  ui.NewSignal(setOpen),
		settingsAt:    ui.NewSignal(setAt),
		settingsQuery: ui.NewSignal(setQuery),
		settingsFocus: ui.NewSignalFunc(setFocus, focusSnapEqual),

		tourSheetOpen: ui.NewSignal(tSheetOpen),
		tourState:     ui.NewSignal(tSnap),

		createOpen: ui.NewSignal(createOpen),
		createVer:  ui.NewSignal(createVer),
		editorVer:  ui.NewSignal(edVer),

		certDlgOpen: ui.NewSignal(certOpen),
		certDlgVer:  ui.NewSignal(certDlgVer),
		caDlgOpen:   ui.NewSignal(caOpen),
		caDlgVer:    ui.NewSignal(caDlgVer),
		dnsDlgOpen:  ui.NewSignal(dnsOpen),
		dnsDlgVer:   ui.NewSignal(dnsDlgVer),
		signDlgOpen: ui.NewSignal(signOpen),
		signDlgVer:  ui.NewSignal(signDlgVer),

		coresVer: ui.NewSignal(coresV),
		certsVer: ui.NewSignal(certsV),
		dnsVer:   ui.NewSignal(dnsV),
		tsVer:    ui.NewSignal(tsV),
		exitVer:  ui.NewSignal(exitV),
		compVer:  ui.NewSignal(compV),
		updVer:   ui.NewSignal(updV),
		appUpd:   ui.NewSignal(updSnap),

		phoneTab:    ui.NewSignal(pTab),
		posture:     ui.NewSignal(handset.Posture{}),
		phoneScroll: make(reactive.ScrollRegistry),
		phoneOpen:   ui.NewSignal(pOpen),
		phoneAdding: ui.NewSignal(pAdding),
		phonePage:   ui.NewSignal(pPage),
		phoneVPNVer: ui.NewSignal(pVPNV),
		phoneSheets: phoneSheetsSignals{
			nav:          ui.NewSignal(pSheets.nav),
			rail:         ui.NewSignal(pSheets.rail),
			theme:        ui.NewSignal(pSheets.theme),
			badge:        ui.NewSignal(pSheets.badge),
			lang:         ui.NewSignal(pSheets.lang),
			wifi:         ui.NewSignal(pSheets.wifi),
			apps:         ui.NewSignal(pSheets.apps),
			power:        ui.NewSignal(pSheets.power),
			inboundPower: ui.NewSignal(pSheets.inboundPower),
			wifiName:     ui.NewSignal(pSheets.wifiName),
		},

		lastTraffic:    lastTraffic,
		lastDetails:    lastDetails,
		lastEvents:     lastEvents,
		lastSummaries:  lastSummaries,
		lastExitTests:  lastExitTests,
		lastExpanded:   lastExpanded,
		lastCreatePtr:  lastCreatePtr,
		lastCreateVer:  createVer,
		lastEditorPtr:  lastEditorPtr,
		lastEditorVer:  edVer,
		lastCertDlgPtr: lastCertDlgPtr,
		lastCertDlgVer: certDlgVer,
		lastCaDlgPtr:   lastCaDlgPtr,
		lastCaDlgVer:   caDlgVer,
		lastDnsDlgPtr:  lastDnsDlgPtr,
		lastDnsDlgVer:  dnsDlgVer,
		lastSignDlgPtr: lastSignDlgPtr,
		lastSignDlgVer: signDlgVer,
		lastCores:      lastCores,
		lastCoresVer:   coresV,
		lastCerts:      lastCerts,
		lastCertsVer:   certsV,
		lastDNS:        lastDNS,
		lastDNSVer:     dnsV,
		lastTS:         lastTS,
		lastTSVer:      tsV,
		lastExit:       lastExit,
		lastExitVer:    exitV,
		lastComp:       lastComp,
		lastCompVer:    compV,
		lastUpd:        lastUpd,
		lastUpdVer:     updV,
		lastPhoneVPN:   lastPVPN,
		lastPVPNVer:    pVPNV,
	}

	a.mu.Lock()
	a.sig = sig
	a.uiCtx = c
	a.mu.Unlock()
	ui.OnCleanup(func() {
		a.mu.Lock()
		if a.sig == sig {
			a.sig = nil
			a.uiCtx = nil
		}
		a.mu.Unlock()
	})
	return sig
}

// initTraySignals creates a lightweight reactive signal subset for a desktop
// tray quick panel flyout and registers cleanup when that flyout closes.
// Returns: the initialized trayPanelSignals for the current flyout view.
// Side effects: appends the signal set to App.traySigs and registers
// ui.OnCleanup to remove it without disturbing App.sig or App.uiCtx.
// Notes: snapshots live App state under App.mu with zero signal writes during
// mount so FitContent renders fresh state on frame 1 and OwnedWrites stays 0.
func (a *App) initTraySignals() *trayPanelSignals {
	c := ui.Current()
	a.mu.Lock()
	prefs := a.prefs
	conn := connSnap{
		connected:      a.connected,
		stale:          a.stale(),
		connErr:        a.connErr,
		socket:         a.socket,
		info:           cloneInfo(a.info),
		helperSt:       a.helperSt,
		helperOutdated: a.helperOutdated,
		modeErr:        a.modeErr,
	}
	busy := maps.Clone(a.busy)
	nets := slices.Clone(a.networks)
	settings := cloneSettings(a.settings)
	a.mu.Unlock()

	ts := &trayPanelSignals{
		ctx:      c,
		prefs:    ui.NewSignalFunc(prefs, func(x, y Prefs) bool { return reflect.DeepEqual(x, y) }),
		conn:     ui.NewSignalFunc(conn, connSnapEqual),
		busy:     ui.NewSignalFunc(busy, maps.Equal[map[string]bool]),
		networks: ui.NewSignalFunc(nets, func(x, y []localapi.NetworkStatus) bool { return reflect.DeepEqual(x, y) }),
		settings: ui.NewSignalFunc(settings, func(x, y localapi.Settings) bool { return reflect.DeepEqual(x, y) }),
	}

	return a.traySigs.Mount(func() *trayPanelSignals { return ts })
}

// syncSignals snapshots App state under App.mu, releases App.mu, and updates
// all changed signals on the UI thread for both the main window and any open
// desktop tray quick panel.
// Side effects: updates a.sig and a.traySigs signals on change.
// Notes: must be called on the UI thread (Window.Update or Context.Post) and
// never while holding App.mu so signal effects never re-enter App.mu.
func (a *App) syncSignals() {
	a.mu.Lock()
	if !a.visible && a.phoneLayout() {
		a.mu.Unlock()
		return // A frame queued before onStop must also wait for onResume.
	}
	s := a.sig
	if !a.visible {
		s = nil
	} // Only the flyout consumes updates while the main window is hidden.
	trays := a.traySigs.Snapshot()
	if s == nil && len(trays) == 0 {
		a.mu.Unlock()
		return
	}

	prefs := a.prefs
	conn := connSnap{
		connected:      a.connected,
		stale:          a.stale(),
		connErr:        a.connErr,
		socket:         a.socket,
		info:           cloneInfo(a.info),
		helperSt:       a.helperSt,
		helperOutdated: a.helperOutdated,
		modeErr:        a.modeErr,
	}
	busy := maps.Clone(a.busy)
	nets := slices.Clone(a.networks)
	settings := cloneSettings(a.settings)
	if s == nil {
		a.mu.Unlock()
		for _, ts := range trays {
			ts.prefs.Set(prefs)
			ts.conn.Set(conn)
			ts.busy.Set(busy)
			ts.networks.Set(nets)
			ts.settings.Set(settings)
		}
		return
	}

	pg := a.page
	sel := a.selected
	fs := a.fullScreen
	login := a.openAtLogin
	trayGen := a.trayGen
	toast := toastSnap{text: a.toast, err: a.toastErr, at: a.toastAt}

	netTab := a.netTab
	w5 := a.window5m
	cSel := a.chartSel

	setOpen := a.settingsOpen
	setAt := a.settingsAt
	setQuery := a.settingsQuery
	setFocus := a.settingsFocus
	tSnap := tourSnapOf(a.tour)
	tSheetOpen := a.tour != nil && a.tour.replay && a.page != pageWelcome
	createOpen := a.createDlg != nil && !a.phoneLayout()
	certOpen := a.certDlg != nil
	caOpen := a.caDlg != nil
	dnsOpen := a.dnsDlg != nil
	signOpen := a.signDlg != nil

	updSnap := appUpdSnap{
		available:      a.appUpdate != nil,
		updating:       a.updating,
		progress:       a.updateProgress,
		coreUpdate:     a.coreUpdate,
		helperOutdated: a.helperOutdated,
	}
	if a.appUpdate != nil {
		updSnap.version = a.appUpdate.Version
		updSnap.notes = a.appUpdate.Notes
	}

	pTab := a.phone.tab
	pOpen := a.phone.open
	pAdding := a.phone.adding
	pPage := a.phone.page
	pSheets := a.phone.sheets

	trafficChanged := a.trafficVer != s.trafficVer.Peek() || !reflect.DeepEqual(s.lastTraffic, a.traffic)
	var trafficCopy map[string][]localapi.TrafficPoint
	if trafficChanged {
		a.trafficVer++
		trafficCopy = cloneTraffic(a.traffic)
	}
	tVer := a.trafficVer

	detailsChanged := a.detailsVer != s.detailsVer.Peek() || !reflect.DeepEqual(s.lastDetails, a.details)
	var detailsCopy map[string]*localapi.NetworkDetail
	if detailsChanged {
		a.detailsVer++
		detailsCopy = cloneDetails(a.details)
	}
	dVer := a.detailsVer

	eventsChanged := a.eventsVer != s.eventsVer.Peek() || !reflect.DeepEqual(s.lastEvents, a.events)
	var eventsCopy []health.Event
	if eventsChanged {
		a.eventsVer++
		eventsCopy = slices.Clone(a.events)
	}
	eVer := a.eventsVer

	summariesChanged := a.summariesVer != s.summariesVer.Peek() || !reflect.DeepEqual(s.lastSummaries, a.summaries)
	var summariesCopy map[string]netSummary
	if summariesChanged {
		a.summariesVer++
		summariesCopy = maps.Clone(a.summaries)
	}
	sVer := a.summariesVer

	exitTestsChanged := a.exitTestsVer != s.exitTestsVer.Peek() || !reflect.DeepEqual(s.lastExitTests, a.exitTests)
	var exitTestsCopy map[string]*localapi.ExitTestResult
	if exitTestsChanged {
		a.exitTestsVer++
		exitTestsCopy = cloneExitTests(a.exitTests)
	}
	etVer := a.exitTestsVer

	expandedChanged := a.expandedVer != s.expandedVer.Peek() || !maps.Equal(s.lastExpanded, a.expanded)
	var expandedCopy map[string]bool
	if expandedChanged {
		a.expandedVer++
		expandedCopy = maps.Clone(a.expanded)
	}
	exVer := a.expandedVer

	createPtr := a.createDlg
	createVer := a.createVer
	createChanged := createPtr != s.lastCreatePtr || createVer != s.lastCreateVer
	if createChanged {
		a.createVer++
		createVer = a.createVer
	}

	editorPtr := a.editor
	edVer := a.editorVer
	editorChanged := editorPtr != s.lastEditorPtr || edVer != s.lastEditorVer
	if editorChanged {
		a.editorVer++
		edVer = a.editorVer
	}

	certDlgPtr := a.certDlg
	certDlgVer := a.certDlgVer
	certDlgChanged := certDlgPtr != s.lastCertDlgPtr || certDlgVer != s.lastCertDlgVer
	if certDlgChanged {
		a.certDlgVer++
		certDlgVer = a.certDlgVer
	}

	caDlgPtr := a.caDlg
	caDlgVer := a.caDlgVer
	caDlgChanged := caDlgPtr != s.lastCaDlgPtr || caDlgVer != s.lastCaDlgVer
	if caDlgChanged {
		a.caDlgVer++
		caDlgVer = a.caDlgVer
	}

	dnsDlgPtr := a.dnsDlg
	dnsDlgVer := a.dnsDlgVer
	dnsDlgChanged := dnsDlgPtr != s.lastDnsDlgPtr || dnsDlgVer != s.lastDnsDlgVer
	if dnsDlgChanged {
		a.dnsDlgVer++
		dnsDlgVer = a.dnsDlgVer
	}

	signDlgPtr := a.signDlg
	signDlgVer := a.signDlgVer
	signDlgChanged := signDlgPtr != s.lastSignDlgPtr || signDlgVer != s.lastSignDlgVer
	if signDlgChanged {
		a.signDlgVer++
		signDlgVer = a.signDlgVer
	}

	coresChanged := a.coresVer != s.lastCoresVer || !reflect.DeepEqual(s.lastCores, a.coresView)
	var coresCopy coresState
	if coresChanged {
		a.coresVer++
		coresCopy = coresState{
			loaded:      a.coresView.loaded,
			cores:       slices.Clone(a.coresView.cores),
			releases:    slices.Clone(a.coresView.releases),
			checked:     a.coresView.checked,
			mini:        slices.Clone(a.coresView.mini),
			miniChecked: a.coresView.miniChecked,
		}
	}
	coresV := a.coresVer

	certsChanged := a.certsVer != s.lastCertsVer ||
		s.lastCerts.loaded != a.certsView.loaded ||
		!s.lastCerts.loadedAt.Equal(a.certsView.loadedAt) ||
		s.lastCerts.err != a.certsView.err ||
		s.lastCerts.helper != a.certsView.helper ||
		!reflect.DeepEqual(s.lastCerts.status, a.certsView.status)
	var certsCopy certsState
	if certsChanged {
		a.certsVer++
		certsCopy = cloneCertsState(a.certsView)
	}
	certsV := a.certsVer

	dnsChanged := a.dnsVer != s.lastDNSVer ||
		s.lastDNS.loaded != a.dnsView.loaded ||
		!s.lastDNS.loadedAt.Equal(a.dnsView.loadedAt) ||
		s.lastDNS.err != a.dnsView.err ||
		s.lastDNS.lookup != a.dnsView.lookup ||
		!reflect.DeepEqual(s.lastDNS.status, a.dnsView.status) ||
		!reflect.DeepEqual(s.lastDNS.result, a.dnsView.result)
	var dnsCopy dnsState
	if dnsChanged {
		a.dnsVer++
		dnsCopy = cloneDNSState(a.dnsView)
	}
	dnsV := a.dnsVer

	tsChanged := a.tsVer != s.lastTSVer ||
		s.lastTS.loaded != a.tsView.loaded ||
		s.lastTS.api != a.tsView.api ||
		s.lastTS.checked != a.tsView.checked ||
		s.lastTS.unstable != a.tsView.unstable ||
		!s.lastTS.sysAt.Equal(a.tsView.sysAt) ||
		s.lastTS.brewDir != a.tsView.brewDir ||
		s.lastTS.brewVersion != a.tsView.brewVersion ||
		s.lastTS.building != a.tsView.building ||
		s.lastTS.buildTools != a.tsView.buildTools ||
		s.lastTS.mac != a.tsView.mac ||
		s.lastTS.system != a.tsView.system ||
		!reflect.DeepEqual(s.lastTS.cores, a.tsView.cores) ||
		!reflect.DeepEqual(s.lastTS.releases, a.tsView.releases)
	var tsCopy tsState
	if tsChanged {
		a.tsVer++
		tsCopy = tsState{
			loaded:      a.tsView.loaded,
			api:         a.tsView.api,
			cores:       slices.Clone(a.tsView.cores),
			releases:    slices.Clone(a.tsView.releases),
			checked:     a.tsView.checked,
			unstable:    a.tsView.unstable,
			system:      a.tsView.system,
			sysAt:       a.tsView.sysAt,
			brewDir:     a.tsView.brewDir,
			brewVersion: a.tsView.brewVersion,
			building:    a.tsView.building,
			buildTools:  a.tsView.buildTools,
			mac:         a.tsView.mac,
		}
	}
	tsV := a.tsVer

	exitChanged := a.exitVer != s.lastExitVer ||
		s.lastExit.loaded != a.exitView.loaded ||
		!s.lastExit.loadedAt.Equal(a.exitView.loadedAt) ||
		s.lastExit.err != a.exitView.err ||
		!reflect.DeepEqual(s.lastExit.page, a.exitView.page)
	var exitCopy exitState
	if exitChanged {
		a.exitVer++
		exitCopy = cloneExitState(a.exitView)
	}
	exitV := a.exitVer

	compChanged := a.compVer != s.lastCompVer ||
		s.lastComp.loaded != a.compView.loaded ||
		!s.lastComp.loadedAt.Equal(a.compView.loadedAt) ||
		s.lastComp.err != a.compView.err ||
		!reflect.DeepEqual(s.lastComp.view, a.compView.view)
	var compCopy computersState
	if compChanged {
		a.compVer++
		compCopy = cloneCompState(a.compView)
	}
	compV := a.compVer

	updChanged := a.updVer != s.lastUpdVer ||
		s.lastUpd.loaded != a.updView.loaded ||
		!s.lastUpd.loadedAt.Equal(a.updView.loadedAt) ||
		!slices.Equal(s.lastUpd.list, a.updView.list)
	var updCopy updatesState
	if updChanged {
		a.updVer++
		updCopy = updatesState{
			loaded:   a.updView.loaded,
			loadedAt: a.updView.loadedAt,
			list:     slices.Clone(a.updView.list),
		}
	}
	updV := a.updVer

	pvpnChanged := a.phoneVPNVer != s.lastPVPNVer || !reflect.DeepEqual(s.lastPhoneVPN, a.phone.vpn)
	var pvpnCopy phoneVPN
	if pvpnChanged {
		a.phoneVPNVer++
		pvpnCopy = clonePhoneVPN(a.phone.vpn)
	}
	pvpnV := a.phoneVPNVer
	a.mu.Unlock()

	netTabChanged := s.netTab.Peek() != netTab
	w5Changed := s.window5m.Peek() != w5
	selChanged := s.selected.Peek() != sel

	s.page.Set(pg)
	s.selected.Set(sel)
	s.fullScreen.Set(fs)
	s.prefs.Set(prefs)
	s.openAtLogin.Set(login)
	s.customTrayGen.Set(trayGen)

	s.conn.Set(conn)
	s.busy.Set(busy)
	s.toast.Set(toast)
	s.networks.Set(nets)
	s.settings.Set(settings)

	for _, ts := range trays {
		ts.prefs.Set(prefs)
		ts.conn.Set(conn)
		ts.busy.Set(busy)
		ts.networks.Set(nets)
		ts.settings.Set(settings)
	}

	if netTabChanged {
		s.netTab.Set(netTab)
	}
	if w5Changed {
		s.window5m.Set(w5)
	}
	if selChanged || w5Changed {
		s.chartSel.Set(-1)
	}
	_ = cSel

	s.settingsOpen.Set(setOpen)
	s.settingsAt.Set(setAt)
	s.settingsQuery.Set(setQuery)
	s.settingsFocus.Set(setFocus)

	s.tourSheetOpen.Set(tSheetOpen)
	s.tourState.Set(tSnap)

	s.createOpen.Set(createOpen)
	s.certDlgOpen.Set(certOpen)
	s.caDlgOpen.Set(caOpen)
	s.dnsDlgOpen.Set(dnsOpen)
	s.signDlgOpen.Set(signOpen)

	s.appUpd.Set(updSnap)

	s.phoneTab.Set(pTab)
	s.phoneOpen.Set(pOpen)
	s.phoneAdding.Set(pAdding)
	s.phonePage.Set(pPage)

	s.phoneSheets.nav.Set(pSheets.nav)
	s.phoneSheets.rail.Set(pSheets.rail)
	s.phoneSheets.theme.Set(pSheets.theme)
	s.phoneSheets.badge.Set(pSheets.badge)
	s.phoneSheets.lang.Set(pSheets.lang)
	s.phoneSheets.wifi.Set(pSheets.wifi)
	s.phoneSheets.apps.Set(pSheets.apps)
	s.phoneSheets.power.Set(pSheets.power)
	s.phoneSheets.inboundPower.Set(pSheets.inboundPower)
	s.phoneSheets.wifiName.Set(pSheets.wifiName)

	if trafficChanged {
		s.lastTraffic = trafficCopy
		s.trafficVer.Set(tVer)
	}
	if detailsChanged {
		s.lastDetails = detailsCopy
		s.detailsVer.Set(dVer)
	}
	if eventsChanged {
		s.lastEvents = eventsCopy
		s.eventsVer.Set(eVer)
	}
	if summariesChanged {
		s.lastSummaries = summariesCopy
		s.summariesVer.Set(sVer)
	}
	if exitTestsChanged {
		s.lastExitTests = exitTestsCopy
		s.exitTestsVer.Set(etVer)
	}
	if expandedChanged {
		s.lastExpanded = expandedCopy
		s.expandedVer.Set(exVer)
	}
	if createChanged {
		s.lastCreatePtr = createPtr
		s.lastCreateVer = createVer
		s.createVer.Set(createVer)
	}
	if editorChanged {
		s.lastEditorPtr = editorPtr
		s.lastEditorVer = edVer
		s.editorVer.Set(edVer)
	}
	if certDlgChanged {
		s.lastCertDlgPtr = certDlgPtr
		s.lastCertDlgVer = certDlgVer
		s.certDlgVer.Set(certDlgVer)
	}
	if caDlgChanged {
		s.lastCaDlgPtr = caDlgPtr
		s.lastCaDlgVer = caDlgVer
		s.caDlgVer.Set(caDlgVer)
	}
	if dnsDlgChanged {
		s.lastDnsDlgPtr = dnsDlgPtr
		s.lastDnsDlgVer = dnsDlgVer
		s.dnsDlgVer.Set(dnsDlgVer)
	}
	if signDlgChanged {
		s.lastSignDlgPtr = signDlgPtr
		s.lastSignDlgVer = signDlgVer
		s.signDlgVer.Set(signDlgVer)
	}
	if coresChanged {
		s.lastCores = coresCopy
		s.lastCoresVer = coresV
		s.coresVer.Set(coresV)
	}
	if certsChanged {
		s.lastCerts = certsCopy
		s.lastCertsVer = certsV
		s.certsVer.Set(certsV)
	}
	if dnsChanged {
		s.lastDNS = dnsCopy
		s.lastDNSVer = dnsV
		s.dnsVer.Set(dnsV)
	}
	if tsChanged {
		s.lastTS = tsCopy
		s.lastTSVer = tsV
		s.tsVer.Set(tsV)
	}
	if exitChanged {
		s.lastExit = exitCopy
		s.lastExitVer = exitV
		s.exitVer.Set(exitV)
	}
	if compChanged {
		s.lastComp = compCopy
		s.lastCompVer = compV
		s.compVer.Set(compV)
	}
	if updChanged {
		s.lastUpd = updCopy
		s.lastUpdVer = updV
		s.updVer.Set(updV)
	}
	if pvpnChanged {
		s.lastPhoneVPN = pvpnCopy
		s.lastPVPNVer = pvpnV
		s.phoneVPNVer.Set(pvpnV)
	}
}

// dialogOverlay mounts a modal ui.DialogBase whose Escape or backdrop dismissal
// invokes onClose so App state stays synchronized with open.
func dialogOverlay(open *ui.Signal[bool], onClose func(), fn func(backdrop, panel ui.Element)) {
	forms.SettingsSheet(open, onClose, fn)
}

// phoneSheetOverlay mounts a mobile.Sheet whose drag or outside dismissal
// invokes onClose so App.phone.sheets stays synchronized with open.
func phoneSheetOverlay(open *ui.Signal[bool], onClose func(), o mobile.SheetOptions, content func()) {
	handset.SheetHost(open, onClose, o, content)
}

// syncSwitch creates a desktop switch synced to get and calling onChange on
// user flips.
// Inputs: get must read at least one reactive signal; label may be empty.
func syncSwitch(get func() bool, label string, onChange func(bool)) ui.Element {
	sig := reactive.SyncedSignal(get)
	return ui.Switch(sig, label).OnChange(func() {
		if onChange != nil {
			onChange(sig.Peek())
		}
	})
}

// syncSegmented creates a desktop segmented control synced to get and calling
// onChange when the user picks another segment.
// Inputs: get must read at least one reactive signal.
func syncSegmented(get func() int, onChange func(int), labels ...string) *ui.ChoiceElement {
	sig := reactive.SyncedSignal(get)
	ch := ui.Segmented(sig, labels...)
	ch.OnChange(func() {
		if onChange != nil {
			onChange(sig.Peek())
		}
	})
	return ch
}

// syncSelect creates a drop-down select synced to get and calling onChange when
// the user picks an option.
// Inputs: get must read at least one reactive signal.
func syncSelect[V ui.ListValue[string]](get func() string, options V, onChange func(string)) ui.Element {
	sig := reactive.SyncedSignal(get)
	return ui.Select(sig, options).OnChange(func() {
		if onChange != nil {
			onChange(sig.Peek())
		}
	})
}

// syncMobileSwitch creates a mobile.Switch synced to get and calling onChange
// on user flips.
// Notes: mobile.Switch updates its signal inside OnClick without SetChanged,
// so user flips are detected via ui.Watch while guarding model-driven writes.
func syncMobileSwitch(get func() bool, label string, onChange func(bool)) ui.Element {
	sig := ui.NewSignal(ui.Untrack(get))
	syncing := false
	ui.Watch(get, func(v, _ bool) {
		if sig.Peek() != v {
			syncing = true
			sig.Set(v)
			syncing = false
		}
	})
	first := true
	ui.Watch(sig.Get, func(v, _ bool) {
		if first {
			first = false
			return
		}
		if syncing || v == ui.Untrack(get) {
			return
		}
		if onChange != nil {
			onChange(v)
		}
	})
	return mobile.Switch(sig, label)
}

// refreshEvery calls fn at each interval while the current reactive scope
// remains mounted, cancelling the pending timer on cleanup.
// Side effects: schedules Context.After timers and registers ui.OnCleanup.
func refreshEvery(interval time.Duration, fn func()) {
	c := ui.Current()
	var cancel func()
	alive := true
	ui.OnCleanup(func() {
		alive = false
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})
	var schedule func()
	schedule = func() {
		cancel = c.After(interval, func() {
			if !alive {
				return
			}
			fn()
			schedule()
		})
	}
	schedule()
}
