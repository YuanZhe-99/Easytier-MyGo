//go:build !linux

package supervisor

import "errors"

// packetPair is Linux only (Android is Linux): the library engine runs on
// Android, and macOS has no SOCK_SEQPACKET for AF_UNIX.
func packetPair() (mine, theirs int, err error) {
	return -1, -1, errors.ErrUnsupported
}

// closeFD does nothing where there are no packet sockets.
func closeFD(int) {}
