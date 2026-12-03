// Package systs detects Tailscale's own installation on this computer,
// read only (PLAN.md D8): MyGo never uses, starts, stops or changes it, and
// never runs its programs to find out. Managed tailscaled instances live
// under MyGo's state directory and are not counted.
package systs

import (
	"net"
	"regexp"
	"strings"
)

// Info is what can be told about Tailscale's own installation.
type Info struct {
	// Installed: its program or app is on this computer.
	Installed bool
	// Version is the installed version ("" when it cannot be told).
	Version string
	// Running: its service runs (its service, default socket or macOS
	// network extension is up).
	Running bool
	// TUN: its network device is up, so it routes this computer.
	TUN bool
}

// Detect reports Tailscale's own installation.
// Notes: an up network device of its own implies it is installed and
// running, whatever the platform check found.
func Detect() Info {
	i := detect()
	if TUNUp() {
		i.TUN, i.Installed, i.Running = true, true, true
	}
	return i
}

// TUNUp reports Tailscale's own network device up: "tailscale0" on Linux,
// "Tailscale" on Windows. macOS's utun devices carry no name to tell (not
// detected there). Managed instances use other names ("tsmygo0",
// "MyGo Tailscale").
func TUNUp() bool {
	ifs, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp != 0 && (i.Name == "tailscale0" || i.Name == "Tailscale") {
			return true
		}
	}
	return false
}

// dpkgVersion finds the installed version of package pkg in the contents
// of /var/lib/dpkg/status ("" when it is absent or not installed).
func dpkgVersion(status, pkg string) string {
	re := regexp.MustCompile(`(?ms)^Package: ` + regexp.QuoteMeta(pkg) + `\n(.*?)(?:\n\n|\z)`)
	m := re.FindStringSubmatch(status)
	if m == nil || !regexp.MustCompile(`(?m)^Status: install ok installed$`).MatchString(m[1]) {
		return ""
	}
	if v := regexp.MustCompile(`(?m)^Version: (\S+)$`).FindStringSubmatch(m[1]); v != nil {
		return v[1]
	}
	return ""
}

// cellarVersion reads the version from a Homebrew install path such as
// /opt/homebrew/Cellar/tailscale/1.90.0_1/bin/tailscaled, without
// Homebrew's own revision suffix ("" for other paths).
func cellarVersion(path string) string {
	m := regexp.MustCompile(`/Cellar/tailscale/([^/_]+)(?:_\d+)?/`).FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1]
}

// appExtension reports whether a process name (as the kernel keeps it,
// cut to 16 bytes) is the network extension of Tailscale's macOS app:
// "IPNExtension" from the App Store, the io.tailscale.ipn.macsys system
// extension from the standalone download.
func appExtension(comm string) bool {
	return comm == "IPNExtension" || strings.HasPrefix(comm, "io.tailscale.ipn")
}

// plistVersion reads CFBundleShortVersionString from an app's Info.plist
// (XML form) ("" when absent).
func plistVersion(plist string) string {
	m := regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`).FindStringSubmatch(plist)
	if m == nil {
		return ""
	}
	return m[1]
}

// Homebrew finds Homebrew's open-source Tailscale (`brew install
// tailscale`), which holds tailscaled and tailscale in one directory.
// Returns: that directory, the version Homebrew installed ("" when its
// path does not tell) and false when there is none (always, except on
// macOS).
func Homebrew() (dir, version string, ok bool) { return homebrew() }
