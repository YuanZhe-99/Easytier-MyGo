package gui

import (
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// ownWindowButtons tells whether the view draws the window's buttons
// (windowButtons): on Windows, where the system's would sit on the window's
// corner rather than on the pane. macOS keeps its traffic lights and Linux
// the desktop's own buttons.
var ownWindowButtons = runtime.GOOS == "windows"

// TitleBarOptions hides the system title bar: the pane's header takes its
// place (doc/en-us/gui.md, "Window"). On macOS the traffic lights sit over
// the sidebar's top row, centred on the pane's header; on Windows the view
// draws minimize, maximize and close at the end of the header; on Linux the
// desktop's buttons are centred in a title bar as tall as the header and
// its margin. The window keeps its resizing edges, shadow and corners, and
// its material shows around the pane.
// Inputs: o, the window's other options.
// Returns: o with the title-bar fields set.
func TitleBarOptions(o mygo.WindowOptions) mygo.WindowOptions {
	o.TitleBarStyle = mygo.TitleBarHidden
	o.TitleBarHeight = int(2*paneMargin + paneHeaderH)
	o.HideWindowButtons = ownWindowButtons
	o.TrafficLightPosition = &mygo.Point{X: trafficX, Y: trafficY}
	o.Vibrancy = windowMaterial()
	return o
}

// windowMaterial is the material behind the sidebar and around the pane:
// Mica on Windows 11, the sidebar's on macOS, none on Linux (the view then
// paints windowBase itself).
func windowMaterial() mygo.Vibrancy {
	switch runtime.GOOS {
	case "windows":
		return mygo.VibrancyMica
	case "darwin":
		return mygo.VibrancySidebar
	}
	return mygo.VibrancyNone
}

// WatchFullScreen records whether w is in full screen, where the system
// shows no traffic lights, so the sidebar need not keep their room.
// Side effects: subscribes to w's full-screen events.
func (a *App) WatchFullScreen(w *mygo.Window) {
	set := func(on bool) func() {
		return func() { a.update(func() { a.fullScreen = on }) }
	}
	w.OnEnterFullScreen(set(true))
	w.OnLeaveFullScreen(set(false))
}

// titleRoom is the room the system's window buttons take over the view
// (traffic lights on the left on macOS, the desktop's layout on Linux):
// none in full screen, and none on Windows, where the view draws its own.
// Notes: must be read inside a reactive binding or dynamic scope when sig is set.
func (a *App) titleRoom() ui.TitleBar {
	c := ui.Current()
	a.mu.Lock()
	sig := a.sig
	full := a.fullScreen
	a.mu.Unlock()
	if sig != nil {
		full = sig.fullScreen.Get()
	}
	if full {
		return ui.TitleBar{}
	}
	return c.TitleBar().Get()
}

// windowButtons are the window's minimize, maximize or restore, and close
// on Windows (ownWindowButtons), after a separator at the end of the pane's
// header. While the Settings sheet covers the pane they stay in that
// place, over the dimmed window and apart from the sheet's × (onScrim: no
// separator, light glyphs). Maximize brings Windows 11's snap layouts, as
// the system's does; close is the system's close (HandleClose decides).
// The window is nil in the view tests.
func (a *App) windowButtons(key string, onScrim bool) {
	if !ownWindowButtons {
		return
	}

	a.mu.Lock()
	win := a.window
	a.mu.Unlock()
	maximized := ui.NewSignal(win != nil && win.IsMaximized())
	if win != nil {
		c := ui.Current()
		ui.Watch(c.Size().Get, func(_, _ ui.Size) {
			if m := win.IsMaximized(); maximized.Peek() != m {
				maximized.Set(m)
			}
		})
	}
	button := func(name string, glyph *ui.SVG, label string, onClick func()) ui.Element {
		fg, hover, hoverFg := s.Palette.TextMuted, s.Palette.SurfaceHover, s.Palette.Text
		if onScrim {
			fg, hover, hoverFg = scrimGlyph, scrimHover, scrimGlyph
		}
		if name == "close" {
			hover, hoverFg = closeHover, closeHoverText
		}
		b := ui.ButtonBase().Key(key+"-"+name).Group().
			Style(s.Width(winButtonW), s.Height(winButtonH), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(hover))).
			Label(label).Tooltip(label).OnClick(onClick)
		b.Children(func() {
			ui.Icon(glyph).Style(s.Width(winGlyph), s.Height(winGlyph), s.TextColor(fg), s.GroupHover(s.TextColor(hoverFg)))
		})
		return b
	}
	if !onScrim {
		ui.Box().Style(s.Width(1), s.Height(18), s.NoShrink(true), s.Margin(0, 6), s.Background(s.Palette.Border))
	}
	button("min", winMinimize, L.WindowMinimize(), func() {
		if win != nil {
			win.Minimize()
		}
	})
	toggleMax := func() {
		if win == nil {
			return
		}
		if win.IsMaximized() {
			win.Unmaximize()
			maximized.Set(false)
		} else {
			win.Maximize()
			maximized.Set(true)
		}
	}
	ui.Show(maximized, func() {
		button("max", winRestore, L.WindowRestore(), toggleMax).MaximizeButton()
	}, func() {
		button("max", winMaximize, L.WindowMaximize(), toggleMax).MaximizeButton()
	})
	button("close", winClose, L.WindowClose(), func() {
		if win != nil {
			win.Close()
		}
	})
}
