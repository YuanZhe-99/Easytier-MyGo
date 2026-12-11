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
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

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

const (
	maxManifestSize = 1 << 20
	maxBundleFile   = 256 << 20
)

// ErrNoKey reports a build without a release public key (development).
var ErrNoKey = errors.New("this build has no release key; bundles cannot be verified")

// Manifest lists the bundle's files and their SHA-256.
type Manifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
}

// PublicKey returns the embedded release key.
func PublicKey() (ed25519.PublicKey, error) {
	s := strings.TrimSpace(releasePub)
	if s == "" {
		return nil, ErrNoKey
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release.pub is malformed")
	}
	return ed25519.PublicKey(b), nil
}

// fileHash returns the hex SHA-256 of the file at p (signing only).
func fileHash(p string) (string, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Sign writes bundle.json and bundle.sig for the executables in dir.
func Sign(dir, version string, key ed25519.PrivateKey) error {
	m := Manifest{Version: version, Files: map[string]string{}}
	for _, f := range Files {
		p := filepath.Join(dir, f)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		h, err := fileHash(p)
		if err != nil {
			return err
		}
		m.Files[f] = h
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("no executables in %s", dir)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), data, 0o644); err != nil {
		return err
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, data))
	return os.WriteFile(filepath.Join(dir, "bundle.sig"), []byte(sig+"\n"), 0o644)
}

// Bundle is a verified bundle: its manifest and the contents of every file
// it lists, exactly the bytes that were hashed during verification.
type Bundle struct {
	Manifest
	// Data maps each manifest file name to its verified contents.
	Data map[string][]byte
}

// Names returns the bundle's file names, sorted.
func (b Bundle) Names() []string {
	names := make([]string, 0, len(b.Data))
	for n := range b.Data {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Read loads dir's bundle, checks the manifest signature with key and every
// listed file's hash, and returns the verified contents.
//
// Inputs: dir, a possibly user-writable app directory; key, the release key.
// Returns: the bundle when everything matches.
// Notes: opens dir via os.OpenRoot and reads each file once via
// ReadRegularFileInRoot (refusing symlinks, junctions, FIFOs, and oversized
// files). Callers install Bundle.Data and never read dir again, closing TOCTOU.
func Read(dir string, key ed25519.PublicKey) (Bundle, error) {
	var b Bundle
	root, err := os.OpenRoot(dir)
	if err != nil {
		return b, fmt.Errorf("open bundle directory: %w", err)
	}
	defer root.Close()
	data, err := fsutil.ReadRegularFileInRoot(root, "bundle.json", maxManifestSize)
	if err != nil {
		return b, fmt.Errorf("unsigned bundle: %w", err)
	}
	sigText, err := fsutil.ReadRegularFileInRoot(root, "bundle.sig", maxManifestSize)
	if err != nil {
		return b, fmt.Errorf("unsigned bundle: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigText)))
	if err != nil || len(sig) != ed25519.SignatureSize || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, data, sig) {
		return b, errors.New("bundle signature does not verify")
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return b, err
	}
	if len(m.Files) == 0 {
		return b, errors.New("bundle manifest lists no files")
	}
	b.Manifest = m
	names := make([]string, 0, len(m.Files))
	for n := range m.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	files := make(map[string][]byte, len(names))
	for _, n := range names {
		if !fsutil.SafePathComponent(n) || !AllowedFile(n) {
			return b, fmt.Errorf("disallowed file name %q in manifest", n)
		}
		content, err := fsutil.ReadRegularFileInRoot(root, n, maxBundleFile)
		if err != nil {
			return b, err
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != m.Files[n] {
			return b, fmt.Errorf("%s does not match the signed manifest", n)
		}
		files[n] = content
	}
	b.Data = files
	return b, nil
}

// Verify checks dir's manifest signature with key and every listed file's
// hash. Returns the manifest when everything matches.
// Notes: a check only; installing a bundle uses Read and its Data.
func Verify(dir string, key ed25519.PublicKey) (Manifest, error) {
	b, err := Read(dir, key)
	return b.Manifest, err
}

// packageDomain separates a package signature from a bundle manifest's,
// so neither can stand for the other.
const packageDomain = "easytier-mygo package v1\n"

func packageMessage(data []byte) []byte {
	sum := sha256.Sum256(data)
	return append([]byte(packageDomain), sum[:]...)
}

// SignPackage returns the signature of a downloadable package that the
// release builds (MyGo's builds of Tailscale for macOS): base64 ed25519
// over a domain prefix and the package's SHA-256.
func SignPackage(data []byte, key ed25519.PrivateKey) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, packageMessage(data))) + "\n")
}

// VerifyPackage checks a signature written by SignPackage.
// Returns: nil only when key signed exactly these bytes.
func VerifyPackage(data, sig []byte, key ed25519.PublicKey) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize || len(key) != ed25519.PublicKeySize {
		return errors.New("the package signature is malformed")
	}
	if !ed25519.Verify(key, packageMessage(data), raw) {
		return errors.New("the package is not signed by EasyTier MyGo's release key")
	}
	return nil
}
