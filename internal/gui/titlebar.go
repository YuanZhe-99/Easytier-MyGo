package gui

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/MyGo-UI/chrome"
)

// ownWindowButtons tells whether the view draws the window's buttons
// (windowButtons): on Windows, where the system's would sit on the window's
// corner rather than on the pane, and on Linux, where the desktop's (GTK's
// header-bar buttons) would cover the pane's and the top tab bar's own
// controls. macOS keeps its traffic lights.
var ownWindowButtons = chrome.OwnWindowButtons

// TitleBarOptions hides the system title bar: the navigation and the pane
// take its place (doc/en-us/gui.md, "Window"). On macOS TitleBarHiddenInset
// gives the window an empty unified toolbar, so AppKit puts the traffic
// lights at the system's standard inset and rounds the window to match; the
// view lines its controls up with them (titleBarMetrics). On Windows and
// Linux HideWindowButtons removes the system's buttons and the view draws
// minimize, maximize and close itself (windowButtons). The window keeps its
// resizing edges, shadow and corners, and its material shows around the
// pane.
// Inputs: o, the window's other options.
// Returns: o with the title-bar fields set.
func TitleBarOptions(o mygo.WindowOptions) mygo.WindowOptions {
	return chrome.WindowOptions(o)
}

// windowMaterial is the material behind the navigation and around the
// pane: Mica on Windows 11, the sidebar's on macOS, none on Linux (the view
// then paints windowBase itself).
func windowMaterial() mygo.Vibrancy {
	return chrome.WindowMaterial(runtime.GOOS)
}

// WatchFullScreen records whether w is in full screen, where the system
// shows no traffic lights, so the view need not keep their room.
// Side effects: subscribes to w's full-screen events.
func (a *App) WatchFullScreen(w *mygo.Window) {
	chrome.WatchFullScreen(w, func(on bool) { a.update(func() { a.fullScreen = on }) })
}

// titleRoom is the room the system's window buttons take over the view:
// the traffic lights' on macOS, none in full screen, and none on Windows and
// Linux, where the view draws its own (the title bar MyGo reports is then
// zero).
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

// titleBarMetrics sizes a bar whose controls share the traffic lights' row.
// Inputs: tb, the title bar's room (titleRoom) measured from the bar's top;
// baseH, the bar's own height; controlH, the height of its controls.
// Returns: the bar's height and its top and bottom padding, which centre
// controlH-high controls on the lights' centre line.
// Notes: the centre line is tb.Bottom − 7 (the lights are 14 points
// across). tb.Height is never used: on macOS 26 and 27 a hidden-inset title
// bar reports about 67 points, the toolbar's safe area under the lights
// included, which as a height would leave empty room above the controls.
// Without traffic lights (tb.Bottom 0) the controls are centred in baseH.
func titleBarMetrics(tb ui.TitleBar, baseH, controlH float32) (height, topPad, bottomPad float32) {
	return chrome.TitleBarMetrics(tb, baseH, controlH)
}

// railMacWidth is the width of the sidebar folded to its icons: railW, or on
// macOS the traffic lights' room and 4 points more, so that the lights sit
// over the rail without leaving it needlessly wide.
func railMacWidth(tb ui.TitleBar) float32 {
	if tb.Left > 0 {
		return max(railW, tb.Left+4)
	}
	return railW
}

// railTopSpacerH is the room above the rail's first control (and the room
// the first run's strip keeps clear): 6 points under the traffic lights,
// not the title bar's whole Height (titleBarMetrics says why).
func railTopSpacerH(tb ui.TitleBar) float32 {
	if tb.Bottom > 0 {
		return tb.Bottom + 6
	}
	return tb.Height
}

// paneTop is the room above the pane when its header shares the traffic
// lights' row: paneMargin, or on macOS less, down to none, so that the
// header's centre meets the lights' centre line.
func paneTop(tb ui.TitleBar) float32 {
	return chrome.PaneTop(tb, paneMargin, paneHeaderH)
}

// paneHeadMetrics sizes the pane's header (titleBarMetrics) when it shares
// the traffic lights' row, its top paneTop under the window's.
// Inputs: tb, the title bar's room, zero when the header is not in that row.
// Returns: the header's height and its top and bottom padding.
func paneHeadMetrics(tb ui.TitleBar) (height, topPad, bottomPad float32) {
	if tb.Bottom > 0 {
		tb.Bottom -= paneTop(tb)
	}
	return titleBarMetrics(tb, paneHeaderH, paneButton)
}

// windowButtons are the window's minimize, maximize or restore, and close
// on Windows and Linux (ownWindowButtons), after a separator at the end of
// the pane's header or the top tab bar. While the Settings sheet or a
// dialog covers the window they stay in that place, over the dimmed window
// and apart from the sheet's × (onScrim: no separator, light glyphs;
// scrimWindowButtons). Maximize brings Windows 11's snap layouts, as the
// system's does; close is the system's close (HandleClose decides). The
// window is nil in the view tests.
func (a *App) windowButtons(key string, onScrim bool) {
	if !ownWindowButtons {
		return
	}
	a.mu.Lock()
	win := a.window
	a.mu.Unlock()
	chrome.WindowButtons(key, win, onScrim,
		chrome.Caption[string]{Minimize: L.WindowMinimize(), Maximize: L.WindowMaximize(), Restore: L.WindowRestore(), Close: L.WindowClose()},
		chrome.Caption[*ui.SVG]{Minimize: winMinimize, Maximize: winMaximize, Restore: winRestore, Close: winClose})
}

// scrimWindowButtons keeps the window's buttons (windowButtons) where they
// are while a sheet or a dialog dims the window: drawn over it, light, at
// the place of those of the top tab bar or of the pane's header.
// Inputs: key, the buttons' key; open, whether the sheet or dialog shows.
func (a *App) scrimWindowButtons(key string, open *ui.Signal[bool]) {
	if !ownWindowButtons {
		return
	}
	chrome.ScrimWindowButtons(key, open, a.winButtonsAt, a.windowButtons)
}

// winButtonsAt is where the window's buttons are: the top of the buttons
// and their distance from the window's right edge, at the end of the top
// tab bar or of the pane's header.
// Notes: must be read inside a reactive binding.
func (a *App) winButtonsAt() (top, right float32) {
	tb := a.titleRoom()
	if !a.paneIsTitleBar() {
		_, pad, _ := titleBarMetrics(tb, topBarH, paneButton)
		return pad + (paneButton-winButtonH)/2, topBarEnd
	}
	_, pad, _ := paneHeadMetrics(tb)
	return paneTop(tb) + pad + (paneButton-winButtonH)/2, 2 * paneMargin
}
