package daemon

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// dnsDoc is what MyGo DNS needs from a running revision's document.
type dnsDoc struct {
	rev        string
	legacyZone string // the document's MagicDNS zone ("" when off)
	noTUN      bool
}

// dnsCache keeps the parsed running revision per network, so feeding the
// registry every check round does not re-read documents.
type dnsCache struct {
	mu   sync.Mutex
	docs map[string]dnsDoc
}

// openDNS creates the DNS manager in <state>/dns. Only the privileged
// helper routes this computer's DNS; a daemon without privileges keeps
// the names (for diagnostics) but changes nothing on the system.
func (d *Daemon) openDNS() {
	dir := filepath.Join(d.opts.StateDir, "dns")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		d.opts.Logf("dns: %v", err)
	}
	var sys dnsmanager.System
	var sysUpstreams func() []netip.AddrPort
	switch {
	case d.opts.Host == localapi.HostHelper && d.opts.Privileged:
		sys = d.opts.DNSSystem
		if sys == nil {
			sys = dnsmanager.DefaultSystem()
		}
	case d.opts.Host == localapi.HostAndroid:
		// The app's VPN carries the phone's DNS while a network runs.
		sys = d.opts.DNSSystem
	default:
		// No privileges mode never changes OS DNS, but still reads this
		// computer's live DNS servers read-only for Fusion proxy and Look up.
		if d.opts.DNSSystem != nil {
			sysUpstreams = d.opts.DNSSystem.Upstreams
		} else {
			sysUpstreams = dnsmanager.DefaultUpstreams
		}
	}
	d.migrateDNSLabels()
	d.dnsDocs.docs = map[string]dnsDoc{}
	d.dns = dnsmanager.New(dnsmanager.Options{
		Dir:             dir,
		System:          sys,
		SystemUpstreams: sysUpstreams,
		DirectDial:      d.dnsDirectDial,
		ExitDial:        daemonDNSExitDialer{d: d},
		ExitCandidates:  d.dnsExitCandidates,
		UpstreamState:   d.dnsUpstreamState,
		Logf:            d.opts.Logf,
		Instance:        d.tsResolver,
	})
	if sz, ok := d.opts.Tun.(standbyDNS); ok {
		sz.SetDNSOff(d.dns.Status().Settings.Off)
	}
	d.dns.Registry().OnChange(d.notify)
}

type standbyDNS interface {
	SetZones(id string, zones []string)
	NotifyDNSReady(id string)
	SetDNSOff(off bool)
}

func (d *Daemon) invalidateDoc(id string) {
	d.docMu.Lock()
	delete(d.docMeta, id)
	d.docMu.Unlock()
}

func (d *Daemon) cachedDoc(p profiles.Profile) (docSummary, bool) {
	d.docMu.Lock()
	sum, ok := d.docMeta[p.ID]
	d.docMu.Unlock()
	if ok {
		return sum, true
	}
	text, entry, err := d.store.Config(p.ID)
	if err != nil {
		return docSummary{}, false
	}
	sum = docSummary{rev: entry.Revision}
	if p.EngineKind() == profiles.EngineTailscale {
		if st, err := tsdoc.Parse(text); err == nil {
			sum.noTUN = st.Mode != tsdoc.ModeTUN
		}
	} else if parsed, err := configdoc.Parse(text); err == nil {
		sum.networkName, sum.noTUN, sum.disableRelayData, sum.magicDNSZone = parsed.NetworkName, parsed.NoTun, parsed.DisableRelayData, parsed.MagicDNSZone
	}
	d.docMu.Lock()
	if d.docMeta == nil {
		d.docMeta = map[string]docSummary{}
	}
	d.docMeta[p.ID] = sum
	d.docMu.Unlock()
	return sum, true
}

// nameLabel is the label a network's name gives it ("network" when the
// name has nothing usable).
func nameLabel(name string) string {
	if l := dnsmanager.Label(name); l != "" {
		return l
	}
	return "network"
}

// dnsLabels is every network's label in MyGo DNS. A label the user set is
// kept as it is; the others follow the network's name, unique among the
// networks (home, home-2, … in creation order).
// Returns: labels by network ID, and which of them follow the name.
func (d *Daemon) dnsLabels() (labels map[string]string, auto map[string]bool) {
	list := d.store.List()
	labels, auto = map[string]string{}, map[string]bool{}
	taken := map[string]bool{}
	for _, p := range list {
		if p.DNSLabel != "" {
			labels[p.ID], taken[p.DNSLabel] = p.DNSLabel, true
		}
	}
	for _, p := range list {
		if p.DNSLabel != "" {
			continue
		}
		base := nameLabel(p.Name)
		label := base
		for n := 2; taken[label]; n++ {
			suffix := fmt.Sprintf("-%d", n)
			label = strings.TrimRight(base[:min(len(base), 63-len(suffix))], "-") + suffix
		}
		labels[p.ID], auto[p.ID], taken[label] = label, true, true
	}
	return labels, auto
}

// dnsLabel is one network's label in MyGo DNS ("" when it does not exist).
func (d *Daemon) dnsLabel(id string) string {
	labels, _ := d.dnsLabels()
	return labels[id]
}

// migrateDNSLabels turns the labels 0.3.5 stored for every network back
// into labels that follow the name, when they are what the name gives
// (home, or home-2 for a second network of that name). A label that
// differs from the name was set by the user and stays.
func (d *Daemon) migrateDNSLabels() {
	for _, p := range d.store.List() {
		if p.DNSLabel == "" {
			continue
		}
		base := nameLabel(p.Name)
		rest, ok := strings.CutPrefix(p.DNSLabel, strings.TrimRight(base, "-"))
		if !ok {
			continue
		}
		if rest != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(rest, "-"))
			if !strings.HasPrefix(rest, "-") || err != nil || n < 2 {
				continue
			}
		}
		if _, err := d.store.SetDNSLabel(p.ID, ""); err != nil {
			d.opts.Logf("network %s: dns label: %v", p.ID, err)
		}
	}
}

// dnsFeed hands one network's current nodes to the registry, or removes
// the network while it is not running (names never outlive their evidence).
func (d *Daemon) dnsFeed(id string) {
	if d.dns == nil {
		return
	}
	reg := d.dns.Registry()
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e == nil {
		reg.Remove(id)
		return
	}
	st := e.w.Status()
	if st.State != localapi.StateConnected {
		e.dnsReady.Store(false)
	}
	switch st.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
	case localapi.StateStandby, localapi.StateStarting:
		reg.Remove(id)
		return
	default:
		reg.Remove(id)
		if sz, ok := d.opts.Tun.(standbyDNS); ok {
			sz.SetZones(id, nil)
		}
		return
	}
	p, err := d.store.Get(id)
	if err != nil {
		e.dnsReady.Store(false)
		reg.Remove(id)
		return
	}
	labels, auto := d.dnsLabels()
	if p.EngineKind() == profiles.EngineTailscale {
		if src, ok := d.tailnetSource(e, st, p, labels[id], auto[id]); ok {
			d.publishDNS(e, src, st.State == localapi.StateConnected)
		} else {
			e.dnsReady.Store(false)
			reg.Remove(id)
		}
		return
	}
	doc := d.runningDoc(id, st.Applied)
	noTUN := doc.noTUN
	if d.isFusion() {
		noTUN = (!d.opts.Privileged && d.opts.Host != localapi.HostAndroid) || (p.Mini && d.opts.Host != localapi.HostAndroid)
	}
	src := dnsmanager.Source{Network: id, Title: p.Name, Label: labels[id], LabelAuto: auto[id], NoTUN: noTUN}
	if d.dns.Replaces() {
		src.LegacyZone = doc.legacyZone
	}
	if pfx, err := netip.ParsePrefix(st.VirtualIPv4); err == nil {
		src.Prefixes = []netip.Prefix{pfx.Masked()}
	}
	for _, peer := range e.w.Detail().Peers {
		if peer.PublicServer {
			continue
		}
		h := dnsmanager.Host{Name: peer.Hostname, Self: peer.Local}
		if pfx, err := netip.ParsePrefix(peer.IPv4); err == nil {
			h.IPv4 = pfx.Addr()
		} else if a, err := netip.ParseAddr(peer.IPv4); err == nil {
			h.IPv4 = a
		}
		if a, err := netip.ParseAddr(peer.IPv6); err == nil && d.opts.Host != localapi.HostAndroid {
			h.IPv6 = a
		}
		if h.IPv4.IsValid() || h.IPv6.IsValid() {
			src.Hosts = append(src.Hosts, h)
		}
	}
	d.publishDNS(e, src, st.State == localapi.StateConnected && hasRemoteHost(src.Hosts))
}

// publishDNS signals the first ready state after wake and subsequent record changes.
func (d *Daemon) publishDNS(e *workerEntry, src dnsmanager.Source, ready bool) {
	changed := d.dns.Registry().Set(src)
	if sz, ok := d.opts.Tun.(standbyDNS); ok {
		wasReady := e.dnsReady.Swap(ready)
		if changed || ready != wasReady {
			sz.SetZones(src.Network, sourceZones(src))
		}
		if ready && (changed || !wasReady) {
			sz.NotifyDNSReady(src.Network)
		}
	}
}

// hasRemoteHost reports whether hosts includes at least one non-self node
// with a virtual address so DNS wake waits for real mesh peers rather than
// a public relay server alone.
func hasRemoteHost(hosts []dnsmanager.Host) bool {
	for _, h := range hosts {
		if !h.Self {
			return true
		}
	}
	return false
}

func sourceZones(src dnsmanager.Source) []string {
	var zones []string
	if src.Label != "" {
		zones = append(zones, dnsmanager.NetworkZone(src.Label))
	}
	if src.LegacyZone != "" {
		zones = append(zones, src.LegacyZone)
	}
	if src.Tailnet != nil {
		for _, r := range src.Tailnet.Routes {
			if r.Suffix != "" {
				zones = append(zones, r.Suffix)
			}
		}
	}
	return zones
}

// runningDoc reads the facts of the revision a network runs (cached).
func (d *Daemon) runningDoc(id, rev string) dnsDoc {
	d.dnsDocs.mu.Lock()
	if doc, ok := d.dnsDocs.docs[id]; ok && doc.rev == rev {
		d.dnsDocs.mu.Unlock()
		return doc
	}
	d.dnsDocs.mu.Unlock()
	doc := dnsDoc{rev: rev}
	var text string
	if path, ok := d.store.FrozenPath(id, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(id)
	}
	if sum, err := configdoc.Parse(text); err == nil {
		doc.legacyZone, doc.noTUN = sum.MagicDNSZone, sum.NoTun
	}
	d.dnsDocs.mu.Lock()
	if d.dnsDocs.docs == nil {
		d.dnsDocs.docs = map[string]dnsDoc{}
	}
	d.dnsDocs.docs[id] = doc
	d.dnsDocs.mu.Unlock()
	return doc
}

// projectDNS turns EasyTier's own MagicDNS off in the copy a core starts
// with while MyGo DNS takes it over (supervisor.Config.Project); the
// user's document keeps accept_dns, which keeps its legacy names in MyGo
// DNS.
func (d *Daemon) projectDNS(text string) (string, bool, error) {
	if d.dns == nil || !d.dns.Replaces() {
		return text, false, nil
	}
	sum, err := configdoc.Parse(text)
	if err != nil || sum.MagicDNSZone == "" {
		return text, false, nil
	}
	out, err := configdoc.SetBool(text, "flags.accept_dns", false)
	if err != nil {
		return text, false, err
	}
	return out, true, nil
}

// dnsActive reports whether MyGo DNS answers names on this computer now.
func (d *Daemon) dnsActive() bool {
	return d.dns != nil && d.dns.State() == dnsmanager.StateActive
}

// decorateDNS adds the network's MyGo zone and each node's MyGo name while
// MyGo DNS answers them.
func (d *Daemon) decorateDNS(detail *localapi.NetworkDetail, id string) {
	if !d.dnsActive() {
		return
	}
	names := d.dns.Names(id)
	for i := range detail.Peers {
		detail.Peers[i].DNSName = names[hostKey(detail.Peers[i])]
	}
}

// restartForDNS restarts the running networks whose documents turn
// EasyTier's MagicDNS on, after MyGo DNS started or stopped replacing it.
func (d *Daemon) restartForDNS(ctx context.Context) {
	d.mu.Lock()
	type item struct {
		id string
		e  *workerEntry
	}
	var items []item
	for id, e := range d.workers {
		if e.running && !e.mini && e.engine != profiles.EngineTailscale {
			items = append(items, item{id, e})
		}
	}
	d.mu.Unlock()
	for _, it := range items {
		if d.runningDoc(it.id, it.e.w.Status().Applied).legacyZone == "" {
			continue
		}
		if err := it.e.w.Restart(ctx); err != nil {
			d.opts.Logf("network %s: restart for DNS: %v", it.id, err)
		}
	}
}

// handleDNS answers the dns.* requests.
func (d *Daemon) handleDNS(ctx context.Context, req localapi.Request) localapi.Response {
	if d.dns == nil {
		return localapi.Fail("", "DNS is not available")
	}
	args := req.DNS
	if args == nil {
		args = &localapi.DNSRequest{}
	}
	status := func() localapi.Response {
		s := d.dns.Status()
		return localapi.Response{OK: true, DNS: &s}
	}
	switch req.Type {
	case localapi.RequestDNSStatus:
		return status()
	case localapi.RequestDNSSet:
		if args.Settings == nil {
			return localapi.Fail("", "no DNS settings")
		}
		if id := args.Settings.TailnetUpstream; id != "" {
			if p, err := d.store.Get(id); err != nil || p.EngineKind() != profiles.EngineTailscale {
				return localapi.Fail(localapi.CodeInvalidConfig, "only a Tailscale network can answer all other names")
			}
		}
		if err := d.checkDNSExitConflicts(d.exitChoice(), *args.Settings); err != nil {
			return localapi.Fail(localapi.CodeConflict, "%s", err)
		}
		oldSettings := d.dns.Settings()
		before := d.dns.Replaces()
		if err := d.dns.SetSettings(*args.Settings); err != nil {
			return localapi.Fail(localapi.CodeInvalidConfig, "%s", err)
		}
		if sz, ok := d.opts.Tun.(standbyDNS); ok {
			sz.SetDNSOff(args.Settings.Off)
		}
		d.applyDNSExits(ctx, oldSettings, d.dns.Settings())
		if d.dns.Replaces() != before {
			d.restartForDNS(ctx)
		}
		d.refreshDNS()
		return status()
	case localapi.RequestDNSQuery:
		q, err := d.dns.Query(ctx, args.Name, args.Type)
		if err != nil {
			return localapi.Fail("", "%s", err)
		}
		return localapi.Response{OK: true, DNSQuery: &q}
	case localapi.RequestDNSBind:
		if _, err := d.store.Get(req.Network); err != nil {
			return failOf(err)
		}
		if err := d.dns.Registry().Bind(args.Name, req.Network); err != nil {
			return localapi.Fail("", "%s", err)
		}
		return status()
	case localapi.RequestDNSLabel:
		if _, err := d.store.Get(req.Network); err != nil {
			return failOf(err)
		}
		// An empty label follows the network's name again.
		label := ""
		if strings.TrimSpace(args.Label) != "" {
			label = dnsmanager.Label(args.Label)
			if label == "" || label != strings.ToLower(strings.TrimSpace(args.Label)) {
				return localapi.Fail(localapi.CodeInvalidConfig, "use letters, digits and hyphens only")
			}
			labels, _ := d.dnsLabels()
			for id, l := range labels {
				if id != req.Network && l == label {
					return localapi.Fail(localapi.CodeConflict, "another network already uses %s", dnsmanager.NetworkZone(label))
				}
			}
		}
		if _, err := d.store.SetDNSLabel(req.Network, label); err != nil {
			return failOf(err)
		}
		d.refreshDNS()
		d.notify()
		return status()
	}
	return localapi.Fail("", "unknown request %q", req.Type)
}

// refreshDNS feeds every network again (after a settings change).
func (d *Daemon) refreshDNS() {
	for _, p := range d.store.List() {
		d.dnsFeed(p.ID)
	}
}
