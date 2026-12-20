// Package bundlesig signs and verifies the app bundle's executables, so
// the privileged helper can update itself from a user-writable app
// directory without an administrator prompt: it trusts only files listed
// in a manifest signed with the release key whose public half is embedded
// here (release.pub).
//
//	bundle.json  {"version": "0.1.0", "files": {"easytier-mygo-svc": "<sha256>", …}}
//	bundle.sig   base64 ed25519 signature of bundle.json
package bundlesig

import (
	"crypto/ed25519"
	_ "embed"
	"slices"
	"strings"

	shared "github.com/YuanZhe-99/MyGo-Helper/bundlesig"
)

//go:embed release.pqpub
var releasePQPub string

//go:embed release.pub
var releasePub string

// requireSigned is set to "true" at link time on signed release builds
// (-ldflags "-X github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig.requireSigned=true")
// so `helper install` unconditionally refuses unsigned bundles and cannot be
// downgraded by stripping bundle.json/bundle.sig.
var requireSigned string

// RequireSigned reports whether this build requires signed bundles even for
// initial helper installation.
func RequireSigned() bool { return requireSigned == "true" }

// Files a bundle manifest covers (when present in the directory), including
// Windows driver/DLL companions so every executable or library copied into the
// helper's directory is integrity-verified.
var Files = []string{
	"easytier-mygo-svc", "easytier-core", "easytier-cli", "upx", "upx-COPYING",
	"easytier-mygo-svc.exe", "easytier-core.exe", "easytier-cli.exe", "upx.exe",
	"wintun.dll", "Packet.dll", "WinDivert64.sys",
}

// AllowedFile reports whether name is in the bundle file allowlist.
func AllowedFile(name string) bool { return slices.Contains(Files, name) }

// ErrNoKey reports a development build without an embedded public key.
var ErrNoKey = shared.ErrNoKey

// Manifest preserves the existing signed JSON representation.
type Manifest = shared.Manifest

// Bundle carries only verified contents from the release directory.
type Bundle = shared.Bundle

// PublicKey decodes this application's primary trust anchor.
func PublicKey() (ed25519.PublicKey, error) { return shared.ParsePublicKey(releasePub) }

// RequiresPQ reports whether a second signature is mandatory for release tooling.
func RequiresPQ() bool { return strings.TrimSpace(releasePQPub) != "" }

// Verifier binds this application's file list and optional second trust anchor.
func Verifier(key ed25519.PublicKey) (shared.Verifier, error) {
	pq, err := shared.ParsePQ(releasePQPub)
	return shared.Verifier{Key: key, PQ: pq, AllowedFiles: Files}, err
}

// Sign creates a legacy manifest. Releases with a secondary key use tools/sign.
func Sign(dir, version string, key ed25519.PrivateKey) error {
	return shared.Sign(dir, version, Files, key, nil)
}

// Read returns files that match the exact manifest bytes and both configured keys.
func Read(dir string, key ed25519.PublicKey) (Bundle, error) {
	v, err := Verifier(key)
	if err != nil {
		return Bundle{}, err
	}
	return v.Read(dir)
}

// Verify checks the manifest without installing any files.
func Verify(dir string, key ed25519.PublicKey) (Manifest, error) {
	b, err := Read(dir, key)
	return b.Manifest, err
}

// VerifyExecutablePlatform checks the daemon's native format and CPU architecture.
func VerifyExecutablePlatform(data []byte, goos, goarch string) error {
	return shared.VerifyExecutablePlatform(data, goos, goarch)
}

const packageDomain = "easytier-mygo package v1\n"

// SignPackage retains the standalone package domain used by older releases.
func SignPackage(data []byte, key ed25519.PrivateKey) []byte {
	sig, _ := shared.SignPackage(packageDomain, data, key)
	return sig
}

// VerifyPackage verifies the original application domain and package digest.
func VerifyPackage(data, sig []byte, key ed25519.PublicKey) error {
	return shared.VerifyPackage(packageDomain, data, sig, key)
}
