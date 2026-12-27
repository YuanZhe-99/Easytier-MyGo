package gui

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// peerView is the node list of one network as it shows now: the rows in
// order (orderPeers), each peer by its row's key, and how many offline
// nodes are hidden.
type peerView struct {
	n      localapi.NetworkStatus
	shape  peerListShape
	rows   []peerRow
	byKey  map[string]localapi.PeerInfo
	hidden int
}

// peerListShape is what the node list is: nothing (no such network),
// "Loading nodes…", or the list.
type peerListShape int

const (
	peerListNone peerListShape = iota
	peerListLoading
	peerListShown
)

// peerRow is what a peer's row is made of: its identity and whether it is
// expanded, which change rarely. What the row says — its path, latency,
// loss, address line, badges — is read live from the peerView, so that a
// new frame of peers leaves the row standing.
// Regression: the list was made anew with every frame (several a second)
// and the tooltips on it blinked.
type peerRow struct {
	key           string // as a.expanded keys it: network/hostname/address
	host, ip      string
	first, open   bool
	local, public bool
	tailscale     bool
}

// peerList shows the nodes of the network (local node first).
// Side effects: a row's context menu and copy button write to the clipboard
// and show a toast; clicking a peer with connections expands it.
// Notes: made once per network; rows are keyed by identity (ui.For) and
// change in place.
func (a *App) peerList(id string) {
	sig := a.sig
	view := ui.NewMemoFunc(func() peerView {
		n, ok := a.netStatusSig(id)
		if !ok {
			return peerView{}
		}
		_ = sig.detailsVer.Get()
		_ = sig.expandedVer.Get()
		pref := sig.prefs.Get()
		a.mu.Lock()
		d := a.details[id]
		var expanded map[string]bool
		if d != nil {
			expanded = make(map[string]bool, len(a.expanded))
			for ek, ev := range a.expanded {
				expanded[ek] = ev
			}
		}
		a.mu.Unlock()
		v := peerView{n: n, shape: peerListLoading}
		if d == nil || len(d.Peers) == 0 {
			return v
		}
		ts := isTailscale(n)
		peers, hidden := orderPeers(d.Peers, pref.PeerSort, pref.HideOffline, ts)
		v.shape, v.hidden = peerListShown, hidden
		v.byKey = make(map[string]localapi.PeerInfo, len(peers))
		for i, p := range peers {
			key := d.Status.ID + "/" + p.Hostname + "/" + p.IPv4
			v.byKey[key] = p
			v.rows = append(v.rows, peerRow{
				key: key, host: p.Name(), ip: shortIP(p.IPv4),
				first: i == 0, open: expanded[key],
				local: p.Local, public: p.PublicServer, tailscale: ts,
			})
		}
		return v
	}, nil)
	ui.DynamicOn(func() peerListShape { return view.Get().shape }, func(shape peerListShape) {
		switch shape {
		case peerListLoading:
			ui.Text(L.PeersLoading()).Style(style.TextColor(style.Palette.TextMuted))
			return
		case peerListNone:
			return
		}
		card().Style(style.Padding(4), style.Gap(0)).Children(func() {
			ui.For(func() []peerRow { return view.Get().rows }, func(r peerRow) string { return r.key }, func(r peerRow) {
				a.peerRowView(view, r)
			})
		})
		ui.Show(func() bool { return view.Get().hidden > 0 }, func() {
			ui.Text(func() string { return L.PeersOfflineHidden(view.Get().hidden) }).
				Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Margin(0, 4, 0, 4))
		})
	})
}

// peerRowView is one peer's row of the node list: its avatar, name and
// address line, what it shares and the computer it is, and at the end its
// exit-node badge, optional packet loss (>= 2%) and flush-right path chip
// (peerPathChip); under it, its connections while it is expanded.
func (a *App) peerRowView(view *ui.Memo[peerView], r peerRow) {
	c := ui.Current()
	k := tok()
	cur := func() localapi.PeerInfo { return view.Get().byKey[r.key] }
	network := func() localapi.NetworkStatus { return view.Get().n }
	name := friendlyName(r.host)
	copyText := func(s string) {
		c.WriteClipboard(s)
		a.update(func() { a.setToast(L.Copied(s), false) })
	}
	// A native menu can invoke its action outside the current view callback.
	copyID := func(id string) {
		if id != "" {
			c.WriteClipboard(id)
			a.update(func() { a.setToast(L.NodeIDCopied(), false) })
		}
	}
	if !r.first {
		ui.Divider()
	}
	row := ui.ButtonBase().Key("peer-" + r.key).Group().Style(style.Width(style.Fill)).Label(name)
	if name != r.host {
		row.Tooltip(r.host)
	}
	if !r.local {
		row.OnClick(func() {
			if len(ui.Untrack(cur).Conns) == 0 {
				return
			}
			a.update(func() {
				a.expanded[r.key] = !r.open
				a.expandedVer++
			})
		})
	}
	row.ContextMenu(func(m *ui.Menu) {
		p, n := ui.Untrack(cur), ui.Untrack(network)
		info := ui.Untrack(a.sig.conn.Get).info
		ex := n.ExitNode
		ip, dns := r.ip, peerDNSName(p, n)
		m.Item(L.PeerCopyIP()).Disabled(ip == "").OnClick(func() {
			copyText(ip)
		})
		if dns != "" {
			m.Item(L.PeerCopyDNS()).OnClick(func() {
				copyText(dns)
			})
		}
		m.Item(L.PeerCopyHostname()).OnClick(func() {
			copyText(p.Hostname)
		})
		if nid := peerNodeID(p, info); nid != "" {
			m.Item(L.PeerCopyNodeID()).OnClick(func() {
				copyID(nid)
			})
		}
		// A Tailscale peer is chosen by its node ID, and only when it
		// offers itself as an exit node.
		node := ip
		if p.NodeID != "" {
			node = p.NodeID
		}
		if !p.Local && !p.PublicServer && ip != "" && (p.NodeID == "" || p.ExitOption) {
			m.Separator()
			isExit := p.ExitNode || (ex != nil && slices.Contains(ex.Configured, ip))
			if isExit {
				m.Item(L.PeerClearExitNode()).OnClick(func() {
					a.setExitNodePeer(n.ID, "", "")
				})
			} else {
				m.Item(L.PeerSetExitNode()).OnClick(func() {
					a.setExitNodePeer(n.ID, node, name)
				})
			}
		}
	})
	row.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(12), style.Align(style.Center)).Children(func() {
			col := k.peer
			switch {
			case r.local:
				col = k.local
			case r.public:
				col = k.server
			}
			ui.Box().Style(style.Width(avatarSize), style.Height(avatarSize), style.NoShrink(true), style.Radius(avatarSize/2), style.Background(col.Alpha(0.14)), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				switch logo := vendorLogo(r.host); {
				case r.local:
					ui.Text("●").Style(style.TextColor(col), style.FontWeight(style.Bold))
				case logo != nil:
					w, h := logo.Size()
					lw := logoSize
					if h > w {
						lw = logoSize * w / h
					}
					ui.Icon(logo).Style(style.Width(lw), style.TextColor(col))
				default:
					ui.Text(avatarInitial(name)).Style(style.TextColor(col), style.FontWeight(style.Bold))
				}
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				title := name
				if r.local {
					title = name + "  (" + L.PeerThisDevice() + ")"
				}
				ui.Text(title).Style(style.FontWeight(style.Bold), style.SingleLine(true), style.Ellipsis("…"))
				ui.Row().Style(style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(func() string { return joinDot(peerSubLine(cur(), r, a.sig.prefs.Get().ShowPeerVersion)) }).
						Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0), style.Ellipsis("…"))
					if r.ip == "" {
						return
					}
					b := ui.ButtonBase().Key("copy-"+r.key).Label(L.PeerCopyIP()).Tooltip(L.PeerCopyIP()).Style(
						style.Padding(2), style.Radius(4),
						style.Opacity(0),
						style.GroupHover(style.Opacity(1)),
						style.GroupFocusWithin(style.Opacity(1)),
					).OnClick(func() {
						copyText(r.ip)
					})
					b.Children(func() {
						ui.Icon(iconCopy).Style(style.Width(copyIconSz), style.TextColor(style.Palette.TextMuted))
					})
				})
				ui.Show(func() bool { return len(cur().Subnets) > 0 }, func() {
					ui.Text(func() string { return L.PeerSubnets(strings.Join(cur().Subnets, ", ")) }).
						Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted)).Selectable()
				})
				ui.Show(func() bool {
					p := cur()
					if peerNodeID(p, a.sig.conn.Get().info) != "" {
						return true
					}
					return p.Computer != nil && len(peerServiceBadges(p.Computer.Services)) > 0
				}, func() {
					ui.Dynamic(func() {
						p := cur()
						nid := peerNodeID(p, a.sig.conn.Get().info)
						var badges []string
						if p.Computer != nil {
							badges = peerServiceBadges(p.Computer.Services)
						}
						if nid == "" && len(badges) == 0 {
							return
						}
						ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true), style.Margin(2, 0, 0, 0)).Children(func() {
							if nid != "" {
								idBtn := ui.ButtonBase().Key("copy-nid-"+r.key).Label(L.ActionCopyNodeID()).Tooltip(L.ActionCopyNodeID()).Style(
									style.Padding(1, 7), style.Radius(6),
									style.Background(tileBackground()),
									style.BorderWidth(1), style.BorderColor(style.Palette.Border),
									style.Hover(style.Background(style.Palette.SurfaceHover)),
								).OnClick(func() {
									copyID(nid)
								})
								idBtn.Children(func() {
									ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
										ui.Text(nid).Style(
											style.FontSize(sizeSmall), style.FontFeatures("tnum"),
											style.TextColor(style.Palette.TextMuted), style.NoWrap(true),
										)
										ui.Icon(iconCopy).Style(style.Width(11), style.Height(11), style.TextColor(style.Palette.TextMuted))
									})
								})
							}
							for _, svc := range badges {
								capsule(svc, style.Palette.Accent)
							}
						})
					})
				})
				ui.Show(func() bool { return sameComputerText(cur()) != "" }, func() {
					ui.Text(func() string { return sameComputerText(cur()) }).
						Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
				})
			})
			if r.local {
				ui.Show(func() bool { ex := network().ExitNode; return ex != nil && ex.ActingAsExit }, func() {
					capsule(L.PeerActingExitBadge(), k.local)
				})
				return
			}
			ui.DynamicOn(func() exitBadge { return peerExitBadge(cur(), network()) }, func(b exitBadge) {
				switch b {
				case exitBadgeActive:
					capsule(L.PeerExitNodeBadge(), k.good)
				case exitBadgeChosen:
					capsule(L.PeerExitNodeBadge(), k.warn)
				}
			})
			if r.tailscale {
				ui.Show(func() bool { p := cur(); return p.ExitOption && !p.ExitNode }, func() {
					capsule(L.PeerExitOffered(), style.Palette.TextMuted)
				})
			}
			if !r.tailscale {
				// Show packet loss (>= 2%) to the left of the path chip so the
				// trailing chip stays aligned with the right edge of every row
				// (including Acting as exit and Tailscale rows) and never shifts
				// as loss comes and goes.
				ui.Show(func() bool { return cur().LossRate >= 0.02 }, func() {
					ui.Text(func() string { return fmt.Sprintf("%.0f%%", cur().LossRate*100) }).Style(
						style.FontSize(sizeSmall), style.FontWeight(style.Bold), style.FontFeatures("tnum"),
						style.NoWrap(true), style.NoShrink(true),
						style.TextColor(func() style.Color { return lossColor(tok(), cur().LossRate) }),
					)
				})
			}
			peerPathChip(r.key, func() peerPath { return viewPeerPath(cur(), r.tailscale) }, !r.tailscale, func() bool {
				return a.pathBadgeLayout() == badgeStacked
			})
		})
	})
	if r.open {
		connDetails(cur)
	}
}

// peerSubLine is a peer row's address line: its address, then the tunnel,
// NAT type, and optional EasyTier version of an EasyTier peer (or the
// operating system of a tailnet's), "Public server" first for one.
func peerSubLine(p localapi.PeerInfo, r peerRow, showVersion bool) []string {
	sub := nonEmpty(r.ip, p.Tunnel, natLabel(p.NATType))
	if r.tailscale {
		sub = nonEmpty(r.ip, p.OS)
	} else if !r.local && showVersion {
		if ver := peerVersionLabel(p.Version); ver != "" {
			sub = append(sub, ver)
		}
	}
	if r.public {
		sub = append([]string{L.PeerPublicServer()}, sub...)
	}
	return sub
}

// peerVersionLabel formats an EasyTier peer version string for display,
// stripping trailing git commit hashes and build dates ("2.7.2-2d5d1c9e-20261223"
// -> "v2.7.2", "2.7.0-rc.1-8b7f1f01" -> "v2.7.0-rc.1").
func peerVersionLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, "-")
	kept := parts[:1]
	for _, part := range parts[1:] {
		if isCommitToken(part) {
			break
		}
		kept = append(kept, part)
	}
	out := strings.Join(kept, "-")
	if out == "" {
		return ""
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "v" + out
	}
	return out
}

// isCommitToken reports whether a dash-separated version suffix is a git commit
// hash or build-date stamp (7+ hex digits, optionally ending in "~").
func isCommitToken(s string) bool {
	s = strings.TrimSuffix(s, "~")
	if len(s) < 7 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// setShowPeerVersion toggles displaying remote EasyTier peer versions on peer
// rows and persists the preference in gui.json.
// Side effects: saves Prefs and updates live peer lists immediately.
func (a *App) setShowPeerVersion(show bool) {
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	if p.ShowPeerVersion == show {
		return
	}
	p.ShowPeerVersion = show
	a.setPrefs(p)
}

// peerNodeID returns the verified 4x4 formatted NodeID for peer p (using
// Info.NodeID for the local device row, or PeerComputer.NodeID for verified
// remote peers), or "" when unavailable.
func peerNodeID(p localapi.PeerInfo, info localapi.Info) string {
	if p.Local {
		if id := localapi.FormatNodeID(info.NodeID); id != "" {
			return id
		}
	}
	if p.Computer != nil {
		return localapi.FormatNodeID(p.Computer.NodeID)
	}
	return ""
}

// sameComputerText says that a peer is a computer recognized on other
// running networks ("" for none).
func sameComputerText(p localapi.PeerInfo) string {
	pc := p.Computer
	if pc == nil || len(pc.Others) == 0 {
		return ""
	}
	others := strings.Join(pc.Others, ", ")
	if pc.Balanced {
		return L.PeerSameComputerSpread(others)
	}
	return L.PeerSameComputer(others)
}

// exitBadge is a peer's exit-node badge: none, the exit node in use, or one
// chosen that does not carry the traffic now.
type exitBadge int

const (
	exitBadgeNone exitBadge = iota
	exitBadgeActive
	exitBadgeChosen
)

// peerExitBadge is peer p's exit-node badge on network n.
func peerExitBadge(p localapi.PeerInfo, n localapi.NetworkStatus) exitBadge {
	ex := n.ExitNode
	if !p.ExitNode && (ex == nil || ex.ActiveIP == "" || shortIP(p.IPv4) != ex.ActiveIP) {
		return exitBadgeNone
	}
	if ex != nil && ex.State == localapi.ExitNodeActive {
		return exitBadgeActive
	}
	return exitBadgeChosen
}

// peerPath is how this computer reaches a peer, as its path chip says it:
// the light (green direct, orange relayed, red offline, grey idle), a short
// word, the latency, and the tooltip's detail.
type peerPath struct {
	dot         style.Color
	word, delay string
	tip         string
}

// viewPeerPath works out peer p's path chip; ts: a tailnet's node, which
// reports no latency.
func viewPeerPath(p localapi.PeerInfo, ts bool) peerPath {
	k := tok()
	v := peerPath{delay: formatLatency(p.LatencyMS)}
	var detail string
	switch {
	case ts && p.Offline:
		v.dot, v.word, detail = k.bad, L.PeerOffline(), L.PeerPathOfflineHint()
	case p.Direct || p.Tunnel == "direct":
		v.dot, v.word, detail = k.good, L.PeerDirect(), L.PeerPathDirectHint()
	case ts && p.Tunnel == "peer-relay":
		v.dot, v.word, detail = k.warn, L.PeerPathRelay(), L.PeerPathPeerRelayHint()
	case ts && strings.HasPrefix(p.Tunnel, "derp-"):
		v.dot, v.word, detail = k.warn, L.PeerPathRelay(), L.PeerPathDERPHint(strings.TrimPrefix(p.Tunnel, "derp-"))
	case ts:
		v.dot, v.word, detail = k.muted, L.PeerPathIdle(), L.PeerPathIdleHint()
	default:
		v.dot, v.word, detail = k.warn, L.PeerPathRelay(), L.PeerPathRelayHint(max(p.Cost, 1))
	}
	lines := []string{detail}
	if !ts {
		lines = append(lines, L.PeerPathLatency(v.delay))
		if p.LossRate > 0 {
			lines = append(lines, L.PeerPathLoss(fmt.Sprintf("%.0f%%", p.LossRate*100)))
		}
		if ver := peerVersionLabel(p.Version); ver != "" {
			lines = append(lines, L.PeerPathVersion(ver))
		}
	}
	v.tip = strings.Join(lines, "\n")
	return v
}

// pathWords are every word a path chip may say, the room of its slot.
func pathWords() []string {
	return []string{L.PeerDirect(), L.PeerPathRelay(), L.PeerOffline(), L.PeerPathIdle()}
}

// latencyRoom is the widest formatLatency may say, the room of a latency's
// slot.
func latencyRoom() []string { return []string{"000.0 ms", "00.0 s", "–"} }

// pathBadgeLayout returns the user's preferred peer path badge layout:
// badgeInline (horizontal, default) or badgeStacked (two-line stacked).
// Notes: reads sig.prefs; call inside a reactive binding.
func (a *App) pathBadgeLayout() string {
	if a.sig.prefs.Get().PathBadge == badgeStacked {
		return badgeStacked
	}
	return badgeInline
}

// setPathBadgeLayout switches peer path badges between horizontal and stacked
// layouts and persists the choice in gui.json.
// Side effects: saves Prefs and updates live peer lists and Settings previews.
func (a *App) setPathBadgeLayout(layout string) {
	if layout != badgeStacked {
		layout = badgeInline
	}
	a.mu.Lock()
	p := a.prefs
	a.mu.Unlock()
	if p.PathBadge == layout || (p.PathBadge == "" && layout == badgeInline) {
		return
	}
	p.PathBadge = layout
	a.setPrefs(p)
}

// pathBadgeName returns the localized display name for a stored PathBadge value.
func pathBadgeName(layout string) string {
	if layout == badgeStacked {
		return L.PathBadgeStacked()
	}
	return L.PathBadgeInline()
}

// peerPathChip is how this computer reaches a peer: a capsule with a light
// — green direct, orange relayed, red offline — and a short word (Direct,
// Relay, Offline, Idle) paired with latency, either side by side (default
// horizontal layout) or stacked on two lines when stacked returns true.
// Both word and latency sit in fixed-width slots in neutral colors so nothing
// beside the chip shifts as values change. The tooltip details relay hops,
// DERP regions or peer relays, latency, and loss. A tailnet node reports no
// latency and shows the word alone.
// Notes: mounted once per row while the layout choice is unchanged; light,
// words, and tooltip update reactively in place without blinking tooltips.
func peerPathChip(key string, path func() peerPath, latency bool, stacked func() bool) {
	if !latency {
		ui.Row().Key("path-"+key).Style(
			style.Height(pathChipH1), style.Padding(0, 9), style.Gap(6), style.Align(style.Center), style.NoShrink(true),
			style.Radius(pathChipH1/2), style.BorderWidth(1), style.BorderColor(style.Palette.Border),
		).Label(func() string { return path().word }).Tooltip(func() string { return path().tip }).Children(func() {
			ui.Box().Style(style.Width(pathDot), style.Height(pathDot), style.Radius(pathDot/2), style.NoShrink(true),
				style.Background(func() style.Color { return path().dot }))
			textSlot(pathWords(), func() string { return path().word }, slot{}, style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
		})
		return
	}
	stackedFn := func() bool { return stacked != nil && stacked() }
	ui.DynamicOn(stackedFn, func(isStacked bool) {
		h := pathChipH1
		if isStacked {
			h = pathChipH
		}
		ui.Row().Key("path-"+key).Style(
			style.Height(h), style.Padding(0, 9), style.Gap(6), style.Align(style.Center), style.NoShrink(true),
			style.Radius(h/2), style.BorderWidth(1), style.BorderColor(style.Palette.Border),
		).Label(func() string {
			p := path()
			return p.word + " " + p.delay
		}).Tooltip(func() string { return path().tip }).Children(func() {
			ui.Box().Style(style.Width(pathDot), style.Height(pathDot), style.Radius(pathDot/2), style.NoShrink(true),
				style.Background(func() style.Color { return path().dot }))
			if isStacked {
				ui.Column().Children(func() {
					textSlot(pathWords(), func() string { return path().word }, slot{leading: pathLeading},
						style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
					textSlot(latencyRoom(), func() string { return path().delay }, slot{leading: pathLeading},
						style.FontSize(sizeSmall), style.FontWeight(style.Bold), style.FontFeatures("tnum"), style.TextColor(style.Palette.Text))
				})
				return
			}
			textSlot(pathWords(), func() string { return path().word }, slot{},
				style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
			textSlot(latencyRoom(), func() string { return path().delay }, slot{end: true},
				style.FontSize(sizeSmall), style.FontWeight(style.Bold), style.FontFeatures("tnum"), style.TextColor(style.Palette.Text))
		})
	})
}

// pathBadgePreviewChips renders live direct and relayed sample path chips so
// Settings can preview horizontal and stacked layouts interactively.
// Inputs: keyPrefix disambiguates element keys; stacked selects the layout
// reactively.
func pathBadgePreviewChips(keyPrefix string, stacked func() bool) {
	direct := localapi.PeerInfo{Direct: true, LatencyMS: 13.9}
	relayed := localapi.PeerInfo{Cost: 2, LatencyMS: 68.4}
	ui.Row().Key(keyPrefix).Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
		peerPathChip(keyPrefix+"-direct", func() peerPath { return viewPeerPath(direct, false) }, true, stacked)
		peerPathChip(keyPrefix+"-relay", func() peerPath { return viewPeerPath(relayed, false) }, true, stacked)
	})
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" && x != "–" {
			out = append(out, x)
		}
	}
	return out
}

// connDetails lists a peer's tunnel connections (shown when its row is
// expanded): their tunnel, addresses, traffic, loss and latency, the
// numbers in tabular figures and the latency in a slot of its own.
// Notes: made anew only as connections come or go; the numbers follow p.
func connDetails(p func() localapi.PeerInfo) {
	k := tok()
	ui.Column().Style(style.Padding(4, 60, 4, 60), style.Gap(6), style.Width(style.Fill)).Children(func() {
		ui.Text(func() string { return L.PeerConnections(len(p().Conns)) }).Style(style.FontSize(sizeSmall), style.FontWeight(style.Bold), style.TextColor(style.Palette.TextMuted))
		ui.DynamicOn(func() int { return len(p().Conns) }, func(count int) {
			for i := range count {
				cn := func() localapi.ConnInfo {
					if cs := p().Conns; i < len(cs) {
						return cs[i]
					}
					return localapi.ConnInfo{}
				}
				ui.Row().Key(fmt.Sprint("conn-", i)).Style(style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Box().Style(style.Padding(2, 8), style.Radius(999), style.Background(k.peer.Alpha(0.14))).Children(func() {
						ui.Text(func() string { return cn().Tunnel }).Style(style.FontSize(sizeSmall), style.TextColor(k.peer), style.FontWeight(style.Bold), style.NoWrap(true))
					})
					ui.Text(func() string { c := cn(); return c.Local + "  →  " + c.Remote }).Style(style.FontSize(sizeSmall), style.Grow(1), style.SingleLine(true)).Selectable()
					ui.Text(func() string {
						c := cn()
						return "↓ " + formatBytes(float64(c.RxBytes)) + "   ↑ " + formatBytes(float64(c.TxBytes))
					}).Style(style.FontSize(sizeSmall), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted), style.NoWrap(true))
					textSlot([]string{"100%"}, func() string { return fmt.Sprintf("%.0f%%", cn().LossRate*100) }, slot{end: true},
						style.FontSize(sizeSmall), style.FontFeatures("tnum"), style.TextColor(func() style.Color { return lossColor(tok(), cn().LossRate) }))
					textSlot(latencyRoom(), func() string { return formatLatency(cn().LatencyMS) }, slot{end: true},
						style.FontSize(sizeSmall), style.FontFeatures("tnum"), style.TextColor(style.Palette.Text))
				})
			}
		})
	})
}

// formatLatency renders a round trip in milliseconds with one decimal below
// a second, in seconds above (at most "00.0 s" below 100 s), so that it
// fits latencyRoom.
func formatLatency(ms float64) string {
	switch {
	case ms <= 0 || math.IsNaN(ms):
		return "–"
	case ms < 999.95:
		return fmt.Sprintf("%.1f ms", ms)
	case ms < 99950:
		return fmt.Sprintf("%.1f s", ms/1000)
	}
	return fmt.Sprintf("%.0f s", ms/1000)
}
