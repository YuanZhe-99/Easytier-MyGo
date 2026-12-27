package gui

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// configEditor edits one network's document as a form or as raw TOML.
// The form is a projection: saving rewrites only the changed spans
// (configdoc.Changes/ApplyValues), so comments and unknown fields survive.
type configEditor struct {
	id       string
	loaded   bool
	baseText string
	baseRev  string
	base     configdoc.Values
	tab      int // 0 form, 1 TOML
	raw      editor.State
	err      string
	advanced bool

	// mini and release describe the core the network runs on (EasyTier
	// mini; its EasyTier release, "" when unknown). miniIgnored and
	// conflicts are what that core leaves out of or refuses in the saved
	// document (configdoc feature IDs).
	mini                   bool
	release                string
	miniIgnored, conflicts []string

	// tailscale marks a Tailscale network; ts is its form (nil while the
	// document cannot be read as one).
	tailscale bool
	ts        *tsForm

	// Form fields.
	name, netName, secret, ipv4, hostname string
	instanceID                            string
	dhcp, noTun, showSecret               bool
	allowRelay, defaultNoRelay            bool
	exitAutoRoute                         bool
	peers, listeners, proxies, exits      string
	mtu, devName                          string
	flags                                 map[string]bool

	sig *configEditorSignals
}

type configEditorSignals struct {
	tab                                   *ui.Signal[int]
	loaded                                *ui.Signal[bool]
	err                                   *ui.Signal[string]
	advanced                              *ui.Signal[bool]
	name, netName, secret, ipv4, hostname *ui.Signal[string]
	instanceID                            *ui.Signal[string]
	dhcp, device, showSecret              *ui.Signal[bool]
	allowRelay, exitAutoRoute             *ui.Signal[bool]
	peers, listeners, proxies, exits      *ui.Signal[string]
	mtu, devName                          *ui.Signal[string]
	flags                                 map[string]*ui.Signal[bool]
}

// ensureSignals returns or initializes the reactive signals backing e's form
// controls without mutating existing signals during view mount.
func (e *configEditor) ensureSignals() *configEditorSignals {
	if e.sig != nil {
		if e.ts != nil {
			e.ts.ensureSignals()
		}
		return e.sig
	}
	flags := make(map[string]*ui.Signal[bool], len(advancedFlags))
	for _, k := range advancedFlags {
		flags[k] = ui.NewSignal(e.flags[k])
	}
	e.sig = &configEditorSignals{
		tab:           ui.NewSignal(e.tab),
		loaded:        ui.NewSignal(e.loaded),
		err:           ui.NewSignal(e.err),
		advanced:      ui.NewSignal(e.advanced),
		name:          ui.NewSignal(e.name),
		netName:       ui.NewSignal(e.netName),
		secret:        ui.NewSignal(e.secret),
		ipv4:          ui.NewSignal(e.ipv4),
		hostname:      ui.NewSignal(e.hostname),
		instanceID:    ui.NewSignal(e.instanceID),
		dhcp:          ui.NewSignal(e.dhcp),
		device:        ui.NewSignal(!e.noTun),
		showSecret:    ui.NewSignal(e.showSecret),
		allowRelay:    ui.NewSignal(e.allowRelay),
		exitAutoRoute: ui.NewSignal(e.exitAutoRoute),
		peers:         ui.NewSignal(e.peers),
		listeners:     ui.NewSignal(e.listeners),
		proxies:       ui.NewSignal(e.proxies),
		exits:         ui.NewSignal(e.exits),
		mtu:           ui.NewSignal(e.mtu),
		devName:       ui.NewSignal(e.devName),
		flags:         flags,
	}
	if e.ts != nil {
		e.ts.ensureSignals()
	}
	return e.sig
}

// syncToSignals pushes programmatically updated fields (async load, tab switch,
// or save errors) into e.sig.
func (e *configEditor) syncToSignals() {
	if e == nil || e.sig == nil {
		return
	}
	s := e.sig
	s.tab.Set(e.tab)
	s.loaded.Set(e.loaded)
	s.err.Set(e.err)
	s.advanced.Set(e.advanced)
	s.name.Set(e.name)
	s.netName.Set(e.netName)
	s.secret.Set(e.secret)
	s.ipv4.Set(e.ipv4)
	s.hostname.Set(e.hostname)
	s.instanceID.Set(e.instanceID)
	s.dhcp.Set(e.dhcp)
	s.device.Set(!e.noTun)
	s.showSecret.Set(e.showSecret)
	s.allowRelay.Set(e.allowRelay)
	s.exitAutoRoute.Set(e.exitAutoRoute)
	s.peers.Set(e.peers)
	s.listeners.Set(e.listeners)
	s.proxies.Set(e.proxies)
	s.exits.Set(e.exits)
	s.mtu.Set(e.mtu)
	s.devName.Set(e.devName)
	for k, sig := range s.flags {
		sig.Set(e.flags[k])
	}
	if e.ts != nil {
		e.ts.syncToSignals()
	}
}

// advancedFlags are the flags the form offers, in order, with labels.
var advancedFlags = []string{
	"latency_first", "enable_exit_node", "accept_dns", "disable_p2p", "p2p_only", "lazy_p2p",
	"enable_kcp_proxy", "enable_quic_proxy", "private_mode", "enable_encryption", "enable_ipv6", "multi_thread",
	"prefer_peer_relay", // EasyTier 2.7+: offered on those cores, or when the document sets it
}

func flagLabel(key string) (string, string) {
	switch key {
	case "latency_first":
		return L.FlagLatencyFirst(), L.FlagLatencyFirstHint()
	case "enable_exit_node":
		return L.FlagExitNode(), L.FlagExitNodeHint()
	case "accept_dns":
		return L.FlagMagicDNS(), L.FlagMagicDNSHint()
	case "disable_p2p":
		return L.FlagDisableP2P(), L.FlagDisableP2PHint()
	case "p2p_only":
		return L.FlagP2POnly(), L.FlagP2POnlyHint()
	case "lazy_p2p":
		return L.FlagLazyP2P(), L.FlagLazyP2PHint()
	case "enable_kcp_proxy":
		return L.FlagKCP(), L.FlagKCPHint()
	case "enable_quic_proxy":
		return L.FlagQUIC(), L.FlagQUICHint()
	case "private_mode":
		return L.FlagPrivate(), L.FlagPrivateHint()
	case "enable_encryption":
		return L.FlagEncryption(), L.FlagEncryptionHint()
	case "enable_ipv6":
		return L.FlagIPv6(), L.FlagIPv6Hint()
	case "multi_thread":
		return L.FlagMultiThread(), L.FlagMultiThreadHint()
	case "prefer_peer_relay":
		return L.FlagPreferRelay(), L.FlagPreferRelayHint()
	}
	return key, ""
}

// openEditor loads a network's document and shows the editor.
func (a *App) openEditor(id string) {
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() {
		a.page, a.selected = pageEdit, id
		a.editor = &configEditor{
			id:             id,
			defaultNoRelay: a.info.Host == localapi.HostAndroid || a.phoneLayout(),
		}
	})
	go func() {
		doc, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigGet, Network: id})
		a.update(func() {
			e := a.editor
			if e == nil || e.id != id {
				return
			}
			a.editorVer++
			if err != nil {
				e.err = describeError(err)
				return
			}
			n, _ := a.networkByID(id)
			e.name, e.mini, e.release, e.exitAutoRoute = n.Name, n.Mini, n.CoreRelease, n.ExitAutoRoute
			e.tailscale = isTailscale(n)
			e.load(doc.Config.Text, doc.Config.Revision)
		})
	}()
}

// load fills the editor from a document.
func (e *configEditor) load(text, rev string) {
	e.baseText, e.baseRev, e.loaded, e.err = text, rev, true, ""
	b := editor.NewBuffer(text)
	b.SetLanguage(editor.LanguageFor("network.toml"))
	e.raw = editor.State{Buffer: b, Label: L.EditTomlLabel(), LineNumbers: editor.LineNumbersOn}
	if e.tailscale {
		s, err := tsdoc.Parse(text)
		if err != nil {
			// The form cannot represent this document; edit it as TOML.
			e.tab, e.ts, e.err = 1, nil, describeError(err)
			return
		}
		e.ts = newTSForm(s)
		return
	}
	e.miniIgnored = nil
	if e.mini {
		e.miniIgnored, _ = configdoc.MiniUnsupported(text)
	}
	e.conflicts, _ = configdoc.VersionConflicts(text, configdoc.AtLeast27(e.release))
	v, err := configdoc.Extract(text)
	if err != nil {
		// The form cannot represent this document; edit it as TOML.
		e.tab = 1
		e.err = L.EditFormUnavailable()
		return
	}
	e.base = v
	e.fromValues(v)
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func lines(p *[]string) string {
	if p == nil {
		return ""
	}
	return strings.Join(*p, "\n")
}

// fromValues copies a projection into the form fields.
func (e *configEditor) fromValues(v configdoc.Values) {
	e.netName, e.secret, e.ipv4, e.hostname = str(v.NetworkName), str(v.NetworkSecret), str(v.IPv4), str(v.Hostname)
	// An empty or missing instance_id gets a fresh UUID, shown in the form
	// and written by the next save.
	if e.instanceID = strings.TrimSpace(str(v.InstanceID)); e.instanceID == "" {
		e.instanceID = configdoc.NewUUID()
	}
	e.dhcp = v.DHCP != nil && *v.DHCP
	e.listeners, e.exits = lines(v.Listeners), lines(v.ExitNodes)
	var peers []string
	if v.Peers != nil {
		for _, p := range *v.Peers {
			peers = append(peers, p.URI)
		}
	}
	e.peers = strings.Join(peers, "\n")
	var proxies []string
	if v.ProxyNetworks != nil {
		for _, p := range *v.ProxyNetworks {
			proxies = append(proxies, p.CIDR)
		}
	}
	e.proxies = strings.Join(proxies, "\n")
	e.flags = configdoc.DefaultFlags()
	for k, b := range v.Flags {
		e.flags[k] = b
	}
	e.noTun = e.flags["no_tun"]
	if b, ok := v.Flags["disable_relay_data"]; ok {
		e.allowRelay = !b
	} else {
		e.allowRelay = !e.defaultNoRelay
	}
	if _, set := v.Flags["lazy_p2p"]; !set && e.defaultNoRelay {
		e.flags["lazy_p2p"] = e.defaultLazyP2P()
	}
	e.mtu, e.devName = "", str(v.DevName)
	if v.MTU != nil {
		e.mtu = strconv.FormatUint(uint64(*v.MTU), 10)
	}
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// formText applies the form's changes to the loaded document.
func (e *configEditor) formText() (string, error) {
	cur := e.base
	set := func(dst **string, v string) { *dst = &v }
	set(&cur.NetworkName, e.netName)
	set(&cur.NetworkSecret, e.secret)
	set(&cur.Hostname, e.hostname)
	if strings.TrimSpace(e.instanceID) == "" {
		e.instanceID = configdoc.NewUUID()
	}
	set(&cur.InstanceID, strings.TrimSpace(e.instanceID))
	dhcp := e.dhcp
	cur.DHCP = &dhcp
	if !e.dhcp {
		set(&cur.IPv4, e.ipv4)
	}
	ls, ex := splitLines(e.listeners), splitLines(e.exits)
	cur.Listeners, cur.ExitNodes = &ls, &ex
	var peers []configdoc.Peer
	for _, uri := range splitLines(e.peers) {
		p := configdoc.Peer{URI: uri}
		if e.base.Peers != nil { // keep a known peer's public key
			if i := slices.IndexFunc(*e.base.Peers, func(o configdoc.Peer) bool { return o.URI == uri }); i >= 0 {
				p = (*e.base.Peers)[i]
			}
		}
		peers = append(peers, p)
	}
	cur.Peers = &peers
	var proxies []configdoc.ProxyNetwork
	for _, cidr := range splitLines(e.proxies) {
		p := configdoc.ProxyNetwork{CIDR: cidr}
		if e.base.ProxyNetworks != nil {
			if i := slices.IndexFunc(*e.base.ProxyNetworks, func(o configdoc.ProxyNetwork) bool { return o.CIDR == cidr }); i >= 0 {
				p = (*e.base.ProxyNetworks)[i]
			}
		}
		proxies = append(proxies, p)
	}
	cur.ProxyNetworks = &proxies
	flags := map[string]bool{}
	for k, b := range e.flags {
		if k == "lazy_p2p" && e.defaultNoRelay {
			if _, set := e.base.Flags[k]; !set && b == e.defaultLazyP2P() {
				continue // Keep an implicit runtime default out of the saved document.
			}
		}
		flags[k] = b
	}
	flags["no_tun"] = e.noTun
	flags["disable_relay_data"] = !e.allowRelay
	cur.Flags = flags
	if e.devName != "" || e.base.DevName != nil {
		set(&cur.DevName, e.devName)
	}
	if e.mtu != "" {
		v, err := strconv.ParseUint(e.mtu, 10, 32)
		if err != nil {
			return "", errors.New(L.EditBadMTU())
		}
		m := uint32(v)
		cur.MTU = &m
	}
	return configdoc.ApplyValues(e.baseText, configdoc.Changes(e.base, cur))
}

// defaultLazyP2P mirrors the Android engine projection for a missing lazy_p2p flag.
func (e *configEditor) defaultLazyP2P() bool {
	flags := e.base.Flags
	noRelay, set := flags["disable_relay_data"]
	return (!set || noRelay) && !flags["enable_exit_node"] && !flags["p2p_only"] && !flags["disable_p2p"]
}

// text is what saving writes.
func (e *configEditor) text() (string, error) {
	switch {
	case e.tab == 1:
		return e.raw.Buffer.String(), nil
	case e.tailscale:
		if e.ts == nil {
			return "", errors.New(L.EditFormUnavailable())
		}
		return e.ts.text(e.baseText)
	}
	return e.formText()
}

// switchTab moves between the form and TOML, carrying the edits along.
func (e *configEditor) switchTab(to int) {
	if to == e.tab {
		return
	}
	if to == 1 {
		text, err := e.text()
		if err != nil {
			e.err = err.Error()
			return
		}
		e.raw.Buffer.Set(text)
		e.tab, e.err = 1, ""
		return
	}
	text := e.raw.Buffer.String()
	if e.tailscale {
		s, err := tsdoc.Parse(text)
		if err != nil {
			e.err = describeError(err)
			return
		}
		e.baseText, e.ts = text, newTSForm(s)
		e.tab, e.err = 0, ""
		return
	}
	v, err := configdoc.Extract(text)
	if err != nil {
		e.err = L.EditFormUnavailable()
		return
	}
	e.baseText, e.base = text, v
	e.fromValues(v)
	e.tab, e.err = 0, ""
}

// editView is the editor in the network's pane (doc/en-us/gui.md,
// "Editing"): its header has Form | TOML, Cancel, Save and Save and apply;
// the form is rows like Settings', the TOML MyGo's editor.
func (a *App) editView() {
	sig := a.sig
	ui.DynamicOn(func() *configEditor {
		_ = sig.editorVer.Get()
		a.mu.Lock()
		e := a.editor
		a.mu.Unlock()
		return e
	}, func(e *configEditor) {
		if e == nil {
			return
		}
		a.mu.Lock()
		n, _ := a.networkByID(e.id)
		title := n.Name
		es := e.ensureSignals()
		a.mu.Unlock()

		first := true
		ui.Watch(sig.editorVer.Get, func(_, _ uint64) {
			if first {
				first = false
				return
			}
			a.mu.Lock()
			e.syncToSignals()
			a.mu.Unlock()
		})

		saveDisabled := func() bool {
			return sig.busy.Get()["save-"+e.id] || !es.loaded.Get()
		}
		head := paneHead{icon: iconPencil, title: title, sub: L.EditConfiguration(),
			badge: func() {
				ui.Show(es.loaded, func() {
					ui.Segmented(es.tab, L.EditTabForm(), L.EditTabToml()).Key("edit-tab").Label(L.EditConfiguration()).OnChange(func() {
						tab := es.tab.Peek()
						a.update(func() {
							e.switchTab(tab)
							a.editorVer++
						})
					})
				})
			},
			actions: func() {
				ui.Button(L.ActionCancel()).Key("edit-cancel").OnClick(func() {
					a.update(func() { a.page, a.editor = pageNetwork, nil })
				})
				ui.Button(L.ActionSave()).Key("edit-save").Disabled(saveDisabled).OnClick(func() {
					a.saveEditor(false)
				})
				ui.PrimaryButton(L.ActionSaveApply()).Key("edit-apply").Disabled(saveDisabled).OnClick(func() {
					a.saveEditor(true)
				})
			},
		}
		a.pane(head, func() {
			ui.Show(func() bool { return es.err.Get() != "" }, func() {
				ui.Text(es.err).Style(style.FontSize(sizeSmall), style.TextColor(tok().bad), style.Padding(4, 24, 8, 24))
			})
			ui.Show(es.loaded, func() {
				ui.DynamicOn(es.tab.Get, func(tab int) {
					if tab == 1 {
						ui.Column().Key("edit-toml").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Padding(4, 24, 24, 24), style.Gap(10)).Children(func() {
							ui.Text(L.EditTomlHint()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
							editor.View(&e.raw).Style(style.Grow(1), style.Width(style.Fill), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(cardRadius))
						})
						return
					}
					pageColumn("edit-form", pageColumnW, func() {
						if e.tailscale {
							a.tsFormView(e)
							return
						}
						a.formView(e)
					})
				})
			}, func() {
				ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Spinner() })
			})
		})
	})
}

// formView is the projection of the document as rows: the network, its
// address, its connections, routing, the advanced flags (folded), and
// Delete network last. Lists of addresses take a text area under their
// row.
func (a *App) formView(e *configEditor) {
	sig := a.sig
	es := e.ensureSignals()
	busyFn := func() bool { return sig.busy.Get()["save-"+e.id] }
	var r rows
	field := func(key string, v *ui.Signal[string], dst *string, placeholder string, action bool) *ui.TextInputElement {
		in := ui.TextInput(v).Placeholder(placeholder).OnChange(func() { *dst = v.Peek() })
		in.Key(key).Style(style.Width(style.Fill), style.MinWidth(0))
		if action {
			in.Style(style.Grow(1), style.Basis(0))
		}
		return in
	}
	area := func(key string, v *ui.Signal[string], dst *string, placeholder string) {
		in := ui.TextArea(v).Placeholder(placeholder).OnChange(func() { *dst = v.Peek() })
		in.Key(key).Style(style.Width(style.Fill), style.MinHeight(64))
	}
	// On EasyTier mini, rows it does not run say so in the warning color.
	hint := func(about, onMini string) (string, style.Color) {
		if e.mini {
			return onMini, tok().warn
		}
		return about, style.Color{}
	}
	ui.Dynamic(func() {
		_ = sig.editorVer.Get()
		a.coreNotes(e)
	})
	r.Section("f-basic", L.EditSectionBasic(), nil, func(r *rows) {
		r.Field("f-name", iconTag, L.FieldDisplayName(), L.EditNameAbout(), func() {
			field("f-name-in", es.name, &e.name, "", false)
		})
		r.Field("f-netname", iconNetwork, L.FieldNetworkName(), L.FieldSecretHint(), func() {
			field("f-netname-in", es.netName, &e.netName, "", false)
		})
		r.Field("f-secret", iconKey, L.FieldNetworkSecret(), L.EditSecretAbout(), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4)).Children(func() {
				field("f-secret-in", es.secret, &e.secret, "", true).Password(func() bool {
					return !es.showSecret.Get()
				})
				ui.DynamicOn(es.showSecret.Get, func(show bool) {
					icon, label := iconEye, L.FieldShowSecret()
					if show {
						icon, label = iconEyeOff, L.ActionHide()
					}
					iconButton("f-secret-show", icon, label, nil, func() {
						next := !es.showSecret.Peek()
						e.showSecret = next
						es.showSecret.Set(next)
					})
				})
			})
		})
		r.Field("f-host", iconDevice, L.FieldHostname(), L.EditHostnameAbout(), func() {
			field("f-host-in", es.hostname, &e.hostname, a.str(L.FieldHostnamePlaceholder, L.PhoneFieldHostnamePlaceholder), false)
		})
		r.Field("f-instance", iconHash, L.FieldInstanceID(), L.FieldInstanceIDHint(), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4)).Children(func() {
				field("f-instance-in", es.instanceID, &e.instanceID, "", true)
				iconButton("f-instance-new", iconRefresh, L.ActionNewInstanceID(), nil, func() {
					id := configdoc.NewUUID()
					e.instanceID = id
					es.instanceID.Set(id)
				})
			})
		})
	})
	r.Section("f-address", L.EditSectionAddress(), nil, func(r *rows) {
		r.Row("f-dhcp", iconPin, L.FieldDHCP(), L.EditDHCPAbout(), func() {
			ui.Switch(es.dhcp, "").Key("f-dhcp-sw").Label(L.FieldDHCP()).OnChange(func() {
				e.dhcp = es.dhcp.Peek()
			})
		})
		r.Field("f-ipv4", iconPin, L.FieldIPv4(), L.EditIPv4About(), func() {
			field("f-ipv4-in", es.ipv4, &e.ipv4, "10.144.144.1/24", false).Disabled(es.dhcp)
		})
	})
	r.Section("f-connect", L.EditSectionConnect(), nil, func(r *rows) {
		about, col := hint(L.FieldPeersHint(), L.EditMiniSchemes())
		r.RowIn("f-peers", iconServer, L.FieldPeers(), about, col, nil)
		r.Block("f-peers-area", func() { area("f-peers-in", es.peers, &e.peers, "tcp://public.easytier.cn:11010") })
		about, col = hint(L.FieldListenersHint(), L.EditMiniSchemes())
		r.RowIn("f-listeners", iconEar, L.FieldListeners(), about, col, nil)
		r.Block("f-listeners-area", func() {
			area("f-listeners-in", es.listeners, &e.listeners, "tcp://0.0.0.0:11010\nudp://0.0.0.0:11010")
		})
		r.Row("f-device", iconDevice, L.SummaryDevice(), L.EditDeviceAbout(), func() {
			ui.Switch(es.device, "").Key("f-device-sw").Label(L.SummaryDevice()).OnChange(func() {
				e.noTun = !es.device.Peek()
			})
		})
		r.Row("f-relay", iconRoute, L.FieldRelayForOthers(), a.str(L.FieldRelayForOthersHint, L.PhoneFieldRelayForOthersHint), func() {
			ui.Switch(es.allowRelay, "").Key("f-relay-sw").Label(L.FieldRelayForOthers()).OnChange(func() {
				e.allowRelay = es.allowRelay.Peek()
			})
		})
	})
	r.Section("f-routing", L.EditSectionRouting(), nil, func(r *rows) {
		about, col := hint(L.FieldProxiesHint(), L.EditMiniNotRun())
		r.RowIn("f-proxies", iconRoute, L.FieldProxies(), about, col, nil)
		r.Block("f-proxies-area", func() { area("f-proxies-in", es.proxies, &e.proxies, "192.168.1.0/24") })
		about, col = hint(a.str(L.FieldExitNodesHint, L.PhoneFieldExitNodesHint), L.EditMiniNotRun())
		r.RowIn("f-exits", iconExit, L.FieldExitNodes(), about, col, nil)
		r.Block("f-exits-area", func() {
			area("f-exits-in", es.exits, &e.exits, "10.144.144.2")
			ui.Dynamic(func() {
				_ = es.exits.Get()
				_ = es.device.Get()
				_ = es.dhcp.Get()
				_ = es.ipv4.Get()
				if msg, msgCol := exitFormWarning(e, a.phoneLayout()); msg != "" {
					ui.Text(msg).Style(style.FontSize(sizeSmall), style.TextColor(msgCol))
				}
			})
		})
		if !e.mini {
			r.Row("f-exit-auto", iconGlobe, L.FieldExitAutoRoute(), L.FieldExitAutoRouteHint(), func() {
				ui.Switch(es.exitAutoRoute, "").Key("f-exit-auto-sw").Label(L.FieldExitAutoRoute()).Disabled(func() bool {
					return !es.device.Get()
				}).OnChange(func() {
					e.exitAutoRoute = es.exitAutoRoute.Peek()
				})
			})
		}
	})
	r.Section("f-advanced", L.EditSectionAdvanced(), func() {
		ui.Button(func() string {
			if es.advanced.Get() {
				return L.ActionHide()
			}
			return L.ActionShow()
		}).Key("adv-toggle").OnClick(func() {
			next := !es.advanced.Peek()
			e.advanced = next
			es.advanced.Set(next)
		})
	}, func(r *rows) {
		ui.Show(es.advanced, func() {
			subR := rows{Focus: r.Focus}
			for _, key := range advancedFlags {
				key := key
				if _, set := e.base.Flags[key]; key == "prefer_peer_relay" && !set && !configdoc.AtLeast27(e.release) {
					continue // the 2.6 core does not have it
				}
				sw := es.flags[key]
				label, h := flagLabel(key)
				col := style.Color{}
				if miniFlags[key] {
					h, col = hint(h, L.EditMiniNotRun())
				}
				subR.RowIn("flag-"+key, iconFlag, label, h, col, func() {
					ui.Switch(sw, "").Key("flag-sw-" + key).Label(label).OnChange(func() {
						e.flags[key] = sw.Peek()
					})
				})
			}
			subR.Field("f-dev", iconDevice, L.FieldDevName(), "", func() {
				field("f-dev-in", es.devName, &e.devName, "et0", false)
			})
			subR.Field("f-mtu", iconRuler, L.FieldMTU(), "", func() {
				field("f-mtu-in", es.mtu, &e.mtu, "1380", false)
			})
		}, func() {
			var subR rows
			subR.Row("f-adv-folded", iconFlag, L.EditAdvancedHint(), "", nil)
		})
	})
	a.coreSection(&r, e)
	r.Section("f-delete", L.EditSectionDelete(), nil, func(r *rows) {
		r.RowIn("f-delete-row", iconTrash, L.ActionDeleteNetwork(), L.EditDeleteAbout(), style.Palette.TextMuted, func() {
			ui.Button(L.ActionDeleteNetwork()).Key("f-delete-btn").Disabled(busyFn).OnClick(func() {
				a.confirmDelete(e.id, e.name)
			})
		})
	})
}

// exitFormWarning validates the editor's exit-node list and returns an
// inline error or warning sentence when applicable.
func exitFormWarning(e *configEditor, phone bool) (string, style.Color) {
	lines := splitLines(e.exits)
	if len(lines) == 0 {
		return "", style.Color{}
	}
	k := tok()
	addrs, err := configdoc.ParseExitNodes(lines)
	if err != nil {
		return L.EditExitBadIP(), k.bad
	}
	if e.noTun {
		if phone {
			return L.PhoneEditExitNoTunWarn(), k.warn
		}
		return L.EditExitNoTunWarn(), k.warn
	}
	if !e.dhcp && e.ipv4 != "" {
		self := shortIP(e.ipv4)
		for _, a := range addrs {
			if a.String() == self {
				if phone {
					return L.PhoneEditExitSelfWarn(), k.warn
				}
				return L.EditExitSelfWarn(), k.warn
			}
		}
	}
	return "", style.Color{}
}

// saveEditor saves the document (conflict-checked), renames when needed
// and, when asked, applies it.
func (a *App) saveEditor(apply bool) {
	a.mu.Lock()
	e := a.editor
	text, err := e.text()
	id, rev, name := e.id, e.baseRev, strings.TrimSpace(e.name)
	autoRoute, hasTabForm := e.exitAutoRoute, e.tab == 0
	n, _ := a.networkByID(id)
	a.mu.Unlock()
	if err != nil {
		a.update(func() { e.err = err.Error(); a.editorVer++ })
		return
	}
	c := a.client()
	if c == nil {
		a.showToast(msgNotConnected(), true)
		return
	}
	a.update(func() { a.busy["save-"+id] = true })
	go func() {
		defer a.update(func() { delete(a.busy, "save-"+id) })
		if name != "" && name != n.Name {
			if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestNetworkRename, Network: id, Name: name}); err != nil {
				a.update(func() { e.err = describeError(err); a.editorVer++ })
				return
			}
		}
		if hasTabForm && autoRoute != n.ExitAutoRoute {
			if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestExitAutoRoute, Network: id, AutoRoute: autoRoute}); err != nil {
				a.update(func() { e.err = describeError(err); a.editorVer++ })
				return
			}
		}
		resp, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestConfigSave, Network: id, Text: text, Expected: rev})
		if err != nil {
			a.update(func() {
				if localapi.CodeOf(err) == localapi.CodeConflict {
					e.err = L.EditConflict()
				} else {
					e.err = describeError(err)
				}
				a.editorVer++
			})
			return
		}
		a.update(func() { e.load(text, resp.Config.Revision); a.editorVer++ })
		if apply {
			if _, err := c.Do(a.ctx, localapi.Request{Type: localapi.RequestApply, Network: id}); err != nil {
				a.update(func() { e.err = describeError(err); a.editorVer++ })
				return
			}
		}
		a.update(func() {
			a.page, a.editor = pageNetwork, nil
			if apply {
				a.setToast(L.ToastApplied(), false)
			} else {
				a.setToast(L.ToastSaved(), false)
			}
		})
	}()
}

// createDialog adds a network: from a few fields, or by importing a file.
type createDialog struct {
	// engine is 0 for EasyTier, 1 for Tailscale (host its device name, tun
	// whether it is the computer's whole-computer network).
	engine                      int
	name, netName, secret, peer string
	host                        string
	noTun, allowRelay, tun      bool
	err                         string
	// progress says what a Tailscale network's creation is doing.
	progress string
	// doc is the document pasted or opened in the phone's Import a
	// configuration.
	doc string

	sig *createDialogSignals
}

type createDialogSignals struct {
	engine                      *ui.Signal[int]
	name, netName, secret, peer *ui.Signal[string]
	host                        *ui.Signal[string]
	device, allowRelay, tun     *ui.Signal[bool]
	err                         *ui.Signal[string]
	progress                    *ui.Signal[string]
	doc                         *ui.Signal[string]
}

// ensureSignals returns or initializes reactive signals for d's form fields.
func (d *createDialog) ensureSignals() *createDialogSignals {
	if d.sig != nil {
		return d.sig
	}
	d.sig = &createDialogSignals{
		engine:     ui.NewSignal(d.engine),
		name:       ui.NewSignal(d.name),
		netName:    ui.NewSignal(d.netName),
		secret:     ui.NewSignal(d.secret),
		peer:       ui.NewSignal(d.peer),
		host:       ui.NewSignal(d.host),
		device:     ui.NewSignal(!d.noTun),
		allowRelay: ui.NewSignal(d.allowRelay),
		tun:        ui.NewSignal(d.tun),
		err:        ui.NewSignal(d.err),
		progress:   ui.NewSignal(d.progress),
		doc:        ui.NewSignal(d.doc),
	}
	return d.sig
}

// syncToSignals pushes async progress/error/doc updates into d.sig.
func (d *createDialog) syncToSignals() {
	if d == nil || d.sig == nil {
		return
	}
	s := d.sig
	s.engine.Set(d.engine)
	s.name.Set(d.name)
	s.netName.Set(d.netName)
	s.secret.Set(d.secret)
	s.peer.Set(d.peer)
	s.host.Set(d.host)
	s.device.Set(!d.noTun)
	s.allowRelay.Set(d.allowRelay)
	s.tun.Set(d.tun)
	s.err.Set(d.err)
	s.progress.Set(d.progress)
	s.doc.Set(d.doc)
}

func (a *App) openCreate() {
	a.update(func() { a.createDlg = &createDialog{} })
}

// createDialogView is Add network (doc/en-us/gui.md, "Editing"): a dialog
// over the dimmed window, its fields as rows, then Import file…, Cancel
// and Create. The window's buttons stay over the dimming on Windows.
func (a *App) createDialogView() {
	sig := a.sig
	closeCreate := func() {
		a.update(func() { a.createDlg = nil })
	}
	size := ui.Current().Size()
	maxBody := func() float32 { return max(112, size.Get().Height-dialogTop-sheetBottom-sheetHeaderH-dialogFootH-2) }
	formDialogBase(sig.createOpen, closeCreate, func(back, panel ui.Element) {
		back.Style(style.Background(sheetScrim), style.Padding(dialogTop, gap, sheetBottom, gap), style.Align(style.Center), style.Justify(style.Start))
		panel.Style(style.Radius(paneRadius), style.Background(style.Palette.Background), style.Shadow(style.BoxShadow{Y: 10, Blur: 30, Color: sheetShadow}), style.Overflow(style.Clip))
		ui.DynamicOn(func() *createDialog {
			_ = sig.createVer.Get()
			a.mu.Lock()
			d := a.createDlg
			a.mu.Unlock()
			return d
		}, func(d *createDialog) {
			if d == nil {
				return
			}
			ds := d.ensureSignals()
			first := true
			ui.Watch(sig.createVer.Get, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				a.mu.Lock()
				d.syncToSignals()
				a.mu.Unlock()
			})
			busyFn := func() bool { return sig.busy.Get()["create"] }
			privFn := func() bool { return sig.conn.Get().info.Privileged }

			ui.Column().Key("create").Style(style.Width(func() float32 { return min(dialogW, size.Get().Width-2*gap) })).Children(func() {
				ui.Row().Key("create-head").Style(style.Height(sheetHeaderH), style.NoShrink(true), style.Padding(0, 12, 0, 20), style.Align(style.Center)).Children(func() {
					ui.Text(L.CreateTitle()).Style(style.FontSize(sizeHeading), style.FontWeight(style.Bold), style.Grow(1))
					iconButton("create-close", iconClose, L.ActionClose(), nil, closeCreate)
				})
				ui.Divider()
				ui.ScrollView().Key("create-scroll").Style(style.Width(style.Fill), style.MaxHeight(maxBody)).Children(func() {
					ui.Column().Key("create-body").Style(style.Width(style.Fill), style.Padding(16, 20, 6, 20)).Children(func() {
						ui.Segmented(ds.engine, "EasyTier", "Tailscale").FillEqually().Style(style.Width(style.Fill)).Key("create-engine").Label(L.CreateKind()).Disabled(busyFn).OnChange(func() {
							d.engine = ds.engine.Peek()
						})
						ui.Text(func() string {
							if ds.engine.Get() == 1 {
								return L.CreateTSAbout()
							}
							return L.CreateBody()
						}).Style(style.TextColor(style.Palette.TextMuted), style.Margin(12, 0, 0, 0))
						field := func(key string, v *ui.Signal[string], dst *string, placeholder string) *ui.TextInputElement {
							in := ui.TextInput(v).Placeholder(placeholder).OnChange(func() { *dst = v.Peek() })
							in.Key(key).Style(style.Width(style.Fill))
							return in
						}
						ui.Show(func() bool { return ds.engine.Get() == 1 }, func() {
							var r rows
							r.Section("create-ts", L.EditSectionBasic(), nil, func(r *rows) {
								r.Field("c-ts-name", nil, L.FieldDisplayName(), L.EditNameAbout(), func() {
									field("c-ts-name-in", ds.name, &d.name, L.CreateNamePlaceholder()).AutoFocus()
								})
								r.Field("c-ts-host", nil, L.FieldTSHostname(), L.FieldTSHostnameAbout(), func() {
									field("c-ts-host-in", ds.host, &d.host, L.FieldHostnamePlaceholder())
								})
								ui.Dynamic(func() {
									priv := privFn()
									about, col := L.CreateTSWholeAbout(), style.Color{}
									if !priv {
										about, col = L.CreateTSWholeNeedsHelper(), style.Palette.TextMuted
									}
									subR := rows{Count: 1}
									subR.RowIn("c-ts-tun", nil, L.TSWholeComputer(), about, col, func() {
										ui.Switch(ds.tun, "").Key("c-ts-tun-sw").Label(L.TSWholeComputer()).Disabled(!priv).OnChange(func() {
											d.tun = ds.tun.Peek()
										})
									})
								})
							})
							ui.Text(L.CreateTSDownload()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Margin(10, 4, 0, 4))
						}, func() {
							var r rows
							createEasyTierFields(&r, d, ds, field)
						})
						ui.Show(func() bool { return ds.progress.Get() != "" }, func() {
							ui.Row().Key("create-progress").Style(style.Gap(8), style.Align(style.Center), style.Margin(10, 4, 0, 4)).Children(func() {
								ui.Spinner()
								ui.Text(ds.progress).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
							})
						})
						ui.Show(func() bool { return ds.err.Get() != "" }, func() {
							ui.Text(ds.err).Style(style.FontSize(sizeSmall), style.TextColor(tok().bad), style.Margin(10, 4, 0, 4))
						})
					})
				})
				ui.Row().Key("create-foot").Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.Height(dialogFootH), style.Padding(0, 20)).Children(func() {
					ui.Show(func() bool { return ds.engine.Get() == 0 }, func() {
						ui.Button(L.ActionImport()).Key("c-import").Disabled(busyFn).OnClick(func() {
							a.importNetwork()
						})
					})
					ui.Spacer()
					ui.Button(L.ActionCancel()).Key("c-cancel").OnClick(closeCreate)
					ui.PrimaryButton(L.ActionCreate()).Key("c-create").Disabled(busyFn).Style(style.MinWidth(88)).OnClick(func() {
						a.createNetwork()
					})
				})
			})
		})
	})
	a.scrimWindowButtons("create-win", sig.createOpen)
}

// createEasyTierFields are Add network's rows for an EasyTier network.
func createEasyTierFields(r *rows, d *createDialog, ds *createDialogSignals, field func(string, *ui.Signal[string], *string, string) *ui.TextInputElement) {
	r.Section("create-fields", L.EditSectionBasic(), nil, func(r *rows) {
		r.Field("c-name", nil, L.FieldDisplayName(), L.EditNameAbout(), func() {
			field("c-name-in", ds.name, &d.name, L.CreateNamePlaceholder()).AutoFocus()
		})
		r.Field("c-net", nil, L.FieldNetworkName(), L.FieldSecretHint(), func() {
			field("c-net-in", ds.netName, &d.netName, "")
		})
		r.Field("c-secret", nil, L.FieldNetworkSecret(), L.EditSecretAbout(), func() {
			field("c-secret-in", ds.secret, &d.secret, "").Password(true)
		})
		r.Field("c-peer", nil, L.CreatePeer(), L.CreatePeerAbout(), func() {
			field("c-peer-in", ds.peer, &d.peer, "tcp://public.easytier.cn:11010")
		})
		open := ui.NewSignal(d.noTun || d.allowRelay)
		r.Block("c-options", func() {
			ui.Button(func() string {
				if open.Get() {
					return L.HideDeviceOptions()
				}
				return L.ShowDeviceOptions()
			}).Key("c-options-button").Expanded(open).OnClick(func() { open.Set(!open.Peek()) })
		})
		ui.Show(open, func() {
			sub := rows{Count: 1}
			sub.Row("c-device", nil, L.SummaryDevice(), L.EditDeviceAbout(), func() {
				ui.Switch(ds.device, "").Key("c-device-sw").Label(L.SummaryDevice()).OnChange(func() {
					d.noTun = !ds.device.Peek()
				})
			})
			sub.Row("c-relay", nil, L.FieldRelayForOthers(), L.FieldRelayForOthersHint(), func() {
				ui.Switch(ds.allowRelay, "").Key("c-relay-sw").Label(L.FieldRelayForOthers()).OnChange(func() {
					d.allowRelay = ds.allowRelay.Peek()
				})
			})
		})
	})
}

// createNetwork builds a document from the template and the fields.
func (a *App) createNetwork() {
	a.mu.Lock()
	d := *a.createDlg
	a.mu.Unlock()
	if d.engine == 1 {
		if strings.TrimSpace(d.name) == "" {
			a.update(func() { a.createDlg.err = L.CreateMissingName(); a.createVer++ })
			return
		}
		a.createTailscale(d)
		return
	}
	if strings.TrimSpace(d.name) == "" || strings.TrimSpace(d.netName) == "" {
		a.update(func() { a.createDlg.err = L.CreateMissing(); a.createVer++ })
		return
	}
	id := configdoc.NewUUID()
	v := configdoc.Values{NetworkName: &d.netName, NetworkSecret: &d.secret, InstanceName: &d.name, InstanceID: &id}
	if d.peer != "" {
		v.Peers = &[]configdoc.Peer{{URI: strings.TrimSpace(d.peer)}}
	}
	flags := map[string]bool{
		"disable_relay_data": !d.allowRelay,
	}
	if d.noTun {
		flags["no_tun"] = true
	}
	v.Flags = flags
	text, err := configdoc.ApplyValues(configdoc.Template(), v)
	if err != nil {
		a.update(func() { a.createDlg.err = err.Error(); a.createVer++ })
		return
	}
	a.submitCreate(d.name, text)
}

// importNetwork reads a TOML file chosen by the user.
func (a *App) importNetwork() {
	a.mu.Lock()
	w := a.window
	name := a.createDlg.name
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Title: L.ImportTitle(),
			Filters: []mygo.FileFilter{{Name: "EasyTier TOML", Extensions: []string{"toml"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		data, err := os.ReadFile(paths[0])
		if err != nil {
			a.update(func() { a.createDlg.err = err.Error(); a.createVer++ })
			return
		}
		if name == "" {
			name = strings.TrimSuffix(paths[0][strings.LastIndexAny(paths[0], `/\`)+1:], ".toml")
		}
		a.submitCreate(name, string(data))
	}()
}

// submitCreate creates an EasyTier network from a document and shows it
// (on a phone, full screen in place of Add network).
func (a *App) submitCreate(name, text string) {
	a.do("create", localapi.Request{Type: localapi.RequestNetworkCreate, Name: name, Text: text}, L.ToastCreated(), func(r *localapi.Response) {
		a.createDlg = nil
		a.phone.adding, a.phone.page = false, ""
		if len(r.Networks) > 0 {
			a.selected, a.page = r.Networks[len(r.Networks)-1].ID, pageNetwork
			a.phone.open = a.selected
		}
	})
}

// confirmDelete asks before deleting a network and its configuration (a
// Tailscale network's identity too, which the dialog says).
func (a *App) confirmDelete(id, name string) {
	a.mu.Lock()
	w := a.window
	n, _ := a.networkByID(id)
	a.mu.Unlock()
	body := L.DeleteConfirmBody()
	if isTailscale(n) {
		body = L.DeleteTSConfirmBody()
	}
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: w, Type: mygo.MessageWarning,
			Message: L.DeleteConfirmTitle(name), Detail: body,
			Buttons: []string{L.ActionDeleteNetwork(), L.ActionCancel()}, DefaultButton: 1, CancelButton: 1})
		if err != nil || res.Button != 0 {
			return
		}
		a.do("save-"+id, localapi.Request{Type: localapi.RequestNetworkDelete, Network: id}, L.ToastDeleted(), func(*localapi.Response) {
			a.page, a.editor, a.selected = pageNetwork, nil, ""
		})
	}()
}
