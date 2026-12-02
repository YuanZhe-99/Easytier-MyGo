package main

import (
	"context"
	"fmt"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// tailscaleCheck prints the pinned Tailscale version (third_party/tailscale.json)
// against the latest stable release. It is informational: Tailscale is never
// bundled, so a newer release never fails -strict; it is added to "tested"
// after its live checks pass.
// Side effects: one request to pkgs.tailscale.com.
func tailscaleCheck() {
	m, err := third_party.Tailscale()
	if err != nil {
		fmt.Printf("%-9s %v\n", "Tailscale", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The track's index is the same for every platform; ask as linux/amd64
	// so the check also runs on a Mac.
	r, err := (&cores.Manager{GOOS: "linux", GOARCH: "amd64"}).TailscaleLatest(ctx, cores.TrackStable)
	if err != nil {
		fmt.Printf("%-9s pinned %-10s latest unknown (%v)\n", "Tailscale", m.Pinned, err)
		return
	}
	state := "current"
	switch {
	case newerTag(r.Version, m.Pinned):
		state = "newer release (not bundled; test, then add to tested)"
	case newerTag(m.Pinned, r.Version):
		state = "ahead of latest"
	}
	fmt.Printf("%-9s pinned %-10s latest %-10s %s\n", "Tailscale", m.Pinned, r.Version, state)
}
