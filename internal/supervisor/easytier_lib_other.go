//go:build !unix

package supervisor

import "errors"

// packetPair is Unix only: the library engine runs on Android.
func packetPair() (mine, theirs int, err error) {
	return -1, -1, errors.ErrUnsupported
}

// closeFD does nothing where there are no packet sockets.
func closeFD(int) {}
