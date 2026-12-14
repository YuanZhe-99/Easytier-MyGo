//go:build !windows

package main

// isValidErrPipeID is unused outside Windows (pkexec/osascript already capture stderr).
func isValidErrPipeID(string) bool { return false }

// writeErrPipe is a no-op outside Windows.
func writeErrPipe(string, error) {}
