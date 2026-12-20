package daemon

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestTailscaleUpdateHistory upgrades older state without losing rollout or EasyTier evidence.
func TestTailscaleUpdateHistory(t *testing.T) {
	d := &Daemon{opts: Options{StateDir: t.TempDir(), Logf: t.Logf}}
	if err := os.WriteFile(d.updatesPath(), []byte(`{"easytier":{"untested":true,"installed":"v2.7.1"},"tailscale":{"untested":true,"installed":"1.106.6","failed":"1.107.2"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	d.loadUpdates()
	status := d.coreUpdates()
	if !status[0].Untested || status[1].Untested || status[1].Installed != "1.106.6" || status[1].Failed != "1.107.2" {
		t.Fatalf("unexpected migrated status: %+v", status)
	}
}

// An unattended update installs only a newer release of the channel, never
// a downgrade, and never the version it last rolled back until a newer
// one appears.
func TestPickUpdate(t *testing.T) {
	cases := []struct {
		name            string
		candidates      []string
		current, failed string
		want            string
	}{
		{"newer stable", []string{"v2.7.1"}, "v2.6.4", "", "v2.7.1"},
		{"same", []string{"v2.6.4"}, "v2.6.4", "", ""},
		{"older is no downgrade", []string{"v2.6.3"}, "v2.6.4", "", ""},
		{"newest of the channel", []string{"1.106.3", "1.107.40"}, "1.104.7", "", "1.107.40"},
		{"newest first or not", []string{"1.107.40", "1.106.3"}, "1.104.7", "", "1.107.40"},
		{"failed is skipped", []string{"v2.7.1"}, "v2.6.4", "v2.7.1", ""},
		{"a newer one after a failure", []string{"v2.7.2"}, "v2.6.4", "v2.7.1", "v2.7.2"},
		{"final after its pre-release", []string{"v2.7.0"}, "v2.7.0-rc.1", "", "v2.7.0"},
		{"pre-release of a newer version", []string{"v2.8.0-rc.1"}, "v2.7.1", "", "v2.8.0-rc.1"},
		{"no pre-release of the same version", []string{"v2.7.0-rc.1"}, "v2.7.0", "", ""},
		{"numbers, not text", []string{"v2.10.0"}, "v2.9.9", "", "v2.10.0"},
		{"nothing listed", nil, "v2.6.4", "", ""},
	}
	for _, tc := range cases {
		got, ok := pickUpdate(tc.candidates, tc.current, tc.failed)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: pickUpdate = %q, %v; want %q", tc.name, got, ok, tc.want)
		}
	}
}

// A network counts as back up only on a core started after the update, in
// a state where that core answers; a failure is reported at once, and a
// network the user stopped meanwhile is not held against the update.
func TestUpVerdict(t *testing.T) {
	since := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	after, before := since.Add(5*time.Second), since.Add(-time.Hour)
	cases := []struct {
		name string
		s    localapi.NetworkStatus
		done bool
		err  bool
	}{
		{"connected on the new core", localapi.NetworkStatus{Run: true, State: localapi.StateConnected, StartedAt: after}, true, false},
		{"waiting for a sign-in", localapi.NetworkStatus{Run: true, State: localapi.StateConnecting, StartedAt: after}, true, false},
		{"degraded from outside", localapi.NetworkStatus{Run: true, State: localapi.StateDegraded, StartedAt: after}, true, false},
		{"local failure", localapi.NetworkStatus{Run: true, State: localapi.StateDegraded, Cause: health.CauseLocalFault, StartedAt: after}, false, false},
		{"collector failure", localapi.NetworkStatus{Run: true, State: localapi.StateDegraded, Cause: health.CauseCollector, StartedAt: after}, false, false},
		{"unresponsive", localapi.NetworkStatus{Run: true, State: localapi.StateDegraded, Cause: health.CauseUnresponsive, StartedAt: after}, false, false},
		{"still the old core", localapi.NetworkStatus{Run: true, State: localapi.StateConnected, StartedAt: before}, false, false},
		{"starting", localapi.NetworkStatus{Run: true, State: localapi.StateStarting, StartedAt: after}, false, false},
		{"failed", localapi.NetworkStatus{Run: true, State: localapi.StateFailed, StartedAt: after, Error: "check-config failed"}, false, true},
		{"failed before restarting", localapi.NetworkStatus{Run: true, State: localapi.StateFailed, StartedAt: before}, false, true},
		{"stopped by the user", localapi.NetworkStatus{Run: false, State: localapi.StateStopped}, true, false},
	}
	for _, tc := range cases {
		done, err := upVerdict(tc.s, since)
		if done != tc.done || (err != nil) != tc.err {
			t.Errorf("%s: upVerdict = %v, %v; want %v, error %v", tc.name, done, err, tc.done, tc.err)
		}
	}
}

// A rollout stops at the first step that fails to apply or to confirm and
// undoes that step and every earlier one, newest first; steps after it
// never run.
func TestRollout(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name        string
		applyFail   int // step whose apply fails (-1: none)
		confirmFail int // step whose confirm fails (-1: none)
		wantLog     []string
		wantErr     bool
	}{
		{"all confirmed", -1, -1, []string{"apply 0", "confirm 0", "apply 1", "confirm 1", "apply 2", "confirm 2"}, false},
		{"second does not come up", -1, 1, []string{"apply 0", "confirm 0", "apply 1", "confirm 1", "undo 1", "undo 0"}, true},
		{"first fails to apply", 0, -1, []string{"apply 0", "undo 0"}, true},
		{"last fails to apply", 2, -1, []string{"apply 0", "confirm 0", "apply 1", "confirm 1", "apply 2", "undo 2", "undo 1", "undo 0"}, true},
	}
	for _, tc := range cases {
		var log []string
		var steps []step
		for i := range 3 {
			name := string(rune('0' + i))
			steps = append(steps, step{
				apply: func() error {
					log = append(log, "apply "+name)
					if i == tc.applyFail {
						return boom
					}
					return nil
				},
				confirm: func() error {
					log = append(log, "confirm "+name)
					if i == tc.confirmFail {
						return boom
					}
					return nil
				},
				undo: func() error { log = append(log, "undo "+name); return nil },
			})
		}
		err := rollout(steps)
		if (err != nil) != tc.wantErr || !slices.Equal(log, tc.wantLog) {
			t.Errorf("%s: err %v, log %v; want %v", tc.name, err, log, tc.wantLog)
		}
	}
}

// TestRolloutUndoFailure verifies that the caller can distinguish incomplete recovery.
func TestRolloutUndoFailure(t *testing.T) {
	applyErr, restoreErr := errors.New("new process failed"), errors.New("identity unavailable")
	var restored bool
	err := rollout([]step{
		{apply: func() error { return nil }, undo: func() error { restored = true; return nil }},
		{apply: func() error { return applyErr }, undo: func() error { return restoreErr }},
	})
	if !restored || !errors.Is(err, applyErr) || !errors.Is(err, restoreErr) || !errors.Is(err, errRollback) {
		t.Errorf("undo error lost: %v", err)
	}
}

// An engine's check runs a day after the last one at any time, or once
// within its hour; the next check says when, so the app's own install can
// wait for it.
func TestUpdateSchedule(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, time.Local) }
	anyTime := localapi.CoreUpdatePolicy{Auto: true}
	at3 := localapi.CoreUpdatePolicy{Auto: true, Daily: true, Hour: 3}
	for _, tc := range []struct {
		name    string
		pol     localapi.CoreUpdatePolicy
		checked time.Time
		now     time.Time
		due     bool
		next    time.Time
	}{
		{"off", localapi.CoreUpdatePolicy{Daily: true, Hour: 3}, time.Time{}, at(3, 3, 10), false, time.Time{}},
		{"any time, never checked", anyTime, time.Time{}, at(3, 9, 0), true, at(3, 9, 0)},
		{"any time, checked today", anyTime, at(3, 8, 0), at(3, 9, 0), false, at(4, 8, 0)},
		{"any time, a day later", anyTime, at(2, 8, 0), at(3, 8, 0), true, at(3, 8, 0)},
		{"at 3, inside the hour", at3, at(2, 3, 5), at(3, 3, 10), true, at(3, 3, 10)},
		{"at 3, checked this hour", at3, at(3, 3, 1), at(3, 3, 40), false, at(4, 3, 0)},
		{"at 3, before the hour", at3, at(2, 3, 5), at(3, 2, 50), false, at(3, 3, 0)},
		{"at 3, after the hour", at3, at(2, 3, 5), at(3, 4, 0), false, at(4, 3, 0)},
		{"at 3, switched on (never checked) outside it", at3, time.Time{}, at(3, 12, 0), false, at(4, 3, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := updateDue(tc.pol, tc.checked, tc.now); got != tc.due {
				t.Fatalf("due = %v, want %v", got, tc.due)
			}
			if got := nextUpdate(tc.pol, tc.checked, tc.now); !got.Equal(tc.next) {
				t.Fatalf("next = %v, want %v", got, tc.next)
			}
		})
	}
}
