// Package gui is the EasyTier MyGo desktop interface. It is a client of
// the daemon (internal/daemon): it starts the no-privileges daemon or
// connects to the privileged helper, keeps one session attached while it
// runs, and renders what the session pushes.
//
// Views are functions of App's state; background results reach them
// through Window.Update under App.mu (.agents/skills/mygo-maintenance).
package gui

import (
	"context"
	"errors"
	"log"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/helper"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	sharedtray "github.com/YuanZhe-99/MyGo-UI/tray"
)

// trafficKeep is how many traffic points the GUI keeps per network
// (15 minutes at one per second).
const trafficKeep = 900

// staleAfter marks pushed data as old when no frame arrived for this long
// (sessions push at least every few seconds).
const staleAfter = 6 * time.Second

// App is the GUI's state.
type App struct {
	mu sync.Mutex

	prefs  Prefs
	window *mygo.Window
	user   userDaemon

	// Connection.
	socket    string
	connected bool
	connErr   string
	lastPush  time.Time
	session   string
	info      localapi.Info
	helperSt  helper.Status

	// Data pushed by the daemon.
	networks []localapi.NetworkStatus
	traffic  map[string][]localapi.TrafficPoint
	events   []health.Event
	details  map[string]*localapi.NetworkDetail
	settings localapi.Settings

	// View state (main thread).
	page      page
	selected  string
	netTab    int // 0 peers, 1 routes, 2 events
	window5m  int // chart window: 0 1 min, 1 5 min, 2 15 min
	chartSel  int
	busy      map[string]bool
	expanded  map[string]bool // peer rows showing their connections
	exitTests map[string]*localapi.ExitTestResult
	toast     string
	toastErr  bool
	toastAt   time.Time
	editor    *configEditor
	createDlg *createDialog
	coresView coresState
	// certsView is Settings › Certificates; certDlg and caDlg its dialogs
	// (nil while closed).
	certsView certsState
	certDlg   *certJobDialog
	caDlg     *caDialog
	// dnsView is Settings > DNS; dnsDlg its dialog (nil while closed).
	dnsView dnsState
	dnsDlg  *dnsDialog
	// tsView is Settings › Tailscale, exitView Settings › Exit node;
	// signDlg a Tailscale network's sign-in dialog (nil while closed).
	tsView   tsState
	exitView exitState
	// compView is Settings › Same computer.
	compView computersState
	// phone is the phone layout's state (phone.go).
	phone    phoneState
	policyIO phonePolicyIO
	signDlg  *signIn
	// updView is what the daemon's unattended core updates last did.
	updView updatesState
	// summaries are the disconnected networks' configuration summaries,
	// read once per saved revision (stoppedView).
	summaries map[string]netSummary
	// The Settings sheet: whether it is open, its page, the search's words
	// and the setting a search hit leads to.
	settingsOpen  bool
	settingsAt    settingsPage
	settingsQuery string
	settingsFocus settingsFocus
	// tour is the first-run tour, or the same shown again from Settings;
	// nil while neither shows.
	tour *tour
	// coreUpdate is a newer stable EasyTier found by the daily check.
	coreUpdate string
	// appUpdate is a newer signed version of the app; updating pauses the
	// user daemon while it is installed (updateProgress 0–1).
	appUpdate      *mygo.Update
	updating       bool
	updateProgress float64
	// helperOutdated: the helper is another version and could not update
	// itself from a signed bundle; updating it needs approval.
	helperOutdated bool
	// modeErr is the latest run-mode switch or helper error, shown inline
	// in Settings › Run mode (above the sheet scrim, where toasts hide).
	modeErr    string
	quitting   bool
	visible    bool
	fullScreen bool // the window is in full screen: no title-bar strip
	tray       *Tray
	trayPanel  *mygo.Window // open desktop tray quick panel (nil while closed)
	// customTrayPNG, customTrayBmp and trayGen back the custom tray icon
	// preview and live tray reloads without disk I/O during rendering.
	customTrayPNG []byte
	customTrayBmp *ui.Bitmap
	trayGen       uint64
	// openAtLogin caches the login item (reading it needs the main thread).
	openAtLogin bool

	// Reactive UI root context, signal store, tray flyout signal subscribers,
	// and domain change counters.
	uiCtx                                                       *ui.Context
	sig                                                         *appSignals
	traySigs                                                    sharedtray.FlyoutHost[trayPanelSignals]
	trafficVer, detailsVer, eventsVer                           uint64
	summariesVer, exitTestsVer, expandedVer                     uint64
	createVer, editorVer                                        uint64
	certDlgVer, caDlgVer, dnsDlgVer, signDlgVer                 uint64
	coresVer, certsVer, dnsVer, tsVer, exitVer, compVer, updVer uint64
	phoneVPNVer                                                 uint64

	pendingNotes []func()

	ctx        context.Context
	cancel     context.CancelFunc
	sessCancel context.CancelFunc
	wake       chan struct{}
	detailWake chan struct{}
	lastWatch  []string
}

// page is the pane's content.
type page int

const (
	pageNetwork page = iota
	pageWelcome
	pageLogs
	pageEdit
)

// New creates the GUI state; Start connects it.
func New() *App {
	ctx, cancel := context.WithCancel(context.Background())
	customPNG := loadCustomTrayIcon()
	var customBmp *ui.Bitmap
	if len(customPNG) > 0 {
		customBmp, _ = ui.DecodeBitmap(customPNG)
	}
	a := &App{
		policyIO: phonePolicyIO{
			read:           phonehost.GetPolicy,
			write:          phonehost.SetPolicy,
			begin:          phonehost.BeginManual,
			consent:        phonehost.Consent,
			stopAll:        phonehost.StopAll,
			batteryIgnored: phonehost.BatteryOptimizationIgnored,
			requestBattery: phonehost.RequestIgnoreBatteryOptimizations,
			link:           phonehost.CurrentLink,
		},
		prefs: loadPrefs(), traffic: map[string][]localapi.TrafficPoint{}, details: map[string]*localapi.NetworkDetail{},
		settings:      localapi.Settings{NoBalance: true},
		customTrayPNG: customPNG, customTrayBmp: customBmp,
		summaries: map[string]netSummary{},
		busy:      map[string]bool{}, expanded: map[string]bool{}, exitTests: map[string]*localapi.ExitTestResult{}, chartSel: -1, window5m: 1, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), detailWake: make(chan struct{}, 1),
		visible: true,
	}
	if a.prefs.Mode == ModeUnset {
		a.page, a.tour = pageWelcome, &tour{}
	}
	return a
}

// SetWindow lets background updates redraw the window.
func (a *App) SetWindow(w *mygo.Window) {
	a.mu.Lock()
	a.window = w
	a.mu.Unlock()
}

// Start runs the connection loop (main thread, once the app is ready).
func (a *App) Start() {
	login := mygo.App.OpenAtLogin()
	a.mu.Lock()
	a.openAtLogin = login
	a.mu.Unlock()
	if runtime.GOOS == "android" {
		phonehost.SetLinkListener(func(l phonehost.Link) {
			a.update(func() {
				a.phone.vpn.link = l
				a.phoneVPNVer++
			})
		})
	}
	go a.connectLoop()
	go a.appUpdateLoop()
}

// Stop ends the session (Follow GUI networks stop) and the user daemon.
func (a *App) Stop() {
	if runtime.GOOS == "android" {
		phonehost.SetLinkListener(nil)
	}
	a.cancel()
	a.user.stop()
}

// update runs fn under the lock, redraws the window and refreshes the
// tray on the main thread when visible (or when the tray panel is open).
func (a *App) update(fn func()) {
	a.mu.Lock()
	fn()
	w, tr, vis, panel, uiCtx := a.window, a.tray, a.visible, a.trayPanel, a.uiCtx
	var trayCtxs []*ui.Context
	if w == nil {
		trays := a.traySigs.Snapshot()
		trayCtxs = make([]*ui.Context, 0, len(trays))
		for _, ts := range trays {
			if ts.ctx != nil {
				trayCtxs = append(trayCtxs, ts.ctx)
			}
		}
	}
	notes := a.pendingNotes
	a.pendingNotes = nil
	a.mu.Unlock()
	for _, n := range notes {
		n()
	}
	if w != nil && (vis || panel != nil) {
		w.Update(func() {
			a.syncSignals()
			tr.Refresh()
		})
	} else if w != nil && tr != nil {
		w.Update(func() {
			tr.Refresh()
		})
	} else if w == nil && (vis || !a.phoneLayout()) {
		if uiCtx != nil {
			uiCtx.Post(a.syncSignals)
		}
		for _, tc := range trayCtxs {
			tc.Post(a.syncSignals)
		}
	}
}

// postMain schedules fn on the UI main thread via the main window or ui.Context.
func (a *App) postMain(fn func()) {
	a.mu.Lock()
	w, uiCtx := a.window, a.uiCtx
	if uiCtx == nil {
		if trays := a.traySigs.Snapshot(); len(trays) > 0 {
			uiCtx = trays[0].ctx
		}
	}
	a.mu.Unlock()
	if w != nil {
		w.Update(fn)
	} else if uiCtx != nil {
		uiCtx.Post(fn)
	}
}

// setTrayPanel records the open desktop tray quick panel (nil when closed) and
// updates daemon push cadence so the panel shows live status while open and
// returns to background idle once closed.
func (a *App) setTrayPanel(panel *mygo.Window) {
	a.mu.Lock()
	wasOpen := a.trayPanel != nil
	a.trayPanel = panel
	w, tr := a.window, a.tray
	a.mu.Unlock()
	if (panel != nil) == wasOpen {
		return
	}
	a.syncWatch()
	select {
	case a.detailWake <- struct{}{}:
	default:
	}
	if panel != nil && w != nil {
		w.Update(func() {
			a.syncSignals()
			tr.Refresh()
		})
	}
}

func (a *App) str(desktop, phone func() string) string {
	if a.phoneLayout() {
		return phone()
	}
	return desktop()
}

func (a *App) str1(desktop, phone func(string) string, v string) string {
	if a.phoneLayout() {
		return phone(v)
	}
	return desktop(v)
}

// wakeConnect nudges connectLoop out of its wait without dropping an active
// session.
func (a *App) wakeConnect() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// reconnect drops the current session (if any) and makes connectLoop start
// over immediately (after a mode change or helper reinstall).
func (a *App) reconnect() {
	a.mu.Lock()
	cancel := a.sessCancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.wakeConnect()
}

// connectLoop keeps a session attached to the daemon of the chosen mode,
// retrying with a short backoff.
func (a *App) connectLoop() {
	backoff := time.Second
	for a.ctx.Err() == nil {
		a.mu.Lock()
		mode, updating, switching := a.prefs.Mode, a.updating, a.busy["mode"]
		a.mu.Unlock()
		if switching {
			select {
			case <-a.ctx.Done():
				return
			case <-a.wake:
				backoff = time.Second
			case <-time.After(time.Second):
			}
			continue
		}
		var err error
		switch {
		case runtime.GOOS == "android":
			// The daemon runs in this process (internal/phonehost).
			var sock string
			if sock, err = phonehost.Start(log.Printf); err == nil {
				err = a.runSession(sock)
			}
		case mode == ModeUnset:
			a.update(func() { a.connected, a.connErr = false, "" })
			err = errWaitForChoice
		case mode == ModeHelper:
			st := helper.Inspect()
			a.update(func() { a.helperSt = st })
			if !st.Installed {
				err = errHelperMissing
			} else {
				err = a.runSession(localapi.SystemSocketPath)
			}
		default:
			if updating {
				err = errWaitForChoice // the update replaces the daemon's files
				break
			}
			sock := localapi.UserSocketPath()
			if err = a.user.ensure(a.ctx, sock); err == nil {
				err = a.runSession(sock)
			}
		}
		if a.ctx.Err() != nil {
			return
		}
		if errors.Is(err, errReconnecting) {
			a.update(func() { a.connected, a.connErr, a.session = false, "", "" })
			backoff = time.Second
			continue
		}
		msg := ""
		if err != nil && !errors.Is(err, errWaitForChoice) {
			msg = err.Error()
		}
		a.update(func() { a.connected, a.connErr, a.session = false, msg, "" })
		select {
		case <-a.ctx.Done():
			return
		case <-a.wake:
			backoff = time.Second
		case <-time.After(backoff):
			backoff = min(backoff*2, 10*time.Second)
		}
	}
}

var (
	errWaitForChoice = errors.New("no run mode chosen")
	errHelperMissing = errors.New("the privileged helper is not installed")
	errReconnecting  = errors.New("reconnecting")
)

// runSession attaches one session and applies its frames until it ends.
func (a *App) runSession(socket string) error {
	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	a.sessCancel = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.sessCancel = nil
		a.mu.Unlock()
		cancel()
	}()
	c := localapi.NewClient(socket)
	info, err := c.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
	if err != nil {
		if ctx.Err() != nil && a.ctx.Err() == nil {
			return errReconnecting
		}
		return err
	}
	settings, _ := c.Do(ctx, localapi.Request{Type: localapi.RequestSettingsGet})
	a.update(func() {
		a.socket, a.info, a.connected, a.connErr = socket, *info.Info, true, ""
		if settings != nil && settings.Settings != nil {
			a.settings = *settings.Settings
		}
	})
	if socket == localapi.SystemSocketPath && info.Info.Version != version.Version {
		go a.updateHelper(c)
	}
	a.mu.Lock()
	vis := a.visible || a.trayPanel != nil
	a.mu.Unlock()
	go a.detailLoop(ctx, c)
	a.maybeCheckCores(c)
	err = c.AttachWith(ctx, a.watchList(), !vis, func(p *localapi.Push) error {
		a.update(func() { a.applyPush(p) })
		watch := a.watchList()
		a.mu.Lock()
		changed := !slices.Equal(a.lastWatch, watch)
		a.mu.Unlock()
		if p.Session != "" || changed {
			a.syncWatch()
		}
		return nil
	})
	if ctx.Err() != nil && a.ctx.Err() == nil {
		return errReconnecting
	}
	return err
}

// applyPush merges one frame into the state (caller holds a.mu).
func (a *App) applyPush(p *localapi.Push) {
	a.lastPush = time.Now()
	if p.Session != "" {
		a.session = p.Session
		// A new session starts with the daemon's current ring and recent
		// events; replace prior history instead of duplicating across reconnects.
		a.traffic = map[string][]localapi.TrafficPoint{}
		a.events = slices.Clone(p.Events)
	} else {
		a.events = append(a.events, p.Events...)
	}
	a.pendingNotes = append(a.pendingNotes, a.noticeChanges(a.networks, p.Networks)...)
	a.networks = p.Networks
	if p.NodeID != "" && a.info.NodeID != p.NodeID {
		a.info.NodeID = p.NodeID
		if a.compView.view != nil {
			a.compView.view.Self = p.NodeID
			a.compVer++
		}
	}
	if p.Fusion != nil {
		a.info.Fusion = p.Fusion
	}
	if p.AppAssistant != nil {
		a.info.AppAssistant = p.AppAssistant
	}
	for id, pts := range p.Traffic {
		cur := append(a.traffic[id], pts...)
		if len(cur) > trafficKeep {
			cur = cur[len(cur)-trafficKeep:]
		}
		a.traffic[id] = cur
	}
	for id := range a.traffic {
		if !slices.ContainsFunc(a.networks, func(n localapi.NetworkStatus) bool { return n.ID == id }) {
			delete(a.traffic, id)
			delete(a.details, id)
		}
	}
	for id := range a.summaries {
		if !slices.ContainsFunc(a.networks, func(n localapi.NetworkStatus) bool { return n.ID == id }) {
			delete(a.summaries, id)
		}
	}
	for id := range a.exitTests {
		i := slices.IndexFunc(a.networks, func(n localapi.NetworkStatus) bool { return n.ID == id })
		if i < 0 || !a.networks[i].Run || a.networks[i].State == localapi.StateStopped || a.networks[i].ExitNode == nil {
			delete(a.exitTests, id)
		}
	}
	if len(a.events) > 300 {
		a.events = a.events[len(a.events)-300:]
	}
	if a.selected == "" && len(a.networks) > 0 && a.page == pageNetwork {
		a.selected = a.networks[0].ID
	}
}

// detailLoop refreshes the peers of the selected network while visible, and
// stops its ticker while hidden or unselected so no background polls fire.
func (a *App) detailLoop(ctx context.Context, c *localapi.Client) {
	t := time.NewTimer(time.Hour)
	t.Stop()
	defer t.Stop()
	for {
		a.mu.Lock()
		id, visible := a.selected, a.visible
		a.mu.Unlock()
		if id != "" && visible {
			if r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestDetail, Network: id}); err == nil {
				a.update(func() { a.details[id] = r.Detail })
			}
			t.Reset(2 * time.Second)
		} else if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-a.detailWake:
		case <-t.C:
		}
	}
}

// watchList is what the window displays now (the fast check cadence).
// On phones when visible, every active running network is watched so both
// EasyTier and Tailscale refresh promptly while displayed together.
func (a *App) watchList() []string {
	phone := a.phoneLayout()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.visible && a.trayPanel == nil {
		return nil
	}
	if phone {
		var out []string
		for _, n := range a.networks {
			if n.Run && n.State != localapi.StateStopped && n.State != localapi.StateStandby {
				out = append(out, n.ID)
			}
		}
		if a.selected != "" && !slices.Contains(out, a.selected) {
			out = append(out, a.selected)
		}
		slices.Sort(out)
		return out
	}
	if a.selected == "" {
		return nil
	}
	return []string{a.selected}
}

// syncWatch tells the daemon what is on screen and whether the GUI is hidden.
func (a *App) syncWatch() {
	watch := a.watchList()
	a.mu.Lock()
	sock, sess, active := a.socket, a.session, a.visible || a.trayPanel != nil
	a.lastWatch = slices.Clone(watch)
	a.mu.Unlock()
	if sock == "" || sess == "" {
		return
	}
	go func() {
		_, _ = localapi.NewClient(sock).Do(a.ctx, localapi.Request{Type: localapi.RequestSessionWatch, Session: sess, Watch: watch, Hidden: !active})
	}()
}

// SetVisible records whether the window is on screen and updates daemon push
// and detail-polling cadences immediately.
func (a *App) SetVisible(v bool) {
	a.mu.Lock()
	changed := a.visible != v
	a.visible = v
	w, tr, uiCtx := a.window, a.tray, a.uiCtx
	a.mu.Unlock()
	if v && runtime.GOOS == "android" {
		// Re-check Android battery optimization, Always-on VPN, and location
		// permissions whenever returning to the app (including after dismissing
		// an in-place system dialog that paused without stopping the Activity).
		a.loadPhoneVPN()
	}
	if !changed {
		return
	}
	a.syncWatch()
	select {
	case a.detailWake <- struct{}{}:
	default:
	}
	if v {
		if w != nil {
			w.Update(func() {
				a.syncSignals()
				tr.Refresh()
			})
		} else if uiCtx != nil {
			uiCtx.Post(a.syncSignals)
		}
	}
}

// client returns a client of the connected daemon, or nil.
func (a *App) client() *localapi.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.connected {
		return nil
	}
	return localapi.NewClient(a.socket)
}

// do runs a daemon request in the background; busyKey marks a control as
// working meanwhile, and the result shows as a toast on failure (or ok,
// when given).
func (a *App) do(busyKey string, req localapi.Request, ok string, then func(*localapi.Response)) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy[busyKey] = true })
	go func() {
		resp, err := c.Do(a.ctx, req)
		a.update(func() {
			delete(a.busy, busyKey)
			if err != nil {
				a.setToast(describeError(err), true)
				return
			}
			if ok != "" {
				a.setToast(ok, false)
			}
			if then != nil {
				then(resp)
			}
		})
	}()
}

func (a *App) showToast(msg string, isErr bool) { a.update(func() { a.setToast(msg, isErr) }) }

// setToast shows a short message (caller holds a.mu).
func (a *App) setToast(msg string, isErr bool) {
	a.toast, a.toastErr, a.toastAt = msg, isErr, time.Now()
}

// networkByID finds a network (caller holds a.mu).
func (a *App) networkByID(id string) (localapi.NetworkStatus, bool) {
	i := slices.IndexFunc(a.networks, func(n localapi.NetworkStatus) bool { return n.ID == id })
	if i < 0 {
		return localapi.NetworkStatus{}, false
	}
	return a.networks[i], true
}

// stale reports pushed data that stopped arriving (caller holds a.mu).
func (a *App) stale() bool {
	return !a.connected || time.Since(a.lastPush) > staleAfter
}

// trayIconSpec returns the active tray icon style, custom PNG bytes, template
// flag, and change generation under a.mu.
func (a *App) trayIconSpec() (style string, customPNG []byte, customTemplate bool, gen uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prefs.TrayIcon, a.customTrayPNG, a.prefs.TrayIconTemplate, a.trayGen
}

// reloadTray rebuilds the tray icon immediately on the main thread.
func (a *App) reloadTray() {
	a.mu.Lock()
	tr := a.tray
	a.mu.Unlock()
	tr.Reload()
}

// View is the window's content.
func (a *App) View() { a.view() }
