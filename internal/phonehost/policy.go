package phonehost

import (
	"slices"
	"strings"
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
	// Wi-Fi, Wi-Fi only), to bring back once the reason is gone.
	Paused []string `json:"paused,omitempty"`
	// Resume are the networks the last Disconnect (notification, tile, or
	// another VPN taking over) turned off, which the tile brings back.
	Resume []string `json:"resume,omitempty"`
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

// Decide applies the policy to a connection.
// Inputs: running are the networks the user has on now.
// Returns: the networks to turn off, those to bring back, and the new
// paused list. A connection the phone has lost changes nothing: the
// networks wait for the next one.
// Notes: a network the user turned off by hand is never in Paused, so it
// is never brought back; with TrustedStayOff neither is one a trusted
// Wi-Fi turned off (unless it was already paused for Wi-Fi only).
func (p Policy) Decide(l Link, running []string) (stop, start, paused []string) {
	if !l.Connected {
		return nil, nil, slices.Clone(p.Paused)
	}
	for _, id := range running {
		if p.held(id, l) {
			stop = append(stop, id)
		}
	}
	for _, id := range p.Paused {
		if p.held(id, l) {
			paused = append(paused, id)
		} else {
			start = append(start, id)
		}
	}
	for _, id := range stop {
		if p.TrustedStayOff && p.Trusted(l) {
			continue // not remembered: it stays off after this Wi-Fi
		}
		if !slices.Contains(paused, id) {
			paused = append(paused, id)
		}
	}
	return stop, start, paused
}

// Unpause forgets a network the user turned on or off by hand.
func (p *Policy) Unpause(id string) {
	p.Paused = slices.DeleteFunc(p.Paused, func(s string) bool { return s == id })
}
