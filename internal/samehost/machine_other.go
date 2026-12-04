//go:build !linux && !windows && !darwin

package samehost

// machineID is unknown on this system: the key is kept as it is.
func machineID() string { return "" }
