package phonehost

import (
	"slices"
	"strings"
	"time"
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

// ShouldSleepFor reports whether an active network may enter on-demand
// standby under the Android 3-tier power model:
//   - Tier 1 (Active): UI open or hasActiveLease=true -> never sleeps.
//   - Tier 2 (PassiveInbound): hasActiveLease=false and hasRegisteredServices=true
//     -> keeps the underlying overlay socket alive without sleeping while
//     background polling timers disarm to zero so PC->Phone inbound TCP SYNs
//     still arrive at ultra-low battery cost.
//   - Tier 3 (Standby): hasActiveLease=false and hasRegisteredServices=false
//     -> sleeps into zero-keepalive StateStandby after IdleTimeout.
func (p Policy) ShouldSleepFor(hasExitRoute, hasActiveLease, hasRegisteredServices bool) bool {
	if hasActiveLease || hasRegisteredServices {
		return false
	}
	return p.ShouldSleep(hasExitRoute)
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

// Link is the phone's connection as the policy sees it.
type Link struct {
	Connected bool
	WiFi      bool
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
