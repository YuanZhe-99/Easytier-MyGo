package gui

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	sharedtray "github.com/YuanZhe-99/MyGo-UI/tray"
)

//go:embed assets/tray.png
var trayGlyph []byte

const (
	customIconSize    = sharedtray.CustomIconSize
	maxCustomIconFile = sharedtray.MaxCustomIconFile
	trayOff           = sharedtray.Off
	trayOn            = sharedtray.On
	trayWarn          = sharedtray.Warn
)

// trayState is the aggregate shown by the status icon.
type trayState = sharedtray.State

// trayIcons renders the app's glyph in all three connection states.
func trayIcons(dark bool) map[trayState][]byte {
	return renderTrayIcons(TrayIconColor, nil, false, dark).Icons
}

// renderTrayIcons supplies EasyTier artwork to the shared renderer.
func renderTrayIcons(style string, customPNG []byte, customTemplate, dark bool) sharedtray.IconSet {
	return sharedtray.RenderIcons(trayGlyph, style, customPNG, customTemplate, dark)
}

// normalizeCustomIcon validates the selected image and fits it to the tray canvas.
func normalizeCustomIcon(raw []byte) ([]byte, error) { return sharedtray.NormalizeCustomIcon(raw) }

// saveCustomTrayIcon reads an image file up to maxCustomIconFile, normalizes
// it to a 64×64 PNG, and writes it atomically to customTrayIconPath.
// Side effects: creates or replaces customTrayIconPath on disk.
func saveCustomTrayIcon(srcPath string) ([]byte, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCustomIconFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCustomIconFile {
		return nil, errors.New("image file is larger than 10 MB")
	}
	norm, err := normalizeCustomIcon(raw)
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(customTrayIconPath(), norm, 0o600); err != nil {
		return nil, err
	}
	return norm, nil
}

// loadCustomTrayIcon reads the saved custom tray icon PNG if present.
func loadCustomTrayIcon() []byte {
	b, err := os.ReadFile(customTrayIconPath())
	if err != nil || len(b) == 0 {
		return nil
	}
	return b
}

// removeCustomTrayIcon deletes the saved custom tray icon file if present.
func removeCustomTrayIcon() error {
	err := os.Remove(customTrayIconPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// trayModel is what the tray shows; the menu is rebuilt when it changes.
type trayModel struct {
	state    trayState
	status   string
	networks []localapi.NetworkStatus
	mode     runChoice
}

func (m trayModel) key() string {
	var b strings.Builder
	b.WriteString(m.status)
	for _, n := range m.networks {
		b.WriteString("|" + n.ID + n.Name + string(n.State))
		if n.Run {
			b.WriteString("+")
		}
	}
	b.WriteByte(byte('0' + m.mode))
	return b.String()
}

// Tray owns the status icon and its desktop quick panel.
type Tray struct {
	app    *App
	tray   *mygo.Tray
	panel  *mygo.Window
	router *sharedtray.ClickRouter
	set    sharedtray.IconSet
	last   string
	state  trayState
	gen    uint64
}

// NewTray creates the status icon (main thread). It returns nil when the
// desktop has no tray; closing the window then quits. The glyph follows the
// bar it shows on, which on Windows may be dark while the app is light.
// On Windows and macOS, a single click opens the quick panel, a double click
// opens the main window, and a right click (or Control-click) opens the native
// menu; on Linux, the menu stays attached to the StatusNotifierItem and
// Activate toggles the quick panel or opens the main window.
func (a *App) NewTray() *Tray {
	style, customPNG, customTpl, gen := a.trayIconSpec()
	initSet := renderTrayIcons(style, customPNG, customTpl, false)
	t, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           initSet.Icons[trayOff],
		IconIsTemplate: initSet.Template,
		ToolTip:        "EasyTier MyGo",
	})
	if err != nil {
		return nil
	}
	tr := &Tray{app: a, tray: t, set: renderTrayIcons(style, customPNG, customTpl, t.Dark()), last: "-", gen: gen}
	tr.router = sharedtray.NewScheduledRouter(tr.openPanel, tr.closePanel, a.Focus, func() bool { return tr.panel != nil }, time.Now, func(d time.Duration, fn func()) func() {
		timer := time.AfterFunc(d, func() { a.postMain(fn) })
		return func() { timer.Stop() }
	})
	t.OnClick(tr.handleClick)
	if runtime.GOOS != "linux" {
		t.OnRightClick(tr.handleRightClick)
	}
	t.OnAppearanceChange(func() {
		st, pngData, tpl, g := a.trayIconSpec()
		tr.set = renderTrayIcons(st, pngData, tpl, t.Dark())
		tr.gen = g
		_ = t.SetIcon(tr.set.Icons[tr.state], tr.set.Template)
	})
	tr.Refresh()
	return tr
}

// handleClick dispatches a primary click on the tray icon (main thread).
func (t *Tray) handleClick() {
	if t == nil || t.router == nil {
		return
	}
	t.router.Click()
}

// handleRightClick closes any open quick panel and pops up the native context
// menu for this click only so primary clicks continue reaching OnClick.
func (t *Tray) handleRightClick() {
	if t == nil || t.tray == nil {
		return
	}
	if t.router != nil {
		t.router.RightClick()
	}
	m := t.menu(t.app.trayModel())
	t.tray.SetMenu(m)
	defer t.tray.SetMenu(nil)
	t.tray.PopUpMenu()
}

// openPanel opens the quick panel flyout anchored to the tray icon (main thread).
func (t *Tray) openPanel() {
	if t == nil || t.tray == nil || t.panel != nil {
		return
	}
	p := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:       t.tray,
		Placement:  mygo.PlacementBottom,
		Gap:        6,
		Width:      int(trayPanelW),
		Height:     320,
		FitContent: true,
		MinWidth:   int(trayPanelW),
		MaxWidth:   int(trayPanelW),
		MaxHeight:  int(trayPanelMaxH),
		Focusable:  true,
		Shadow:     true,
		Popover:    true,
		Content:    ui.View(t.app.trayPanelView),
	})
	t.panel = p
	hide := func() {
		if t.panel == p {
			t.app.setTrayPanel(nil)
		}
	}
	refresh := func() {
		if t.panel != p {
			return
		}
		if p.IsVisible() && !p.IsMinimized() {
			t.app.setTrayPanel(p)
		} else {
			hide()
		}
	}
	p.OnHide(hide)
	p.OnMinimize(hide)
	p.OnShow(refresh)
	p.OnRestore(refresh)
	p.OnClosed(func() {
		if t.panel != p {
			return
		}
		t.panel = nil
		t.app.setTrayPanel(nil)
		if t.router != nil {
			t.router.PanelClosed()
		}
	})
	refresh()
}

// closePanel closes the quick panel if open (main thread or any goroutine).
func (t *Tray) closePanel() {
	if t == nil {
		return
	}
	if t.router != nil {
		t.router.Cancel()
	}
	if t.panel != nil {
		p := t.panel
		t.panel = nil
		t.app.setTrayPanel(nil)
		p.Close()
	}
}

// Reload rebuilds the tray icon images from current preferences and
// reapplies the active icon immediately (main thread).
func (t *Tray) Reload() {
	if t == nil {
		return
	}
	style, customPNG, customTpl, gen := t.app.trayIconSpec()
	t.set = renderTrayIcons(style, customPNG, customTpl, t.tray.Dark())
	t.gen = gen
	_ = t.tray.SetIcon(t.set.Icons[t.state], t.set.Template)
}

// model summarizes the app's state for the tray.
func (a *App) trayModel() trayModel {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := trayModel{networks: append([]localapi.NetworkStatus(nil), a.networks...), mode: a.currentChoice()}
	on, bad := 0, false
	for _, n := range a.networks {
		if n.State == localapi.StateConnected {
			on++
		}
		if n.State == localapi.StateFailed || n.Error != "" {
			bad = true
		}
	}
	switch {
	case !a.connected:
		m.status = L.TrayDisconnected()
	case on == 0:
		m.status = L.TrayNoneConnected()
	default:
		m.status = L.TrayConnected(on)
	}
	switch {
	case bad:
		m.state = trayWarn
	case on > 0:
		m.state = trayOn
	}
	return m
}

// Refresh updates the icon and rebuilds the menu when something changed
// (main thread).
func (t *Tray) Refresh() {
	if t == nil {
		return
	}
	_, _, _, gen := t.app.trayIconSpec()
	if gen != t.gen {
		t.Reload()
	}
	m := t.app.trayModel()
	if m.state != t.state || t.last == "-" {
		_ = t.tray.SetIcon(t.set.Icons[m.state], t.set.Template)
		t.state = m.state
	}
	if k := m.key(); k != t.last {
		t.last = k
		t.tray.SetToolTip("EasyTier MyGo — " + m.status)
		if runtime.GOOS == "linux" {
			t.tray.SetMenu(t.menu(m))
		}
	}
}

// menu: status, one toggle per network, quick panel (Linux), show, settings, quit.
func (t *Tray) menu(m trayModel) *mygo.Menu {
	a := t.app
	items := []*mygo.MenuItem{{Label: m.status, Disabled: true}, mygo.Separator()}
	for _, n := range m.networks {
		id := n.ID
		label := n.Name
		if n.VirtualIPv4 != "" {
			label += "  " + shortIP(n.VirtualIPv4)
		}
		items = append(items, &mygo.MenuItem{Label: label, Type: mygo.MenuItemCheckbox, Checked: n.Run,
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				req := localapi.RequestDisconnect
				if it.IsChecked() {
					req = localapi.RequestConnect
				}
				a.do("connect-"+id, localapi.Request{Type: req, Network: id}, "", nil)
			}})
	}
	if len(m.networks) > 0 {
		items = append(items, mygo.Separator())
	}
	if runtime.GOOS == "linux" {
		items = append(items, &mygo.MenuItem{Label: L.TrayQuickPanel(), Click: func(*mygo.MenuItem, *mygo.Window) {
			if t.panel != nil {
				t.closePanel()
			} else {
				t.openPanel()
			}
		}})
	}
	items = append(items,
		&mygo.MenuItem{Label: L.TrayShow(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Focus() }},
		&mygo.MenuItem{Label: L.PageSettings(), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.openSettings(setGeneral)
			a.Focus()
		}},
		mygo.Separator(),
	)
	if m.mode == choiceBackground {
		items = append(items,
			&mygo.MenuItem{Label: L.TrayQuitKeep(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(false) }},
			&mygo.MenuItem{Label: L.TrayQuitDisconnect(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(true) }},
		)
	} else {
		items = append(items, &mygo.MenuItem{Label: L.TrayQuit(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(false) }})
	}
	return mygo.NewMenu(items)
}

// Destroy removes the icon and closes any open quick panel.
func (t *Tray) Destroy() {
	if t != nil {
		t.closePanel()
		t.tray.Destroy()
	}
}
