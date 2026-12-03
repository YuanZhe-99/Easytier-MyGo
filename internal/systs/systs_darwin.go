package systs

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// detect looks for each way Tailscale installs on macOS: the app (App Store
// or standalone, both in /Applications) and the open-source tailscaled
// (Homebrew). Running is the app's network extension being up or
// tailscaled's default socket being there; managed instances use neither.
func detect() Info {
	var i Info
	if b, err := os.ReadFile("/Applications/Tailscale.app/Contents/Info.plist"); err == nil {
		i.Installed, i.Version = true, plistVersion(string(b))
	}
	if _, v, ok := homebrew(); ok {
		i.Installed = true
		if i.Version == "" {
			i.Version = v
		}
	}
	if st, err := os.Stat("/var/run/tailscaled.socket"); err == nil && st.Mode().Type() == fs.ModeSocket {
		i.Installed, i.Running = true, true
	}
	if extensionRunning() {
		i.Installed, i.Running = true, true
	}
	return i
}

// homebrew follows Homebrew's tailscaled link (Apple silicon, then Intel)
// into its Cellar directory.
func homebrew() (string, string, bool) {
	for _, p := range []string{"/opt/homebrew/bin/tailscaled", "/usr/local/bin/tailscaled"} {
		if t, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Dir(t), cellarVersion(t), true
		}
	}
	return "", "", false
}

// extensionRunning reports a process of the app's network extension,
// read from the kernel's process list (nothing is run to find out).
func extensionRunning() bool {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return false
	}
	for _, p := range procs {
		if appExtension(unix.ByteSliceToString(p.Proc.P_comm[:])) {
			return true
		}
	}
	return false
}
