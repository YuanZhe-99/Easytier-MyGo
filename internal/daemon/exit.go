package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// exitState is the computer's one exit node (PLAN.md D7).
type exitState struct {
	mu     sync.Mutex
	choice localapi.ExitChoice
	notice string
}

// exitFile is <state>/exit.json.
type exitFile struct {
	Choice localapi.ExitChoice `json:"choice"`
	// Notice is why an earlier exit node was not carried over.
	Notice string `json:"notice,omitempty"`
}

func (d *Daemon) exitPath() string { return filepath.Join(d.opts.StateDir, "exit.json") }

// loadExit reads the computer's exit node, creating exit.json from the
// documents the first time, and lets only its network own exit routes.
// Side effects: may write exit.json.
func (d *Daemon) loadExit() {
	d.exitLease.allowed = func(id string) bool { return d.exitChoice().Network == id }
	var f exitFile
	ok, err := fsutil.ReadJSON(d.exitPath(), &f)
	if err != nil {
		d.opts.Logf("exit.json: %v", err)
	}
	if !ok {
		f = d.migrateExit()
		if err := fsutil.WriteJSON(d.exitPath(), f); err != nil {
			d.opts.Logf("exit.json: %v", err)
		}
	}
	d.exit.mu.Lock()
	d.exit.choice, d.exit.notice = f.Choice, f.Notice
	d.exit.mu.Unlock()
}

// migrateExit turns the exit nodes the documents named before 0.4.0 into
// the computer's choice: exactly one EasyTier network with exit_nodes and
// automatic routing keeps its list; several are left for the user to
// choose between (their documents stay as they are).
func (d *Daemon) migrateExit() exitFile {
	var ids, names []string
	for _, p := range d.store.List() {
		if p.EngineKind() != profiles.EngineEasyTier || p.Mini || p.ExitAutoRouteOff {
			continue
		}
		text, _, err := d.store.Config(p.ID)
		if err != nil {
			continue
		}
		if sum, err := configdoc.Parse(text); err == nil && len(sum.ExitNodes) > 0 {
			ids, names = append(ids, p.ID), append(names, p.Name)
		}
	}
	switch len(ids) {
	case 0:
		return exitFile{}
	case 1:
		return exitFile{Choice: localapi.ExitChoice{Network: ids[0]}}
	}
	return exitFile{Notice: "several networks name exit nodes (" + strings.Join(names, ", ") +
		"); this computer uses one exit node at a time, so choose it again"}
}

// exitChoice is the computer's exit node.
func (d *Daemon) exitChoice() localapi.ExitChoice {
	d.exit.mu.Lock()
	defer d.exit.mu.Unlock()
	return d.exit.choice
}

// project is the copy a core starts with: MyGo DNS's change, the
// computer's exit node, and Android's default relay-data protection.
func (d *Daemon) project(id, text string) (string, bool, error) {
	out, dnsChanged, err := d.projectDNS(text)
	if err != nil {
		return text, false, err
	}
	out, exitChanged, err := d.projectExit(id, out)
	if err != nil {
		return text, false, err
	}
	out, relayChanged, err := d.projectRelay(id, out)
	if err != nil {
		return text, false, err
	}
	return out, dnsChanged || exitChanged || relayChanged, nil
}

// projectRelay disables data relaying in an Android EasyTier network's started
// copy unless the document explicitly sets flags.disable_relay_data = false.
// Inputs: id is the network ID; text is the projected TOML document.
// Returns: the rewritten TOML text, whether any fields were changed, and any edit error.
// Notes: when relay_network_whitelist is unset, it also sets "" so foreign-network forwarding stays off; the saved document never changes.
func (d *Daemon) projectRelay(id, text string) (string, bool, error) {
	p, err := d.store.Get(id)
	if err != nil || p.Mini || p.EngineKind() != profiles.EngineEasyTier || d.opts.Host != localapi.HostAndroid {
		return text, false, nil
	}
	sum, err := configdoc.Parse(text)
	if err != nil {
		return text, false, nil
	}
	if sum.DisableRelayData != nil && !*sum.DisableRelayData {
		return text, false, nil
	}
	out := text
	changed := false
	if sum.DisableRelayData == nil {
		out, err = configdoc.SetBool(out, "flags.disable_relay_data", true)
		if err != nil {
			return text, false, err
		}
		changed = true
	}
	if !sum.HasRelayWhitelist {
		out, err = configdoc.SetString(out, "flags.relay_network_whitelist", "")
		if err != nil {
			return text, false, err
		}
		changed = true
	}
	return out, changed, nil
}

// projectExit gives an EasyTier network's started copy the computer's exit
// node: the chosen network keeps its document's exit_nodes (or gets the
// chosen peer), every other network runs without exit_nodes. The document
// is never changed.
func (d *Daemon) projectExit(id, text string) (string, bool, error) {
	p, err := d.store.Get(id)
	if err != nil || p.Mini || p.EngineKind() != profiles.EngineEasyTier {
		return text, false, nil
	}
	sum, err := configdoc.Parse(text)
	if err != nil {
		return text, false, nil
	}
	var want []string
	if ch := d.exitChoice(); ch.Network == id {
		if ch.Node == "" {
			want = sum.ExitNodes
		} else {
			want = []string{ch.Node}
		}
	}
	if slices.Equal(want, sum.ExitNodes) {
		return text, false, nil
	}
	out, err := configdoc.SetStringArray(text, "exit_nodes", want)
	if err != nil {
		return text, false, err
	}
	return out, true, nil
}

// runningText is the document of the revision a network runs.
func (d *Daemon) runningText(id, rev string) string {
	if path, ok := d.store.FrozenPath(id, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	text, _, _ := d.store.Config(id)
	return text
}

// exitPage lists the computer's exit node and every candidate of every
// running network (PLAN.md D7): Tailscale nodes that offer themselves
// (only the TUN network's can carry this computer's traffic), EasyTier
// peers (capability unknown; the exit test tells) and each EasyTier
// document's exit_nodes as one failover entry.
func (d *Daemon) exitPage() *localapi.ExitPage {
	d.exit.mu.Lock()
	page := &localapi.ExitPage{Choice: d.exit.choice, Notice: d.exit.notice}
	d.exit.mu.Unlock()
	for _, p := range d.store.List() {
		d.mu.Lock()
		e := d.workers[p.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if !st.Run || st.State == localapi.StateStopped {
			continue
		}
		var cs []localapi.ExitCandidate
		if p.EngineKind() == profiles.EngineTailscale {
			cs = d.tailscaleExits(p, st, e)
		} else {
			cs = d.easyTierExits(p, st, e)
		}
		for i := range cs {
			c := &cs[i]
			c.Network, c.NetworkName, c.Engine = p.ID, p.Name, string(p.EngineKind())
			c.Chosen = page.Choice.Network == p.ID && page.Choice.Node == c.Node
			c.Active = c.Chosen && st.ExitNode != nil && st.ExitNode.State == localapi.ExitNodeActive
		}
		page.Candidates = append(page.Candidates, cs...)
	}
	return page
}

func (d *Daemon) tailscaleExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	if st.Tailscale == nil || st.Tailscale.State != "Running" {
		return nil
	}
	tun := d.tsMode(p.ID, st.Applied) == tsdoc.ModeTUN
	var out []localapi.ExitCandidate
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || !peer.ExitOption || peer.NodeID == "" {
			continue
		}
		c := localapi.ExitCandidate{Node: peer.NodeID, Hostname: peer.Hostname, Addr: peer.IPv4, Online: !peer.Offline,
			Capability: "offered", Selectable: tun}
		if !tun {
			c.Reason = "proxy-only"
		}
		out = append(out, c)
	}
	return out
}

func (d *Daemon) easyTierExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	sum, err := configdoc.Parse(d.runningText(p.ID, st.Applied))
	if err != nil {
		return nil
	}
	reason := ""
	switch {
	case p.Mini:
		reason = "mini"
	case sum.NoTun:
		reason = "no-tun"
	}
	online := map[string]bool{}
	var peers []localapi.ExitCandidate
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || peer.PublicServer {
			continue
		}
		ip := peer.IPv4
		if pfx, err := netip.ParsePrefix(ip); err == nil {
			ip = pfx.Addr().String()
		}
		if _, err := netip.ParseAddr(ip); err != nil {
			continue
		}
		online[ip] = true
		peers = append(peers, localapi.ExitCandidate{Node: ip, Hostname: peer.Hostname, Addr: ip, Online: true,
			Capability: "unknown", Selectable: reason == "", Reason: reason})
	}
	var out []localapi.ExitCandidate
	if len(sum.ExitNodes) > 0 {
		list := localapi.ExitCandidate{Node: "", Hostname: strings.Join(sum.ExitNodes, ", "), Capability: "list",
			Selectable: reason == "", Reason: reason}
		for _, ip := range sum.ExitNodes {
			list.Online = list.Online || online[ip]
		}
		out = append(out, list)
	}
	return append(out, peers...)
}

var errNotExit = errors.New("not an exit node this computer can use now")

// setExit makes ch the computer's exit node (Network "": none).
// Side effects: writes exit.json; Tailscale networks get the choice (or
// lose it) at once; the EasyTier networks it concerns restart, so their
// started copies gain or lose exit_nodes.
func (d *Daemon) setExit(ctx context.Context, ch localapi.ExitChoice) (*localapi.ExitPage, error) {
	if ch.Network != "" {
		page := d.exitPage()
		i := slices.IndexFunc(page.Candidates, func(c localapi.ExitCandidate) bool {
			return c.Network == ch.Network && c.Node == ch.Node
		})
		if i < 0 {
			return nil, errNotExit
		}
		c := page.Candidates[i]
		if !c.Selectable {
			return nil, fmt.Errorf("%w (%s)", errNotExit, c.Reason)
		}
		ch.Name = c.Hostname
		if c.Engine != string(profiles.EngineTailscale) {
			ch.AllowLAN = false
		}
	} else {
		ch = localapi.ExitChoice{}
	}
	d.exit.mu.Lock()
	old := d.exit.choice
	d.exit.choice, d.exit.notice = ch, ""
	d.exit.mu.Unlock()
	if err := fsutil.WriteJSON(d.exitPath(), exitFile{Choice: ch}); err != nil {
		return nil, err
	}
	d.applyExit(ctx, old, ch)
	return d.exitPage(), nil
}

// applyExit carries a new choice to the running networks.
func (d *Daemon) applyExit(ctx context.Context, old, ch localapi.ExitChoice) {
	d.mu.Lock()
	type item struct {
		id string
		e  *workerEntry
	}
	var items []item
	for id, e := range d.workers {
		items = append(items, item{id, e})
	}
	d.mu.Unlock()
	for _, it := range items {
		switch {
		case it.e.engine == profiles.EngineTailscale:
			node := ""
			if ch.Network == it.id {
				node = ch.Node
			}
			if err := it.e.w.SetExitNode(ctx, node, ch.AllowLAN); err != nil {
				d.opts.Logf("network %s: exit node: %v", it.id, err)
			}
			it.e.w.Refresh()
		case !it.e.mini && (it.id == old.Network || it.id == ch.Network) && old != ch:
			// The started copy changes: restart (no-op when stopped).
			if err := it.e.w.Restart(ctx); err != nil {
				d.opts.Logf("network %s: restart for the exit node: %v", it.id, err)
			}
		}
	}
	d.notify()
}

// tailscaleExit is a Tailscale network's part of the choice at start.
func (d *Daemon) tailscaleExit(id string) (node string, allowLAN bool) {
	if ch := d.exitChoice(); ch.Network == id {
		return ch.Node, ch.AllowLAN
	}
	return "", false
}
