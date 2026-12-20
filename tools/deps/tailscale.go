package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

const tailscaleManifestPath = "third_party/tailscale.json"

// tailscaleLatest is the latest stable Tailscale release.
// Side effects: one request to pkgs.tailscale.com.
func tailscaleLatest() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The track's index is the same for every platform; ask as linux/amd64
	// so the check also runs on a Mac.
	r, err := (&cores.Manager{GOOS: "linux", GOARCH: "amd64"}).TailscaleLatest(ctx, cores.TrackStable)
	if err != nil {
		return "", err
	}
	return r.Version, nil
}

// tailscaleCheck prints the pinned Tailscale version (third_party/tailscale.json)
// against the latest stable release.
// Returns: true when a newer stable release exists (Tailscale follows its
// releases like MyGo and EasyTier, so -strict fails); an unreachable server
// is reported, not an error.
// Side effects: one request to pkgs.tailscale.com.
func tailscaleCheck() bool {
	m, err := third_party.Tailscale()
	if err != nil {
		fmt.Printf("%-9s %v\n", "Tailscale", err)
		return false
	}
	fmt.Printf("Adapter   LocalAPI %s (Tailscale %s reference)\n", ts.LocalAPIVersion, ts.ReferenceVersion)
	latest, err := tailscaleLatest()
	if err != nil {
		fmt.Printf("%-9s pinned %-10s latest unknown (%v)\n", "Tailscale", m.Pinned, err)
		return false
	}
	state, outdated := "current", false
	switch {
	case newerTag(latest, m.Pinned):
		state, outdated = "UPDATE AVAILABLE", true
	case newerTag(m.Pinned, latest):
		state = "ahead of latest"
	}
	fmt.Printf("%-9s pinned %-10s latest %-10s %s\n", "Tailscale", m.Pinned, latest, state)
	return outdated
}

// tailscaleUpdate pins version (latest stable when "") in
// third_party/tailscale.json.
// Side effects: updates only the distribution pin, retaining the root keys.
func tailscaleUpdate(version string) error {
	m, err := third_party.Tailscale()
	if err != nil {
		return err
	}
	if version == "" {
		if version, err = tailscaleLatest(); err != nil {
			return err
		}
	}
	m.Pinned = version
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	if err := os.WriteFile(tailscaleManifestPath, buf.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Printf("Tailscale pinned to %s (LocalAPI %s, reference %s)\n", m.Pinned, ts.LocalAPIVersion, ts.ReferenceVersion)
	return nil
}
