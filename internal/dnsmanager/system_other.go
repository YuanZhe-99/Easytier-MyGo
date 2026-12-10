//go:build !linux && !windows && !darwin

package dnsmanager

import "net/netip"

// DefaultSystem is nil where the app cannot route DNS.
func DefaultSystem() System { return nil }

// DefaultUpstreams returns nil on unsupported platforms.
func DefaultUpstreams() []netip.AddrPort { return nil }
