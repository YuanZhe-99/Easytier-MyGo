//go:build !linux && !windows && !darwin

package systs

// detect knows no installation on other systems.
func detect() Info { return Info{} }

// homebrew: Homebrew's Tailscale is looked for on macOS only.
func homebrew() (string, string, bool) { return "", "", false }
