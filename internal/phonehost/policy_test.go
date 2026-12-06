package phonehost

import (
	"slices"
	"testing"
	"time"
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
	}
}
