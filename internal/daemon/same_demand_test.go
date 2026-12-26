package daemon

import (
	"testing"
	"time"
)

// TestFusionExitDemand ensures underlay-only changes and offline deadlines survive deduplication.
func TestFusionExitDemand(t *testing.T) {
	var f fusionState
	now := time.Now()
	in := fusionExitInput{network: "a", online: true, running: true, remotes: []string{"one"}}
	if !f.exitDue(in, now) || f.exitDue(in, now) {
		t.Fatal("unchanged exit repeatedly scheduled")
	}
	in.remotes = []string{"two"}
	if !f.exitDue(in, now) {
		t.Fatal("underlay change ignored")
	}
	in.online = false
	if !f.exitDue(in, now) || f.exitDue(in, now) || !f.exitDue(in, now.Add(10*time.Second)) {
		t.Fatal("offline grace not reconciled")
	}
	if !f.exitDue(fusionExitInput{}, now) || f.exitDue(fusionExitInput{}, now) {
		t.Fatal("exit withdrawal not coalesced")
	}
}
