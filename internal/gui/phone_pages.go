package gui

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// The phone's full screens (doc/en-us/gui.md, "Phones"): Join a network
// and Import a configuration from Add network, DNS, Exit node and About
// from Settings, and a Tailscale network's sign-in.

// phonePage is a full screen page with Back in its top bar. DNS and Exit
// node are the desktop's Settings pages, whose rows wrap on a phone; they
// carry their own title.
func (a *App) phonePage(c *ui.Context, mc m3Colors, page string) {
	back := func() {
		if m3IconButton(c, "phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, ui.Transparent) {
			a.update(func() { a.phone.page = "" })
		}
	}
	switch page {
	case phonePageJoin:
		m3TopBar(c, mc, L.PhoneAddETForm(), back, nil)
		a.phoneJoin(c, mc)
	case phonePageImport:
		m3TopBar(c, mc, L.PhoneAddETImport(), back, nil)
		a.phoneImport(c, mc)
	case phonePageDNS:
		m3TopBar(c, mc, "", back, nil)
		a.dnsPage(c)
	case phonePageExit:
		m3TopBar(c, mc, "", back, nil)
		a.exitPage(c)
	case phonePageAbout:
		m3TopBar(c, mc, L.PhoneAbout(), back, nil)
		a.phoneAbout(c, mc)
	default:
		m3TopBar(c, mc, "", back, nil)
	}
}

// openPhoneCreate opens Join a network or Import a configuration with
// empty fields.
func (a *App) openPhoneCreate(page string) {
	a.update(func() { a.createDlg, a.phone.page = &createDialog{}, page })
}

// phoneCreateFoot is a create page's error and its Create button.
func (a *App) phoneCreateFoot(c *ui.Context, mc m3Colors, key string, d *createDialog, busy bool, create func()) {
	if d.err != "" {
		ui.Text(c, d.err).FontSize(14).TextColor(mc.Error).Margin(0, 4, 0, 4)
	}
	ui.Row(c.Key(key)).FillWidth().Justify(ui.End).Children(func() {
		if m3Button(c, mc, key+"-create", L.ActionCreate(), m3Filled, busy) {
			create()
		}
	})
}

// phoneJoin is Join a network: the display name, the network's name and
// secret, and a peer to start from (createNetwork).
func (a *App) phoneJoin(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	d := a.createDlg
	busy := a.busy["create"]
	a.mu.Unlock()
	if d == nil {
		return
	}
	a.phoneScroll(c, "phone-join", func() {
		m3Card(c, mc, "join-fields").Gap(16).Children(func() {
			m3Field(c, mc, "join-name", L.FieldDisplayName(), &d.name, L.CreateNamePlaceholder(), false)
			m3Field(c, mc, "join-net", L.FieldNetworkName(), &d.netName, "", false)
			m3Field(c, mc, "join-secret", L.FieldNetworkSecret(), &d.secret, "", true)
			m3Field(c, mc, "join-peer", L.CreatePeer(), &d.peer, "tcp://public.easytier.cn:11010", false)
			ui.Text(c, L.CreatePeerAbout()).FontSize(12).TextColor(mc.OnSurfaceVariant)
			m3SwitchRow(c, mc, "join-relay", iconRoute, L.FieldRelayForOthers(), L.PhoneFieldRelayForOthersHint(), &d.allowRelay)
		})
		a.phoneCreateFoot(c, mc, "join-foot", d, busy, a.createNetwork)
	})
}

// phoneImport is Import a configuration: a display name and an EasyTier
// document, pasted or opened from a file, then Create.
func (a *App) phoneImport(c *ui.Context, mc m3Colors) {
	a.mu.Lock()
	d := a.createDlg
	busy := a.busy["create"]
	a.mu.Unlock()
	if d == nil {
		return
	}
	a.phoneScroll(c, "phone-import", func() {
		m3Card(c, mc, "import-fields").Gap(16).Children(func() {
			m3Field(c, mc, "import-name", L.FieldDisplayName(), &d.name, L.CreateNamePlaceholder(), false)
			ui.Column(c.Key("import-doc")).FillWidth().Gap(6).Children(func() {
				ui.Text(c, L.PhoneImportDoc()).FontSize(13).FontWeight(500).TextColor(mc.OnSurfaceVariant)
				// A fixed height: the area scrolls a long document itself,
				// and Create stays reachable below it.
				ui.TextArea(c.Key("import-doc-in"), &d.doc).FillWidth().Height(phoneImportDocHeight).FontSize(13)
			})
			ui.Row(c.Key("import-src")).FillWidth().Gap(8).Wrap().Children(func() {
				if m3Button(c, mc, "import-paste", L.PhoneActionPaste(), m3Tonal, busy) {
					go func() {
						text := mygo.Clipboard.ReadText()
						a.update(func() { d.doc, d.err = text, "" })
					}()
				}
				if m3Button(c, mc, "import-open", L.ActionImport(), m3Tonal, busy) {
					a.openImportFile(d)
				}
			})
		})
		a.phoneCreateFoot(c, mc, "import-foot", d, busy, func() { a.createImported(d) })
	})
}

// openImportFile has the user choose a document and puts its text in
// Import a configuration (the name too, from the file's, when empty).
// Side effects: the system's document picker, which gives a copy.
func (a *App) openImportFile(d *createDialog) {
	a.mu.Lock()
	w := a.window
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Title: L.ImportTitle(),
			Filters: []mygo.FileFilter{{Name: "EasyTier TOML", Extensions: []string{"toml"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		data, err := os.ReadFile(paths[0])
		a.update(func() {
			if err != nil {
				d.err = describeError(err)
				return
			}
			d.doc, d.err = string(data), ""
			if strings.TrimSpace(d.name) == "" {
				d.name = strings.TrimSuffix(paths[0][strings.LastIndexAny(paths[0], `/\`)+1:], ".toml")
			}
		})
	}()
}

// createImported creates an EasyTier network from Import a
// configuration's document (submitCreate; the daemon checks it).
func (a *App) createImported(d *createDialog) {
	a.mu.Lock()
	name, doc := strings.TrimSpace(d.name), d.doc
	a.mu.Unlock()
	switch {
	case name == "":
		a.update(func() { d.err = L.CreateMissingName() })
	case strings.TrimSpace(doc) == "":
		a.update(func() { d.err = L.PhoneImportMissing() })
	default:
		a.update(func() { d.err = "" })
		a.submitCreate(name, doc)
	}
}

// phoneAddTailscale adds a Tailscale network named after the engine
// (numbered when the name is taken) and opens its sign-in
// (createTailscale): the device name and the way to sign in are chosen
// there.
func (a *App) phoneAddTailscale() {
	a.mu.Lock()
	var names []string
	for _, n := range a.networks {
		names = append(names, n.Name)
	}
	a.mu.Unlock()
	name := "Tailscale"
	for i := 2; slices.Contains(names, name); i++ {
		name = fmt.Sprintf("Tailscale %d", i)
	}
	d := createDialog{engine: 1, name: name}
	a.update(func() { a.createDlg = &d })
	a.createTailscale(d)
}

// phoneSignIn is a Tailscale network's sign-in full screen, as the
// desktop's dialog (signInView): the device name and the browser or an
// auth key; then the link while the browser is used; then the account.
func (a *App) phoneSignIn(c *ui.Context, mc m3Colors) {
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
	closeFn := func() { a.update(func() { a.signDlg = nil }) }
	name := d.name
	if name == "" {
		name = n.Name
	}
	acct := n.Tailscale
	done, finishing, approval := signInStage(d, acct)
	m3TopBar(c, mc, L.SignInTitle(name), func() {
		if m3IconButton(c, "phone-back", iconArrowBack, L.PhoneBack(), mc.OnSurface, ui.Transparent) {
			closeFn()
		}
	}, nil)
	status := func(key string, icon *ui.SVG, title, about string, spin bool) {
		m3Card(c, mc, key).Children(func() {
			ui.Row(c).FillWidth().Gap(m3Pad).AlignItems(ui.Center).Children(func() {
				m3Avatar(c, icon, 48, mc.OnPrimaryContainer, mc.PrimaryContainer)
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, title).FontSize(18).FontWeight(500).TextColor(mc.OnSurface)
					if about != "" {
						ui.Text(c, about).FontSize(14).TextColor(mc.OnSurfaceVariant)
					}
				})
				if spin {
					ui.Spinner(c)
				}
			})
		})
	}
	buttons := func(key string, body func()) {
		ui.Row(c.Key(key)).FillWidth().Gap(8).Justify(ui.End).Wrap().Children(body)
	}
	a.phoneScroll(c, "phone-signin", func() {
		switch {
		case finishing:
			status("signin-done", iconCheck, L.SignInFinishing(), "", true)
		case done:
			status("signin-done", iconCheck, L.SignInDone(), L.SignInDoneAbout(acct.LoginName, acct.Tailnet), false)
			buttons("signin-done-foot", func() {
				if m3Button(c, mc, "signin-close", L.ActionClose(), m3Filled, false) {
					closeFn()
				}
			})
		case d.phase == signBrowser:
			title, about := L.SignInWaiting(), L.SignInWaitingAbout()
			if approval {
				title, about = L.SignInDone(), L.SignInApproval()
			}
			status("signin-wait", iconExternal, title, about, !approval)
			if d.url != "" && !approval {
				ui.Text(c, d.url).FontSize(12).TextColor(mc.OnSurfaceVariant).Selectable().Margin(0, 4, 0, 4)
			}
			buttons("signin-wait-foot", func() {
				if approval {
					if m3Button(c, mc, "signin-close", L.ActionClose(), m3Filled, false) {
						closeFn()
					}
					return
				}
				if m3Button(c, mc, "signin-copy", L.ActionCopyLink(), m3Text, d.url == "") {
					c.WriteClipboard(d.url)
					a.showToast(L.Copied(L.SignInLink()), false)
				}
				if m3Button(c, mc, "signin-open", L.ActionOpenBrowser(), m3Filled, d.url == "") {
					url := d.url
					go func() { _ = mygo.Shell.OpenExternal(url) }()
				}
			})
		default:
			working := d.phase == signWorking
			ui.Text(c, L.PhoneSignInAbout()).FontSize(14).TextColor(mc.OnSurfaceVariant).Margin(0, 4, 0, 4)
			m3Card(c, mc, "signin-fields").Gap(16).Children(func() {
				m3Field(c, mc, "signin-host", L.FieldTSHostname(), &d.host, L.PhoneFieldHostnamePlaceholder(), false)
				ui.Text(c, L.PhoneTSHostnameAbout()).FontSize(12).TextColor(mc.OnSurfaceVariant)
				ui.Text(c, L.SignInMethod()).FontSize(13).FontWeight(500).TextColor(mc.OnSurfaceVariant)
				m3Segmented(c, mc, "signin-method", &d.method, L.SignInBrowser(), L.SignInAuthKey())
				if d.method == 1 {
					m3Field(c, mc, "signin-key", L.FieldAuthKey(), &d.key, "tskey-auth-…", true)
					ui.Text(c, L.FieldAuthKeyAbout()).FontSize(12).TextColor(mc.OnSurfaceVariant)
				}
			})
			if d.control != "" {
				ui.Text(c, L.PhoneSignInControlWarn(d.control)).FontSize(14).TextColor(mc.Warning).Margin(0, 4, 0, 4)
			}
			label := L.ActionSignIn()
			if working {
				label = L.ActionSigningIn()
			}
			missingKey := d.method == 1 && strings.TrimSpace(d.key) == ""
			buttons("signin-foot", func() {
				if working {
					ui.Spinner(c)
				}
				if m3Button(c, mc, "signin-go", label, m3Filled, working || !d.loaded || missingKey) {
					a.startSignIn(d)
				}
			})
		}
		if d.err != "" {
			ui.Text(c, d.err).FontSize(14).TextColor(mc.Error).Margin(0, 4, 0, 4)
		}
	})
}

// phoneAbout is About: the app's and EasyTier's versions, the source
// code, the license of what the app includes, and the design's credit.
func (a *App) phoneAbout(c *ui.Context, mc m3Colors) {
	man, _ := third_party.EasyTier()
	open := func(url string) { go func() { _ = mygo.Shell.OpenExternal(url) }() }
	const source = "https://github.com/YuanZhe-99/Easytier-MyGo"
	a.phoneScroll(c, "phone-about", func() {
		m3ListCard(c, mc, "about-app",
			func() {
				m3ListRow(c, mc, "about-version", iconNetwork, appTitle+" "+version.Version, L.AboutVersions(man.Bundled), false)
			},
			func() {
				if m3ListRow(c, mc, "about-source", iconExternal, L.AboutSource(), strings.TrimPrefix(source, "https://"), true) {
					open(source)
				}
			},
			func() {
				if m3ListRow(c, mc, "about-et-source", iconExternal, L.AboutEasyTierSource(), strings.TrimPrefix(man.Source, "https://"), true) {
					open(man.Source)
				}
			},
		)
		m3ListCard(c, mc, "about-credits",
			func() {
				m3ListRow(c, mc, "about-license", iconFile, L.AboutLicenseTitle(), L.AboutLicenseAndroid(), false)
			},
			func() { m3ListRow(c, mc, "about-design", iconHeart, L.AboutDesignTitle(), L.AboutDesign(), false) },
		)
	})
}
