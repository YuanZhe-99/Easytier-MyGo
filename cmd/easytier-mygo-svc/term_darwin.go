//go:build darwin

package main

import "golang.org/x/sys/unix"

// isTerminal reports whether fd is a terminal: the terminal driver answers
// for it (a file, a pipe or /dev/null does not).
func isTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TIOCGETA)
	return err == nil
}
