//go:build !linux && !windows && !darwin

package dnsmanager

// DefaultSystem is nil where the app cannot route DNS.
func DefaultSystem() System { return nil }
