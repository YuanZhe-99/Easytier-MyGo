//go:build unix

package supervisor

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestComputeTargetFileLimit(t *testing.T) {
	cases := []struct {
		name  string
		lim   syscall.Rlimit
		osCap uint64
		want  uint64
	}{
		{"macos cap below 65536", syscall.Rlimit{Cur: 256, Max: ^uint64(0)}, 24576, 24576},
		{"macos cap above 65536", syscall.Rlimit{Cur: 256, Max: ^uint64(0)}, 122880, 65536},
		{"linux high max", syscall.Rlimit{Cur: 1024, Max: 524288}, 0, 65536},
		{"linux low max", syscall.Rlimit{Cur: 1024, Max: 4096}, 0, 4096},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeTargetFileLimit(tc.lim, tc.osCap); got != tc.want {
				t.Fatalf("computeTargetFileLimit(%+v, %d) = %d, want %d", tc.lim, tc.osCap, got, tc.want)
			}
		})
	}
}

// TestRaiseFileLimitInheritedByChild verifies that RaiseFileLimit updates
// RLIMIT_NOFILE and clears Go's saved origRlimitNofile so child processes
// inherit the raised limit instead of a low default such as 256.
func TestRaiseFileLimitInheritedByChild(t *testing.T) {
	RaiseFileLimit(t.Logf)
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	if lim.Cur <= 256 {
		t.Fatalf("RLIMIT_NOFILE Cur = %d, want > 256", lim.Cur)
	}
	out, err := exec.Command("/bin/sh", "-c", "ulimit -n").Output()
	if err != nil {
		t.Skipf("ulimit -n unavailable: %v", err)
	}
	got, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		t.Skipf("non-numeric ulimit -n %q: %v", out, err)
	}
	if got < lim.Cur {
		t.Fatalf("child inherited ulimit -n = %d, parent Cur = %d", got, lim.Cur)
	}
}
