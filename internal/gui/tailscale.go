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
	"github.com/egoist/mygo/style"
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
func (a *App) tsNotes(n localapi.NetworkStatus) {
	k := tok()
	acct := n.Tailscale
	if needsSignIn(n) {
		msg := L.DetailTSNeedsLogin()
		if n.Reason == "key-expired" {
			msg = L.DetailTSKeyExpired()
		}
		callout("ts-signin", style.Palette.Accent, iconUser, msg, func() {
			ui.PrimaryButton(L.ActionSignIn()).Key("ts-signin-btn").OnClick(func() {
				a.openSignIn(n.ID, false)
			})
		})
	}
	if acct == nil {
		return
	}
	if acct.ControlHost != "" {
		callout("ts-control", k.warn, iconServer, a.str1(L.TSControlNote, L.PhoneTSControlNote, acct.ControlHost), nil)
	}
	if acct.ControlChanged && signedIn(acct) {
		callout("ts-control-changed", style.Palette.Accent, iconInfo, L.TSControlChanged(), func() {
			ui.Button(L.ActionSignInAgain()).Key("ts-control-again").OnClick(func() {
				a.openSignIn(n.ID, true)
			})
		})
	}
	if acct.State == "Running" && acct.KeyExpiry != nil && time.Until(*acct.KeyExpiry) < 30*24*time.Hour {
		ui.Text(L.TSKeyExpires(acct.KeyExpiry.Local().Format("2006-01-02"))+" "+L.TSKeyExpiryAdvice()).
			Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Padding(0, 4))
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

	sig *signInSignals
}

type signInSignals struct {
	loaded   *ui.Signal[bool]
	host     *ui.Signal[string]
	control  *ui.Signal[string]
	method   *ui.Signal[int]
	key      *ui.Signal[string]
	phase    *ui.Signal[signPhase]
	url      *ui.Signal[string]
	approval *ui.Signal[bool]
	err      *ui.Signal[string]
}

// ensureSignals returns or initializes the reactive signals backing d.
func (d *signIn) ensureSignals() *signInSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &signInSignals{
		loaded:   ui.NewSignal(d.loaded),
		host:     ui.NewSignal(d.host),
		control:  ui.NewSignal(d.control),
		method:   ui.NewSignal(d.method),
		key:      ui.NewSignal(d.key),
		phase:    ui.NewSignal(d.phase),
		url:      ui.NewSignal(d.url),
		approval: ui.NewSignal(d.approval),
		err:      ui.NewSignal(d.err),
	}
	return d.sig
}

// syncToSignals pushes async sign-in state changes into d.sig.
func (d *signIn) syncToSignals() {
	if d == nil || d.sig == nil {
		return
	}
	s := d.sig
	s.loaded.Set(d.loaded)
	s.host.Set(d.host)
	s.control.Set(d.control)
	s.method.Set(d.method)
	s.key.Set(d.key)
	s.phase.Set(d.phase)
	s.url.Set(d.url)
	s.approval.Set(d.approval)
	s.err.Set(d.err)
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
	a.update(func() { a.signDlg = d; a.signDlgVer++ })
	go func() {
		doc, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		a.update(func() {
			a.signDlgVer++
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
	a.update(func() { a.signDlgVer++ })
	fail := func(err error) {
		a.update(func() { d.phase, d.err = signForm, describeError(err); a.signDlgVer++ })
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
			a.update(func() { d.text, d.rev, d.savedHost = out, saved.Config.Revision, host; a.signDlgVer++ })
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
			a.signDlgVer++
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
func (a *App) signInView() {
	c := ui.Current()
	sig, k := a.sig, tok()
	closeDlg := func() {
		a.update(func() { a.signDlg = nil })
	}
	currentSignIn := func() (*signIn, localapi.NetworkStatus) {
		a.mu.Lock()
		d := a.signDlg
		var n localapi.NetworkStatus
		if d != nil {
			n, _ = a.networkByID(d.network)
		}
		a.mu.Unlock()
		return d, n
	}
	titleFn := func() string {
		_ = sig.signDlgVer.Get()
		d, n := currentSignIn()
		if d == nil {
			return ""
		}
		name := d.name
		if name == "" {
			if netSt, ok := a.netStatusSig(d.network); ok {
				name = netSt.Name
			} else {
				name = n.Name
			}
		}
		return L.SignInTitle(name)
	}
	a.dialog("signin", sig.signDlgOpen, titleFn, closeDlg, func(r *rows) {
		ui.DynamicOn(func() *signIn {
			_ = sig.signDlgVer.Get()
			a.mu.Lock()
			d := a.signDlg
			a.mu.Unlock()
			return d
		}, func(d *signIn) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.signDlgVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})
			stageFn := func() string {
				phase := ds.phase.Get()
				apvSig := ds.approval.Get()
				netSt, _ := a.netStatusSig(d.network)
				acct := netSt.Tailscale
				done := phase == signDone || phase == signBrowser && acct != nil && acct.State == "Running"
				finishing := done && (acct == nil || acct.LoginName == "")
				approval := phase == signBrowser && (apvSig || acct != nil && acct.State == "NeedsMachineAuth")
				switch {
				case finishing:
					return "finishing"
				case done:
					return "done"
				case phase == signBrowser && approval:
					return "approval"
				case phase == signBrowser:
					return "browser"
				default:
					return "form"
				}
			}
			ui.DynamicOn(stageFn, func(stage string) {
				var sr rows
				switch stage {
				case "finishing":
					sr.List("signin-done", func(r *rows) {
						r.Row("signin-done-row", iconCheck, L.SignInFinishing(), "", func() { ui.Spinner() })
					})
				case "done":
					ui.Dynamic(func() {
						netSt, _ := a.netStatusSig(d.network)
						acct := netSt.Tailscale
						var dr rows
						dr.List("signin-done", func(r *rows) {
							if acct != nil {
								r.RowIn("signin-done-row", iconCheck, L.SignInDone(), L.SignInDoneAbout(acct.LoginName, acct.Tailnet), k.good, nil)
							}
						})
					})
				case "approval":
					sr.List("signin-wait", func(r *rows) {
						r.Row("signin-wait-row", iconExternal, L.SignInDone(), L.SignInApproval(), nil)
					})
				case "browser":
					sr.List("signin-wait", func(r *rows) {
						r.Row("signin-wait-row", iconExternal, L.SignInWaiting(), L.SignInWaitingAbout(), func() {
							ui.Spinner()
						})
						ui.Show(func() bool { return ds.url.Get() != "" }, func() {
							ur := rows{Count: 1}
							ur.Row("signin-link", iconLink, L.SignInLink(), "", func() {
								ui.Text(ds.url).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.MaxWidth(rowControlW), style.SingleLine(true)).Selectable()
							})
						})
					})
				default:
					workingFn := func() bool { return ds.phase.Get() == signWorking }
					ui.Text(L.SignInAbout()).Style(style.TextColor(style.Palette.TextMuted), style.Margin(10, 4, 0, 4))
					sr.List("signin-fields", func(r *rows) {
						r.Row("signin-host", iconDevice, L.FieldTSHostname(), L.FieldTSHostnameAbout(), func() {
							ui.TextInput(ds.host).Placeholder(L.FieldHostnamePlaceholder()).OnChange(func() {
								d.host = ds.host.Peek()
							}).Disabled(func() bool {
								return workingFn() || !ds.loaded.Get()
							}).Key("signin-host-in").Style(style.Width(rowControlW))
						})
						r.Row("signin-method", iconUser, L.SignInMethod(), "", func() {
							ui.Segmented(ds.method, L.SignInBrowser(), L.SignInAuthKey()).OnChange(func() {
								d.method = ds.method.Peek()
							}).Key("signin-method-seg").Label(L.SignInMethod())
						})
						ui.Show(func() bool { return ds.method.Get() == 1 }, func() {
							kr := rows{Count: 1}
							kr.Row("signin-key", iconKey, L.FieldAuthKey(), L.FieldAuthKeyAbout(), func() {
								ui.TextInput(ds.key).Password(true).Placeholder("tskey-auth-…").OnChange(func() {
									d.key = ds.key.Peek()
								}).Disabled(workingFn).Key("signin-key-in").Style(style.Width(rowControlW))
							})
						})
					})
					ui.Show(func() bool { return ds.control.Get() != "" }, func() {
						ui.Box().Style(style.Height(10))
						ui.Dynamic(func() {
							callout("signin-control", k.warn, iconAlert, L.SignInControlWarn(ds.control.Get()), nil)
						})
					})
				}
			})
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(style.FontSize(sizeSmall), style.TextColor(k.bad), style.Margin(10, 4, 0, 4))
			})
		})
	}, func(close func()) {
		ui.Spacer()
		ui.DynamicOn(func() *signIn {
			_ = sig.signDlgVer.Get()
			a.mu.Lock()
			d := a.signDlg
			a.mu.Unlock()
			return d
		}, func(d *signIn) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			modeFn := func() string {
				phase := ds.phase.Get()
				apvSig := ds.approval.Get()
				netSt, _ := a.netStatusSig(d.network)
				acct := netSt.Tailscale
				done := phase == signDone || phase == signBrowser && acct != nil && acct.State == "Running"
				approval := phase == signBrowser && (apvSig || acct != nil && acct.State == "NeedsMachineAuth")
				switch {
				case done || approval:
					return "done"
				case phase == signBrowser:
					return "browser"
				default:
					return "form"
				}
			}
			ui.DynamicOn(modeFn, func(m string) {
				switch m {
				case "done":
					ui.PrimaryButton(L.ActionClose()).Key("signin-close").Style(style.MinWidth(88)).OnClick(close)
				case "browser":
					ui.Button(L.ActionCopyLink()).Key("signin-copy").Disabled(func() bool { return ds.url.Get() == "" }).OnClick(func() {
						u := ds.url.Peek()
						c.WriteClipboard(u)
						a.update(func() { a.setToast(L.Copied(L.SignInLink()), false) })
					})
					ui.Button(L.ActionOpenBrowser()).Key("signin-open").Disabled(func() bool { return ds.url.Get() == "" }).OnClick(func() {
						u := ds.url.Peek()
						go func() { _ = mygo.Shell.OpenExternal(u) }()
					})
					ui.Button(L.ActionClose()).Key("signin-later").OnClick(close)
				default:
					ui.Button(L.ActionCancel()).Key("signin-cancel").OnClick(close)
					workingFn := func() bool { return ds.phase.Get() == signWorking }
					ui.PrimaryButton(func() string {
						if workingFn() {
							return L.ActionSigningIn()
						}
						return L.ActionSignIn()
					}).Key("signin-go").Disabled(func() bool {
						missingKey := ds.method.Get() == 1 && strings.TrimSpace(ds.key.Get()) == ""
						return workingFn() || !ds.loaded.Get() || missingKey
					}).Style(style.MinWidth(88)).OnClick(func() {
						a.startSignIn(d)
					})
				}
			})
		})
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
	api      localapi.TailscaleAPI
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
func (a *App) tailscalePage() {
	sig, k := a.sig, tok()
	loadIfNeeded := func() {
		a.mu.Lock()
		tv, connected, busy := a.tsView, a.connected, a.busy["ts-cores"]
		a.mu.Unlock()
		if connected && !tv.loaded && !busy {
			a.loadTSCores(false)
		}
		if time.Since(tv.sysAt) > systemRefresh {
			a.loadSystemTS()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected || time.Since(ui.Untrack(func() time.Time { a.mu.Lock(); defer a.mu.Unlock(); return a.tsView.sysAt })) > systemRefresh {
			loadIfNeeded()
		}
	})
	refreshEvery(systemRefresh, func() {
		a.mu.Lock()
		sysAt := a.tsView.sysAt
		a.mu.Unlock()
		if time.Since(sysAt) > systemRefresh {
			a.loadSystemTS()
		}
	})

	r := a.settingsRows()
	pageColumn("set-ts", pageColumnW, func() {
		pageIntro(L.SettingsTailscale(), L.SettingsTailscaleAbout())
		r.Section("ts-accounts", L.SectionTSAccounts(), func() {
			ui.Button(L.ActionAddTailscale()).Key("ts-add").Disabled(func() bool { return !sig.conn.Get().connected }).OnClick(func() {
				a.update(func() { a.settingsOpen, a.createDlg = false, &createDialog{engine: 1} })
			})
		}, func(r *rows) {
			ui.Dynamic(func() {
				allNets := sig.networks.Get()
				_ = sig.tsVer.Get()
				busyMap := sig.busy.Get()
				a.mu.Lock()
				tv := a.tsView
				a.mu.Unlock()
				var nets []localapi.NetworkStatus
				for _, n := range allNets {
					if isTailscale(n) {
						nets = append(nets, n)
					}
				}
				subR := rows{Focus: r.Focus}
				if len(nets) == 0 {
					subR.Row("ts-none", iconTailnet, L.TSNoAccounts(), L.TSNoAccountsAbout(), nil)
				}
				for _, n := range nets {
					n := n
					acct := n.Tailscale
					about := L.TSAccountStopped()
					switch {
					case n.Run && signedIn(acct):
						about = joinDot(nonEmpty(acct.LoginName, acct.Tailnet, acct.NodeName))
					case n.Run:
						about = L.TSAccountSignedOut()
					}
					subR.Row("ts-acct-"+n.ID, iconTailnet, n.Name, about, func() {
						if n.NoTUN {
							pill(L.TSProxyOnly(), style.Palette.TextMuted)
						} else {
							pill(L.TSWholeComputer(), style.Palette.Accent)
						}
						working := busyMap["signout-"+n.ID] || busyMap["connect-"+n.ID]
						switch {
						case !n.Run:
							ui.Button(L.ActionConnect()).Key("ts-connect-" + n.ID).Disabled(working).OnClick(func() {
								a.do("connect-"+n.ID, localapi.Request{Type: localapi.RequestConnect, Network: n.ID}, "", nil)
							})
						case signedIn(acct):
							ui.Button(L.ActionSignOut()).Key("ts-out-" + n.ID).Disabled(working).OnClick(func() {
								a.signOut(n.ID, n.Name)
							})
						default:
							ui.PrimaryButton(L.ActionSignIn()).Key("ts-in-" + n.ID).Disabled(working).OnClick(func() {
								a.update(func() { a.settingsOpen = false })
								a.openSignIn(n.ID, false)
							})
						}
					})
					if acct == nil || !n.Run {
						continue
					}
					if acct.ControlHost != "" {
						subR.RowIn("ts-ctl-"+n.ID, iconServer, L.FieldControlURL(), L.TSControlNote(acct.ControlHost), k.warn, nil)
					}
					if signedIn(acct) {
						// The advice to turn key expiry off is only for a key that expires.
						exp, advice := L.TSKeyNoExpiry(), ""
						if acct.KeyExpiry != nil {
							exp, advice = L.TSKeyExpires(acct.KeyExpiry.Local().Format("2006-01-02")), L.TSKeyExpiryAdvice()
						}
						subR.Row("ts-key-"+n.ID, iconKey, exp, advice, nil)
					}
				}
				// Tailscale's own app, read only: never used or changed.
				if sys := tv.system; sys.Installed {
					subR.Row("ts-system", iconInfo, L.TSSystemTitle(), systemTSAbout(sys), func() {
						if sys.Version != "" {
							pill(sys.Version, style.Palette.TextMuted)
						}
					})
				}
			})
		})
		r.Section("ts-updates", L.SectionUpdates(), nil, func(r *rows) {
			r.Row("ts-check-daily", iconRefresh, L.SettingsCheckTSUpdates(), L.SettingsCheckTSUpdatesHint(), func() {
				syncSwitch(func() bool { return sig.prefs.Get().CheckTSUpdates }, "", func(on bool) {
					p := sig.prefs.Peek()
					p.CheckTSUpdates = on
					a.setPrefs(p)
				}).Key("ts-check-daily-sw").Label(L.SettingsCheckTSUpdates())
			})
			a.coreUpdateRows(r, engineTailscale, "Tailscale")
			ui.Dynamic(func() {
				_ = sig.tsVer.Get()
				pol := sig.settings.Get().TailscaleUpdates
				connected := sig.conn.Get().connected
				busyPolicy := sig.busy.Get()["core-policy"]
				a.mu.Lock()
				mac := a.tsView.mac
				a.mu.Unlock()
				if !mac || !pol.Auto {
					return
				}
				build := ui.NewSignal(pol.Build)
				subR := rows{Count: 1, Focus: r.Focus}
				subR.Row("ts-auto-build", iconCPU, L.TSAutoBuild(), L.TSAutoBuildAbout(), func() {
					ui.Switch(build, "").Key("ts-auto-build-sw").Label(L.TSAutoBuild()).Disabled(!connected || busyPolicy).OnChange(func() {
						pol.Build = build.Peek()
						a.setUpdatePolicy(engineTailscale, pol)
					})
				})
			})
		})
		r.Section("ts-versions", L.SectionTSVersions(), func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				syncSwitch(func() bool {
					_ = sig.tsVer.Get()
					a.mu.Lock()
					u := a.tsView.unstable
					a.mu.Unlock()
					return u
				}, "", func(on bool) {
					a.update(func() { a.tsView.unstable = on; a.tsVer++ })
					a.loadTSCores(true)
				}).Key("ts-unstable").Label(L.CoresShowPre())
				ui.Text(L.CoresShowPre()).Style(style.FontSize(sizeSmall))
			})
			ui.Button(L.ActionCheckReleases()).Key("ts-check").Disabled(func() bool {
				return sig.busy.Get()["ts-cores"] || !sig.conn.Get().connected
			}).OnClick(func() {
				a.loadTSCores(true)
			})
		}, func(r *rows) {
			ui.Dynamic(func() {
				_ = sig.tsVer.Get()
				connected := sig.conn.Get().connected
				busyMap := sig.busy.Get()
				busy := busyMap["ts-cores"]
				busyPolicy := busyMap["core-policy"]
				settings := sig.settings.Get()
				a.mu.Lock()
				tv := a.tsView
				a.mu.Unlock()

				subR := rows{Focus: r.Focus}
				api := tv.api
				if api.Version == "" {
					api = localapi.TailscaleContract()
				}
				subR.Row("ts-ver-api", iconNetwork, L.TSContractTitle(api.Version), L.TSContractAbout(api.Reference), nil)
				verAbout := L.TSVersionsAbout()
				if tv.mac {
					verAbout = L.TSVersionsAboutMac()
				}
				subR.Row("ts-ver-about", iconInfo, L.TSVersionsTitle(), verAbout, nil)
				if tv.mac {
					keep := ui.NewSignal(settings.KeepTailscaleBuild)
					about := L.TSKeepToolsAbout()
					if tv.buildTools > 0 {
						about += " " + L.TSKeepToolsSize(formatBytes(float64(tv.buildTools)))
					}
					subR.Row("ts-keep-tools", iconCPU, L.TSKeepTools(), about, func() {
						ui.Switch(keep, "").Key("ts-keep-tools-sw").Label(L.TSKeepTools()).Disabled(!connected || busy || busyPolicy).OnChange(func() {
							a.setKeepTSBuild(keep.Peek())
						})
					})
				}
				for _, core := range tv.cores {
					core := core
					subR.Row("ts-core-"+core.Tag, iconCPU, "Tailscale "+core.Tag, tsSourceAbout(core.Source), func() {
						if core.Pre {
							pill(L.CorePrerelease(), k.relay)
						}
						if core.InUse {
							pill(L.CoreInUse(), style.Palette.Accent)
							return
						}
						ui.Button(L.ActionRemove()).Key("ts-rm-" + core.Tag).Disabled(busy).OnClick(func() {
							a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreRemove, Tag: core.Tag, Engine: engineTailscale})
						})
					})
				}
				// Homebrew's Tailscale, offered until this version of it is copied in.
				if tv.mac && tv.brewDir != "" && tv.brewVersion != "" && !slices.ContainsFunc(tv.cores, func(c localapi.CoreInfo) bool {
					return c.Tag == tv.brewVersion && c.Source == "homebrew"
				}) {
					subR.Row("ts-brew", iconDownload, L.TSHomebrewTitle(tv.brewVersion), L.TSHomebrewAbout(), func() {
						ui.Button(L.ActionUseCore()).Key("ts-brew-use").Disabled(busy || !connected).OnClick(func() {
							a.useHomebrewTS()
						})
					})
				}
				switch {
				case busy && tv.building != "":
					about := L.TSBuildingAbout()
					if settings.KeepTailscaleBuild {
						about = L.TSBuildingAboutKept()
					}
					subR.Row("ts-busy", iconDownload, L.TSBuilding(tv.building), about, func() { ui.Spinner() })
				case busy:
					subR.Row("ts-busy", iconDownload, L.CoresWorking(), "", func() { ui.Spinner() })
				case !tv.checked:
					subR.Row("ts-unchecked", iconDownload, L.CoresUnchecked(), "", nil)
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
					rel := rel
					if rel.Installed {
						continue
					}
					// Going back has limits: say them where it can happen.
					about := ""
					switch {
					case rel.NotBuilt:
						// macOS: no MyGo build to download yet; Build here only.
						about = L.TSNotBuiltAbout()
					case inUse != "" && newerTag(inUse, rel.Tag):
						about = L.TSOlderAbout()
					}
					subR.Row("ts-rel-"+rel.Tag, iconDownload, "Tailscale "+rel.Tag, about, func() {
						if rel.Prerelease {
							pill(L.CorePrerelease(), k.relay)
						}
						// macOS: the same tagged source compiled on this Mac.
						if tv.mac && !rel.Prerelease {
							ui.Button(L.ActionBuildHere()).Key("ts-build-" + rel.Tag).Disabled(busy).OnClick(func() {
								a.update(func() { a.tsView.building = rel.Tag })
								a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag, Engine: engineTailscale, Build: true})
							})
						}
						if rel.NotBuilt {
							return
						}
						ui.Button(L.ActionInstall()).Key("ts-dl-" + rel.Tag).Disabled(busy).OnClick(func() {
							a.update(func() { a.tsView.building = "" })
							a.tsCoreRequest(localapi.Request{Type: localapi.RequestCoreInstall, Tag: rel.Tag, Engine: engineTailscale})
						})
					})
				}
			})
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
			a.tsView.api = list.TailscaleAPI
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
		a.tsView.api = r.TailscaleAPI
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
func (a *App) exitPage() {
	sig, k := a.sig, tok()
	loadIfStale := func() {
		a.mu.Lock()
		ev, connected, busy, loading := a.exitView, a.connected, a.busy["exit"], a.busy["exit-load"]
		a.mu.Unlock()
		if connected && !busy && !loading && (!ev.loaded || time.Since(ev.loadedAt) > exitRefresh) {
			a.loadExit()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected {
			loadIfStale()
		}
	})
	refreshEvery(exitRefresh, loadIfStale)

	pageColumn("set-exit", pageColumnW, func() {
		pageIntro(L.SettingsExit(), a.str(L.SettingsExitAbout, L.PhoneSettingsExitAbout))
		ui.Dynamic(func() {
			r := a.settingsRows()
			connected := sig.conn.Get().connected
			_ = sig.exitVer.Get()
			busyMap := sig.busy.Get()
			busy := busyMap["exit"]
			a.mu.Lock()
			ev := a.exitView
			a.mu.Unlock()
			p := ev.page
			switch {
			case !connected:
				ui.Box().Style(style.Height(14))
				callout("exit-offline", k.warn, iconAlert, msgNotConnected(), nil)
				return
			case ev.err != "":
				ui.Box().Style(style.Height(14))
				callout("exit-err", k.warn, iconAlert, ev.err, nil)
				return
			case p == nil:
				ui.Row().Key("exit-loading").Style(style.Gap(8), style.Align(style.Center), style.Margin(18, 4, 0, 4)).Children(func() { ui.Spinner() })
				return
			}
			if p.Notice != "" {
				ui.Box().Style(style.Height(14))
				callout("exit-notice", style.Palette.Accent, iconInfo, p.Notice, nil)
			}
			ch := p.Choice
			chosenTS := false
			for _, cand := range p.Candidates {
				if cand.Chosen && cand.Engine == engineTailscale {
					chosenTS = true
				}
			}
			r.Section("exit-choice", a.str(L.SectionExitChoice, L.PhoneSectionExitChoice), nil, func(r *rows) {
				r.Row("exit-none", iconPower, L.ExitNone(), a.str(L.ExitNoneAbout, L.PhoneExitNoneAbout), func() {
					if ch.Network == "" {
						pill(L.ExitChosen(), style.Palette.Accent)
						return
					}
					ui.Button(L.ActionUseExit()).Key("exit-none-btn").Disabled(busy).OnClick(func() {
						a.setExit(localapi.ExitChoice{})
					})
				})
				lan := ui.NewSignal(ch.AllowLAN)
				r.Row("exit-lan", iconNetwork, L.ExitAllowLAN(), L.ExitAllowLANAbout(), func() {
					ui.Switch(lan, "").Key("exit-lan-sw").Label(L.ExitAllowLAN()).Disabled(busy || !chosenTS).OnChange(func() {
						next := ch
						next.AllowLAN = lan.Peek()
						a.setExit(next)
					})
				})
			})
			if len(p.Candidates) == 0 {
				r.Section("exit-cands", L.SectionExitCandidates(), nil, func(r *rows) {
					r.Row("exit-cands-none", iconExit, L.ExitCandidatesNone(), "", nil)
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
				id := id
				title := id
				for _, cand := range p.Candidates {
					if cand.Network == id {
						title = cand.NetworkName
						break
					}
				}
				r.Section("exit-net-"+id, title, nil, func(r *rows) {
					for _, cand := range p.Candidates {
						cand := cand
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
						col := style.Color{}
						if !cand.Selectable {
							col = style.Palette.TextMuted
						}
						r.RowIn("exit-c-"+id+"-"+cand.Node, iconExit, name, about, col, func() {
							switch {
							case cand.Active:
								pill(L.ExitActivePill(), k.good)
							case cand.Chosen:
								pill(L.ExitChosen(), style.Palette.Accent)
							case !cand.Selectable:
								ui.Text(exitReason(cand.Reason)).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.MaxWidth(rowControlW), style.TextAlign(style.End))
							default:
								ui.Button(L.ActionUseExit()).Key("exit-use-" + id + "-" + cand.Node).Disabled(busy).OnClick(func() {
									a.setExit(localapi.ExitChoice{Network: id, Node: cand.Node, AllowLAN: ch.AllowLAN})
								})
							}
						})
					}
				})
			}
		})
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
	case "macos-fusion-required":
		return L.ExitReasonMacOSFusion()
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

	sig *tsFormSignals
}

type tsFormSignals struct {
	mode                                  *ui.Signal[int]
	host, port, socks5, httpProxy, routes *ui.Signal[string]
	control                               *ui.Signal[string]
	acceptRoutes, advertiseExit, shields  *ui.Signal[bool]
}

// ensureSignals returns or initializes the reactive signals backing f.
func (f *tsForm) ensureSignals() *tsFormSignals {
	if f.sig != nil {
		return f.sig
	}
	f.sig = &tsFormSignals{
		mode:          ui.NewSignal(f.mode),
		host:          ui.NewSignal(f.host),
		port:          ui.NewSignal(f.port),
		socks5:        ui.NewSignal(f.socks5),
		httpProxy:     ui.NewSignal(f.httpProxy),
		routes:        ui.NewSignal(f.routes),
		control:       ui.NewSignal(f.control),
		acceptRoutes:  ui.NewSignal(f.acceptRoutes),
		advertiseExit: ui.NewSignal(f.advertiseExit),
		shields:       ui.NewSignal(f.shields),
	}
	return f.sig
}

// syncToSignals pushes loaded or tab-switched tsForm values into f.sig.
func (f *tsForm) syncToSignals() {
	if f == nil || f.sig == nil {
		return
	}
	s := f.sig
	s.mode.Set(f.mode)
	s.host.Set(f.host)
	s.port.Set(f.port)
	s.socks5.Set(f.socks5)
	s.httpProxy.Set(f.httpProxy)
	s.routes.Set(f.routes)
	s.control.Set(f.control)
	s.acceptRoutes.Set(f.acceptRoutes)
	s.advertiseExit.Set(f.advertiseExit)
	s.shields.Set(f.shields)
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
func (a *App) tsFormView(e *configEditor) {
	sig, k := a.sig, tok()
	es := e.ensureSignals()
	f := e.ts
	fs := f.ensureSignals()
	busyFn := func() bool { return sig.busy.Get()["save-"+e.id] }
	var r rows
	field := func(key string, v *ui.Signal[string], dst *string, placeholder string) {
		in := ui.TextInput(v).Placeholder(placeholder).OnChange(func() { *dst = v.Peek() })
		in.Key(key).Style(style.Width(rowControlW))
	}
	r.Section("t-basic", L.EditSectionBasic(), nil, func(r *rows) {
		r.Row("t-name", iconTag, L.FieldDisplayName(), L.EditNameAbout(), func() { field("t-name-in", es.name, &e.name, "") })
		r.Row("t-host", iconDevice, L.FieldTSHostname(), a.str(L.FieldTSHostnameAbout, L.PhoneTSHostnameAbout), func() {
			field("t-host-in", fs.host, &f.host, a.str(L.FieldHostnamePlaceholder, L.PhoneFieldHostnamePlaceholder))
		})
	})
	r.Section("t-connect", L.EditSectionConnect(), nil, func(r *rows) {
		r.Count++
		ui.Dynamic(func() {
			priv := sig.conn.Get().info.Privileged
			mode := fs.mode.Get()
			about, col := L.FieldTSModeAbout(), style.Color{}
			if mode == 1 && !priv {
				about, col = L.CreateTSWholeNeedsHelper(), k.warn
			}
			subR := rows{Focus: r.Focus}
			subR.RowIn("t-mode", iconDevice, L.FieldTSMode(), about, col, func() {
				ui.Segmented(fs.mode, L.TSProxyOnly(), L.TSWholeComputer()).Key("t-mode-seg").Label(L.FieldTSMode()).OnChange(func() {
					f.mode = fs.mode.Peek()
				})
			})
		})
		ui.Show(func() bool { return fs.mode.Get() == 0 }, func() {
			pr := rows{Count: 1, Focus: r.Focus}
			pr.Row("t-socks", iconEar, L.FieldSOCKS5(), L.FieldTSProxyAbout(), func() {
				field("t-socks-in", fs.socks5, &f.socks5, "127.0.0.1:1055")
			})
			pr.Row("t-http", iconEar, L.FieldHTTPProxy(), L.FieldTSProxyAbout(), func() {
				field("t-http-in", fs.httpProxy, &f.httpProxy, "127.0.0.1:1056")
			})
		})
		r.Row("t-shields", iconShield, L.FieldShieldsUp(), a.str(L.FieldShieldsUpAbout, L.PhoneFieldShieldsUpAbout), func() {
			ui.Switch(fs.shields, "").Key("t-shields-sw").Label(L.FieldShieldsUp()).OnChange(func() {
				f.shields = fs.shields.Peek()
			})
		})
	})
	r.Section("t-routing", L.EditSectionRouting(), nil, func(r *rows) {
		r.Row("t-accept", iconRoute, L.FieldAcceptRoutes(), L.FieldAcceptRoutesAbout(), func() {
			ui.Switch(fs.acceptRoutes, "").Key("t-accept-sw").Label(L.FieldAcceptRoutes()).OnChange(func() {
				f.acceptRoutes = fs.acceptRoutes.Peek()
			})
		})
		r.RowIn("t-routes", iconRoute, L.FieldAdvertiseRoutes(), L.FieldAdvertiseRoutesAbout(), style.Color{}, nil)
		r.Block("t-routes-area", func() {
			ui.TextArea(fs.routes).Placeholder("192.168.1.0/24").OnChange(func() {
				f.routes = fs.routes.Peek()
			}).Key("t-routes-in").Style(style.Width(style.Fill), style.MinHeight(64))
		})
		r.Row("t-exit", iconExit, L.FieldAdvertiseExit(), a.str(L.FieldAdvertiseExitAbout, L.PhoneFieldAdvertiseExitAbout), func() {
			ui.Switch(fs.advertiseExit, "").Key("t-exit-sw").Label(L.FieldAdvertiseExit()).OnChange(func() {
				f.advertiseExit = fs.advertiseExit.Peek()
			})
		})
	})
	r.Section("t-advanced", L.EditSectionAdvanced(), func() {
		ui.Button(func() string {
			if es.advanced.Get() {
				return L.ActionHide()
			}
			return L.ActionShow()
		}).Key("t-adv-toggle").OnClick(func() {
			next := !es.advanced.Peek()
			e.advanced = next
			es.advanced.Set(next)
		})
	}, func(r *rows) {
		ui.Show(es.advanced, func() {
			var subR rows
			subR.Row("t-port", iconHash, L.FieldTSPort(), L.FieldTSPortAbout(), func() {
				field("t-port-in", fs.port, &f.port, "41641")
			})
			col := style.Color{}
			if strings.TrimSpace(f.control) != "" {
				col = k.warn
			}
			subR.RowIn("t-control", iconServer, L.FieldControlURL(), L.FieldControlURLAbout(), col, func() {
				field("t-control-in", fs.control, &f.control, "https://headscale.example.com")
			})
		}, func() {
			var subR rows
			subR.Row("t-adv-folded", iconFlag, L.EditAdvancedHint(), "", nil)
		})
	})
	r.Section("t-delete", L.EditSectionDelete(), nil, func(r *rows) {
		r.RowIn("t-delete-row", iconTrash, L.ActionDeleteNetwork(), a.str(L.EditDeleteTSAbout, L.PhoneEditDeleteTSAbout), style.Palette.TextMuted, func() {
			ui.Button(L.ActionDeleteNetwork()).Key("t-delete-btn").Disabled(busyFn).OnClick(func() {
				a.confirmDelete(e.id, e.name)
			})
		})
	})
}

// createTailscale adds a Tailscale network from Add network: it installs
// the newest downloadable stable Tailscale first when none is installed (the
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
		a.update(func() { a.createDlg.err = describeError(err); a.createVer++ })
		return
	}
	a.mu.Lock()
	android := a.info.Host == localapi.HostAndroid
	a.mu.Unlock()
	a.update(func() { a.busy["create"], a.createDlg.err = true, ""; a.createVer++ })
	fail := func(err error) {
		a.update(func() {
			delete(a.busy, "create")
			if a.createDlg != nil {
				a.createDlg.err, a.createDlg.progress = describeError(err), ""
				a.createVer++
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

// installTailscaleIfNone installs the newest downloadable stable Tailscale when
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
		if !rel.Prerelease && !rel.NotBuilt && newerTag(rel.Tag, pick) {
			pick = rel.Tag
		}
	}
	if pick == "" {
		return errors.New(L.CoresNone())
	}
	a.update(func() {
		if a.createDlg != nil {
			a.createDlg.progress = L.CreateTSDownloading(pick)
			a.createVer++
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
