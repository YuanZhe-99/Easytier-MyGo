package gui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// Certificates (doc/en-us/gui.md, "Settings"; doc/en-us/certificates.md):
// the daemon's private CA, whether this computer trusts it, and the
// certificates it keeps current. The GUI never runs elevated, so trusting
// the CA is a command for the user to run.

// certsRefresh is how old the shown certificate state may be before the
// page reads it again (renewals happen in the daemon meanwhile).
const certsRefresh = 30 * time.Second

// certsState is the Certificates page's view state.
type certsState struct {
	loaded   bool
	loadedAt time.Time
	status   *certmanager.Status
	// err is why the state could not be read (an older daemon, a broken
	// certificate store).
	err string
	// helper marks the privileged helper's certificates, shown read-only
	// in No privileges mode (they are not renewed there).
	helper bool
}

// certJobDialog is Add or Edit certificate. job keeps the settings the
// dialog does not show (file names, modes, key type), so editing never
// drops them.
type certJobDialog struct {
	job      certmanager.Job
	editing  bool
	network  string // the Select's label: a network's name or None
	issuer   string // the Select's label; offered for a Tailscale network only
	dns      string
	ips      string
	days     string // the Select's label
	hookMode int    // 0 command, 1 inline PowerShell/shell script
	hook     string
	script   string
	err      string
	sig      *certJobDialogSignals
}

// certJobDialogSignals holds reactive field signals backing certJobDialog.
type certJobDialogSignals struct {
	name, network, issuer, dns, ips, days, outDir, hook, script, err *ui.Signal[string]
	hookMode                                                         *ui.Signal[int]
}

// ensureSignals returns or initializes the reactive signals backing d.
func (d *certJobDialog) ensureSignals() *certJobDialogSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &certJobDialogSignals{
		name:     ui.NewSignal(d.job.Name),
		network:  ui.NewSignal(d.network),
		issuer:   ui.NewSignal(d.issuer),
		dns:      ui.NewSignal(d.dns),
		ips:      ui.NewSignal(d.ips),
		days:     ui.NewSignal(d.days),
		outDir:   ui.NewSignal(d.job.OutDir),
		hookMode: ui.NewSignal(d.hookMode),
		hook:     ui.NewSignal(d.hook),
		script:   ui.NewSignal(d.script),
		err:      ui.NewSignal(d.err),
	}
	return d.sig
}

// syncToSignals copies async error or folder updates into d's signals.
func (d *certJobDialog) syncToSignals() {
	if d == nil || d.sig == nil {
		return
	}
	d.sig.name.Set(d.job.Name)
	d.sig.network.Set(d.network)
	d.sig.issuer.Set(d.issuer)
	d.sig.dns.Set(d.dns)
	d.sig.ips.Set(d.ips)
	d.sig.days.Set(d.days)
	d.sig.outDir.Set(d.job.OutDir)
	d.sig.hookMode.Set(d.hookMode)
	d.sig.hook.Set(d.hook)
	d.sig.script.Set(d.script)
	d.sig.err.Set(d.err)
}

// caDialog creates, imports or replaces the certificate authority.
type caDialog struct {
	tab     int // 0 create, 1 import
	replace bool
	name    string
	key     string // the Select's label
	years   string // the Select's label
	certPEM string
	keyPEM  string
	err     string
	sig     *caDialogSignals
}

// caDialogSignals holds reactive field signals backing caDialog.
type caDialogSignals struct {
	tab                                    *ui.Signal[int]
	name, key, years, certPEM, keyPEM, err *ui.Signal[string]
}

// ensureSignals returns or initializes the reactive signals backing d.
func (d *caDialog) ensureSignals() *caDialogSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &caDialogSignals{
		tab:     ui.NewSignal(d.tab),
		name:    ui.NewSignal(d.name),
		key:     ui.NewSignal(d.key),
		years:   ui.NewSignal(d.years),
		certPEM: ui.NewSignal(d.certPEM),
		keyPEM:  ui.NewSignal(d.keyPEM),
		err:     ui.NewSignal(d.err),
	}
	return d.sig
}

// syncToSignals copies async PEM or error updates into d's signals.
func (d *caDialog) syncToSignals() {
	if d == nil || d.sig == nil {
		return
	}
	d.sig.tab.Set(d.tab)
	d.sig.name.Set(d.name)
	d.sig.key.Set(d.key)
	d.sig.years.Set(d.years)
	d.sig.certPEM.Set(d.certPEM)
	d.sig.keyPEM.Set(d.keyPEM)
	d.sig.err.Set(d.err)
}

// dialogFootH is the button row under a scrolling dialog's body.
const dialogFootH float32 = 64

// certDays are the leaf lifetimes the dialog offers (397: the longest
// browsers accept).
var certDays = []int{30, 90, 180, 397}

// caYears are the CA lifetimes the dialog offers.
var caYears = []int{5, 10, 20}

// caKeyTypes pairs the dialog's key labels with their types; the RSA
// names are not translated.
func caKeyTypes() ([]string, []certmanager.KeyType) {
	return []string{L.CertKeyECDSA(), "RSA 2048", "RSA 4096"},
		[]certmanager.KeyType{certmanager.KeyECDSAP256, certmanager.KeyRSA2048, certmanager.KeyRSA4096}
}

// certsPage shows the CA, the trust store and the certificates.
// Side effects: reads the daemon's certificate state when it is missing
// or older than certsRefresh.
func (a *App) certsPage() {
	sig, k := a.sig, tok()
	loadIfStale := func() {
		a.mu.Lock()
		cs, connected, busy := a.certsView, a.connected, a.busy["certs"]
		a.mu.Unlock()
		if connected && !busy && (!cs.loaded || time.Since(cs.loadedAt) > certsRefresh) {
			a.loadCerts()
		}
	}
	ui.Watch(func() bool { return sig.conn.Get().connected }, func(connected, _ bool) {
		if connected {
			loadIfStale()
		}
	})
	refreshEvery(certsRefresh, loadIfStale)

	pageColumn("set-certs", pageColumnW, func() {
		pageIntro(L.SettingsCerts(), L.SettingsCertsAbout())
		ui.Dynamic(func() {
			r := a.settingsRows()
			cn := sig.conn.Get()
			if !cn.connected {
				ui.Box().Style(style.Height(14))
				callout("certs-offline", k.warn, iconAlert, msgNotConnected(), nil)
				return
			}
			_ = sig.certsVer.Get()
			busy := sig.busy.Get()["certs"]
			nets := sig.networks.Get()
			a.mu.Lock()
			cs := a.certsView
			a.mu.Unlock()

			st := cs.status
			switch {
			case cs.err != "":
				ui.Box().Style(style.Height(14))
				callout("certs-err", k.warn, iconAlert, cs.err, nil)
				return
			case st == nil:
				ui.Row().Key("certs-loading").Style(style.Gap(8), style.Align(style.Center), style.Margin(18, 4, 0, 4)).Children(func() {
					ui.Spinner()
					ui.Text(L.CertsLoading()).Style(style.TextColor(style.Palette.TextMuted))
				})
				return
			}
			// The helper's certificates in No privileges mode: shown, never
			// changed from here.
			ro := cs.helper
			switch {
			case ro:
				ui.Box().Style(style.Height(14))
				callout("certs-helper", k.warn, iconInfo, L.CertsHelperReadOnly(), nil)
			case st.Restricted:
				ui.Box().Style(style.Height(14))
				callout("certs-restricted", style.Palette.Accent, iconInfo, L.CertsRestricted(), nil)
			}
			a.caSection(r, st, busy || ro)
			// Without an authority only Let's Encrypt, through a Tailscale
			// network, can issue.
			tailnet := slices.ContainsFunc(nets, letsEncryptNetwork)
			r.section("cert-jobs", L.SectionCerts(), func() {
				ui.Button(L.ActionAddCert()).Key("cert-add").Disabled(busy || ro || st.CA == nil && !tailnet).OnClick(func() {
					a.openCertJob(nil)
				})
			}, func(r *rows) {
				if len(st.Jobs) == 0 {
					about := L.CertNoneAbout()
					switch {
					case st.CA == nil && tailnet:
						about = L.CertNeedsCAOrTailscale()
					case st.CA == nil:
						about = L.CertNeedsCA()
					}
					r.row("cert-none", iconLock, L.CertNone(), about, nil)
				}
				for _, j := range st.Jobs {
					a.certJobRow(r, j, nets, ro, busy || ro || st.CA == nil && j.Job.Issuer != certmanager.IssuerTailscale)
				}
			})
		})
	})
}

// caSection is the certificate authority: create or import one, or the
// one in use with Replace, Export and whether this computer trusts it.
func (a *App) caSection(r *rows, st *certmanager.Status, busy bool) {
	c := ui.Current()
	k := tok()
	r.section("cert-ca", L.SectionCertAuthority(), nil, func(r *rows) {
		if st.CA == nil {
			r.row("ca-none", iconShieldCheck, L.CertCANone(), L.CertCANoneAbout(), func() {
				ui.Button(L.ActionImportCA()).Key("ca-import").Disabled(busy).OnClick(func() {
					a.openCA(1, false)
				})
				ui.PrimaryButton(L.ActionCreateCA()).Key("ca-create").Disabled(busy).OnClick(func() {
					a.openCA(0, false)
				})
			})
			return
		}
		ca := st.CA
		about, col := L.CertCAValid(ca.NotAfter.Local().Format("2006-01-02")), style.Color{}
		if !ca.Usable {
			about, col = L.CertCAProblem(ca.Problem), k.bad
		}
		name := ca.Name
		if name == "" {
			name = L.SectionCertAuthority()
		}
		r.rowIn("ca", iconShieldCheck, name, about, col, func() {
			ui.Button(L.ActionReplaceCA()).Key("ca-replace").Disabled(busy).OnClick(func() {
				a.openCA(0, true)
			})
		})
		r.row("ca-export", iconUpload, L.CertExportTitle(), L.CertExportAbout(), func() {
			ui.Button(L.ActionExportCA()).Key("ca-export-cert").Disabled(busy || !ca.Usable).OnClick(func() {
				a.exportCA(false)
			})
			ui.Button(L.ActionExportCAKey()).Key("ca-export-key").Disabled(busy || !ca.Usable).OnClick(func() {
				a.exportCA(true)
			})
		})
		tr := st.Trust
		switch {
		case tr.Installed:
			r.row("ca-trust", iconCheck, L.CertTrusted(), L.CertTrustedAbout(), nil)
		case !tr.Supported || tr.InstallCommand == "":
			r.row("ca-trust", iconShield, L.CertNotTrusted(), L.CertTrustUnsupported(), nil)
		default:
			r.rowIn("ca-trust", iconShield, L.CertNotTrusted(), L.CertNotTrustedAbout(), k.warn, func() {
				ui.Button(L.ActionCopyCommand()).Key("ca-trust-copy").OnClick(func() {
					c.WriteClipboard(tr.InstallCommand)
					a.update(func() { a.setToast(L.ToastCommandCopied(), false) })
				})
			})
			r.block("ca-trust-cmd", func() {
				ui.Text(tr.InstallCommand).Style(style.Font("monospace"), style.FontSize(sizeSmall), style.Padding(8, 10), style.Radius(8), style.Background(tileBackground()), style.Width(style.Fill)).Selectable()
			})
		}
	})
}

// certJobRow is one certificate: its name, its state in words, Renew now
// and Edit, then its names, folder and a failed command's output.
// Inputs: helper marks the privileged helper's certificate shown in No
// privileges mode, which is not renewed from here; off disables the buttons.
func (a *App) certJobRow(r *rows, j certmanager.JobStatus, nets []localapi.NetworkStatus, helper, off bool) {
	k := tok()
	id := j.Job.ID
	about, col := certPhase(j, nets), style.Color{}
	if helper && j.Phase == certmanager.PhaseOK && j.Cert != nil {
		about = L.CertCAValid(j.Cert.NotAfter.Local().Format("2006-01-02"))
	}
	if j.Phase == certmanager.PhaseFailed {
		col = k.bad
	}
	r.rowIn("job-"+id, iconLock, certTitle(j, nets), about, col, func() {
		if j.HookWarning {
			pill(L.CertHookPill(), k.warn)
		}
		if j.NeedsApproval && !helper {
			job := j.Job
			ui.PrimaryButton(L.ActionApproveRenew()).Key("job-approve-" + id).Disabled(off).OnClick(func() {
				a.approveAndRenewCertJob(job)
			})
		} else {
			ui.Button(L.ActionRenewCert()).Key("job-renew-" + id).Disabled(off).OnClick(func() {
				a.renewCertJob(id)
			})
		}
		ui.Button(L.ActionEditCert()).Key("job-edit-" + id).Disabled(off).OnClick(func() {
			job := j.Job
			a.openCertJob(&job)
		})
	})
	names := j.Names.All()
	if j.Cert != nil {
		names = j.Cert.SANs.All()
	}
	r.block("job-"+id+"-more", func() {
		muted := func(s string) {
			ui.Text(s).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted)).Selectable()
		}
		if len(names) > 0 {
			muted(strings.Join(names, ", "))
		}
		if j.Cert != nil && j.Cert.Issuer != "" {
			muted(L.CertIssuedBy(j.Cert.Issuer))
		}
		if j.Phase == certmanager.PhaseFailed && j.RetryAt.After(time.Now()) {
			muted(L.CertRetryAt(j.RetryAt.Local().Format("2006-01-02 15:04")))
		}
		muted(L.CertSavedIn(j.Dir))
		if h := j.Hook; h != nil && !h.OK {
			ui.Text(L.CertHookFailed(h.Error)).Style(style.FontSize(sizeSmall), style.TextColor(k.warn))
			if h.PermissionDenied {
				ui.Text(L.CertHookRights()).Style(style.FontSize(sizeSmall), style.TextColor(k.warn))
			}
			if out := lastLines(h.Output, 4); out != "" {
				ui.Text(out).Style(style.Font("monospace"), style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Padding(6, 8), style.Radius(6), style.Background(tileBackground()), style.Width(style.Fill)).Selectable()
			}
		}
	})
}

// certTitle names a certificate in the list: its name, else its first
// name or address, else its network's name (never an ID).
func certTitle(j certmanager.JobStatus, nets []localapi.NetworkStatus) string {
	if j.Job.Name != "" {
		return j.Job.Name
	}
	if j.Cert != nil && len(j.Cert.SANs.All()) > 0 {
		return j.Cert.SANs.All()[0]
	}
	if all := j.Names.All(); len(all) > 0 {
		return all[0]
	}
	if i := slices.IndexFunc(nets, func(n localapi.NetworkStatus) bool { return n.ID == j.Job.Network }); i >= 0 {
		return nets[i].Name
	}
	return L.CertUnnamed()
}

// certPhase is a certificate's state in words.
func certPhase(j certmanager.JobStatus, nets []localapi.NetworkStatus) string {
	switch j.Phase {
	case certmanager.PhaseFailed:
		return L.CertFailed(j.LastError)
	case certmanager.PhaseWaiting:
		name := L.CertUnnamed()
		if i := slices.IndexFunc(nets, func(n localapi.NetworkStatus) bool { return n.ID == j.Job.Network }); i >= 0 {
			name = nets[i].Name
		}
		return L.CertWaiting(name)
	case certmanager.PhaseOK:
		if j.Cert != nil {
			return L.CertValid(j.Cert.NotAfter.Local().Format("2006-01-02"))
		}
	}
	return L.CertPending()
}

// lastLines keeps the last n non-empty lines of a command's output.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// loadCerts reads the daemon's certificate state.
// Notes: marks the state loaded at once (under the lock, not through
// update) so the page asks only once per refresh.
func (a *App) loadCerts() {
	cl := a.client()
	if cl == nil {
		return
	}
	a.mu.Lock()
	a.busy["certs"] = true
	a.certsView.loaded, a.certsView.loadedAt = true, time.Now()
	useHelper := a.prefs.Mode == ModeUser && a.helperSt.Installed
	a.mu.Unlock()
	go func() {
		if st := helperCerts(a.ctx, useHelper); st != nil {
			a.update(func() {
				delete(a.busy, "certs")
				a.certsView.loadedAt = time.Now()
				a.certsView.status, a.certsView.err, a.certsView.helper = st, "", true
			})
			return
		}
		resp, err := cl.Do(a.ctx, localapi.Request{Type: localapi.RequestCertStatus})
		a.update(func() {
			delete(a.busy, "certs")
			a.certsView.loadedAt = time.Now()
			a.certsView.helper = false
			if err != nil {
				a.certsView.status, a.certsView.err = nil, certsError(err)
				return
			}
			a.certsView.status, a.certsView.err = resp.Cert, ""
		})
	}()
}

// helperCerts reads the privileged helper's certificates while the app
// runs in No privileges mode: they stay in the helper, and the user
// daemon's own store is empty unless certificates were made there.
// Returns: nil when use is false, the helper does not answer, or it has
// neither a certificate authority nor a certificate.
func helperCerts(ctx context.Context, use bool) *certmanager.Status {
	if !use {
		return nil
	}
	hc := localapi.NewClient(localapi.SystemSocketPath)
	hc.Timeout = 5 * time.Second
	resp, err := hc.Do(ctx, localapi.Request{Type: localapi.RequestCertStatus})
	if err != nil || resp.Cert == nil || resp.Cert.CA == nil && len(resp.Cert.Jobs) == 0 {
		return nil
	}
	return resp.Cert
}

// certsError words a failed certificate request; a daemon from before
// certificates answers "unknown request".
func certsError(err error) string {
	if localapi.CodeOf(err) == "" && strings.Contains(err.Error(), "unknown request") {
		return L.CertsOldService()
	}
	return L.CertsUnavailable(describeError(err))
}

// certDo runs a certificate request and shows the status it answers with.
// Inputs: ok is the toast on success (""), fail receives the error in
// words instead of a toast (nil: toast), then runs after success; both
// under a.mu.
func (a *App) certDo(req localapi.Request, ok string, fail func(msg string), then func()) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["certs"] = true })
	go func() {
		resp, err := cl.Do(a.ctx, req)
		a.update(func() {
			delete(a.busy, "certs")
			if err != nil {
				msg := describeError(err)
				if fail != nil {
					fail(msg)
				} else {
					a.setToast(msg, true)
				}
				return
			}
			if resp.Cert != nil {
				a.certsView.status, a.certsView.err, a.certsView.loadedAt = resp.Cert, "", time.Now()
			}
			if ok != "" {
				a.setToast(ok, false)
			}
			if then != nil {
				then()
			}
		})
	}()
}

// renewCertJob forces renewal of job id; when the privileged helper refuses
// an unprivileged forced renewal on a job with a renewal command
// (CodeNeedsAdmin), it asks for administrator confirmation via
// `easytier-mygo-svc helper renew-cert` and refreshes the status.
// Notes: inspects the updated job status before claiming success so a failed
// renewal or hook reports its error instead of showing "Renewed".
func (a *App) renewCertJob(id string) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["certs"] = true })
	go func() {
		req := localapi.Request{Type: localapi.RequestCertRenew, Cert: &localapi.CertRequest{JobID: id, Force: true}}
		resp, err := cl.Do(a.ctx, req)
		if localapi.CodeOf(err) == localapi.CodeNeedsAdmin {
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
			perr := a.runPrivileged(ctx, "renew-cert", "-id", id)
			cancel()
			if perr != nil {
				err = perr
			} else {
				resp, err = cl.Do(a.ctx, localapi.Request{Type: localapi.RequestCertStatus})
			}
		}
		a.finishCertRenew(id, resp, err)
	}()
}

// approveAndRenewCertJob re-approves a certificate job in the privileged helper
// (updating SHA-256 pins and any admin-locked hook script snapshots) and forces
// renewal in a single administrator elevation prompt.
func (a *App) approveAndRenewCertJob(j certmanager.Job) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["certs"] = true })
	go func() {
		data, err := json.Marshal(j)
		var resp *localapi.Response
		if err == nil {
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
			err = a.runPrivileged(ctx, "approve-cert", "-job", base64.RawURLEncoding.EncodeToString(data), "-renew")
			cancel()
		}
		if err == nil {
			resp, err = cl.Do(a.ctx, localapi.Request{Type: localapi.RequestCertStatus})
		}
		a.finishCertRenew(j.ID, resp, err)
	}()
}

// finishCertRenew updates cached certificate status after a renew/approve
// attempt and displays an accurate toast reflecting the job's actual outcome.
func (a *App) finishCertRenew(id string, resp *localapi.Response, err error) {
	a.update(func() {
		delete(a.busy, "certs")
		if err != nil {
			a.setToast(describeError(err), true)
			return
		}
		if resp != nil && resp.Cert != nil {
			a.certsView.status, a.certsView.err, a.certsView.loadedAt = resp.Cert, "", time.Now()
			if i := slices.IndexFunc(resp.Cert.Jobs, func(js certmanager.JobStatus) bool { return js.Job.ID == id }); i >= 0 {
				js := resp.Cert.Jobs[i]
				if js.Phase == certmanager.PhaseFailed && js.LastError != "" {
					a.setToast(js.LastError, true)
					return
				}
				if js.Hook != nil && !js.Hook.OK && js.Hook.Error != "" {
					a.setToast(L.CertHookFailed(js.Hook.Error), true)
					return
				}
			}
		}
		a.setToast(L.ToastCertRenewed(), false)
	})
}

// openCertJob opens Add certificate (job nil) or Edit certificate.
func (a *App) openCertJob(job *certmanager.Job) {
	a.update(func() {
		d := &certJobDialog{network: L.CertNetworkNone(), issuer: L.CertIssuerLetsEncrypt(),
			days: L.CertDays(strconv.Itoa(certmanager.DefaultLeafDays))}
		noCA := a.certsView.status != nil && a.certsView.status.CA == nil
		if job == nil {
			// The ID is fixed now: an administrator's approval is bound to it.
			d.job.ID = certmanager.NewJobID()
			// A new certificate starts with the network on screen; without
			// an authority, with a Tailscale network.
			if n, ok := a.networkByID(a.selected); ok && (!noCA || letsEncryptNetwork(n)) {
				d.job.Network, d.network = n.ID, n.Name
			} else if i := slices.IndexFunc(a.networks, letsEncryptNetwork); noCA && i >= 0 {
				d.job.Network, d.network = a.networks[i].ID, a.networks[i].Name
			}
		} else {
			d.job, d.editing = *job, true
			if job.Issuer != certmanager.IssuerTailscale {
				d.issuer = L.CertIssuerCA()
			}
			if n, ok := a.networkByID(job.Network); ok {
				d.network = n.Name
			}
			d.dns, d.ips = strings.Join(job.DNSNames, ", "), strings.Join(job.IPs, ", ")
			if job.ValidityDays != 0 {
				d.days = L.CertDays(strconv.Itoa(job.ValidityDays))
			}
			d.hook = job.Hook.Command
			d.script = job.Hook.Script
			if strings.TrimSpace(job.Hook.Script) != "" {
				d.hookMode = 1
			}
		}
		a.certDlg = d
		a.certDlgVer++
	})
}

// certJobDialogView is Add or Edit certificate: a dialog over the window
// (and the Settings sheet), its fields as rows. In the privileged helper
// the folder and the command are not offered.
func (a *App) certJobDialogView() {
	sig, k := a.sig, tok()
	closeDlg := func() {
		a.update(func() { a.certDlg = nil })
	}
	titleFn := func() string {
		_ = sig.certDlgVer.Get()
		a.mu.Lock()
		d := a.certDlg
		a.mu.Unlock()
		if d != nil && d.editing {
			return L.CertJobEditTitle()
		}
		return L.CertJobAddTitle()
	}
	busyFn := func() bool { return sig.busy.Get()["certs"] }
	a.dialog("cert-job", sig.certDlgOpen, titleFn, closeDlg, func(r *rows) {
		ui.DynamicOn(func() *certJobDialog {
			_ = sig.certDlgVer.Get()
			a.mu.Lock()
			d := a.certDlg
			a.mu.Unlock()
			return d
		}, func(d *certJobDialog) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.certDlgVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})
			noCAFn := func() bool {
				_ = sig.certsVer.Get()
				a.mu.Lock()
				st := a.certsView.status
				a.mu.Unlock()
				return st != nil && st.CA == nil
			}
			restrictedFn := func() bool {
				_ = sig.certsVer.Get()
				a.mu.Lock()
				st := a.certsView.status
				a.mu.Unlock()
				return st != nil && st.Restricted
			}
			netFn := func() (localapi.NetworkStatus, bool) {
				name := ds.network.Get()
				nets := sig.networks.Get()
				i := slices.IndexFunc(nets, func(n localapi.NetworkStatus) bool { return n.Name == name })
				if i < 0 {
					return localapi.NetworkStatus{}, false
				}
				return nets[i], true
			}
			leFn := func() bool {
				n, ok := netFn()
				return ok && letsEncryptNetwork(n) && ds.issuer.Get() == L.CertIssuerLetsEncrypt()
			}
			netOptsFn := func() []string {
				noCA := noCAFn()
				nets := sig.networks.Get()
				var opts []string
				if !noCA {
					opts = append(opts, L.CertNetworkNone())
				}
				for _, n := range nets {
					if !noCA || letsEncryptNetwork(n) {
						opts = append(opts, n.Name)
					}
				}
				return opts
			}
			issuerOptsFn := func() []string {
				opts := []string{L.CertIssuerLetsEncrypt()}
				if !noCAFn() {
					opts = append(opts, L.CertIssuerCA())
				}
				return opts
			}
			dayOptsFn := func() []string {
				var opts []string
				for _, n := range certDays {
					opts = append(opts, L.CertDays(strconv.Itoa(n)))
				}
				if cur := ds.days.Get(); cur != "" && !slices.Contains(opts, cur) {
					opts = append(opts, cur)
				}
				return opts
			}
			field := func(key string, v *ui.Signal[string], dst *string, placeholder string) *ui.TextInputElement {
				in := ui.TextInput(v).Placeholder(placeholder).OnChange(func() { *dst = v.Peek() })
				in.Key(key).Style(style.Width(rowControlW))
				return in
			}

			ui.Text(func() string {
				if leFn() {
					return L.CertJobAboutLE()
				}
				return L.CertJobAbout()
			}).Style(style.TextColor(style.Palette.TextMuted), style.Margin(12, 0, 14, 0))
			r.list("cj-fields", func(r *rows) {
				r.row("cj-name", nil, L.FieldDisplayName(), L.CertNameAbout(), func() {
					field("cj-name-in", ds.name, &d.job.Name, "").AutoFocus()
				})
				ui.DynamicOn(func() bool {
					net, _ := netFn()
					return net.Engine == engineTailscale
				}, func(tsNet bool) {
					netAbout := L.CertNetworkAbout()
					if tsNet {
						netAbout = L.CertNetworkAboutTailscale()
					}
					subR := rows{n: 1}
					subR.row("cj-net", nil, L.FieldCertNetwork(), netAbout, func() {
						ui.Select(ds.network, netOptsFn).Key("cj-net-sel").Style(style.Width(rowControlW)).Label(L.FieldCertNetwork()).OnChange(func() {
							d.network = ds.network.Peek()
						})
					})
				})
				ui.Show(func() bool {
					net, ok := netFn()
					return ok && letsEncryptNetwork(net)
				}, func() {
					subR := rows{n: 1}
					subR.row("cj-issuer", nil, L.FieldCertIssuer(), L.CertIssuerAbout(), func() {
						ui.Select(ds.issuer, issuerOptsFn).Key("cj-issuer-sel").Style(style.Width(rowControlW)).Label(L.FieldCertIssuer()).OnChange(func() {
							d.issuer = ds.issuer.Peek()
						})
					})
				})
				ui.Show(leFn, func() {
					// Tailscale names the certificate and Let's Encrypt sets its
					// lifetime: the dialog shows the name and offers nothing else.
					ui.Dynamic(func() {
						net, _ := netFn()
						subR := rows{n: 1}
						switch acct := net.Tailscale; {
						case acct != nil && acct.CertDomain != "":
							subR.row("cj-le-name", nil, L.FieldCertLEName(), L.CertLENameAbout(), func() {
								ui.Text(acct.CertDomain).Selectable()
							})
						case acct != nil && acct.State == "Running":
							subR.rowIn("cj-le-name", nil, L.FieldCertLEName(), L.CertLEOff(), k.warn, nil)
						default:
							subR.row("cj-le-name", nil, L.FieldCertLEName(), L.CertLENotRunning(), nil)
						}
					})
				})
				ui.Show(func() bool { return !leFn() }, func() {
					subR := rows{n: 1}
					subR.row("cj-dns", nil, L.FieldCertDNS(), L.CertDNSAbout(), func() {
						field("cj-dns-in", ds.dns, &d.dns, "*.laptop.et.net")
					})
					subR.row("cj-ips", nil, L.FieldCertIPs(), L.CertIPsAbout(), func() {
						field("cj-ips-in", ds.ips, &d.ips, "192.168.1.20")
					})
					subR.row("cj-days", nil, L.FieldCertDays(), L.CertDaysAbout(), func() {
						ui.Select(ds.days, dayOptsFn).Key("cj-days-sel").Style(style.Width(rowControlW)).Label(L.FieldCertDays()).OnChange(func() {
							d.days = ds.days.Peek()
						})
					})
				})
				// In the privileged helper both need an administrator's
				// approval when saved, and the command runs as administrator.
				ui.DynamicOn(restrictedFn, func(restricted bool) {
					folderAbout, hookAbout := L.CertFolderAbout(), L.CertHookAbout()
					if restricted {
						folderAbout, hookAbout = L.CertFolderHelper(), L.CertHookHelper()
					}
					subR := rows{n: 1}
					subR.row("cj-dir", nil, L.FieldCertFolder(), folderAbout, func() {
						in := ui.TextInput(ds.outDir).OnChange(func() { d.job.OutDir = ds.outDir.Peek() })
						in.Key("cj-dir-in").Style(style.Width(rowControlW - 80))
						ui.Button(L.ActionChooseFolder()).Key("cj-dir-pick").OnClick(func() {
							a.chooseCertFolder(d)
						})
					})
					subR.row("cj-hook", nil, L.FieldCertHook(), hookAbout, func() {
						ui.Segmented(ds.hookMode, L.CertHookModeCommand(), hookScriptLabel()).Key("cj-hook-mode").Label(L.FieldCertHook()).OnChange(func() {
							d.hookMode = ds.hookMode.Peek()
						})
					})
					subR.block("cj-hook-body", func() {
						ui.Show(func() bool { return ds.hookMode.Get() == 0 }, func() {
							in := ui.TextInput(ds.hook).Placeholder(hookExample()).OnChange(func() {
								d.hook = ds.hook.Peek()
							})
							in.Key("cj-hook-in").Style(style.Width(style.Fill))
						})
						ui.Show(func() bool { return ds.hookMode.Get() == 1 }, func() {
							ta := ui.TextArea(ds.script).Placeholder(hookScriptExample()).OnChange(func() {
								d.script = ds.script.Peek()
							})
							ta.Key("cj-script-in").Style(style.Width(style.Fill), style.Height(112), style.Font("monospace"), style.FontSize(sizeSmall))
						})
					})
				})
			})
			ui.Show(leFn, func() {
				ui.Box().Style(style.Height(12))
				callout("cj-ct", style.Palette.Accent, iconInfo, L.CertCTNotice(), nil)
			})
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(style.FontSize(sizeSmall), style.TextColor(k.bad), style.Margin(10, 4, 0, 4))
			})
		})
	}, func(close func()) {
		ui.Show(func() bool {
			_ = sig.certDlgVer.Get()
			a.mu.Lock()
			d := a.certDlg
			a.mu.Unlock()
			return d != nil && d.editing
		}, func() {
			ui.Button(L.ActionRemove()).Key("cj-remove").Disabled(busyFn).OnClick(func() {
				a.mu.Lock()
				d := a.certDlg
				a.mu.Unlock()
				if d == nil {
					return
				}
				a.certDo(localapi.Request{Type: localapi.RequestCertJobRemove, Cert: &localapi.CertRequest{JobID: d.job.ID}},
					L.ToastCertRemoved(), nil, func() { a.certDlg = nil })
			})
		})
		ui.Spacer()
		ui.Button(L.ActionCancel()).Key("cj-cancel").OnClick(close)
		ui.PrimaryButton(L.ActionSave()).Key("cj-save").Disabled(busyFn).Style(style.MinWidth(88)).OnClick(func() {
			a.mu.Lock()
			d := a.certDlg
			nets := slices.Clone(a.networks)
			a.mu.Unlock()
			if d != nil {
				a.saveCertJob(d, nets)
			}
		})
	})
}

// saveCertJob sends the dialog's job; the daemon checks it and issues the
// certificate at once. When the privileged helper wants an administrator's
// approval for the job's folder or command, the administrator prompt
// (`easytier-mygo-svc helper approve-cert`) comes first and the job is
// sent again; a cancelled prompt leaves the dialog open with the reason.
func (a *App) saveCertJob(d *certJobDialog, nets []localapi.NetworkStatus) {
	j, ok := jobFromDialog(d, nets)
	if !ok {
		a.update(func() { d.err = L.CertJobMissing(); a.certDlgVer++ })
		return
	}
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["certs"], d.err = true, ""; a.certDlgVer++ })
	go func() {
		req := localapi.Request{Type: localapi.RequestCertJobSet, Cert: &localapi.CertRequest{Job: &j}}
		resp, err := cl.Do(a.ctx, req)
		msg := ""
		if localapi.CodeOf(err) == localapi.CodeNeedsAdmin && certmanager.NeedsApproval(j) {
			if perr := a.approveCertJob(j); perr != nil {
				msg = perr.Error()
			} else {
				resp, err = cl.Do(a.ctx, req)
			}
		}
		if msg == "" && err != nil {
			msg = describeError(err)
		}
		a.update(func() {
			delete(a.busy, "certs")
			if msg != "" {
				d.err = msg
				a.certDlgVer++
				return
			}
			a.certsView.status, a.certsView.err, a.certsView.loadedAt = resp.Cert, "", time.Now()
			a.setToast(L.ToastCertSaved(), false)
			a.certDlg = nil
		})
	}()
}

// approveCertJob asks for administrator rights to approve a job's folder
// and command in the privileged helper (pkexec, the macOS password, UAC).
// The job travels as base64url JSON, so no file is needed.
func (a *App) approveCertJob(j certmanager.Job) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	return a.runPrivileged(ctx, "approve-cert", "-job", base64.RawURLEncoding.EncodeToString(data))
}

// jobFromDialog is the job the dialog describes: the edited job with the
// fields the dialog shows replaced, everything else (file names, modes,
// key type, a command given as arguments) kept.
// A Let's Encrypt certificate takes no names, addresses, lifetime or key
// type: Tailscale and Let's Encrypt decide them.
// Returns: ok=false when it names no network, DNS name or address.
func jobFromDialog(d *certJobDialog, nets []localapi.NetworkStatus) (certmanager.Job, bool) {
	j := d.job
	j.Network = ""
	if n, ok := dialogNetwork(d, nets); ok {
		j.Network = n.ID
	}
	j.Name, j.OutDir = strings.TrimSpace(j.Name), strings.TrimSpace(j.OutDir)
	if usesLetsEncrypt(d, nets) {
		j.Issuer = certmanager.IssuerTailscale
		j.DNSNames, j.IPs, j.ValidityDays, j.RenewBeforeDays, j.KeyType = nil, nil, 0, 0, ""
	} else {
		j.Issuer = certmanager.IssuerCA
		j.DNSNames, j.IPs = splitNames(d.dns), splitNames(d.ips)
		// A lifetime set elsewhere (the CLI) stays unless another is chosen.
		for _, n := range certDays {
			if d.days == L.CertDays(strconv.Itoa(n)) {
				j.ValidityDays = n
			}
		}
	}
	switch {
	case d.hookMode == 1 && strings.TrimSpace(d.script) != "":
		j.Hook.Enabled, j.Hook.Script, j.Hook.Command, j.Hook.Args = true, d.script, "", nil
	case d.hookMode == 0 && strings.TrimSpace(d.hook) != "":
		j.Hook.Enabled, j.Hook.Command, j.Hook.Script, j.Hook.Args = true, strings.TrimSpace(d.hook), "", nil
	case len(j.Hook.Args) == 0:
		j.Hook = certmanager.Hook{} // a command set as arguments (CLI) is kept
	}
	return j, j.Network != "" || len(j.DNSNames) > 0 || len(j.IPs) > 0
}

// hookScriptLabel names the inline script option for the current OS.
func hookScriptLabel() string {
	if runtime.GOOS == "windows" {
		return L.CertHookModePS()
	}
	return L.CertHookModeShell()
}

// hookScriptExample is a short placeholder for the inline script text area.
func hookScriptExample() string {
	if runtime.GOOS == "windows" {
		return "Invoke-RestMethod -Method Post http://localhost:2019/load"
	}
	return "#!/bin/sh\ncaddy reload --config /etc/caddy/Caddyfile"
}

// dialogNetwork is the network the dialog's Select names.
func dialogNetwork(d *certJobDialog, nets []localapi.NetworkStatus) (localapi.NetworkStatus, bool) {
	i := slices.IndexFunc(nets, func(n localapi.NetworkStatus) bool { return n.Name == d.network })
	if i < 0 {
		return localapi.NetworkStatus{}, false
	}
	return nets[i], true
}

// letsEncryptNetwork reports a network that can get a Let's Encrypt
// certificate: a Tailscale network not known to use a custom control
// server (the daemon refuses one it finds on saving).
func letsEncryptNetwork(n localapi.NetworkStatus) bool {
	return n.Engine == engineTailscale && (n.Tailscale == nil || n.Tailscale.ControlHost == "")
}

// usesLetsEncrypt reports a dialog set to Let's Encrypt: a Tailscale
// network with that issuer chosen.
func usesLetsEncrypt(d *certJobDialog, nets []localapi.NetworkStatus) bool {
	n, ok := dialogNetwork(d, nets)
	return ok && letsEncryptNetwork(n) && d.issuer == L.CertIssuerLetsEncrypt()
}

// hookExample is the command field's example: reloading Caddy where it
// usually keeps its configuration on this system.
func hookExample() string {
	switch runtime.GOOS {
	case "windows":
		return `caddy reload --config C:\Caddy\Caddyfile`
	case "darwin":
		return "caddy reload --config /opt/homebrew/etc/Caddyfile"
	}
	return "caddy reload --config /etc/caddy/Caddyfile"
}

// splitNames splits a comma- or space-separated list.
func splitNames(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' })
}

// chooseCertFolder lets the user pick the output folder.
func (a *App) chooseCertFolder(d *certJobDialog) {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Title: L.FieldCertFolder(), Directory: true, CreateDirectories: true})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() {
			if a.certDlg == d {
				d.job.OutDir = paths[0]
				a.certDlgVer++
			}
		})
	}()
}

// openCA opens the certificate authority dialog at Create (tab 0) or
// Import (1); replace when one exists.
func (a *App) openCA(tab int, replace bool) {
	keys, _ := caKeyTypes()
	a.update(func() {
		a.caDlg = &caDialog{tab: tab, replace: replace, key: keys[0], years: L.CertYears(strconv.Itoa(certmanager.DefaultCAYears))}
		a.caDlgVer++
	})
}

// caDialogView creates or imports the certificate authority; replacing
// one says what it means first.
func (a *App) caDialogView() {
	sig, k := a.sig, tok()
	keyLabels, keyTypes := caKeyTypes()
	var yearOptions []string
	for _, n := range caYears {
		yearOptions = append(yearOptions, L.CertYears(strconv.Itoa(n)))
	}
	closeDlg := func() {
		a.update(func() { a.caDlg = nil })
	}
	busyFn := func() bool { return sig.busy.Get()["certs"] }
	a.dialog("ca", sig.caDlgOpen, func() string { return L.SectionCertAuthority() }, closeDlg, func(r *rows) {
		ui.DynamicOn(func() *caDialog {
			_ = sig.caDlgVer.Get()
			a.mu.Lock()
			d := a.caDlg
			a.mu.Unlock()
			return d
		}, func(d *caDialog) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.caDlgVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})

			ui.Row().Key("ca-tabs").Style(style.Margin(14, 0, 0, 0)).Children(func() {
				ui.Segmented(ds.tab, L.CertCAModeCreate(), L.CertCAModeImport()).Key("ca-tab").OnChange(func() {
					d.tab = ds.tab.Peek()
					a.update(func() { a.caDlgVer++ })
				})
			})
			if d.replace {
				ui.Box().Style(style.Height(12))
				callout("ca-replace-warn", k.warn, iconAlert, L.CertReplaceWarn(), nil)
			}
			ui.Show(func() bool { return ds.tab.Get() == 0 }, func() {
				r.section("ca-new", L.CertCAModeCreate(), nil, func(r *rows) {
					r.row("ca-name", nil, L.FieldDisplayName(), L.CertCANameAbout(), func() {
						in := ui.TextInput(ds.name).Placeholder(certmanager.DefaultCACommonName).OnChange(func() { d.name = ds.name.Peek() })
						in.Key("ca-name-in").Style(style.Width(rowControlW))
					})
					r.row("ca-key", nil, L.FieldCAKeyType(), L.CertKeyAbout(), func() {
						ui.Select(ds.key, keyLabels).Key("ca-key-sel").Style(style.Width(rowControlW)).Label(L.FieldCAKeyType()).OnChange(func() {
							d.key = ds.key.Peek()
						})
					})
					r.row("ca-years", nil, L.FieldCertDays(), L.CertYearsAbout(), func() {
						ui.Select(ds.years, yearOptions).Key("ca-years-sel").Style(style.Width(rowControlW)).Label(L.FieldCertDays()).OnChange(func() {
							d.years = ds.years.Peek()
						})
					})
				})
			})
			ui.Show(func() bool { return ds.tab.Get() == 1 }, func() {
				r.section("ca-in", L.CertCAModeImport(), nil, func(r *rows) {
					pem := func(key, title, about string, v *ui.Signal[string], dst *string, placeholder string) {
						r.row(key, nil, title, about, func() {
							ui.Button(L.ActionChooseFile()).Key(key + "-pick").OnClick(func() {
								a.readPEMInto(d, dst, title)
							})
						})
						r.block(key+"-text", func() {
							ta := ui.TextArea(v).Placeholder(placeholder)
							ta.Key(key+"-in").Style(style.Width(style.Fill), style.MinHeight(72), style.Font("monospace"), style.FontSize(sizeSmall)).OnChange(func() {
								*dst = v.Peek()
							})
						})
					}
					pem("ca-cert", L.FieldCACert(), L.CertCACertAbout(), ds.certPEM, &d.certPEM, "-----BEGIN CERTIFICATE-----")
					pem("ca-keyfile", L.FieldCAKey(), L.CertCAKeyAbout(), ds.keyPEM, &d.keyPEM, "-----BEGIN PRIVATE KEY-----")
				})
			})
			ui.Text(L.CertCAAbout()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Margin(10, 4, 0, 4))
			ui.Show(func() bool { return ds.err.Get() != "" }, func() {
				ui.Text(ds.err).Style(style.FontSize(sizeSmall), style.TextColor(k.bad), style.Margin(8, 4, 0, 4))
			})
		})
	}, func(close func()) {
		ui.Spacer()
		ui.Button(L.ActionCancel()).Key("ca-cancel").OnClick(close)
		labelFn := func() string {
			_ = sig.caDlgVer.Get()
			a.mu.Lock()
			d := a.caDlg
			a.mu.Unlock()
			if d == nil {
				return L.ActionCreateCA()
			}
			switch {
			case d.replace:
				return L.ActionReplace()
			case d.tab == 1:
				return L.CertCAModeImport()
			}
			return L.ActionCreateCA()
		}
		ui.PrimaryButton(labelFn).Key("ca-go").Disabled(busyFn).Style(style.MinWidth(88)).OnClick(func() {
			a.mu.Lock()
			d := a.caDlg
			if d == nil {
				a.mu.Unlock()
				return
			}
			tab, replace := d.tab, d.replace
			name, keyLabel, years := d.name, d.key, d.years
			certPEM, keyPEM := d.certPEM, d.keyPEM
			a.mu.Unlock()

			req := localapi.CertRequest{Replace: replace}
			if tab == 0 {
				opts := certmanager.CAOptions{CommonName: strings.TrimSpace(name)}
				if i := slices.Index(keyLabels, keyLabel); i >= 0 {
					opts.KeyType = keyTypes[i]
				}
				for _, n := range caYears {
					if years == L.CertYears(strconv.Itoa(n)) {
						opts.Years = n
					}
				}
				req.CA = &opts
				a.certDo(localapi.Request{Type: localapi.RequestCertCAGenerate, Cert: &req}, L.ToastCAReady(),
					func(msg string) {
						d.err = msg
						a.caDlgVer++
					}, func() { a.caDlg = nil })
			} else {
				if strings.TrimSpace(certPEM) == "" || strings.TrimSpace(keyPEM) == "" {
					a.update(func() {
						d.err = L.CertImportMissing()
						a.caDlgVer++
					})
					return
				}
				req.CertPEM, req.KeyPEM = certPEM, keyPEM
				a.certDo(localapi.Request{Type: localapi.RequestCertCAImport, Cert: &req}, L.ToastCAReady(),
					func(msg string) {
						d.err = msg
						a.caDlgVer++
					}, func() { a.caDlg = nil })
			}
		})
	})
}

// readPEMInto fills a PEM field from a file the user picks.
func (a *App) readPEMInto(d *caDialog, v *string, title string) {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Title: title,
			Filters: []mygo.FileFilter{{Name: "PEM", Extensions: []string{"pem", "crt", "cer", "key"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		data, err := os.ReadFile(paths[0])
		a.update(func() {
			if a.caDlg != d {
				return
			}
			if err != nil {
				d.err = err.Error()
				a.caDlgVer++
				return
			}
			*v, d.err = string(data), ""
			a.caDlgVer++
		})
	}()
}

// exportCA saves the CA certificate, or with withKey (after a warning) the
// certificate and its private key in one PEM file (mode 0600) that Import
// accepts for both fields. In No privileges mode the authority shown, and
// exported, is the privileged helper's.
func (a *App) exportCA(withKey bool) {
	cl := a.client()
	if cl == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.mu.Lock()
	w := a.window
	if a.certsView.helper {
		// The authority shown is the privileged helper's.
		cl = localapi.NewClient(localapi.SystemSocketPath)
	}
	a.mu.Unlock()
	go func() {
		if withKey {
			res, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: w, Type: mygo.MessageWarning,
				Message: L.CertExportKeyTitle(), Detail: L.CertExportKeyBody(),
				Buttons: []string{L.CertExportTitle(), L.ActionCancel()}, DefaultButton: 1, CancelButton: 1})
			if err != nil || res.Button != 0 {
				return
			}
		}
		resp, err := cl.Do(a.ctx, localapi.Request{Type: localapi.RequestCertCAExport, Cert: &localapi.CertRequest{WithKey: withKey}})
		if err != nil {
			a.showToast(describeError(err), true)
			return
		}
		name, data, mode := "easytier-mygo-ca.crt", resp.CertExport.CertPEM, os.FileMode(0o644)
		if withKey {
			name, data, mode = "easytier-mygo-ca-with-key.pem", resp.CertExport.CertPEM+resp.CertExport.KeyPEM, 0o600
		}
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: w, Title: L.CertExportTitle(), DefaultPath: name})
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			a.showToast(err.Error(), true)
			return
		}
		_ = os.Chmod(path, mode) // an existing file keeps its mode otherwise
		a.showToast(L.ToastCAExported(), false)
	}()
}

// formDialogBase is ui.DialogBase for a dialog holding a form: Escape
// closes it (calls onClose), a click outside does not, so a stray click
// never throws away what was typed.
// Notes: mirrors DialogBase's structure (a modal backdrop in an overlay,
// a dialog panel inside it); fn styles both and builds the panel.
func formDialogBase(open *ui.Signal[bool], onClose func(), fn func(back, panel ui.Element)) {
	ui.Show(open, func() {
		ui.Overlay(func() {
			back := ui.Box().Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Align(style.Center), style.Justify(style.Center),
			).Modal()
			back.OverlayShortcut(0, ui.KeyEscape, func() {
				if onClose != nil {
					onClose()
				}
			})
			back.Children(func() {
				panel := ui.Box().Role(ui.RoleDialog)
				panel.Children(func() { fn(back, panel) })
			})
		})
	})
}

// dialog is a dialog over the dimmed window like Add network: a title
// with ×, the body's rows, then the foot's buttons. onClose runs when it
// is closed by ×, Escape or the foot's close; a click outside leaves it
// open (formDialogBase).
func (a *App) dialog(key string, open *ui.Signal[bool], title func() string, onClose func(), body func(r *rows), foot func(close func())) {
	c := ui.Current()
	closeFn := func() {
		if onClose != nil {
			onClose()
		}
	}
	winW := func() float32 { return c.Size().Get().Width }
	winH := func() float32 { return c.Size().Get().Height }
	isPhone := func() bool { return winW() < dialogW+80+2*sheetX }
	widthFn := func() float32 {
		if isPhone() {
			return winW() - 2*12
		}
		return dialogW + 80
	}
	maxScrollH := func() float32 {
		top := dialogTop
		if isPhone() {
			top = 48
		}
		return max(winH()-top-sheetBottom-sheetHeaderH-dialogFootH, 200)
	}
	formDialogBase(open, closeFn, func(back, panel ui.Element) {
		back.Style(style.Background(sheetScrim), style.Align(style.Center), style.Justify(style.Start), style.Dynamic(func() style.Attr {
			padX, top := sheetX, dialogTop
			if isPhone() {
				padX, top = 12, 48
			}
			return style.Padding(top, padX, sheetBottom, padX)
		}))
		panel.Style(style.Radius(paneRadius), style.Background(style.Palette.Background), style.Shadow(style.BoxShadow{Y: 10, Blur: 30, Color: sheetShadow}), style.Overflow(style.Clip))
		ui.Column().Key(key).Style(style.Width(widthFn)).Children(func() {
			ui.Row().Key(key+"-head").Style(style.Height(sheetHeaderH), style.NoShrink(true), style.Padding(0, 12, 0, 20), style.Align(style.Center)).Children(func() {
				ui.Text(title).Style(style.FontSize(sizeHeading), style.FontWeight(style.Bold), style.Grow(1))
				iconButton(key+"-close", iconClose, L.ActionClose(), nil, closeFn)
			})
			ui.Divider()
			// The body scrolls; the buttons stay in view under it.
			ui.ScrollView().Key(key+"-scroll").Style(style.Width(style.Fill), style.MaxHeight(maxScrollH)).Children(func() {
				ui.Column().Key(key+"-body").Style(style.Width(style.Fill), style.Padding(4, 20, 6, 20)).Children(func() {
					var r rows
					body(&r)
				})
			})
			ui.Row().Key(key+"-foot").Style(style.Width(style.Fill), style.Height(dialogFootH), style.NoShrink(true), style.Padding(0, 20), style.Gap(8), style.Align(style.Center)).Children(func() {
				foot(closeFn)
			})
		})
	})
	a.scrimWindowButtons(key+"-win", open)
}
