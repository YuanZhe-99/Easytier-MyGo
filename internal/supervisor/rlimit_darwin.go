//go:build darwin

package supervisor

import "syscall"

// platformMaxFileLimit reads macOS's kern.maxfilesperproc ceiling so
// setrlimit(RLIMIT_NOFILE) never fails with EINVAL when Rlimit.Max is unlimited.
func platformMaxFileLimit() uint64 {
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil && n > 0 {
		return uint64(n)
	}
	return 10240
}
