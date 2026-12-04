//go:build linux

package supervisor

import "syscall"

// packetPair makes a connected pair of packet sockets: one IP packet per
// message, both ends blocking.
func packetPair() (mine, theirs int, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		return -1, -1, err
	}
	return fds[0], fds[1], nil
}

// closeFD closes a descriptor.
func closeFD(fd int) { _ = syscall.Close(fd) }
