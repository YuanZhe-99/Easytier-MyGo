//go:build linux

package phonehost

import (
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// applyLoop keeps the VPN interface what the dispatcher needs: built
// while a network has addresses, gone when none has. Coalesces bursts of
// changes and updates notification status in place when the interface
// configuration itself did not change.
func (h *host) applyLoop() {
	var applied vpnPlan
	const debounce = 150 * time.Millisecond
	var retry *time.Timer

	recheck := func() {
		if applied.failures >= 5 {
			return
		}
		if retry != nil {
			retry.Stop()
		}
		retry = time.AfterFunc(time.Second<<applied.failures, h.poke)
		applied.failures++
	}
	for range h.kick {
		time.Sleep(debounce)
		for {
			select {
			case <-h.kick:
			default:
				goto apply
			}
		}
	apply:
		h.applyVPN(&applied, recheck)
	}
}

// vpnPlan records the configuration and bounded retry count owned by applyLoop.
type vpnPlan struct {
	key, status string
	failures    int
	addresses   netmux.Addresses
}

// applyVPN applies one debounced snapshot and schedules a recheck on transient errors.
func (h *host) applyVPN(plan *vpnPlan, recheck func()) {
	if h.userspace != nil && h.mux.LocalStack() != h.userspace {
		h.mux.SetLocalStack(h.userspace)
	}
	if h.effectiveUserspaceMode() {
		// Mode B (android_userspace): pure userspace hub coexisting with Clash
		// or other third-party VPNs — never claim VpnService or build tun0;
		// UserspaceStack remains mounted via SetLocalStack.
		h.mux.CloseVPN()
		h.vpn.Stop()
		*plan = vpnPlan{}
		return
	}
	h.eventMu.Lock()
	epoch, allowed := h.accessEpoch, h.ready.Load()
	h.eventMu.Unlock()
	if !allowed {
		*plan = vpnPlan{}
		return
	}
	activeCount, desired, known, status := h.networkSummary()
	if !known {
		recheck()
		return
	}
	alwaysOn := h.vpn.AlwaysOn().On
	h.lastAlwaysOn.Store(alwaysOn)
	h.pmu.Lock()
	p, ok := h.readPolicy()
	h.eventMu.Lock()
	current := h.accessEpoch == epoch && h.ready.Load()
	h.eventMu.Unlock()
	if !ok || p.StopPending || !current {
		h.pmu.Unlock()
		if !ok || p.StopPending {
			h.event(androidvpn.Event{Kind: "policy"})
		}
		*plan = vpnPlan{}
		return
	}
	h.vpn.SetAutoStart(desired || len(p.Paused)+len(p.Slept)+len(p.AwaitConsent) > 0)
	h.pmu.Unlock()
	u := h.vpn.Underlying()
	last := plan.addresses
	if !last.IPv4.IsValid() {
		last = netmux.SavedAddresses(h.state)
	}
	claims := h.mux.AddressClaims()
	for _, raw := range u.Prefixes {
		if prefix, err := netip.ParsePrefix(raw); err == nil {
			claims = append(claims, prefix)
		}
	}
	a, err := netmux.SelectAddresses(last, "", "", false, claims)
	if err != nil {
		h.logf("VPN addresses: %v", err)
		recheck()
		return
	}
	c := h.mux.PreviewAddresses(a)
	trusted := p.Trusted(Link{Connected: u.Connected, WiFi: u.WiFi, SSID: u.SSID})
	dormant := alwaysOn && trusted && activeCount == 0
	cfg := androidvpn.Config{Session: Session, MTU: netmux.MTU, Search: c.Search, Status: status}
	if c.Empty() || dormant || !desired {
		// Under Always-on VPN Android restarts a VPN that stops, so the
		// service stays with a zero-route, zero-DNS shell interface that
		// intercepts no packets or DNS queries (near-zero overhead).
		if p.stopEmptyService(alwaysOn, known, desired) {
			if h.mux.HasVPN() {
				h.mux.CloseVPN()
			}
			h.vpn.Stop()
			plan.key, plan.status = "", ""
			return
		}
		if !alwaysOn {
			// A handshake has no routes yet. Keep a started service but
			// withdraw stale routes until the next configuration arrives.
			if h.mux.HasVPN() {
				h.mux.CloseVPN()
			}
			if err := h.vpn.StartService(); err != nil {
				h.logf("VPN service: %v", err)
				recheck()
			} else {
				h.vpn.UpdateStatus(status)
				plan.failures = 0
			}
			plan.key, plan.status = "", ""
			return
		}
		cfg.Addresses = []string{netip.PrefixFrom(a.DNS, 32).String()}
		cfg.Routes = nil
		cfg.DNS = nil
		cfg.Search = nil
	} else {
		for _, a := range c.Addresses {
			cfg.Addresses = append(cfg.Addresses, a.String())
		}
		for _, r := range c.Routes {
			cfg.Routes = append(cfg.Routes, r.String())
		}
		if c.DNS.IsValid() {
			cfg.DNS = []string{c.DNS.String()}
		}
	}
	if len(p.Inside) > 0 {
		cfg.Allowed = p.Inside
	} else {
		cfg.Disallowed = p.Outside
	}
	key := configKey(cfg)
	if key == plan.key && h.mux.HasVPN() {
		plan.failures = 0
		if cfg.Status != plan.status {
			h.vpn.UpdateStatus(cfg.Status)
			plan.status = cfg.Status
		}
		return
	}
	fd, err := h.vpn.Establish(cfg)
	if err != nil {
		h.logf("vpn: %v", err)
		recheck()
		return
	}
	plan.failures = 0
	h.eventMu.Lock()
	if !h.ready.Load() || h.accessEpoch != epoch {
		h.eventMu.Unlock()
		// Never install even briefly. A new permission may have replaced this one.
		_ = syscall.Close(fd)
		return
	}
	plan.key, plan.status = key, cfg.Status
	changed := plan.addresses != a
	if changed {
		plan.addresses = a
		// Establish has succeeded. Retire the previous reader before publishing the new addresses.
		h.mux.CloseVPN()
		h.mux.SetAddresses(a)
	}
	h.mux.SetVPN(fd)
	h.eventMu.Unlock()
	if changed {
		if err := a.Save(h.state); err != nil {
			h.logf("VPN address cache: %v", err)
		}
		h.notifyBridge()
	}
}

// configKey identifies interface changes independently of notification text.
func configKey(cfg androidvpn.Config) string {
	var b strings.Builder
	for _, list := range [][]string{cfg.Addresses, cfg.Routes, cfg.DNS, cfg.Search, cfg.Allowed, cfg.Disallowed} {
		b.WriteByte('\n')
		for _, s := range list {
			b.WriteString(s)
			b.WriteByte(',')
		}
	}
	return b.String()
}
