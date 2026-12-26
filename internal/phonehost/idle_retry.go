package phonehost

import "time"

// idleSleepDeadline anchors inactivity to the latest traffic or engine start.
// Screen-off shortening starts no earlier than the screen transition.
func idleSleepDeadline(now, activity, started time.Time, timeout time.Duration, screenOff bool, screenOffAt time.Time, doze bool) time.Time {
	if started.After(activity) {
		activity = started
	}
	if activity.IsZero() {
		activity = now
	}
	if doze {
		timeout = 0
	} else if screenOff && timeout > 30*time.Second {
		timeout = 30 * time.Second
		if screenOffAt.After(activity) {
			activity = screenOffAt
		}
	}
	return activity.Add(timeout)
}

// idleRetry tracks a single operation or readiness check in the idle loop.
type idleRetry struct {
	delay time.Duration
	due   time.Time
}

// earlierIdle returns the first armed deadline, treating zero as disarmed.
func earlierIdle(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// deferUntilReady preserves a pending check across unrelated events.
func (r *idleRetry) deferUntilReady(now time.Time, initial, limit time.Duration) time.Time {
	if !now.Before(r.due) {
		r.delay = min(limit, max(initial, 2*r.delay))
		r.due = now.Add(r.delay)
	}
	return r.due
}

// next applies capped exponential backoff only after failed idle IPC.
func (r *idleRetry) next(now, due time.Time, failed bool) time.Time {
	if !failed {
		*r = idleRetry{}
		return due
	}
	return earlierIdle(due, r.deferUntilReady(now, time.Second, time.Minute))
}
