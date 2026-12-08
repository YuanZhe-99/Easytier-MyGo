//go:build unix

package supervisor

import "syscall"

const desiredFileLimit uint64 = 65536

// RaiseFileLimit raises the daemon's soft RLIMIT_NOFILE cap and explicitly
// calls syscall.Setrlimit so Go clears its saved original soft limit instead of
// restoring a low OS default (such as macOS launchd's 256-FD limit) in child
// engine processes like easytier-core.
//
// Inputs: logf receives a single diagnostic line if raising fails (may be nil).
// Side effects: updates RLIMIT_NOFILE for the current process and all children
// spawned via os/exec thereafter.
// Notes: in Fusion mode every TCP connection routed through EasyTier's
// userspace SOCKS5 server opens sockets in easytier-core; macOS's default 256
// limit quickly exhausts (EMFILE), starving easytier-cli RPC queries.
func RaiseFileLimit(logf func(string, ...any)) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return
	}
	target := computeTargetFileLimit(lim, platformMaxFileLimit())
	candidates := []uint64{target, 10240, 4096}
	var lastErr error
	for _, cur := range candidates {
		if cur == 0 {
			continue
		}
		if lim.Max > 0 && cur > lim.Max {
			cur = lim.Max
		}
		nlim := syscall.Rlimit{Cur: cur, Max: lim.Max}
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &nlim); err == nil {
			return
		} else {
			lastErr = err
		}
	}
	if logf != nil && lastErr != nil {
		logf("raise RLIMIT_NOFILE: %v", lastErr)
	}
}

// computeTargetFileLimit chooses the soft RLIMIT_NOFILE target from the
// current rlimit and any OS-specific per-process ceiling (0 means no extra cap).
func computeTargetFileLimit(lim syscall.Rlimit, osCap uint64) uint64 {
	target := desiredFileLimit
	if lim.Max > 0 && target > lim.Max {
		target = lim.Max
	}
	if osCap > 0 && target > osCap {
		target = osCap
	}
	return target
}
