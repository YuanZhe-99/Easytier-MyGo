package third_party

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed tailscale.json
var tailscaleJSON []byte

// TailscaleManifest pins what this build knows about Tailscale cores, which
// are never bundled: the distribution server, the version installed by
// default, the versions verified with this build, and the root keys that
// sign the server's signing keys (copied from tailscale.com, BSD-3-Clause).
type TailscaleManifest struct {
	Repository string `json:"repository"`
	License    string `json:"license"`
	Pkgs       string `json:"pkgs"`
	// MacOSBuilds is where release CI publishes MyGo's macOS builds of
	// tailscaled (PLAN.md D1): <MacOSBuilds>/tailscale-v<version>/<package>.
	MacOSBuilds string   `json:"macos_builds"`
	Pinned      string   `json:"pinned"`
	Tested      []string `json:"tested"`
	RootsSource string   `json:"roots_source"`
	// Roots are PEM "ROOT PUBLIC KEY" blocks (ed25519).
	Roots []string `json:"roots"`
}

// Tailscale parses the embedded Tailscale manifest.
// Returns: the manifest; an error only if the embedded file is malformed.
func Tailscale() (TailscaleManifest, error) {
	var m TailscaleManifest
	if err := json.Unmarshal(tailscaleJSON, &m); err != nil {
		return m, fmt.Errorf("tailscale.json: %w", err)
	}
	return m, nil
}

// TailscaleArch maps GOOS/GOARCH to the architecture name in Tailscale's
// package names: tarballs (Linux) use Go's names, MSIs (Windows) call 386
// "x86".
// Returns: false for a platform without an official package (macOS).
func TailscaleArch(goos, goarch string) (string, bool) {
	switch goos {
	case "linux":
		switch goarch {
		case "amd64", "arm64", "386", "arm", "riscv64":
			return goarch, true
		}
	case "windows":
		switch goarch {
		case "amd64", "arm64":
			return goarch, true
		case "386":
			return "x86", true
		}
	}
	return "", false
}
