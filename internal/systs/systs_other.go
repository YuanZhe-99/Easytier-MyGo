//go:build !linux && !windows && !darwin

package systs

// detect knows no installation on other systems.
func detect() Info { return Info{} }
