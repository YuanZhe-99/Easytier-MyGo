package daemon

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// hostKey is the name a peer has in MyGo DNS: a Tailscale node's MagicDNS
// label (unique in its tailnet), else its hostname.
func hostKey(p localapi.PeerInfo) string {
	if p.NodeName != "" {
		label, _, _ := strings.Cut(p.NodeName, ".")
		return label
	}
	return p.Hostname
}

// tailnetSource is what a Tailscale network gives MyGo DNS (PLAN.md D5):
// its nodes under <label>.mygo.internal, its MagicDNS names and extra
// records, its split DNS and global servers.
// Returns: false while the node is not signed in and running, or its key
// expired, so its names go away at once.
func (d *Daemon) tailnetSource(e *workerEntry, st localapi.NetworkStatus, p profiles.Profile, label string, auto bool) (dnsmanager.Source, bool) {
	a := st.Tailscale
	if a == nil || a.State != string(ts.StateRunning) || a.Expired {
		return dnsmanager.Source{}, false
	}
	userspace := d.isFusion() || d.tsMode(p.ID, st.Applied) != tsdoc.ModeTUN
	noTUN := userspace
	if d.isFusion() {
		noTUN = !d.opts.Privileged && d.opts.Host != localapi.HostAndroid
	}
	src := dnsmanager.Source{Network: p.ID, Title: p.Name, Label: label, LabelAuto: auto, NoTUN: noTUN}
	tn := &dnsmanager.Tailnet{Names: map[string][]netip.Addr{}, ViaInstance: userspace}
	detail := e.w.Detail()
	for _, peer := range detail.Peers {
		var addrs []netip.Addr
		h := dnsmanager.Host{Name: hostKey(peer), Self: peer.Local}
		if ad, err := netip.ParseAddr(peer.IPv4); err == nil {
			h.IPv4 = ad
			addrs = append(addrs, ad)
		}
		if ad, err := netip.ParseAddr(peer.IPv6); err == nil {
			h.IPv6 = ad
			addrs = append(addrs, ad)
		}
		if len(addrs) == 0 {
			continue
		}
		src.Hosts = append(src.Hosts, h)
		if peer.NodeName != "" {
			tn.Names[peer.NodeName] = addrs
		}
	}
	if dns := detail.Tailnet; dns != nil {
		for _, r := range dns.ExtraRecords {
			if r.Type != "" && r.Type != "A" && r.Type != "AAAA" {
				continue // only address records are answered
			}
			if ad, err := netip.ParseAddr(r.Value); err == nil {
				tn.Names[r.Name] = append(tn.Names[r.Name], ad)
			}
		}
		own := false
		for _, r := range dns.Routes {
			tn.Routes = append(tn.Routes, dnsmanager.SplitRoute{Suffix: r.Suffix, Servers: r.Servers})
			own = own || r.Suffix == dns.Suffix
		}
		if dns.Suffix != "" && !own {
			tn.Routes = append(tn.Routes, dnsmanager.SplitRoute{Suffix: dns.Suffix})
		}
		tn.Resolvers = dns.Resolvers
		tn.ExitDNS = dns.ExitDNS
	}
	src.Tailnet = tn
	return src, true
}

// tsMode is the mode of the revision a Tailscale network runs.
func (d *Daemon) tsMode(id, rev string) tsdoc.Mode {
	text := ""
	if path, ok := d.store.FrozenPath(id, rev); ok && rev != "" {
		if b, err := os.ReadFile(path); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text, _, _ = d.store.Config(id)
	}
	s, err := tsdoc.Parse(text)
	if err != nil {
		return tsdoc.ModeUserspace
	}
	return s.Mode
}

// tsResolver is a userspace tailnet's own resolver for MyGo DNS: its
// tailscaled answers through dns-query, with the tailnet's split DNS.
func (d *Daemon) tsResolver(network string) dnsmanager.Exchanger {
	return tsExchanger{c: d.tsClient(network)}
}

// tsExchanger asks one tailscaled (dnsmanager.Exchanger).
type tsExchanger struct{ c *ts.Client }

// Exchange resolves q through the instance's dns-query.
// Returns: the instance's raw answer, its ID set to q's.
func (x tsExchanger) Exchange(ctx context.Context, _ []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if len(q.Questions) != 1 {
		return dnsmessage.Message{}, netip.AddrPort{}, fmt.Errorf("one question per query")
	}
	qu := q.Questions[0]
	r, err := x.c.DNSQuery(ctx, strings.TrimSuffix(qu.Name.String(), "."), strings.TrimPrefix(qu.Type.String(), "Type"))
	if err != nil {
		return dnsmessage.Message{}, netip.AddrPort{}, err
	}
	var m dnsmessage.Message
	if err := m.Unpack(r.Bytes); err != nil {
		return dnsmessage.Message{}, netip.AddrPort{}, fmt.Errorf("tailscaled's DNS answer: %w", err)
	}
	m.Header.ID = q.Header.ID
	return m, netip.AddrPort{}, nil
}
