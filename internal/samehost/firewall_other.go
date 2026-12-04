//go:build !windows

package samehost

// AllowInbound has nothing to do on this system.
func AllowInbound(string) error { return nil }

// RemoveInbound has nothing to do on this system.
func RemoveInbound() error { return nil }
