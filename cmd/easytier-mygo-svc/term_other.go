//go:build !linux && !darwin && !windows

package main

// isTerminal reports false: on other systems the purge never asks, and
// --yes is needed.
func isTerminal(fd uintptr) bool { return false }
