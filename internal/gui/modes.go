package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/helper"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// runChoice is what the run-mode cards offer.
type runChoice int

const (
	choiceUser runChoice = iota
	choiceFollow
	choiceBackground
)

// currentChoice derives the active card (caller holds a.mu).
func (a *App) currentChoice() runChoice {
	switch {
	case a.prefs.Mode != ModeHelper:
		return choiceUser
	case a.settings.Background:
		return choiceBackground
	}
	return choiceFollow
}

// chooseMode switches the run mode: installs or starts the helper when
// needed (one administrator prompt), moves the networks along, and reconnects.
func (a *App) chooseMode(to runChoice) {
	a.mu.Lock()
	if a.busy["mode"] {
		a.mu.Unlock()
		return
	}
	from := a.currentChoice()
	unset := a.prefs.Mode == ModeUnset
	a.mu.Unlock()
	if to == from && !unset {
		return
	}
	a.update(func() { a.busy["mode"], a.modeErr, a.toast = true, "", "" })
	go func() {
		err := a.switchMode(from, to, unset)
		st := helper.Inspect()
		a.update(func() {
			delete(a.busy, "mode")
			a.helperSt = st
			if err != nil {
				a.modeErr = err.Error()
				a.setToast(err.Error(), true)
				return
			}
			a.modeErr = ""
			if a.page == pageWelcome {
				a.page, a.tour = pageNetwork, nil
			}
		})
		a.wakeConnect()
	}()
}

// switchMode performs one run-mode transition end to end: installs/starts
// the helper when needed, waits for the target daemon, moves networks,
// updates background mode, persists prefs and reconnects.
func (a *App) switchMode(from, to runChoice, unset bool) error {
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	userSock, helperSock := localapi.UserSocketPath(), localapi.SystemSocketPath
	if to != choiceUser {
		st := helper.Inspect()
		if !st.Installed || !st.Active {
			if err := a.runPrivileged(ctx, "install", "--from", bundleDir()); err != nil {
				return err
			}
		}
		if err := waitReady(ctx, helperSock, 15*time.Second); err != nil {
			return err
		}
	}
	moving := !unset && (from == choiceUser) != (to == choiceUser)
	src, dst := userSock, helperSock
	if to == choiceUser {
		src, dst = helperSock, userSock
		if err := a.user.ensure(ctx, userSock); err != nil {
			return err
		}
	}
	// 1. Copy the networks (not connected yet) when the target has none.
	var toConnect []string
	if moving {
		ids, err := copyNetworks(ctx, src, dst)
		if err != nil {
			return fmt.Errorf("%s: %w", L.ModeCopyFailed(), err)
		}
		toConnect = ids
	}
	// 2. Stop the source's networks before the target starts its copies:
	// both would claim the same ports and devices.
	if moving {
		if from == choiceUser {
			a.user.stop()
			waitGone(ctx, userSock)
		} else {
			disconnectAll(ctx, helperSock)
		}
	}
	// 3. The helper's mode: background or Follow GUI.
	if to != choiceUser || from != choiceUser {
		hc := localapi.NewClient(helperSock)
		if cur, err := hc.Do(ctx, localapi.Request{Type: localapi.RequestSettingsGet}); err == nil {
			st := *cur.Settings
			st.Background = to == choiceBackground
			if _, err := hc.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: &st}); err != nil {
				return err
			}
			a.update(func() { a.settings = st })
		} else if to != choiceUser {
			return err
		}
	}
	// 4. Connect the copies the user had connected.
	dc := localapi.NewClient(dst)
	for _, id := range toConnect {
		_, _ = dc.Do(ctx, localapi.Request{Type: localapi.RequestConnect, Network: id})
	}
	a.mu.Lock()
	if to == choiceUser {
		a.prefs.Mode = ModeUser
	} else {
		a.prefs.Mode = ModeHelper
	}
	p := a.prefs
	a.mu.Unlock()
	if err := savePrefs(p); err != nil {
		return err
	}
	if to != choiceUser {
		a.user.stop()
	}
	a.reconnect()
	return nil
}

// waitReady polls sock with RequestInfo until the daemon answers, limit
// expires, or ctx is cancelled.
// Notes: Windows services report Running before the daemon finishes binding
// and securing its AF_UNIX socket, so callers wait here instead of racing.
func waitReady(ctx context.Context, sock string, limit time.Duration) error {
	c := localapi.NewClient(sock)
	c.Timeout = 2 * time.Second
	deadline := time.Now().Add(limit)
	var lastErr error
	for {
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestInfo}); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !time.Now().Before(deadline) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// waitGone waits until nothing answers on a socket (the user daemon
// stopped its networks and exited) or ctx ends.
func waitGone(ctx context.Context, sock string) {
	c := localapi.NewClient(sock)
	c.Timeout = 2 * time.Second
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := c.Do(ctx, localapi.Request{Type: localapi.RequestInfo}); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// disconnectAll stops every network of a daemon (the user's intent moves
// with the networks to the other daemon).
func disconnectAll(ctx context.Context, sock string) {
	c := localapi.NewClient(sock)
	list, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return
	}
	for _, n := range list.Networks {
		if n.Run {
			_, _ = c.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: n.ID})
		}
	}
}

// copyNetworks copies every network (document and name) from one daemon
// to another, without connecting them. EasyTier networks are copied only
// to a target that has none yet; Tailscale networks always move with their
// identity, and the source deletes its copy.
// Returns: the target IDs of the networks that were connected at the source.
func copyNetworks(ctx context.Context, srcSock, dstSock string) ([]string, error) {
	src, dst := localapi.NewClient(srcSock), localapi.NewClient(dstSock)
	have, err := dst.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		return nil, err
	}
	list, err := src.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
	if err != nil {
		if errors.Is(err, localapi.ErrNotRunning) {
			return nil, nil // nothing to bring along
		}
		return nil, err
	}
	var ids []string
	for _, n := range list.Networks {
		// A target with EasyTier networks of its own keeps them (a move to
		// the helper leaves the user daemon's copies behind); connect those
		// whose names the user had connected at the source. A Tailscale
		// network always moves: its identity is one device, which must not
		// stay behind in a daemon that is about to be removed.
		if len(have.Networks) > 0 && n.Engine != "tailscale" {
			for _, h := range have.Networks {
				if n.Run && h.Name == n.Name {
					ids = append(ids, h.ID)
				}
			}
			continue
		}
		doc, err := src.Do(ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: n.ID})
		if err != nil {
			return nil, err
		}
		req := localapi.Request{Type: localapi.RequestNetworkCreate, Name: n.Name, Text: doc.Config.Text, Engine: n.Engine}
		if n.Engine == "tailscale" {
			if req.Identity, err = takeIdentity(ctx, src, n); err != nil {
				return nil, err
			}
		}
		created, err := dst.Do(ctx, req)
		if err != nil {
			return nil, err
		}
		if n.Engine == "tailscale" {
			// The target wrote and backed up the identity: the source's copy
			// goes, so one node never runs from two places.
			if _, err := src.Do(ctx, localapi.Request{Type: localapi.RequestNetworkDelete, Network: n.ID}); err != nil {
				return nil, err
			}
		}
		if n.Run && len(created.Networks) > 0 {
			ids = append(ids, created.Networks[len(created.Networks)-1].ID)
		}
	}
	return ids, nil
}

// takeIdentity stops a Tailscale network at the source and reads its
// identity (tailscaled.state), so it moves rather than being copied.
// Returns: nil when the network never had one.
func takeIdentity(ctx context.Context, src *localapi.Client, n localapi.NetworkStatus) ([]byte, error) {
	if n.Run {
		if _, err := src.Do(ctx, localapi.Request{Type: localapi.RequestDisconnect, Network: n.ID}); err != nil {
			return nil, err
		}
	}
	for {
		r, err := src.Do(ctx, localapi.Request{Type: localapi.RequestIdentity, Network: n.ID})
		if localapi.CodeOf(err) == localapi.CodeBusy {
			// Still stopping.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		return r.Identity, nil
	}
}

// bundleDir is where the daemon binary and the bundled core live.
func bundleDir() string {
	if p, err := svcBinary(); err == nil {
		return filepath.Dir(p)
	}
	return ""
}

// windowHandle returns the native window handle for elevation prompts, or 0
// when no window exists (headless tests).
func (a *App) windowHandle() uintptr {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	if w == nil {
		return 0
	}
	return w.NativeHandle()
}

// runPrivileged runs `easytier-mygo-svc helper <args>` with administrator
// rights: the one prompt of a run-mode change (pkexec on Linux, the
// administrator password on macOS, UAC on Windows).
// Notes: when operating on an already-installed helper (uninstall,
// approve-cert, add-core, add-tailscale, renew-cert, revoke-cert), it elevates
// the installed administrator-owned helper copy (helper.SvcPath) rather than
// the user-writable app bundle copy.
func (a *App) runPrivileged(ctx context.Context, args ...string) error {
	var svc string
	if len(args) > 0 && args[0] != "install" {
		if installed := helper.SvcPath(); installed != "" && fileExists(installed) {
			svc = installed
		}
	}
	if svc == "" {
		var err error
		if svc, err = svcBinary(); err != nil {
			return err
		}
	}
	if len(args) > 0 && args[0] == "install" {
		switch runtime.GOOS {
		case "darwin":
			args = append(args, "--operator", strconv.Itoa(os.Getuid()))
		case "windows":
			sid := localapi.CurrentSID()
			if sid == "" {
				return errors.New("could not read the current Windows user SID")
			}
			args = append(args, "--operator-sid", sid)
		}
		// Development builds without bundle.json pass --allow-unsigned; signed
		// release builds enforce verification unconditionally in the helper.
		if !bundlesig.RequireSigned() && !fileExists(filepath.Join(bundleDir(), "bundle.json")) {
			args = append(args, "--allow-unsigned")
		}
	}
	withErrPipe := false
	if runtime.GOOS == "windows" {
		if len(args) > 0 && args[0] == "install" {
			withErrPipe = true
		} else {
			a.mu.Lock()
			sameVer := a.helperSt.Version == version.Version || a.info.Version == version.Version
			a.mu.Unlock()
			withErrPipe = sameVer
		}
	}
	return runPrivilegedCmd(ctx, a.windowHandle(), svc, args, withErrPipe)
}

// windowsArg quotes one argument for a Windows command line so that
// CommandLineToArgvW (and Go's os.Args) reads it back unchanged.
func windowsArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			slashes++
		case '"':
			// Double the backslashes before a quote, then escape the quote.
			b.WriteString(strings.Repeat(`\`, slashes+1))
			slashes = 0
		default:
			slashes = 0
		}
		b.WriteByte(s[i])
	}
	// Backslashes before the closing quote are doubled too.
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteByte('"')
	return b.String()
}

// shellQuote quotes a word for /bin/sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// uninstallHelper removes the helper after moving the networks to the
// user daemon.
func (a *App) uninstallHelper(purge bool) {
	a.mu.Lock()
	if a.busy["mode"] {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	a.update(func() { a.busy["mode"], a.modeErr = true, "" })
	go func() {
		err := func() error {
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
			defer cancel()
			a.mu.Lock()
			choice := a.currentChoice()
			a.mu.Unlock()
			if choice != choiceUser {
				if err := a.switchMode(choice, choiceUser, false); err != nil {
					return err
				}
			}
			args := []string{"uninstall"}
			if purge {
				args = append(args, "--purge")
			}
			return a.runPrivileged(ctx, args...)
		}()
		st := helper.Inspect()
		a.update(func() {
			delete(a.busy, "mode")
			a.helperSt = st
			if err != nil {
				a.modeErr = err.Error()
				a.setToast(err.Error(), true)
			} else {
				a.modeErr = ""
				a.setToast(L.ToastHelperRemoved(), false)
			}
		})
		a.wakeConnect()
	}()
}

// updateHelper brings the helper to this app's version: silently from a
// signed bundle, else it asks the user (banner) to approve a reinstall.
func (a *App) updateHelper(c *localapi.Client) {
	_, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestHelperUpdate, Text: bundleDir()})
	a.update(func() {
		a.helperOutdated = err != nil
		if err == nil {
			a.setToast(L.ToastHelperUpdated(), false)
		}
	})
}

// reinstallHelper installs the helper again with an administrator prompt:
// it updates an outdated helper or starts one launchd/SCM no longer runs.
func (a *App) reinstallHelper() {
	a.mu.Lock()
	if a.busy["mode"] {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	a.update(func() { a.busy["mode"], a.modeErr = true, "" })
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
		defer cancel()
		err := a.runPrivileged(ctx, "install", "--from", bundleDir())
		if err == nil {
			err = waitReady(ctx, localapi.SystemSocketPath, 15*time.Second)
		}
		st := helper.Inspect()
		a.update(func() {
			delete(a.busy, "mode")
			a.helperSt = st
			if err != nil {
				a.modeErr = err.Error()
				a.setToast(err.Error(), true)
				return
			}
			a.modeErr = ""
			a.helperOutdated = false
			a.setToast(L.ToastHelperUpdated(), false)
		})
		a.reconnect()
	}()
}
