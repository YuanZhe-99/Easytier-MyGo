package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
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
// computer's exit node, Android's default relay-data & TUN socket projection,
// Desktop Independent no_tun smoltcp projection, Desktop Fusion Mode's
// userspace SOCKS5 bridge projection, and dynamic TCP whitelist merging for
// samehost (25880) and registered sibling app services.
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
	out, androidChanged, err := d.projectAndroidEasyTier(id, out)
	if err != nil {
		return text, false, err
	}
	out, desktopNoTUNChanged, err := d.projectDesktopNoTUN(id, out)
	if err != nil {
		return text, false, err
	}
	out, fusionChanged, err := d.projectFusionEasyTier(id, out)
	if err != nil {
		return text, false, err
	}
	out, wlChanged, err := d.projectTCPWhitelist(id, out)
	if err != nil {
		return text, false, err
	}
	if d.opts.Host == localapi.HostHelper {
		if p, perr := d.store.Get(id); perr == nil && p.EngineKind() != profiles.EngineTailscale {
			if serr := checkHelperSafety(out); serr != nil {
				return text, false, serr
			}
		}
	}
	return out, dnsChanged || exitChanged || relayChanged || androidChanged || desktopNoTUNChanged || fusionChanged || wlChanged, nil
}

// projectAndroidEasyTier ensures Android in-process EasyTier instances always
// run with flags.no_tun=false and flags.use_smoltcp=false in their started
// copy so libeasytier_ffi delivers all inbound packets (including TCP 25880
// and registered sibling app ports) through the SetTunFD packet socket into
// netmux and UserspaceStack/tun0, even when a profile was imported from a
// Desktop no_tun configuration. The saved document is never modified.
func (d *Daemon) projectAndroidEasyTier(id, text string) (string, bool, error) {
	if d.opts.Host != localapi.HostAndroid {
		return text, false, nil
	}
	p, err := d.store.Get(id)
	if err != nil || p.Mini || p.EngineKind() != profiles.EngineEasyTier {
		return text, false, nil
	}
	var raw struct {
		Flags struct {
			NoTun      *bool `toml:"no_tun"`
			UseSmoltcp *bool `toml:"use_smoltcp"`
		} `toml:"flags"`
	}
	if toml.Unmarshal([]byte(text), &raw) != nil {
		return text, false, nil
	}
	out := text
	changed := false
	if raw.Flags.NoTun != nil && *raw.Flags.NoTun {
		out, err = configdoc.SetBool(out, "flags.no_tun", false)
		if err != nil {
			return text, false, err
		}
		changed = true
	}
	if raw.Flags.UseSmoltcp != nil && *raw.Flags.UseSmoltcp {
		out, err = configdoc.SetBool(out, "flags.use_smoltcp", false)
		if err != nil {
			return text, false, err
		}
		changed = true
	}
	return out, changed, nil
}

// projectDesktopNoTUN ensures Desktop Independent Mode EasyTier profiles with
// flags.no_tun=true enable flags.use_smoltcp=true in their started copy so
// inbound TCP connections (including port 25880 and registered sibling app
// ports) forward cleanly to 127.0.0.1:<port> without requiring a TUN device.
func (d *Daemon) projectDesktopNoTUN(id, text string) (string, bool, error) {
	if d.opts.Host == localapi.HostAndroid || d.isFusion() {
		return text, false, nil
	}
	p, err := d.store.Get(id)
	if err != nil || p.Mini || p.EngineKind() != profiles.EngineEasyTier {
		return text, false, nil
	}
	var raw struct {
		Flags struct {
			NoTun      *bool `toml:"no_tun"`
			UseSmoltcp *bool `toml:"use_smoltcp"`
		} `toml:"flags"`
	}
	if toml.Unmarshal([]byte(text), &raw) != nil {
		return text, false, nil
	}
	if raw.Flags.NoTun == nil || !*raw.Flags.NoTun {
		return text, false, nil
	}
	if raw.Flags.UseSmoltcp != nil && *raw.Flags.UseSmoltcp {
		return text, false, nil
	}
	out, err := configdoc.SetBool(text, "flags.use_smoltcp", true)
	if err != nil {
		return text, false, err
	}
	return out, out != text, nil
}

// projectTCPWhitelist merges samehost (TCP 25880) and currently registered
// dynamic TCP sibling app ports into an explicitly configured non-empty
// tcp_whitelist on the started copy. When tcp_whitelist is unset or empty,
// EasyTier already allows all TCP ports so the document is left untouched.
func (d *Daemon) projectTCPWhitelist(id, text string) (string, bool, error) {
	p, err := d.store.Get(id)
	if err != nil || p.Mini || p.EngineKind() != profiles.EngineEasyTier {
		return text, false, nil
	}
	var raw struct {
		TCPWhitelist []string `toml:"tcp_whitelist"`
	}
	if toml.Unmarshal([]byte(text), &raw) != nil || len(raw.TCPWhitelist) == 0 {
		return text, false, nil
	}
	needed := []uint16{samehost.Port}
	for _, svc := range d.localServices() {
		if svc.Port == 0 || svc.Port == samehost.Port {
			continue
		}
		tcpOK := len(svc.Protos) == 0
		for _, pr := range svc.Protos {
			if strings.EqualFold(strings.TrimSpace(pr), "tcp") {
				tcpOK = true
				break
			}
		}
		if tcpOK && !slices.Contains(needed, svc.Port) {
			needed = append(needed, svc.Port)
		}
	}
	merged := slices.Clone(raw.TCPWhitelist)
	changed := false
	for _, port := range needed {
		if tcpWhitelistCovers(merged, port) {
			continue
		}
		merged = append(merged, strconv.Itoa(int(port)))
		changed = true
	}
	if !changed {
		return text, false, nil
	}
	out, err := configdoc.SetStringArray(text, "tcp_whitelist", merged)
	if err != nil {
		return text, false, err
	}
	return out, out != text, nil
}

// tcpWhitelistCovers reports whether an EasyTier tcp_whitelist entry slice
// already covers port (exact port string or "start-end" inclusive range).
func tcpWhitelistCovers(entries []string, port uint16) bool {
	p := int(port)
	for _, raw := range entries {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if a, b, ok := strings.Cut(s, "-"); ok {
			lo, err1 := strconv.Atoi(strings.TrimSpace(a))
			hi, err2 := strconv.Atoi(strings.TrimSpace(b))
			if err1 == nil && err2 == nil && p >= lo && p <= hi {
				return true
			}
			continue
		}
		if v, err := strconv.Atoi(s); err == nil && v == p {
			return true
		}
	}
	return false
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

// projectExit gives an EasyTier network's started copy the computer's global
// exit node or, in Fusion mode, a DNS-only exit node: the chosen network
// keeps its document's exit_nodes (or gets the chosen peer), every other
// network runs without exit_nodes. The document is never changed.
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
	if node, _, active := d.engineExitFor(id); active {
		if node == "" {
			want = sum.ExitNodes
		} else {
			want = []string{node}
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
			cs = d.modeTailscaleExits(p, st, e)
		} else {
			cs = d.modeEasyTierExits(p, st, e)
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

// goos returns the operating system name for runtime checks and unit tests.
func (d *Daemon) goos() string {
	if d.targetOS != "" {
		return d.targetOS
	}
	return runtime.GOOS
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
	if d.dns != nil {
		if err := d.checkDNSExitConflicts(ch, d.dns.Settings()); err != nil {
			return nil, err
		}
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
			node, allowLAN, _ := d.engineExitFor(it.id)
			if err := it.e.w.SetExitNode(ctx, node, allowLAN); err != nil {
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
	d.fusion.mu.Lock()
	mux := d.fusion.mux
	d.fusion.mu.Unlock()
	if mux != nil {
		mux.SetExit(ch.Network)
	}
	d.syncFusionExit()
	if d.dns != nil {
		d.dns.NotifyNetworkChange()
	}
	d.notify()
}

// tailscaleExit is a Tailscale network's exit node at start (global exit or,
// in Fusion / Android / userspace-SOCKS5 mode, a DNS-only exit node).
// Notes: on macOS in Independent TUN mode, never pass an exit node to
// standalone tailscaled TUN because its userspaceBSDRouter breaks en0's
// default/LAN routes.
func (d *Daemon) tailscaleExit(id string) (node string, allowLAN bool) {
	if !d.isFusion() && d.goos() == "darwin" && !d.canCarryDNSOnlyExit(id) {
		return "", false
	}
	node, allowLAN, _ = d.engineExitFor(id)
	return node, allowLAN
}
