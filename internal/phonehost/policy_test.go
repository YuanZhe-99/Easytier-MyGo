package phonehost

import (
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// The phone turns networks off on a trusted Wi-Fi and on mobile data for
// Wi-Fi-only ones, brings back only what it turned off itself, and does
// nothing while it has no connection.
func TestDecide(t *testing.T) {
	p := Policy{TrustedWiFi: []string{"Home"}, WiFiOnly: []string{"ts"}}
	home := Link{Connected: true, WiFi: true, SSID: "home"}
	cafe := Link{Connected: true, WiFi: true, SSID: "Cafe"}
	mobile := Link{Connected: true}
	for _, c := range []struct {
		name              string
		paused, running   []string
		link              Link
		stop, start, want []string
	}{
		{"trusted wifi pauses all", nil, []string{"et", "ts"}, home, []string{"et", "ts"}, nil, []string{"et", "ts"}},
		{"leaving brings them back", []string{"et", "ts"}, nil, cafe, nil, []string{"et", "ts"}, nil},
		{"mobile data holds wifi-only", []string{"et", "ts"}, nil, mobile, nil, []string{"et"}, []string{"ts"}},
		{"wifi-only stops on mobile", nil, []string{"et", "ts"}, mobile, []string{"ts"}, nil, []string{"ts"}},
		{"no connection waits", []string{"et"}, nil, Link{}, nil, nil, []string{"et"}},
		{"unknown wifi name is not trusted", nil, []string{"et"}, Link{Connected: true, WiFi: true}, nil, nil, nil},
	} {
		q := p
		q.Paused = c.paused
		stop, start, paused := q.Decide(c.link, c.running)
		if !slices.Equal(stop, c.stop) || !slices.Equal(start, c.start) || !slices.Equal(paused, c.want) {
			t.Errorf("%s: stop %v start %v paused %v", c.name, stop, start, paused)
		}
	}
}

// With TrustedStayOff a trusted Wi-Fi turns networks off without
// remembering them, so leaving it brings none back; a network already
// paused for Wi-Fi only still comes back.
func TestDecideTrustedStayOff(t *testing.T) {
	p := Policy{TrustedWiFi: []string{"Home"}, TrustedStayOff: true, Paused: []string{"ts"}}
	stop, _, paused := p.Decide(Link{Connected: true, WiFi: true, SSID: "Home"}, []string{"et"})
	if !slices.Equal(stop, []string{"et"}) || !slices.Equal(paused, []string{"ts"}) {
		t.Fatalf("on trusted wifi: stop %v paused %v", stop, paused)
	}
	p.Paused = paused
	_, start, paused := p.Decide(Link{Connected: true, WiFi: true, SSID: "Cafe"}, nil)
	if !slices.Equal(start, []string{"ts"}) || len(paused) != 0 {
		t.Fatalf("after leaving: start %v paused %v", start, paused)
	}
}

func TestPolicyPowerSaving(t *testing.T) {
	cases := []struct {
		name     string
		p        Policy
		hasExit  bool
		timeout  time.Duration
		canSleep bool
	}{
		{"default standby 5m", Policy{}, false, 5 * time.Minute, true},
		{"custom 3m", Policy{IdleMinutes: 3}, false, 3 * time.Minute, true},
		{"keep awake", Policy{KeepAwake: true, IdleMinutes: 3}, false, 0, false},
		{"active exit node blocks sleep", Policy{IdleMinutes: 1}, true, time.Minute, false},
	}
	for _, tc := range cases {
		if got := tc.p.IdleTimeout(); got != tc.timeout {
			t.Errorf("%s: IdleTimeout = %v, want %v", tc.name, got, tc.timeout)
		}
		if got := tc.p.ShouldSleep(tc.hasExit); got != tc.canSleep {
			t.Errorf("%s: ShouldSleep = %v, want %v", tc.name, got, tc.canSleep)
		}
		if tc.p.ShouldSleepWith(tc.hasExit, true) {
			t.Errorf("%s: ShouldSleepWith(hasActiveLease=true) must be false", tc.name)
		}
		if got := tc.p.ShouldSleepWith(tc.hasExit, false); got != tc.canSleep {
			t.Errorf("%s: ShouldSleepWith(hasActiveLease=false) = %v, want %v", tc.name, got, tc.canSleep)
		}
		if tc.p.ShouldSleepFor(tc.hasExit, false, true) {
			t.Errorf("%s: ShouldSleepFor(hasRegisteredServices=true) must be false (Tier-2 PassiveInbound)", tc.name)
		}
		if got := tc.p.ShouldSleepFor(tc.hasExit, false, false); got != tc.canSleep {
			t.Errorf("%s: ShouldSleepFor(false, false) = %v, want %v", tc.name, got, tc.canSleep)
		}
	}
}

// TestPolicyCallerRouted verifies per-app VPN routing visibility for official
// MyGo sibling packages (routed by default unless excluded or outside Inside).
func TestPolicyCallerRouted(t *testing.T) {
	cases := []struct {
		name string
		p    Policy
		pkg  string
		want bool
	}{
		{"empty package is never routed", Policy{}, "", false},
		{"sibling routed by default", Policy{}, "com.yuanzhe.kyokai", true},
		{"sibling excluded in Outside", Policy{Outside: []string{"com.yuanzhe.kyokai"}}, "com.yuanzhe.kyokai", false},
		{"other sibling still routed when one excluded", Policy{Outside: []string{"com.yuanzhe.kyokai"}}, "com.yuanzhe.androfuse", true},
		{"Inside allowlist includes listed sibling", Policy{Inside: []string{"com.yuanzhe.androfuse"}}, "com.yuanzhe.androfuse", true},
		{"Inside allowlist excludes unlisted sibling", Policy{Inside: []string{"com.yuanzhe.androfuse"}}, "com.yuanzhe.kyokai", false},
	}
	for _, tc := range cases {
		if got := tc.p.CallerRouted(tc.pkg); got != tc.want {
			t.Errorf("%s: CallerRouted(%q) = %v, want %v", tc.name, tc.pkg, got, tc.want)
		}
	}
}

// TestDecideForAlwaysOnTrustedWiFi verifies that Always-on VPN on a trusted
// Wi-Fi sleeps active networks and marks the VPN shell dormant (zero routes /
// zero DNS) instead of disconnecting them, wakes them when leaving, handles
// Wi-Fi-only transitions to mobile data, respects TrustedStayOff, and reverts
// to disconnecting if Always-on VPN is turned off.
func TestDecideForAlwaysOnTrustedWiFi(t *testing.T) {
	home := Link{Connected: true, WiFi: true, SSID: "Home"}
	cafe := Link{Connected: true, WiFi: true, SSID: "Cafe"}
	mobile := Link{Connected: true}

	t.Run("always-on sleeps on trusted wifi and wakes on leaving", func(t *testing.T) {
		p := Policy{TrustedWiFi: []string{"Home"}}
		d := p.DecideFor(home, []string{"et"}, []string{"ts"}, true)
		if !d.DormantVPN || len(d.Stop) != 0 || !slices.Equal(d.Sleep, []string{"et"}) || !slices.Equal(d.Slept, []string{"et"}) {
			t.Fatalf("enter trusted wifi: %+v", d)
		}
		p.Paused, p.Slept = d.Paused, d.Slept
		// Leaving to untrusted Wi-Fi wakes slept networks and clears DormantVPN.
		d2 := p.DecideFor(cafe, nil, []string{"et", "ts"}, true)
		if d2.DormantVPN || !slices.Equal(d2.Wake, []string{"et"}) || len(d2.Slept) != 0 || len(d2.Stop) != 0 {
			t.Fatalf("leave trusted wifi: %+v", d2)
		}
	})

	t.Run("without always-on trusted wifi still disconnects all", func(t *testing.T) {
		p := Policy{TrustedWiFi: []string{"Home"}}
		d := p.DecideFor(home, []string{"et"}, []string{"ts"}, false)
		if d.DormantVPN || len(d.Sleep) != 0 || !slices.Equal(d.Stop, []string{"et", "ts"}) || !slices.Equal(d.Paused, []string{"et", "ts"}) {
			t.Fatalf("without always-on: %+v", d)
		}
	})

	t.Run("leaving trusted wifi to mobile data stops wifi-only and wakes others", func(t *testing.T) {
		p := Policy{TrustedWiFi: []string{"Home"}, WiFiOnly: []string{"ts"}, Slept: []string{"et", "ts"}}
		d := p.DecideFor(mobile, nil, []string{"et", "ts"}, true)
		if d.DormantVPN || !slices.Equal(d.Wake, []string{"et"}) || !slices.Equal(d.Stop, []string{"ts"}) || !slices.Equal(d.Paused, []string{"ts"}) || len(d.Slept) != 0 {
			t.Fatalf("to mobile: %+v", d)
		}
	})

	t.Run("trusted_stay_off under always-on sleeps without remembering for auto-wake", func(t *testing.T) {
		p := Policy{TrustedWiFi: []string{"Home"}, TrustedStayOff: true, Paused: []string{"wf"}}
		d := p.DecideFor(home, []string{"et"}, nil, true)
		if !d.DormantVPN || !slices.Equal(d.Sleep, []string{"et"}) || len(d.Slept) != 0 || !slices.Equal(d.Paused, []string{"wf"}) {
			t.Fatalf("stay off on trusted wifi: %+v", d)
		}
		p.Paused, p.Slept = d.Paused, d.Slept
		d2 := p.DecideFor(cafe, nil, []string{"et"}, true)
		if d2.DormantVPN || len(d2.Wake) != 0 || !slices.Equal(d2.Start, []string{"wf"}) {
			t.Fatalf("stay off after leaving: %+v", d2)
		}
	})

	t.Run("turning always-on off while on trusted wifi disconnects sleeping networks", func(t *testing.T) {
		p := Policy{TrustedWiFi: []string{"Home"}, Slept: []string{"et"}}
		d := p.DecideFor(home, nil, []string{"et"}, false)
		if d.DormantVPN || !slices.Equal(d.Stop, []string{"et"}) || !slices.Equal(d.Paused, []string{"et"}) || len(d.Slept) != 0 {
			t.Fatalf("always-on disabled on trusted wifi: %+v", d)
		}
	})

	t.Run("unpause clears both paused and slept", func(t *testing.T) {
		p := Policy{Paused: []string{"a", "b"}, Slept: []string{"a", "c"}}
		p.Unpause("a")
		if !slices.Equal(p.Paused, []string{"b"}) || !slices.Equal(p.Slept, []string{"c"}) {
			t.Fatalf("after Unpause: paused=%v slept=%v", p.Paused, p.Slept)
		}
	})
}

// TestInboundPowerModesAndEvaluatePowerTier verifies InboundPowerWiFiOrCharging
// (default), InboundPowerAlways, and InboundPowerSleep across Wi-Fi,
// cellular+charging, and cellular+unplugged states as well as EvaluatePowerTier.
func TestInboundPowerModesAndEvaluatePowerTier(t *testing.T) {
	wifiUnplugged := Link{Connected: true, WiFi: true, Charging: false}
	cellCharging := Link{Connected: true, WiFi: false, Charging: true}
	cellUnplugged := Link{Connected: true, WiFi: false, Charging: false}

	// Default (empty) normalizes to wifi_or_charging.
	if got := (Policy{}).EffectiveInboundPower(); got != InboundPowerWiFiOrCharging {
		t.Fatalf("default EffectiveInboundPower = %q, want %q", got, InboundPowerWiFiOrCharging)
	}

	sleepCases := []struct {
		name      string
		mode      InboundPowerMode
		link      Link
		lease     bool
		services  bool
		wantSleep bool
	}{
		{"default wifi_or_charging on Wi-Fi stays Tier-2", "", wifiUnplugged, false, true, false},
		{"default wifi_or_charging on cellular+charging stays Tier-2", "", cellCharging, false, true, false},
		{"default wifi_or_charging on cellular+unplugged sleeps Tier-3", "", cellUnplugged, false, true, true},
		{"default wifi_or_charging active lease never sleeps on cellular", "", cellUnplugged, true, true, false},
		{"always stays Tier-2 on cellular+unplugged", InboundPowerAlways, cellUnplugged, false, true, false},
		{"always without services sleeps Tier-3", InboundPowerAlways, wifiUnplugged, false, false, true},
		{"sleep ignores registered services on Wi-Fi", InboundPowerSleep, wifiUnplugged, false, true, true},
		{"sleep ignores registered services while charging", InboundPowerSleep, cellCharging, false, true, true},
		{"sleep still respects active session lease", InboundPowerSleep, cellUnplugged, true, true, false},
	}
	for _, tc := range sleepCases {
		p := Policy{InboundPower: tc.mode}
		if got := p.ShouldSleepForLink(false, tc.lease, tc.services, tc.link); got != tc.wantSleep {
			t.Errorf("%s: ShouldSleepForLink = %v, want %v", tc.name, got, tc.wantSleep)
		}
	}

	tierCases := []struct {
		name       string
		in         PowerTierInput
		wantTier   localapi.PowerTier
		wantReason PowerTierReason
	}{
		{
			name:       "Tier 1 active lease",
			in:         PowerTierInput{Policy: Policy{}, Link: cellUnplugged, HasRunning: true, HasActiveLeases: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierActive,
			wantReason: PowerReasonActiveLease,
		},
		{
			name:       "Tier 2 passive on Wi-Fi",
			in:         PowerTierInput{Policy: Policy{}, Link: wifiUnplugged, HasRunning: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierPassiveInbound,
			wantReason: PowerReasonPassiveWiFi,
		},
		{
			name:       "Tier 2 passive while charging on cellular",
			in:         PowerTierInput{Policy: Policy{}, Link: cellCharging, HasRunning: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierPassiveInbound,
			wantReason: PowerReasonPassiveCharging,
		},
		{
			name:       "Tier 2 passive always on cellular unplugged",
			in:         PowerTierInput{Policy: Policy{InboundPower: InboundPowerAlways}, Link: cellUnplugged, HasRunning: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierPassiveInbound,
			wantReason: PowerReasonPassiveAlways,
		},
		{
			name:       "Tier 1 awaiting standby on cellular unplugged",
			in:         PowerTierInput{Policy: Policy{}, Link: cellUnplugged, HasRunning: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierActive,
			wantReason: PowerReasonActiveCellularWait,
		},
		{
			name:       "Tier 3 standby on cellular unplugged",
			in:         PowerTierInput{Policy: Policy{}, Link: cellUnplugged, HasStandby: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierStandby,
			wantReason: PowerReasonStandbyCellular,
		},
		{
			name:       "Tier 3 standby under sleep policy",
			in:         PowerTierInput{Policy: Policy{InboundPower: InboundPowerSleep}, Link: wifiUnplugged, HasStandby: true, HasRegisteredServices: true},
			wantTier:   localapi.PowerTierStandby,
			wantReason: PowerReasonStandbyPolicySleep,
		},
		{
			name:       "Tier 3 standby with no enabled networks",
			in:         PowerTierInput{Policy: Policy{}, Link: wifiUnplugged},
			wantTier:   localapi.PowerTierStandby,
			wantReason: PowerReasonNone,
		},
	}
	for _, tc := range tierCases {
		got := EvaluatePowerTier(tc.in)
		if got.Tier != tc.wantTier || got.Reason != tc.wantReason {
			t.Errorf("%s: EvaluatePowerTier = (%q, %q), want (%q, %q)", tc.name, got.Tier, got.Reason, tc.wantTier, tc.wantReason)
		}
	}
}
