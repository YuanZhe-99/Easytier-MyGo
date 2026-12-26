// easytier-mygo is the desktop GUI. It starts (or connects to) the daemon
// of the chosen run mode and keeps a session attached while it runs; see
// doc/en-us/gui.md and doc/en-us/run-modes.md.
//
// Closing the window hides it into the tray when the desktop has one;
// quitting from the tray ends the session, which stops Follow GUI networks.
package main

import (
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/gui"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

func main() {
	mygo.App.SetName("EasyTier MyGo")
	mygo.App.SetVersion(version.Version)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	if runtime.GOOS == "android" {
		// HostImpl sets HOME and registers plugins before entering Go. A service
		// can arrive without an Activity or any surface to draw on.
		if _, err := phonehost.Start(log.Printf); err != nil {
			log.Printf("start phone daemon: %v", err)
		}
	}
	a := gui.New()
	gui.ApplyTheme(a.ThemePref())
	mygo.App.OnSecondInstance(func([]string, string) { a.Focus() })
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			a.Focus()
		}
	})

	mygo.App.WhenReady(func() {
		// Asked only once the app runs: macOS reports a login-item launch
		// while the app finishes launching, so asking before Run always
		// answered no and the window opened at login.
		// An update installed while the window was closed keeps it closed.
		desktopHidden := a.TakeRelaunchHidden() || mygo.App.WasOpenedAtLogin() && a.StartHidden()
		windowHidden, initialVisible := startupWindowState(runtime.GOOS, desktopHidden)
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Role: mygo.RoleAppMenu},
			{Role: mygo.RoleEditMenu},
			{Role: mygo.RoleWindowMenu},
		}))
		// The strip at the top of the view is the title bar (gui.TitleBarOptions).
		w := mygo.NewWindow(gui.TitleBarOptions(mygo.WindowOptions{
			Title:     "EasyTier MyGo",
			Width:     1100,
			Height:    720,
			MinWidth:  880,
			MinHeight: 580,
			StateKey:  "main",
			Hidden:    windowHidden,
			Content:   ui.View(a.View),
		}))
		a.SetWindow(w)
		a.WatchFullScreen(w)
		a.SetVisible(initialVisible)
		if windowHidden && a.HidesDock() {
			mygo.App.Dock.Hide()
		}
		tray := a.NewTray()
		a.SetTray(tray)
		w.OnClose(a.HandleClose)
		if runtime.GOOS == "android" {
			mygo.App.OnDidBecomeActive(func() { a.SetVisible(true) })
			mygo.Power.OnResume(func() { a.SetVisible(true) })
			mygo.Power.OnSuspend(func() { a.SetVisible(false) })
		} else {
			refresh := func() { a.SetVisible(w.IsVisible() && !w.IsMinimized()) }
			inactive := func() { a.SetVisible(false) }
			w.OnHide(inactive)
			w.OnMinimize(inactive)
			w.OnClosed(inactive)
			w.OnShow(refresh)
			w.OnRestore(refresh)
			mygo.Power.OnSuspend(func() { a.SetSuspended(true); inactive() })
			mygo.Power.OnResume(func() { refresh(); a.SetSuspended(false) })
			if initialVisible && w.IsMinimized() {
				inactive()
			}
		}
		mygo.App.OnLocaleChanged(func(string) { tray.Refresh() })
		a.Start()
	})
	// A logout or `kill` sends SIGTERM: quit as from the tray, so the
	// session ends and Follow GUI networks stop cleanly.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, os.Interrupt)
	go func() {
		<-sigs
		a.Quit(false)
	}()
	_ = L.PageSettings // the catalogs register the app's languages
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	a.Stop()
}

// startupWindowState chooses whether the main window is created hidden and
// whether GUI visibility starts active for the current platform.
// Inputs: goos, the runtime.GOOS value; desktopHidden, whether relaunch or
// login-item rules want the desktop window hidden on startup.
// Returns: windowHidden for WindowOptions.Hidden, and initialVisible for
// App.SetVisible.
// Notes: on Android, mygo.App.IsActive reports false before the first window is
// shown, and passing Hidden=true skips Navigation.show so MyGoActivity renders
// blank; Android therefore always creates a shown SurfaceWindow while starting
// initialVisible false until Activity.onResume fires OnDidBecomeActive/OnResume.
func startupWindowState(goos string, desktopHidden bool) (windowHidden, initialVisible bool) {
	if goos == "android" {
		return false, false
	}
	return desktopHidden, !desktopHidden
}
