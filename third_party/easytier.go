// Package third_party embeds the pinned EasyTier release manifest
// (easytier.json): the bundled tag, the versions verified with this build,
// and every platform asset with its SHA-256.
package third_party

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
)

//go:embed easytier.json
var manifestJSON []byte

// Asset is one platform archive of an EasyTier release.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Dir is the archive's top-level directory holding the binaries.
	Dir string `json:"dir"`
}

// Manifest pins the EasyTier core shipped with this build.
type Manifest struct {
	Repository string `json:"repository"`
	License    string `json:"license"`
	Source     string `json:"source"`
	Bundled    string `json:"bundled"`
	// AndroidBundled and AndroidSource pin the EasyTier tag compiled into
	// Android's libeasytier_ffi.so when it differs from the desktop bundled tag.
	AndroidBundled string   `json:"android_bundled,omitempty"`
	AndroidSource  string   `json:"android_source,omitempty"`
	Published      string   `json:"published"`
	Tested         []string `json:"tested"`
	// TestedByOS lists additional EasyTier tags verified on specific operating
	// systems (keyed by GOOS, such as "linux", "darwin", "android") when a tag
	// is not yet verified on every platform.
	TestedByOS map[string][]string `json:"tested_by_os,omitempty"`
	// MiniRepository and MiniTested describe EasyTier mini, which is never
	// bundled: users download it on request.
	MiniRepository string           `json:"mini_repository"`
	MiniTested     []string         `json:"mini_tested"`
	Assets         map[string]Asset `json:"assets"`
}

// BundledFor returns the EasyTier release tag shipped for goos (empty uses
// runtime.GOOS). On Android it returns AndroidBundled when set.
func (m Manifest) BundledFor(goos string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "android" && m.AndroidBundled != "" {
		return m.AndroidBundled
	}
	return m.Bundled
}

// SourceFor returns the upstream EasyTier source URL for goos (empty uses
// runtime.GOOS). On Android it returns AndroidSource when set.
func (m Manifest) SourceFor(goos string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "android" && m.AndroidSource != "" {
		return m.AndroidSource
	}
	return m.Source
}

// IsTested reports whether EasyTier tag is verified on goos (empty uses
// runtime.GOOS), checking both the cross-platform Tested list and TestedByOS.
func (m Manifest) IsTested(tag, goos string) bool {
	if goos == "" {
		goos = runtime.GOOS
	}
	if slices.Contains(m.Tested, tag) {
		return true
	}
	return slices.Contains(m.TestedByOS[goos], tag)
}

// EasyTier parses the embedded manifest.
// Returns: the manifest; an error only if the embedded file is malformed.
func EasyTier() (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		return m, fmt.Errorf("easytier.json: %w", err)
	}
	return m, nil
}

// Platform maps GOOS/GOARCH to the manifest's asset key, e.g. "linux-amd64".
func Platform(goos, goarch string) string { return goos + "-" + goarch }

// EasyTierPlatformName maps GOOS/GOARCH to EasyTier's asset naming:
// "linux-x86_64", "macos-aarch64", "windows-arm64" (Windows uses arm64,
// Linux and macOS use aarch64).
func EasyTierPlatformName(goos, goarch string) (string, bool) {
	osName := map[string]string{"linux": "linux", "darwin": "macos", "windows": "windows"}[goos]
	if osName == "" {
		return "", false
	}
	switch goarch {
	case "amd64":
		return osName + "-x86_64", true
	case "arm64":
		if goos == "windows" {
			return osName + "-arm64", true
		}
		return osName + "-aarch64", true
	}
	return "", false
}
