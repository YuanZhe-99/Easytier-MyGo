package daemon

import (
	"net/netip"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// independentCheckPrivilege enforces Independent Mode's per-network device
// rules: TUN networks require the privileged helper, at most one Tailscale TUN
// runs on desktop, and helper path-safety rules always apply.
func (d *Daemon) independentCheckPrivilege(id, text string) error {
	if p, err := d.store.Get(id); err == nil && p.EngineKind() == profiles.EngineTailscale {
		return d.checkTailscale(id, text)
	}
	if d.opts.Host == localapi.HostHelper {
		if err := checkHelperSafety(text); err != nil {
			return &supervisor.ConfigError{Detail: err.Error()}
		}
	}
	if d.opts.Privileged || d.opts.Host == localapi.HostAndroid {
		return nil
	}
	if sum, err := configdoc.Parse(text); err == nil && sum.NoTun {
		return nil
	}
	return errNeedsHelper
}

// independentTailscaleExits lists exit candidates for a Tailscale network in
// Independent Mode: only TUN instances are selectable on Linux/Windows; macOS
// standalone tailscaled TUN is blocked with "macos-fusion-required" because
// Tailscale's userspaceBSDRouter deletes en0's default and LAN routes.
func (d *Daemon) independentTailscaleExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	if st.Tailscale == nil || st.Tailscale.State != "Running" {
		return nil
	}
	tun := d.tsMode(p.ID, st.Applied) == tsdoc.ModeTUN
	macosBlocked := tun && d.goos() == "darwin"
	var out []localapi.ExitCandidate
	for _, peer := range e.w.Detail().Peers {
		if peer.Local || !peer.ExitOption || peer.NodeID == "" {
			continue
		}
		c := localapi.ExitCandidate{
			Node:       peer.NodeID,
			Hostname:   peer.Hostname,
			Addr:       peer.IPv4,
			Online:     !peer.Offline,
			Capability: "offered",
			Selectable: tun && !macosBlocked,
		}
		switch {
		case !tun:
			c.Reason = "proxy-only"
		case macosBlocked:
			c.Reason = "macos-fusion-required"
		}
		out = append(out, c)
	}
	return out
}

// independentEasyTierExits lists exit candidates for an EasyTier network in
// Independent Mode (TUN networks only; mini and no_tun are unselectable).
func (d *Daemon) independentEasyTierExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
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
		peers = append(peers, localapi.ExitCandidate{
			Node:       ip,
			Hostname:   peer.Hostname,
			Addr:       ip,
			Online:     true,
			Capability: "unknown",
			Selectable: reason == "",
			Reason:     reason,
		})
	}
	var out []localapi.ExitCandidate
	if len(sum.ExitNodes) > 0 {
		list := localapi.ExitCandidate{
			Node:       "",
			Hostname:   strings.Join(sum.ExitNodes, ", "),
			Capability: "list",
			Selectable: reason == "",
			Reason:     reason,
		}
		for _, ip := range sum.ExitNodes {
			list.Online = list.Online || online[ip]
		}
		out = append(out, list)
	}
	return append(out, peers...)
}
