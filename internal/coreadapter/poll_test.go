package coreadapter

import (
	"testing"
	"time"
)

// TestCLIPollBudget checks normal launch counts and bounded fault acceleration.
func TestCLIPollBudget(t *testing.T) {
	now := time.Now()
	var last time.Time
	rounds := 0
	for range 6000 {
		if PollDelay(now, last, 0) == 0 {
			rounds++
			last = now
		}
		now = now.Add(10 * time.Millisecond)
	}
	if rounds != 30 {
		t.Fatalf("%d rounds per minute", rounds)
	}
	if PollDelay(now, now, 1) != time.Second || PollDelay(now, now, 100) != 10*time.Second {
		t.Fatal("unbounded failure polling")
	}
}
