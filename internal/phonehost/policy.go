package phonehost

import (
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// InboundPowerMode controls when Android keeps overlay sockets alive in
// background Tier-2 PassiveInbound mode for sibling apps with registered
// inbound services versus entering Tier-3 StateStandby when idle.
type InboundPowerMode string

const (
	// InboundPowerWiFiOrCharging (default, also "") allows Tier-2
	// PassiveInbound only while on Wi-Fi or while charging. On cellular mobile
	// data while unplugged, idle networks without active leases enter Tier-3
	// StateStandby and wake back to Tier-2 automatically
	// when Wi-Fi connects or a charger is plugged in.
	InboundPowerWiFiOrCharging InboundPowerMode = "wifi_or_charging"
	// InboundPowerAlways keeps Tier-2 PassiveInbound active whenever a sibling
	// app has a registered inbound service, even on cellular mobile data.
	InboundPowerAlways InboundPowerMode = "always"
	// InboundPowerSleep ignores registered inbound services for standby
	// decisions: only foreground UI or an active session lease prevents Tier-3
	// StateStandby sleep (maximum battery saving).
	InboundPowerSleep InboundPowerMode = "sleep"
)

// Policy is the phone's own settings, kept in <state>/phone.json
// (doc/en-us/android.md, "Lifecycle").
type Policy struct {
	// TrustedWiFi are Wi-Fi names (SSIDs) on which the VPN turns off.
	TrustedWiFi []string `json:"trusted_wifi,omitempty"`
	// TrustedStayOff keeps the networks a trusted Wi-Fi turned off off
	// after the phone leaves it (by default they come back).
	TrustedStayOff bool `json:"trusted_stay_off,omitempty"`
	// WiFiOnly are networks that run on Wi-Fi only, never on mobile data.
	WiFiOnly []string `json:"wifi_only,omitempty"`
	// NoPassiveInbound excludes networks from idle service keep-alive without
	// interfering with active transfers, exit nodes or traffic-triggered wake.
	NoPassiveInbound []string `json:"no_passive_inbound,omitempty"`
	// Outside are apps kept outside the VPN.
	Outside []string `json:"outside,omitempty"`
	// Inside, when set, are the only apps that use the VPN (Outside is then
	// ignored). Not in the interface yet; written by hand.
	Inside []string `json:"inside,omitempty"`
	// Paused are the networks the phone turned off by itself (trusted
	// Wi-Fi without Always-on VPN, or Wi-Fi only), to bring back once the
	// reason is gone.
	Paused []string `json:"paused,omitempty"`
	// Slept are the networks the phone put into zero-overhead standby on a
	// trusted Wi-Fi while Always-on VPN was on, to wake once it leaves.
	Slept []string `json:"slept,omitempty"`
	// Resume holds manual stops and ambiguous older entries for explicit tile starts.
	Resume []string `json:"resume,omitempty"`
	// StopPending records a manual Disconnect until all run flags have been cleared.
	StopPending bool `json:"stop_pending,omitempty"`
	// AwaitConsent holds previously desired networks until Android permits the VPN again.
	AwaitConsent []string `json:"await_consent,omitempty"`
	// KeepAwake disables automatic on-demand standby so networks stay connected
	// continuously (uses substantially more battery).
	KeepAwake bool `json:"keep_awake,omitempty"`
	// IdleMinutes is how long an active network remains idle before sleeping
	// into on-demand standby (0 uses the default of 5 minutes).
	IdleMinutes int `json:"idle_minutes,omitempty"`
	// InboundPower controls when registered sibling app inbound services keep
	// Android in Tier-2 PassiveInbound versus sleeping into Tier-3 StateStandby
	// (empty defaults to InboundPowerWiFiOrCharging).
	InboundPower InboundPowerMode `json:"inbound_power,omitempty"`
	// HideStatusNotification hides names while keeping the foreground notification.
	HideStatusNotification bool `json:"hide_status_notification,omitempty"`
}

// Decision is what Policy.DecideFor asks the host to do on a link change.
type Decision struct {
	Stop       []string
	Sleep      []string
	Start      []string
	Wake       []string
	Paused     []string
	Slept      []string
	DormantVPN bool
}

// IdleTimeout returns the inactivity window before a connected network enters
// on-demand standby (0 when KeepAwake is enabled).
func (p Policy) IdleTimeout() time.Duration {
	if p.KeepAwake {
		return 0
	}
	if p.IdleMinutes <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(p.IdleMinutes) * time.Minute
}

// ShouldSleep reports whether an active network without an active exit node is
// eligible to sleep into on-demand standby when idle.
func (p Policy) ShouldSleep(hasExitRoute bool) bool {
	return !p.KeepAwake && !hasExitRoute && p.IdleTimeout() > 0
}

// ShouldSleepWith reports whether an active network may enter on-demand
// standby given active exit routing and sibling-app standby keep-awake leases.
// Returns: false while any sibling MyGo app holds an active standby lease.
func (p Policy) ShouldSleepWith(hasExitRoute, hasActiveLease bool) bool {
	return p.ShouldSleepFor(hasExitRoute, hasActiveLease, false)
}

// EffectiveInboundPower returns the normalized InboundPowerMode, defaulting
// empty or unknown values to InboundPowerWiFiOrCharging.
func (p Policy) EffectiveInboundPower() InboundPowerMode {
	switch p.InboundPower {
	case InboundPowerAlways:
		return InboundPowerAlways
	case InboundPowerSleep:
		return InboundPowerSleep
	default:
		return InboundPowerWiFiOrCharging
	}
}

// AllowsPassiveInbound reports whether background Tier-2 PassiveInbound
// (keeping overlay sockets open for unsolicited incoming connections while
// periodic polling timers stay disarmed) is permitted for link/power state l.
func (p Policy) AllowsPassiveInbound(l Link) bool {
	switch p.EffectiveInboundPower() {
	case InboundPowerAlways:
		return true
	case InboundPowerSleep:
		return false
	default:
		return l.WiFi || l.Charging
	}
}

// ShouldSleepFor reports whether an active network may enter on-demand
// standby under the Android 3-tier power model assuming a Wi-Fi link (for
// callers without live link/power context; prefer ShouldSleepForLink).
func (p Policy) ShouldSleepFor(hasExitRoute, hasActiveLease, hasRegisteredServices bool) bool {
	return p.ShouldSleepForLink(hasExitRoute, hasActiveLease, hasRegisteredServices, Link{Connected: true, WiFi: true})
}

// ShouldSleepForLink reports whether an active network may enter Tier-3
// StateStandby under the Android 3-tier power model given current link and
// charging state l:
//   - Tier 1 (Active): hasActiveLease=true -> never sleeps.
//   - Tier 2 (PassiveInbound): hasActiveLease=false,
//     hasRegisteredServices=true, and AllowsPassiveInbound(l)=true -> keeps
//     overlay sockets alive with zero background polling timers.
//   - Tier 3 (Standby): otherwise falls through to ShouldSleep(hasExitRoute).
func (p Policy) ShouldSleepForLink(hasExitRoute, hasActiveLease, hasRegisteredServices bool, l Link) bool {
	if hasActiveLease {
		return false
	}
	if hasRegisteredServices && p.AllowsPassiveInbound(l) {
		return false
	}
	return p.ShouldSleep(hasExitRoute)
}

// PowerTierReason classifies why the active Android 3-tier power state applies.
type PowerTierReason string

const (
	PowerReasonNone               PowerTierReason = "none"
	PowerReasonActiveLease        PowerTierReason = "active_lease"
	PowerReasonKeepAwake          PowerTierReason = "keep_awake"
	PowerReasonExitNode           PowerTierReason = "exit_node"
	PowerReasonActiveIdlePending  PowerTierReason = "active_idle_pending"
	PowerReasonActiveCellularWait PowerTierReason = "active_cellular_wait"
	PowerReasonPassiveWiFi        PowerTierReason = "passive_wifi"
	PowerReasonPassiveCharging    PowerTierReason = "passive_charging"
	PowerReasonPassiveAlways      PowerTierReason = "passive_always"
	PowerReasonStandbyIdle        PowerTierReason = "standby_idle"
	PowerReasonStandbyCellular    PowerTierReason = "standby_cellular"
	PowerReasonStandbyPolicySleep PowerTierReason = "standby_policy_sleep"
	PowerReasonTrustedWiFi        PowerTierReason = "trusted_wifi"
)

// PowerTierInput holds the live signals needed to evaluate Android's 3-tier
// power state consistently across phonehost, daemon, and UI.
type PowerTierInput struct {
	Policy                Policy
	Link                  Link
	HasRunning            bool
	HasStandby            bool
	HasExitRoute          bool
	HasActiveLeases       bool
	HasRegisteredServices bool
}

// PowerTierState is the evaluated live Android 3-tier power state and reason.
type PowerTierState struct {
	Tier   localapi.PowerTier
	Reason PowerTierReason
}

// EvaluatePowerTier determines which of Android's 3 power tiers is currently
// active and why.
func EvaluatePowerTier(in PowerTierInput) PowerTierState {
	if !in.HasRunning && in.Policy.Trusted(in.Link) {
		return PowerTierState{Tier: localapi.PowerTierStandby, Reason: PowerReasonTrustedWiFi}
	}
	if !in.HasRunning && in.HasStandby {
		switch {
		case in.HasRegisteredServices && in.Policy.EffectiveInboundPower() == InboundPowerSleep:
			return PowerTierState{Tier: localapi.PowerTierStandby, Reason: PowerReasonStandbyPolicySleep}
		case in.HasRegisteredServices && !in.Policy.AllowsPassiveInbound(in.Link):
			return PowerTierState{Tier: localapi.PowerTierStandby, Reason: PowerReasonStandbyCellular}
		default:
			return PowerTierState{Tier: localapi.PowerTierStandby, Reason: PowerReasonStandbyIdle}
		}
	}
	if !in.HasRunning {
		return PowerTierState{Tier: localapi.PowerTierStandby, Reason: PowerReasonNone}
	}
	switch {
	case in.HasActiveLeases:
		return PowerTierState{Tier: localapi.PowerTierActive, Reason: PowerReasonActiveLease}
	case in.Policy.KeepAwake:
		return PowerTierState{Tier: localapi.PowerTierActive, Reason: PowerReasonKeepAwake}
	case in.HasExitRoute:
		return PowerTierState{Tier: localapi.PowerTierActive, Reason: PowerReasonExitNode}
	case in.HasRegisteredServices && in.Policy.AllowsPassiveInbound(in.Link):
		switch {
		case in.Policy.EffectiveInboundPower() == InboundPowerAlways:
			return PowerTierState{Tier: localapi.PowerTierPassiveInbound, Reason: PowerReasonPassiveAlways}
		case in.Link.WiFi:
			return PowerTierState{Tier: localapi.PowerTierPassiveInbound, Reason: PowerReasonPassiveWiFi}
		default:
			return PowerTierState{Tier: localapi.PowerTierPassiveInbound, Reason: PowerReasonPassiveCharging}
		}
	case in.HasRegisteredServices && in.Policy.EffectiveInboundPower() == InboundPowerWiFiOrCharging && !in.Policy.AllowsPassiveInbound(in.Link):
		return PowerTierState{Tier: localapi.PowerTierActive, Reason: PowerReasonActiveCellularWait}
	default:
		return PowerTierState{Tier: localapi.PowerTierActive, Reason: PowerReasonActiveIdlePending}
	}
}

// CallerRouted reports whether Android package pkg is routed through VpnService
// tun0 under the current per-app VPN policy. Official sibling MyGo packages are
// routed by default unless explicitly excluded in Outside (or omitted when an
// explicit Inside allowlist is configured).
func (p Policy) CallerRouted(pkg string) bool {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return false
	}
	if len(p.Inside) > 0 {
		return slices.Contains(p.Inside, pkg)
	}
	return !slices.Contains(p.Outside, pkg)
}

// Link is the phone's connection and power state as the policy sees it.
type Link struct {
	Connected bool
	WiFi      bool
	Charging  bool
	SSID      string
}

// Trusted reports whether the connection is a trusted Wi-Fi.
func (p Policy) Trusted(l Link) bool {
	if !l.WiFi || l.SSID == "" {
		return false
	}
	return slices.ContainsFunc(p.TrustedWiFi, func(s string) bool { return strings.EqualFold(s, l.SSID) })
}

// held reports whether a network must stay off on this connection.
func (p Policy) held(id string, l Link) bool {
	if p.Trusted(l) {
		return true
	}
	return l.Connected && !l.WiFi && slices.Contains(p.WiFiOnly, id)
}

// allowAutoWake applies the same durable holds to packets, DNS and bridge requests.
func (p Policy) allowAutoWake(id string, l Link) bool {
	return l.Connected && !p.StopPending && !p.held(id, l) &&
		!slices.Contains(p.Paused, id) && !slices.Contains(p.Slept, id) &&
		!slices.Contains(p.AwaitConsent, id) && !slices.Contains(p.Resume, id)
}

// Decide applies the policy to a connection without Always-on VPN (see DecideFor).
func (p Policy) Decide(l Link, running []string) (stop, start, paused []string) {
	d := p.DecideFor(l, running, nil, false)
	return d.Stop, d.Start, d.Paused
}

// DecideFor applies the phone policy to a connection given active (awake) and
// standby (sleeping) networks and whether Android Always-on VPN is enabled.
// Inputs: l is the current underlying link; active are networks with Run=true
// that are not in StateStandby; standby are networks with Run=true in
// StateStandby; alwaysOn reports Android's Always-on VPN state.
// Returns: a Decision with networks to disconnect (Stop), sleep (Sleep),
// connect (Start), wake (Wake), updated Paused/Slept lists, and DormantVPN
// (true when Always-on VPN is active on a trusted Wi-Fi so the system VPN stays
// open as a zero-route, zero-DNS shell with all networks asleep).
// Notes: without Always-on VPN, a trusted Wi-Fi disconnects networks so the
// VPN stops completely; with Always-on VPN, a trusted Wi-Fi puts active
// networks to sleep instead of disconnecting them. A connection loss changes
// nothing while the phone switches links.
func (p Policy) DecideFor(l Link, active, standby []string, alwaysOn bool) Decision {
	if !l.Connected {
		return Decision{Paused: slices.Clone(p.Paused), Slept: slices.Clone(p.Slept)}
	}
	var d Decision
	if p.Trusted(l) && alwaysOn {
		// Keep the system VPN shell open with no routes or DNS and sleep all
		// active networks so zero keepalives or packet wakeups run.
		d.DormantVPN = true
		d.Paused = slices.Clone(p.Paused)
		if !p.TrustedStayOff {
			for _, id := range p.Slept {
				if (slices.Contains(standby, id) || slices.Contains(active, id)) && !slices.Contains(d.Slept, id) {
					d.Slept = append(d.Slept, id)
				}
			}
		}
		for _, id := range active {
			d.Sleep = append(d.Sleep, id)
			if !p.TrustedStayOff && !slices.Contains(d.Slept, id) {
				d.Slept = append(d.Slept, id)
			}
		}
		return d
	}

	allRunning := make([]string, 0, len(active)+len(standby))
	allRunning = append(allRunning, active...)
	allRunning = append(allRunning, standby...)

	for _, id := range allRunning {
		if p.held(id, l) {
			d.Stop = append(d.Stop, id)
		}
	}
	for _, id := range p.Paused {
		if p.held(id, l) {
			d.Paused = append(d.Paused, id)
		} else {
			d.Start = append(d.Start, id)
		}
	}
	for _, id := range p.Slept {
		if p.held(id, l) {
			// Still held (e.g. Always-on turned off on trusted Wi-Fi, or moved
			// to mobile data for a Wi-Fi-only network).
			if !p.TrustedStayOff || !p.Trusted(l) {
				if !slices.Contains(d.Paused, id) {
					d.Paused = append(d.Paused, id)
				}
			}
			continue
		}
		if slices.Contains(standby, id) {
			d.Wake = append(d.Wake, id)
		}
	}
	for _, id := range d.Stop {
		if p.TrustedStayOff && p.Trusted(l) {
			continue // not remembered: it stays off after this Wi-Fi
		}
		if !slices.Contains(d.Paused, id) {
			d.Paused = append(d.Paused, id)
		}
	}
	return d
}

// Unpause forgets a network the user turned on, woke, or turned off by hand.
func (p *Policy) Unpause(id string) {
	p.Paused = slices.DeleteFunc(p.Paused, func(s string) bool { return s == id })
	p.Slept = slices.DeleteFunc(p.Slept, func(s string) bool { return s == id })
	p.AwaitConsent = slices.DeleteFunc(p.AwaitConsent, func(s string) bool { return s == id })
	p.Resume = slices.DeleteFunc(p.Resume, func(s string) bool { return s == id })
}
