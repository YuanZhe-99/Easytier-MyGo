//go:build windows

package main

import "golang.org/x/sys/windows"

// isTerminal reports whether fd is a console (NUL, a file or a pipe is
// not).
func isTerminal(fd uintptr) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}
