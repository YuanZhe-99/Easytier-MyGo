package phonehost

import (
	"testing"
	"time"
)

// TestIdleSleepDeadline checks that retries and readiness checks cannot refresh inactivity.
func TestIdleSleepDeadline(t *testing.T) {
	now := time.Unix(123456, 0)
	old := now.Add(-time.Minute)
	recent := now.Add(-10 * time.Second)
	for _, tc := range []struct {
		name                     string
		activity, started, offAt time.Time
		doze                     bool
		want                     time.Time
	}{
		{name: "traffic", activity: recent, started: old, want: recent.Add(5 * time.Minute)},
		{name: "restart", activity: old, started: recent, want: recent.Add(5 * time.Minute)},
		{name: "screen off", activity: old, offAt: recent, want: recent.Add(30 * time.Second)},
		{name: "screen off traffic", activity: recent, offAt: old, want: recent.Add(30 * time.Second)},
		{name: "doze", activity: old, offAt: recent, doze: true, want: old},
		{name: "no history", want: now.Add(5 * time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := idleSleepDeadline(now, tc.activity, tc.started, (Policy{}).IdleTimeout(), !tc.offAt.IsZero(), tc.offAt, tc.doze)
			if !got.Equal(tc.want) {
				t.Fatalf("deadline %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIdleRetryDeadline checks failure recovery without extending an earlier policy deadline.
func TestIdleRetryDeadline(t *testing.T) {
	var retries idleRetry
	now := time.Unix(123456, 0)
	for i := range 12 {
		next := retries.next(now, time.Time{}, true)
		if next.Sub(now) != min(time.Second<<i, time.Minute) {
			t.Fatalf("backoff %v", next.Sub(now))
		}
		if !retries.next(now.Add(time.Millisecond), time.Time{}, true).Equal(next) {
			t.Fatal("early event moved retry")
		}
		now = next
	}
	early := now.Add(time.Second)
	if !retries.next(now, early, true).Equal(early) {
		t.Fatal("postponed policy deadline")
	}
	if !retries.next(now, time.Time{}, false).IsZero() {
		t.Fatal("kept retry armed after success")
	}
	if !retries.next(now, time.Time{}, true).Equal(early) {
		t.Fatal("failed to reset")
	}
}
