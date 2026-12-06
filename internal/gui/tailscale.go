package gui

import (
	"errors"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/phonehost"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/systs"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// engineTailscale is a Tailscale network's engine (NetworkStatus.Engine,
// Request.Engine).
const engineTailscale = "tailscale"

// exitRefresh is how often the exit-node page reads the candidates.
const exitRefresh = 5 * time.Second

// networkIcon is a network's icon: waypoints for a tailnet, the network
// icon for EasyTier.
func networkIcon(n localapi.NetworkStatus) *ui.SVG {
	if isTailscale(n) {
		return iconTailnet
	}
	return iconNetwork
}

// isTailscale reports a Tailscale network.
func isTailscale(n localapi.NetworkStatus) bool { return n.Engine == engineTailscale }

// tsVersion is a tailscaled version without its build suffix
// ("1.106.3-tcd47bbd27-g31ea84788" → "1.106.3").
func tsVersion(v string) string {
	v, _, _ = strings.Cut(v, "-")
	return v
}

// signedIn reports an account that is signed in (running, or waiting for
// approval or a new key).
func signedIn(acct *localapi.TailscaleAccount) bool {
	return acct != nil && acct.LoginName != "" && acct.State != "NeedsLogin"
}

// tsDetail explains a Tailscale network's wait in a sentence, or "".
func tsDetail(n localapi.NetworkStatus) string {
	switch n.Reason {
	case "needs-login":
		return L.DetailTSNeedsLogin()
	case "needs-approval":
		return L.DetailTSNeedsApproval()
	case "key-expired":
		return L.DetailTSKeyExpired()
	case "in-use-other-user":
		return L.DetailTSOtherUser()
	}
	return ""
}

// needsSignIn reports a running Tailscale network that waits for a
// sign-in: never signed in, signed out, or its key expired.
func needsSignIn(n localapi.NetworkStatus) bool {
	return isTailscale(n) && n.Run && (n.Reason == "needs-login" || n.Reason == "key-expired")
}

// tsNotes are a running Tailscale network's lines under its header: Sign
// in while it needs one, the custom control server it trusts (PLAN.md D9)
// and one that takes effect at the next sign-in, and its key's expiry.
func (a *App) tsNotes(c *ui.Context, n localapi.NetworkStatus) {
	t, k := c.Theme(), tok(c)
	acct := n.Tailscale
	if needsSignIn(n) {
		msg := L.DetailTSNeedsLogin()
		if n.Reason == "key-expired" {
			msg = L.DetailTSKeyExpired()
		}
		callout(c, "ts-signin", t.Accent, iconUser, msg, func() {
			if ui.PrimaryButton(c.Key("ts-signin-btn"), L.ActionSignIn()).Clicked() {
				a.openSignIn(n.ID, false)
			}
		})
	}
	if acct == nil {
		return
	}
	if acct.ControlHost != "" {
		callout(c, "ts-control", k.warn, iconServer, a.str1(L.TSControlNote, L.PhoneTSControlNote, acct.ControlHost), nil)
	}
	if acct.ControlChanged && signedIn(acct) {
		callout(c, "ts-control-changed", t.Accent, iconInfo, L.TSControlChanged(), func() {
			if ui.Button(c.Key("ts-control-again"), L.ActionSignInAgain()).Clicked() {
				a.openSignIn(n.ID, true)
			}
		})
	}
	if acct.State == "Running" && acct.KeyExpiry != nil && time.Until(*acct.KeyExpiry) < 30*24*time.Hour {
		ui.Text(c, L.TSKeyExpires(acct.KeyExpiry.Local().Format("2006-01-02"))+" "+L.TSKeyExpiryAdvice()).
			FontSize(sizeSmall).TextColor(t.TextMuted).Padding(0, 4)
	}
}

// signIn is the sign-in dialog of a Tailscale network (doc/en-us/gui.md,
// "Tailscale"): the device name, the browser or an auth key, then the
// sign-in link while the browser is used.
type signIn struct {
	network, name string
	// force asks a signed-in node for a new sign-in.
	force bool
	// text and rev are the network's document, read when the dialog opens;
	// host its device name as edited, savedHost as saved.
	loaded          bool
	text, rev       string
	host, savedHost string
	control         string
	method          int // 0 browser, 1 auth key
	key             string
	phase           signPhase
	url             string
	approval        bool
	err             string
}

// signPhase is where a sign-in is.
type signPhase int

const (
	signForm    signPhase = iota // the fields
	signWorking                  // saving the name, starting, asking for a link
	signBrowser                  // waiting for the browser (or an approval)
	signDone
)

// openSignIn shows the sign-in dialog of a network and reads its document
// for the device name and control server.
func (a *App) openSignIn(id string, force bool) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.mu.Lock()
	n, _ := a.networkByID(id)
	a.mu.Unlock()
	d := &signIn{network: id, name: n.Name, force: force}
	a.update(func() { a.signDlg = d })
	go func() {
		doc, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		a.update(func() {
			if err != nil || doc.Config == nil {
				d.err = describeError(err)
				return
			}
			d.loaded, d.text, d.rev = true, doc.Config.Text, doc.Config.Revision
			if s, err := tsdoc.Parse(d.text); err == nil {
				d.host, d.savedHost, d.control = s.Hostname, s.Hostname, tsdoc.ControlHost(s.ControlURL)
			}
		})
	}()
}

// startSignIn saves a new device name (and restarts the network with it),
// connects the network if needed and asks its tailscaled for a sign-in.
// Side effects: config.save and network.apply when the name changed,
// network.connect, tailscale.login; the browser opens on the link once.
// Notes: the auth key leaves the dialog with the request and is never kept.
func (a *App) startSignIn(d *signIn) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.mu.Lock()
	n, _ := a.networkByID(d.network)
	host, key := strings.TrimSpace(d.host), ""
	if d.method == 1 {
		key = strings.TrimSpace(d.key)
	}
	d.key, d.phase, d.err = "", signWorking, ""
	text, rev, renamed := d.text, d.rev, d.loaded && host != d.savedHost
	a.mu.Unlock()
	a.update(func() {})
	fail := func(err error) {
		a.update(func() { d.phase, d.err = signForm, describeError(err) })
	}
	go func() {
		if renamed {
			out, err := tsdoc.SetHostname(text, host)
			if err != nil {
				fail(err)
				return
			}
			saved, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigSave, Network: d.network, Text: out, Expected: rev})
			if err != nil {
				fail(err)
				return
			}
			a.update(func() { d.text, d.rev, d.savedHost = out, saved.Config.Revision, host })
			if n.Run {
				if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestApply, Network: d.network}); err != nil {
					fail(err)
					return
				}
			}
		}
		if !n.Run {
			if err := a.connectNetwork(c, d.network); err != nil {
				fail(err)
				return
			}
		}
		// A network that just started (or restarted with its new name)
		// answers once its tailscaled is up.
		req := localapi.Request{Type: localapi.RequestTSLogin, Network: d.network, Login: &localapi.LoginRequest{AuthKey: key, Force: d.force}}
		var res *localapi.Response
		var err error
		for deadline := time.Now().Add(45 * time.Second); ; {
			if res, err = c.Do(a.ctx, req); err == nil || time.Now().After(deadline) || a.ctx.Err() != nil {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			fail(err)
			return
		}
		lr := res.Login
		if lr == nil {
			fail(errors.New("no answer"))
			return
		}
		a.update(func() {
			switch {
			case lr.Done:
				d.phase = signDone
			default:
				d.phase, d.url, d.approval = signBrowser, lr.AuthURL, lr.NeedsApproval
			}
		})
		if lr.AuthURL != "" {
			_ = mygo.Shell.OpenExternal(lr.AuthURL)
		}
	}()
}

// signInStage is where a sign-in stands, from its phase and the network's
// account: done; finishing, done while the account is not known yet
// (tailscaled may report a sign-in before its status carries it); or
// waiting for an administrator's approval.
func signInStage(d *signIn, acct *localapi.TailscaleAccount) (done, finishing, approval bool) {
	done = d.phase == signDone || d.phase == signBrowser && acct != nil && acct.State == "Running"
	finishing = done && (acct == nil || acct.LoginName == "")
	approval = d.phase == signBrowser && (d.approval || acct != nil && acct.State == "NeedsMachineAuth")
	return done, finishing, approval
}

// signInView is the sign-in dialog, while one is open.
func (a *App) signInView(c *ui.Context) {
	a.mu.Lock()
	d := a.signDlg
	var n localapi.NetworkStatus
	if d != nil {
		n, _ = a.networkByID(d.network)
	}
	a.mu.Unlock()
	if d == nil {
		return
	}
	t, k := c.Theme(), tok(c)
	acct := n.Tailscale
	done, finishing, approval := signInStage(d, acct)
	// A network just created may reach the list after the dialog opened.
	name := d.name
	if name == "" {
		name = n.Name
	}
	a.dialog(c, "signin", L.SignInTitle(name), func() { a.update(func() { a.signDlg = nil }) }, func(r *rows) {
		switch {
		case finishing:
			r.list(c, "signin-done", func(r *rows) {
				r.row(c, "signin-done-row", iconCheck, L.SignInFinishing(), "", func() { ui.Spinner(c) })
			})
		case done:
			r.list(c, "signin-done", func(r *rows) {
				r.rowIn(c, "signin-done-row", iconCheck, L.SignInDone(), L.SignInDoneAbout(acct.LoginName, acct.Tailnet), k.good, nil)
			})
		case d.phase == signBrowser:
			r.list(c, "signin-wait", func(r *rows) {
				title, about := L.SignInWaiting(), L.SignInWaitingAbout()
				if approval {
					title, about = L.SignInDone(), L.SignInApproval()
				}
				r.row(c, "signin-wait-row", iconExternal, title, about, func() {
					if !approval {
						ui.Spinner(c)
					}
				})
				if d.url != "" && !approval {
					r.row(c, "signin-link", iconLink, L.SignInLink(), "", func() {
						ui.Text(c, d.url).FontSize(sizeSmall).TextColor(t.TextMuted).Selectable().MaxWidth(rowControlW).SingleLine()
					})
				}
			})
		default:
			ui.Text(c, L.SignInAbout()).TextColor(t.TextMuted).Margin(10, 4, 0, 4)
			working := d.phase == signWorking
			r.list(c, "signin-fields", func(r *rows) {
				r.row(c, "signin-host", iconDevice, L.FieldTSHostname(), L.FieldTSHostnameAbout(), func() {
					ui.TextInput(c.Key("signin-host-in"), &d.host).Placeholder(L.FieldHostnamePlaceholder()).Width(rowControlW).Disabled(working || !d.loaded)
				})
				r.row(c, "signin-method", iconUser, L.SignInMethod(), "", func() {
					ui.Segmented(c.Key("signin-method-seg"), &d.method, L.SignInBrowser(), L.SignInAuthKey()).Label(L.SignInMethod())
				})
				if d.method == 1 {
					r.row(c, "signin-key", iconKey, L.FieldAuthKey(), L.FieldAuthKeyAbout(), func() {
						ui.TextInput(c.Key("signin-key-in"), &d.key).Password().Placeholder("tskey-auth-…").Width(rowControlW).Disabled(working)
					})
				}
			})
			if d.control != "" {
				ui.Box(c).Height(10)
				callout(c, "signin-control", k.warn, iconAlert, L.SignInControlWarn(d.control), nil)
			}
		}
		if d.err != "" {
			ui.Text(c, d.err).FontSize(sizeSmall).TextColor(k.bad).Margin(10, 4, 0, 4)
		}
	}, func(close func()) {
		ui.Spacer(c)
		switch {
		case done || approval:
			if ui.PrimaryButton(c.Key("signin-close"), L.ActionClose()).MinWidth(88).Clicked() {
				close()
			}
		case d.phase == signBrowser:
			if ui.Button(c.Key("signin-copy"), L.ActionCopyLink()).Disabled(d.url == "").Clicked() {
				c.WriteClipboard(d.url)
				a.update(func() { a.setToast(L.Copied(L.SignInLink()), false) })
			}
			if ui.Button(c.Key("signin-open"), L.ActionOpenBrowser()).Disabled(d.url == "").Clicked() {
				url := d.url
				go func() { _ = mygo.Shell.OpenExternal(url) }()
			}
			if ui.Button(c.Key("signin-later"), L.ActionClose()).Clicked() {
				close()
			}
		default:
			if ui.Button(c.Key("signin-cancel"), L.ActionCancel()).Clicked() {
				close()
			}
			working := d.phase == signWorking
			label := L.ActionSignIn()
			if working {
				label = L.ActionSigningIn()
			}
			missingKey := d.method == 1 && strings.TrimSpace(d.key) == ""
			if ui.PrimaryButton(c.Key("signin-go"), label).Disabled(working || !d.loaded || missingKey).MinWidth(88).Clicked() {
				a.startSignIn(d)
			}
		}
	})
}

// signOut asks, then signs a network out.
// Side effects: tailscale.logout, which also deletes the identity's
// backups.
func (a *App) signOut(id, name string) {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: w, Type: mygo.MessageWarning,
			Message: L.SignOutConfirmTitle(name), Detail: L.SignOutConfirmBody(),
			Buttons: []string{L.ActionSignOut(), L.ActionCancel()}, DefaultButton: 1, CancelButton: 1})
		if err != nil || res.Button != 0 {
			return
		}
		a.do("signout-"+id, localapi.Request{Type: localapi.RequestTSLogout, Network: id}, L.ToastSignedOut(), nil)
	}()
}

// tsState is Settings › Tailscale's view state: the installed versions
// and, once checked, the releases.
type tsState struct {
	loaded   bool
	cores    []localapi.CoreInfo
	releases []localapi.ReleaseInfo
	checked  bool
	unstable bool
	// system is Tailscale's own installation, read when the page opens
	// (sysAt); shown read only.
	system systs.Info
	sysAt  time.Time
	// brewDir and brewVersion are Homebrew's Tailscale (macOS), read with
	// system.
	brewDir, brewVersion string
	// building is the version being built here while the cores are busy.
	building string
	// buildTools is how many bytes Build here's kept tools use (read
	// with cores).
	buildTools int64
	// mac: Tailscale cores come from MyGo's builds, a build here or Homebrew
	// (PLAN.md D1); set with system, so views render for macOS anywhere.
	mac bool
}

// systemRefresh is how often the page reads Tailscale's own installation.
const systemRefresh = 30 * time.Second

// loadSystemTS reads Tailscale's own installation off the UI thread.
func (a *App) loadSystemTS() {
	a.mu.Lock()
	a.tsView.sysAt = time.Now()
	a.mu.Unlock()
	go func() {
		i := systs.Detect()
		dir, v, _ := systs.Homebrew()
		a.update(func() {
			a.tsView.system, a.tsView.brewDir, a.tsView.brewVersion, a.tsView.mac = i, dir, v, runtime.GOOS == "darwin"
		})
	}()
}

// systemTSAbout says what Tailscale's own app is doing and what that means
// for the networks here.
func systemTSAbout(i systs.Info) string {
	switch {
	case i.TUN:
		return L.TSSystemTUN()
	case i.Running:
		return L.TSSystemRunning()
	}
	return L.TSSystemStopped()
}

// tailscalePage is Settings › Tailscale: every Tailscale network's account
// with Sign in or Sign out, and the Tailscale versions installed and
// available.
func (a *App) tailscalePage(c *ui.Context) {
	t, k := c.Theme(), tok(c)
	r := a.settingsRows(c)
	a.mu.Lock()
	tv, connected, busy := a.tsView, a.connected, a.busy["ts-cores"]
	var nets []localapi.NetworkStatus
	for _, n := range a.networks {
		if isTailscale(n) {
			nets = append(nets, n)
		}
	}
	a.mu.Unlock()
	if connected && !tv.loaded && !busy {
		a.loadTSCores(false)
	}
	if time.Since(tv.sysAt) > systemRefresh {
		a.loadSystemTS()
	}
	c.After(systemRefresh)
	pageColumn(c, "set-ts", pageColumnW, func() {
		pageIntro(c, L.SettingsTailscale(), L.SettingsTailscaleAbout())
		r.section(c, "ts-accounts", L.SectionTSAccounts(), func() {
			if ui.Button(c.Key("ts-add"), L.ActionAddTailscale()).Disabled(!connected).Clicked() {
				a.update(func() { a.settingsOpen, a.createDlg = false, &createDialog{engine: 1} })
			}
		}, func(r *rows) {
			if len(nets) == 0 {
				r.row(c, "ts-none", iconTailnet, L.TSNoAccounts(), L.TSNoAccountsAbout(), nil)
			}
			for _, n := range nets {
				acct := n.Tailscale
				about := L.TSAccountStopped()
				switch {
				case n.Run && signedIn(acct):
					about = joinDot(nonEmpty(acct.LoginName, acct.Tailnet, acct.NodeName))
				case n.Run:
					about = L.TSAccountSignedOut()
				}
				r.row(c, "ts-acct-"+n.ID, iconTailnet, n.Name, about, func() {
					if n.NoTUN {
						pill(c, L.TSProxyOnly(), t.TextMuted)
					} else {
						pill(c, L.TSWholeComputer(), t.Accent)
					}
					working := a.isBusy("signout-"+n.ID) || a.isBusy("connect-"+n.ID)
					switch {
					case !n.Run:
						if ui.Button(c.Key("ts-connect-"+n.ID), L.ActionConnect()).Disabled(working).Clicked() {
							a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestConnect, Network: n.ID}, "", nil)
						}
					case signedIn(acct):
						if ui.Button(c.Key("ts-out-"+n.ID), L.ActionSignOut()).Disabled(working).Clicked() {
							a.signOut(n.ID, n.Name)
						}
					default:
						if ui.PrimaryButton(c.Key("ts-in-"+n.ID), L.ActionSignIn()).Disabled(working).Clicked() {
							a.update(func() { a.settingsOpen = false })
							a.openSignIn(n.ID, false)
						}
					}
				})
				if acct == nil || !n.Run {
					continue
				}
				if acct.ControlHost != "" {
					r.rowIn(c, "ts-ctl-"+n.ID, iconServer, L.FieldControlURL(), L.TSControlNote(acct.ControlHost), k.warn, nil)
				}
				if signedIn(acct) {
					// The advice to turn key expiry off is only for a key that expires.
					exp, advice := L.TSKeyNoExpiry(), ""
					if acct.KeyExpiry != nil {
						exp, advice = L.TSKeyExpires(acct.KeyExpiry.Local().Format("2006-01-02")), L.TSKeyExpiryAdvice()
					}
					r.row(c, "ts-key-"+n.ID, iconKey, exp, advice, nil)
				}
			}
			// Tailscale's own app, read only: never used or changed.
			if sys := tv.system; sys.Installed {
				r.row(c, "ts-system", iconInfo, L.TSSystemTitle(), systemTSAbout(sys), func() {
					if sys.Version != "" {
						pill(c, sys.Version, t.TextMuted)
					}
				})
			}
		})
		r.section(c, "ts-updates", L.SectionUpdates(), nil, func(r *rows) {
			check := a.prefsCopy().CheckTSUpdates
			r.row(c, "ts-check-daily", iconRefresh, L.SettingsCheckTSUpdates(), L.SettingsCheckTSUpdatesHint(), func() {
				if ui.Switch(c.Key("ts-check-daily-sw"), &check).Label(L.SettingsCheckTSUpdates()).Changed() {
					p := a.prefsCopy()
					p.CheckTSUpdates = check
					a.setPrefs(p)
				}
			})
			a.coreUpdateRows(c, r, engineTailscale, "Tailscale")
			if pol := a.settingsCopy().TailscaleUpdates; tv.mac && pol.Auto {
				// MyGo's build is downloaded unless new versions are built here.
				build := pol.Build
				r.row(c, "ts-auto-build", iconCPU, L.TSAutoBuild(), L.TSAutoBuildAbout(), func() {
					if ui.Switch(c.Key("ts-auto-build-sw"), &build).Label(L.TSAutoBuild()).Disabled(!connected || a.isBusy("core-policy")).Changed() {
						pol.Build = build
						a.setUpdatePolicy(engineTailscale, pol)
					}
				})
			}
		})
		r.section(c, "ts-versions", L.SectionTSVersions(), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				unstable := tv.unstable
				if ui.Switch(c.Key("ts-unstable"), &unstable).Label(L.CoresShowPre()).Changed() {
					a.update(func() { a.tsView.unstable = unstable })
					a.loadTSCores(true)
				}
				ui.Text(c, L.CoresShowPre()).FontSize(sizeSmall)
			})
			if ui.Button(c.Key("ts-check"), L.ActionCheckReleases()).Disabled(busy || !connected).Clicked() {
				a.loadTSCores(true)
			}
		}, func(r *rows) {
			verAbout := L.TSVersionsAbout()
			if tv.mac {
				verAbout = L.TSVersionsAboutMac()
			}
			r.row(c, "ts-ver-about", iconInfo, L.TSVersionsTitle(), verAbout, nil)
			if tv.mac {
				keep := a.settingsCopy().KeepTailscaleBuild
				about := L.TSKeepToolsAbout()
				if tv.buildTools > 0 {
					about += " " + L.TSKeepToolsSize(formatBytes(float64(tv.buildTools)))
				}
				r.row(c, "ts-keep-tools", iconCPU, L.TSKeepTools(), about, func() {
					if ui.Switch(c.Key("ts-keep-tools-sw"), &keep).Label(L.TSKeepTools()).Disabled(!connected || busy || a.isBusy("core-policy")).Changed() {
						a.setKeepTSBuild(keep)
					}
				})
			}
			for _, core := range tv.cores {
				r.row(c, "ts-core-"+core.Tag, iconCPU, "Tailscale "+core.Tag, tsSourceAbout(core.Source), func() {
					if core.Tested {
						pill(c, L.CoreTested(), k.good)
					} else {
						pill(c, L.CoreUntested(), k.warn)
					}
					if core.Pre {
						pill(c, L.CorePrerelease(), k.relay)
					}
					if core.InUse {
						pill(c, L.CoreInUse(), t.Accent)
						return
					}
					if ui.Button(c.Key("ts-rm-"+core.Tag), L.ActionRemove()).Disabled(busy).Clicked() {
						a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreRemove, Tag: core.Tag, Engine: engineTailscale})
					}
				})
			}
			// Homebrew's Tailscale, offered until this version of it is copied in.
			if tv.mac && tv.brewDir != "" && tv.brewVersion != "" && !slices.ContainsFunc(tv.cores, func(c localapi.CoreInfo) bool {
				return c.Tag == tv.brewVersion && c.Source == "homebrew"
			}) {
				r.row(c, "ts-brew", iconDownload, L.TSHomebrewTitle(tv.brewVersion), L.TSHomebrewAbout(), func() {
					if ui.Button(c.Key("ts-brew-use"), L.ActionUseCore()).Disabled(busy || !connected).Clicked() {
						a.useHomebrewTS()
					}
				})
			}
			switch {
			case busy && tv.building != "":
				about := L.TSBuildingAbout()
				if a.settingsCopy().KeepTailscaleBuild {
					about = L.TSBuildingAboutKept()
				}
				r.row(c, "ts-busy", iconDownload, L.TSBuilding(tv.building), about, func() { ui.Spinner(c) })
			case busy:
				r.row(c, "ts-busy", iconDownload, L.CoresWorking(), "", func() { ui.Spinner(c) })
			case !tv.checked:
				r.row(c, "ts-unchecked", iconDownload, L.CoresUnchecked(), "", nil)
			}
			if !tv.checked {
				return
			}
			inUse := ""
			for _, core := range tv.cores {
				if core.InUse && newerTag(core.Tag, inUse) {
					inUse = core.Tag
				}
			}
			for _, rel := range tv.releases {
				if rel.Installed {
					continue
				}
				// Going back has limits: say them where it can happen.
				about := ""
				if inUse != "" && newerTag(inUse, rel.Tag) {
					about = L.TSOlderAbout()
				}
				r.row(c, "ts-rel-"+rel.Tag, iconDownload, "Tailscale "+rel.Tag, about, func() {
					if rel.Prerelease {
						pill(c, L.CorePrerelease(), k.relay)
					}
					if rel.Tested {
						pill(c, L.CoreTested(), k.good)
					}
					// macOS: the same tagged source compiled on this Mac.
					if tv.mac && !rel.Prerelease && ui.Button(c.Key("ts-build-"+rel.Tag), L.ActionBuildHere()).Disabled(busy).Clicked() {
						a.update(func() { a.tsView.building = rel.Tag })
						a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag, Engine: engineTailscale, Build: true})
					}
					if ui.Button(c.Key("ts-dl-"+rel.Tag), L.ActionInstall()).Disabled(busy).Clicked() {
						a.update(func() { a.tsView.building = "" })
						a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag, Engine: engineTailscale})
					}
				})
			}
		})
	})
}

// tsSourceAbout says where an installed Tailscale version came from.
func tsSourceAbout(source string) string {
	switch source {
	case "mygo-build":
		return L.TSSourceMyGoBuild()
	case "built-here":
		return L.TSSourceBuiltHere()
	case "homebrew":
		return L.TSSourceHomebrew()
	}
	return L.CoreDownloadedAbout()
}

// useHomebrewTS copies Homebrew's Tailscale in: through the user daemon's
// API, or for the helper with an administrator's approval (`helper
// add-tailscale`), since root takes no binary from a user's directory
// otherwise.
// Side effects: may show the system's administrator prompt.
func (a *App) useHomebrewTS() {
	a.mu.Lock()
	helperMode := a.socket == localapi.SystemSocketPath
	a.mu.Unlock()
	if !helperMode {
		a.update(func() { a.tsView.building = "" })
		a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreAdd, Engine: engineTailscale})
		return
	}
	a.update(func() { a.busy["ts-cores"] = true })
	go func() {
		err := a.runPrivileged(a.ctx, "add-tailscale")
		a.update(func() {
			delete(a.busy, "ts-cores")
			if err != nil {
				a.setToast(describeError(err), true)
			}
		})
		a.loadTSCores(false)
	}()
}

// isBusy reports a control at work.
func (a *App) isBusy(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy[key]
}

// loadTSCores reads the Tailscale versions installed and, when asked, the
// releases.
func (a *App) loadTSCores(releases bool) {
	c := a.client()
	if c == nil {
		return
	}
	a.mu.Lock()
	pre := a.tsView.unstable
	a.busy["ts-cores"] = true
	a.tsView.loaded = true
	a.mu.Unlock()
	go func() {
		list, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestCores, Engine: engineTailscale})
		var rels *localapi.Response
		if err == nil && releases {
			rels, err = c.Do(a.ctx, localapi.Request{Type: localapi.RequestReleases, Engine: engineTailscale, Pre: pre})
		}
		a.update(func() {
			delete(a.busy, "ts-cores")
			if err != nil {
				a.setToast(describeError(err), true)
				return
			}
			a.tsView.cores = list.Cores
			a.tsView.buildTools = list.BuildTools
			if rels != nil {
				a.tsView.releases, a.tsView.checked = rels.Releases, true
			}
		})
	}()
}

// tsCoreRequest installs or removes a Tailscale version, then refreshes the
// lists.
func (a *App) tsCoreRequest(req localapi.Request) {
	a.do("ts-cores", req, "", func(r *localapi.Response) {
		a.tsView.cores = r.Cores
		for i := range a.tsView.releases {
			tag := a.tsView.releases[i].Tag
			a.tsView.releases[i].Installed = slices.ContainsFunc(r.Cores, func(c localapi.CoreInfo) bool { return c.Tag == tag })
		}
	})
}

// exitState is Settings › Exit node's view state.
type exitState struct {
	loaded   bool
	loadedAt time.Time
	page     *localapi.ExitPage
	err      string
}

// exitPage is Settings › Exit node (PLAN.md D7): the computer's one exit
// node, "Allow LAN access", and every candidate of every running network
// with Use. It reads the daemon's list every exitRefresh.
func (a *App) exitPage(c *ui.Context) {
	t, k := c.Theme(), tok(c)
	r := a.settingsRows(c)
	a.mu.Lock()
	ev, connected, busy, loading := a.exitView, a.connected, a.busy["exit"], a.busy["exit-load"]
	a.mu.Unlock()
	if connected && !busy && !loading && (!ev.loaded || time.Since(ev.loadedAt) > exitRefresh) {
		a.loadExit()
	}
	if ev.loaded {
		c.After(exitRefresh)
	}
	pageColumn(c, "set-exit", pageColumnW, func() {
		pageIntro(c, L.SettingsExit(), a.str(L.SettingsExitAbout, L.PhoneSettingsExitAbout))
		p := ev.page
		switch {
		case !connected:
			ui.Box(c).Height(14)
			callout(c, "exit-offline", k.warn, iconAlert, msgNotConnected(), nil)
			return
		case ev.err != "":
			ui.Box(c).Height(14)
			callout(c, "exit-err", k.warn, iconAlert, ev.err, nil)
			return
		case p == nil:
			ui.Row(c.Key("exit-loading")).Gap(8).AlignItems(ui.Center).Margin(18, 4, 0, 4).Children(func() { ui.Spinner(c) })
			return
		}
		if p.Notice != "" {
			ui.Box(c).Height(14)
			callout(c, "exit-notice", t.Accent, iconInfo, p.Notice, nil)
		}
		ch := p.Choice
		chosenTS := false
		for _, cand := range p.Candidates {
			if cand.Chosen && cand.Engine == engineTailscale {
				chosenTS = true
			}
		}
		r.section(c, "exit-choice", a.str(L.SectionExitChoice, L.PhoneSectionExitChoice), nil, func(r *rows) {
			r.row(c, "exit-none", iconPower, L.ExitNone(), a.str(L.ExitNoneAbout, L.PhoneExitNoneAbout), func() {
				if ch.Network == "" {
					pill(c, L.ExitChosen(), t.Accent)
					return
				}
				if ui.Button(c.Key("exit-none-btn"), L.ActionUseExit()).Disabled(busy).Clicked() {
					a.setExit(localapi.ExitChoice{})
				}
			})
			lan := ch.AllowLAN
			r.row(c, "exit-lan", iconNetwork, L.ExitAllowLAN(), L.ExitAllowLANAbout(), func() {
				if ui.Switch(c.Key("exit-lan-sw"), &lan).Label(L.ExitAllowLAN()).Disabled(busy || !chosenTS).Changed() {
					next := ch
					next.AllowLAN = lan
					a.setExit(next)
				}
			})
		})
		if len(p.Candidates) == 0 {
			r.section(c, "exit-cands", L.SectionExitCandidates(), nil, func(r *rows) {
				r.row(c, "exit-cands-none", iconExit, L.ExitCandidatesNone(), "", nil)
			})
			return
		}
		var order []string
		for _, cand := range p.Candidates {
			if !slices.Contains(order, cand.Network) {
				order = append(order, cand.Network)
			}
		}
		for _, id := range order {
			title := id
			for _, cand := range p.Candidates {
				if cand.Network == id {
					title = cand.NetworkName
					break
				}
			}
			r.section(c, "exit-net-"+id, title, nil, func(r *rows) {
				for _, cand := range p.Candidates {
					if cand.Network != id {
						continue
					}
					name, about := friendlyName(cand.Hostname), exitCapability(cand)
					if cand.Capability == "list" {
						name = L.ExitListTitle(cand.Hostname)
					}
					if cand.Addr != "" {
						about = cand.Addr + " · " + about
					}
					if !cand.Online {
						about += " · " + L.PeerOffline()
					}
					col := ui.Color{}
					if !cand.Selectable {
						col = t.TextMuted
					}
					r.rowIn(c, "exit-c-"+id+"-"+cand.Node, iconExit, name, about, col, func() {
						switch {
						case cand.Active:
							pill(c, L.ExitActivePill(), k.good)
						case cand.Chosen:
							pill(c, L.ExitChosen(), t.Accent)
						case !cand.Selectable:
							ui.Text(c, exitReason(cand.Reason)).FontSize(sizeSmall).TextColor(t.TextMuted).MaxWidth(rowControlW).TextAlign(ui.End)
						default:
							if ui.Button(c.Key("exit-use-"+id+"-"+cand.Node), L.ActionUseExit()).Disabled(busy).Clicked() {
								a.setExit(localapi.ExitChoice{Network: id, Node: cand.Node, AllowLAN: ch.AllowLAN})
							}
						}
					})
				}
			})
		}
	})
}

// exitCapability says how a candidate is known to be an exit node.
func exitCapability(c localapi.ExitCandidate) string {
	switch c.Capability {
	case "offered":
		return L.ExitCapOffered()
	case "list":
		return L.ExitCapList()
	}
	return L.ExitCapUnknown()
}

// exitReason says why a candidate cannot be chosen now.
func exitReason(reason string) string {
	switch reason {
	case "proxy-only":
		return L.ExitReasonProxy()
	case "mini":
		return L.ExitReasonMini()
	case "no-tun":
		return L.ExitReasonNoTun()
	}
	return reason
}

// loadExit reads the computer's exit node and its candidates.
func (a *App) loadExit() {
	c := a.client()
	if c == nil {
		return
	}
	a.mu.Lock()
	a.busy["exit-load"] = true
	a.mu.Unlock()
	go func() {
		r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestExitList})
		a.update(func() {
			delete(a.busy, "exit-load")
			a.exitView.loaded, a.exitView.loadedAt, a.exitView.err = true, time.Now(), ""
			if err != nil {
				a.exitView.err = describeError(err)
				return
			}
			a.exitView.page = r.Exit
		})
	}()
}

// setExit makes ch the computer's exit node.
func (a *App) setExit(ch localapi.ExitChoice) {
	a.do("exit", localapi.Request{Type: localapi.RequestExitSet, Exit: &ch}, "", func(r *localapi.Response) {
		if r.Exit != nil {
			a.exitView.page, a.exitView.loadedAt = r.Exit, time.Now()
		}
		switch {
		case ch.Network == "":
			a.setToast(L.ToastExitNodeCleared(), false)
		case r.Exit != nil:
			a.setToast(L.ToastExitNodeSet(friendlyName(r.Exit.Choice.Name)), false)
		}
	})
}

// tsForm is the editor's form of a Tailscale document (tsdoc.Settings);
// saving rewrites only the values that changed.
type tsForm struct {
	base                                  tsdoc.Settings
	mode                                  int // 0 userspace, 1 tun
	host, port, socks5, httpProxy, routes string
	control                               string
	acceptRoutes, advertiseExit, shields  bool
}

// newTSForm fills the form from a document's settings.
func newTSForm(s tsdoc.Settings) *tsForm {
	f := &tsForm{base: s, host: s.Hostname, control: s.ControlURL,
		acceptRoutes: s.AcceptRoutes, advertiseExit: s.AdvertiseExitNode, shields: s.ShieldsUp}
	if s.Mode == tsdoc.ModeTUN {
		f.mode = 1
	}
	if s.Port != 0 {
		f.port = strconv.Itoa(int(s.Port))
	}
	f.socks5, f.httpProxy = addrString(s.SOCKS5), addrString(s.HTTPProxy)
	var rs []string
	for _, p := range s.AdvertiseRoutes {
		rs = append(rs, p.String())
	}
	f.routes = strings.Join(rs, "\n")
	return f
}

func addrString(a netip.AddrPort) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

// text applies the form's changes to the document base.
// Returns: the new document, or why the form's values are not valid.
func (f *tsForm) text(base string) (string, error) {
	out, b := base, f.base
	var err error
	set := func(fn func() (string, error)) {
		if err == nil {
			out, err = fn()
		}
	}
	mode := tsdoc.ModeUserspace
	if f.mode == 1 {
		mode = tsdoc.ModeTUN
	}
	if mode != b.Mode {
		set(func() (string, error) { return configdoc.SetString(out, "mode", string(mode)) })
	}
	if h := strings.TrimSpace(f.host); h != b.Hostname {
		set(func() (string, error) { return configdoc.SetString(out, "hostname", h) })
	}
	port := 0
	if p := strings.TrimSpace(f.port); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return "", errors.New(L.EditBadPort())
		}
	}
	if port != int(b.Port) {
		set(func() (string, error) { return configdoc.SetValue(out, "port", strconv.Itoa(port)) })
	}
	if v := strings.TrimSpace(f.socks5); v != addrString(b.SOCKS5) {
		set(func() (string, error) { return configdoc.SetString(out, "socks5", v) })
	}
	if v := strings.TrimSpace(f.httpProxy); v != addrString(b.HTTPProxy) {
		set(func() (string, error) { return configdoc.SetString(out, "http_proxy", v) })
	}
	if f.acceptRoutes != b.AcceptRoutes {
		set(func() (string, error) { return configdoc.SetBool(out, "accept_routes", f.acceptRoutes) })
	}
	if f.advertiseExit != b.AdvertiseExitNode {
		set(func() (string, error) { return configdoc.SetBool(out, "advertise_exit_node", f.advertiseExit) })
	}
	if f.shields != b.ShieldsUp {
		set(func() (string, error) { return configdoc.SetBool(out, "shields_up", f.shields) })
	}
	var old []string
	for _, p := range b.AdvertiseRoutes {
		old = append(old, p.String())
	}
	if routes := splitLines(f.routes); !slices.Equal(routes, old) {
		set(func() (string, error) { return configdoc.SetStringArray(out, "advertise_routes", routes) })
	}
	if v := strings.TrimSpace(f.control); v != b.ControlURL {
		set(func() (string, error) { return configdoc.SetString(out, "control_url", v) })
	}
	if err != nil {
		return "", err
	}
	if _, err := tsdoc.Parse(out); err != nil {
		return "", err
	}
	return out, nil
}

// tsFormView is the editor's form of a Tailscale network: its name and
// device name, how it connects, routing, and the advanced settings
// (folded), then Delete network.
func (a *App) tsFormView(c *ui.Context, e *configEditor) {
	t, k := c.Theme(), tok(c)
	a.mu.Lock()
	busy := a.busy["save-"+e.id]
	priv := a.info.Privileged
	a.mu.Unlock()
	f := e.ts
	var r rows
	field := func(key string, v *string, placeholder string) ui.Element {
		return ui.TextInput(c.Key(key), v).Placeholder(placeholder).Width(rowControlW)
	}
	r.section(c, "t-basic", L.EditSectionBasic(), nil, func(r *rows) {
		r.row(c, "t-name", iconTag, L.FieldDisplayName(), L.EditNameAbout(), func() { field("t-name-in", &e.name, "") })
		r.row(c, "t-host", iconDevice, L.FieldTSHostname(), a.str(L.FieldTSHostnameAbout, L.PhoneTSHostnameAbout), func() {
			field("t-host-in", &f.host, a.str(L.FieldHostnamePlaceholder, L.PhoneFieldHostnamePlaceholder))
		})
	})
	r.section(c, "t-connect", L.EditSectionConnect(), nil, func(r *rows) {
		about, col := L.FieldTSModeAbout(), ui.Color{}
		if f.mode == 1 && !priv {
			about, col = L.CreateTSWholeNeedsHelper(), k.warn
		}
		r.rowIn(c, "t-mode", iconDevice, L.FieldTSMode(), about, col, func() {
			ui.Segmented(c.Key("t-mode-seg"), &f.mode, L.TSProxyOnly(), L.TSWholeComputer()).Label(L.FieldTSMode())
		})
		if f.mode == 0 {
			r.row(c, "t-socks", iconEar, L.FieldSOCKS5(), L.FieldTSProxyAbout(), func() { field("t-socks-in", &f.socks5, "127.0.0.1:1055") })
			r.row(c, "t-http", iconEar, L.FieldHTTPProxy(), L.FieldTSProxyAbout(), func() { field("t-http-in", &f.httpProxy, "127.0.0.1:1056") })
		}
		r.row(c, "t-shields", iconShield, L.FieldShieldsUp(), a.str(L.FieldShieldsUpAbout, L.PhoneFieldShieldsUpAbout), func() {
			ui.Switch(c.Key("t-shields-sw"), &f.shields).Label(L.FieldShieldsUp())
		})
	})
	r.section(c, "t-routing", L.EditSectionRouting(), nil, func(r *rows) {
		r.row(c, "t-accept", iconRoute, L.FieldAcceptRoutes(), L.FieldAcceptRoutesAbout(), func() {
			ui.Switch(c.Key("t-accept-sw"), &f.acceptRoutes).Label(L.FieldAcceptRoutes())
		})
		r.rowIn(c, "t-routes", iconRoute, L.FieldAdvertiseRoutes(), L.FieldAdvertiseRoutesAbout(), ui.Color{}, nil)
		r.block(c, "t-routes-area", func() {
			ui.TextArea(c.Key("t-routes-in"), &f.routes).Placeholder("192.168.1.0/24").FillWidth().MinHeight(64)
		})
		r.row(c, "t-exit", iconExit, L.FieldAdvertiseExit(), a.str(L.FieldAdvertiseExitAbout, L.PhoneFieldAdvertiseExitAbout), func() {
			ui.Switch(c.Key("t-exit-sw"), &f.advertiseExit).Label(L.FieldAdvertiseExit())
		})
	})
	r.section(c, "t-advanced", L.EditSectionAdvanced(), func() {
		label := L.ActionShow()
		if e.advanced {
			label = L.ActionHide()
		}
		if ui.Button(c.Key("t-adv-toggle"), label).Clicked() {
			e.advanced = !e.advanced
		}
	}, func(r *rows) {
		if !e.advanced {
			r.row(c, "t-adv-folded", iconFlag, L.EditAdvancedHint(), "", nil)
			return
		}
		r.row(c, "t-port", iconHash, L.FieldTSPort(), L.FieldTSPortAbout(), func() { field("t-port-in", &f.port, "41641") })
		about, col := L.FieldControlURLAbout(), ui.Color{}
		if strings.TrimSpace(f.control) != "" {
			col = k.warn
		}
		r.rowIn(c, "t-control", iconServer, L.FieldControlURL(), about, col, func() {
			field("t-control-in", &f.control, "https://headscale.example.com")
		})
	})
	r.section(c, "t-delete", L.EditSectionDelete(), nil, func(r *rows) {
		r.rowIn(c, "t-delete-row", iconTrash, L.ActionDeleteNetwork(), a.str(L.EditDeleteTSAbout, L.PhoneEditDeleteTSAbout), t.TextMuted, func() {
			if ui.Button(c.Key("t-delete-btn"), L.ActionDeleteNetwork()).Disabled(busy).Clicked() {
				a.confirmDelete(e.id, e.name)
			}
		})
	})
}

// createTailscale adds a Tailscale network from Add network: it installs
// the newest tested stable Tailscale first when none is installed (the
// dialog says so; not on Android, whose app carries Tailscale), creates
// the network with its device name and mode, connects it and opens its
// sign-in.
// Side effects: cores.install, network.create, network.connect.
func (a *App) createTailscale(d createDialog) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	text, err := tsdoc.SetHostname(tsdoc.Template(), d.host)
	if err == nil && d.tun {
		text, err = configdoc.SetString(text, "mode", string(tsdoc.ModeTUN))
	}
	if err != nil {
		a.update(func() { a.createDlg.err = describeError(err) })
		return
	}
	a.mu.Lock()
	android := a.info.Host == localapi.HostAndroid
	a.mu.Unlock()
	a.update(func() { a.busy["create"], a.createDlg.err = true, "" })
	fail := func(err error) {
		a.update(func() {
			delete(a.busy, "create")
			if a.createDlg != nil {
				a.createDlg.err, a.createDlg.progress = describeError(err), ""
			}
		})
	}
	go func() {
		if !android {
			if err := a.installTailscaleIfNone(c); err != nil {
				fail(err)
				return
			}
		}
		r, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestNetworkCreate, Name: strings.TrimSpace(d.name), Text: text, Engine: engineTailscale})
		if err != nil {
			fail(err)
			return
		}
		id := ""
		if len(r.Networks) > 0 {
			id = r.Networks[len(r.Networks)-1].ID
		}
		a.update(func() {
			delete(a.busy, "create")
			a.createDlg = nil
			a.phone.adding = false
			if id != "" {
				a.selected, a.page, a.phone.open = id, pageNetwork, id
			}
		})
		if id == "" {
			return
		}
		if err := a.connectNetwork(c, id); err != nil {
			a.showToast(describeError(err), true)
			return
		}
		a.openSignIn(id, false)
	}()
}

// installTailscaleIfNone installs the newest tested stable Tailscale when
// none is installed, saying so in Add network meanwhile.
// Side effects: cores.install.
func (a *App) installTailscaleIfNone(c *localapi.Client) error {
	list, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestCores, Engine: engineTailscale})
	if err != nil || len(list.Cores) > 0 {
		return err
	}
	rels, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestReleases, Engine: engineTailscale})
	if err != nil {
		return err
	}
	pick := ""
	for _, rel := range rels.Releases {
		if !rel.Prerelease && (pick == "" || rel.Tested) {
			pick = rel.Tag
			if rel.Tested {
				break
			}
		}
	}
	if pick == "" {
		return errors.New(L.CoresNone())
	}
	a.update(func() {
		if a.createDlg != nil {
			a.createDlg.progress = L.CreateTSDownloading(pick)
		}
	})
	_, err = c.Do(a.ctx, localapi.Request{Type: localapi.RequestCoreInstall, Tag: pick, Engine: engineTailscale})
	return err
}

// connectNetwork connects a network, first asking for Android's VPN
// consent when it is needed (true elsewhere).
// Side effects: network.connect; on Android the VPN is rebuilt.
func (a *App) connectNetwork(c *localapi.Client, id string) error {
	if !phonehost.Consent(a.ctx) {
		return errors.New(L.ToastVpnDenied())
	}
	_, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConnect, Network: id})
	if err == nil {
		phonehost.Retry()
	}
	return err
}
