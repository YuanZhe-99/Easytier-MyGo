package systs

import (
	"io/fs"
	"os"
)

// detect looks for the distribution package's tailscaled and its default
// socket, which managed instances never use.
func detect() Info {
	var i Info
	for _, p := range []string{"/usr/sbin/tailscaled", "/usr/bin/tailscaled", "/usr/local/bin/tailscaled"} {
		if _, err := os.Stat(p); err == nil {
			i.Installed = true
			break
		}
	}
	if b, err := os.ReadFile("/var/lib/dpkg/status"); err == nil {
		if v := dpkgVersion(string(b), "tailscale"); v != "" {
			i.Installed, i.Version = true, v
		}
	}
	for _, p := range []string{"/run/tailscale/tailscaled.sock", "/var/run/tailscale/tailscaled.sock"} {
		if st, err := os.Stat(p); err == nil && st.Mode().Type() == fs.ModeSocket {
			i.Installed, i.Running = true, true
			break
		}
	}
	return i
}

// homebrew: Homebrew's Tailscale is looked for on macOS only.
func homebrew() (string, string, bool) { return "", "", false }
