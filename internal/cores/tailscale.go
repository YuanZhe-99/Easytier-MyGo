package cores

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/blake2s"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// TailscaleDir is the directory under Manager.Dir that holds Tailscale
// cores (<Dir>/tailscale/<version>/), apart from EasyTier cores so that
// List and core switching never see them.
const TailscaleDir = "tailscale"

// Tailscale release tracks.
const (
	TrackStable   = "stable"
	TrackUnstable = "unstable"
)

// TailscaleRelease is one Tailscale package for this platform on
// pkgs.tailscale.com.
type TailscaleRelease struct {
	Version string `json:"version"` // "1.104.7"
	Track   string `json:"track"`   // stable or unstable
	Asset   string `json:"asset"`   // "tailscale_1.104.7_arm64.tgz"
	URL     string `json:"url"`
}

// TailscaleCore is one installed Tailscale core: tailscaled and tailscale
// (plus wintun.dll on Windows) from one verified package.
type TailscaleCore struct {
	Version string `json:"version"`
	Track   string `json:"track"`
	// Package and SHA256 name the verified file it came from.
	Package   string    `json:"package"`
	SHA256    string    `json:"sha256"`
	Installed time.Time `json:"installed"`
	Dir       string    `json:"-"`
	Tested    bool      `json:"-"`
}

// Binaries returns tailscaled and the tailscale CLI.
func (c TailscaleCore) Binaries() (daemon, cli string) {
	return filepath.Join(c.Dir, exe("tailscaled")), filepath.Join(c.Dir, exe("tailscale"))
}

// TrackOf is the track a version belongs to: Tailscale's stable releases
// have an even minor version, unstable ones an odd one.
func TrackOf(version string) string {
	if p := versionParts(version); p[1]%2 == 1 {
		return TrackUnstable
	}
	return TrackStable
}

// versionParts splits "1.104.7" (a leading "v" is ignored).
func versionParts(v string) [3]int {
	var out [3]int
	for i, s := range strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}

// compareVersions orders Tailscale versions numerically.
func compareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] - pb[i]
		}
	}
	return 0
}

// validVersion accepts only "major.minor.patch" in digits, which is all a
// version may contain before it becomes part of a URL or a path.
func validVersion(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 6 || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

func (m *Manager) tailscalePkgs() string {
	if m.TailscalePkgs != "" {
		return strings.TrimRight(m.TailscalePkgs, "/")
	}
	man, _ := third_party.Tailscale()
	return strings.TrimRight(man.Pkgs, "/")
}

// tailscaleAsset is this platform's package name for a version.
func (m *Manager) tailscaleAsset(version string) (string, error) {
	goos, goarch := m.platform()
	arch, ok := third_party.TailscaleArch(goos, goarch)
	if !ok {
		if goos == "darwin" {
			return "", errors.New("Tailscale publishes no standalone tailscaled for macOS; it comes with EasyTier MyGo's own build")
		}
		return "", fmt.Errorf("Tailscale publishes no package for %s/%s", goos, goarch)
	}
	if goos == "windows" {
		return fmt.Sprintf("tailscale-setup-%s-%s.msi", version, arch), nil
	}
	return fmt.Sprintf("tailscale_%s_%s.tgz", version, arch), nil
}

// TailscaleReleaseOf returns the package of one version (to pin or roll
// back to a version that is no longer the newest).
func (m *Manager) TailscaleReleaseOf(version string) (TailscaleRelease, error) {
	version = strings.TrimPrefix(version, "v")
	if !validVersion(version) {
		return TailscaleRelease{}, fmt.Errorf("invalid Tailscale version %q", version)
	}
	asset, err := m.tailscaleAsset(version)
	if err != nil {
		return TailscaleRelease{}, err
	}
	track := TrackOf(version)
	return TailscaleRelease{Version: version, Track: track, Asset: asset,
		URL: m.tailscalePkgs() + "/" + track + "/" + asset}, nil
}

// TailscaleLatest asks pkgs.tailscale.com for the newest version on a
// track ("stable" or "unstable").
// Side effects: one network request.
func (m *Manager) TailscaleLatest(ctx context.Context, track string) (TailscaleRelease, error) {
	if track != TrackStable && track != TrackUnstable {
		return TailscaleRelease{}, fmt.Errorf("unknown Tailscale track %q", track)
	}
	body, err := m.fetch(ctx, m.tailscalePkgs()+"/"+track+"/?mode=json", 1<<20)
	if err != nil {
		return TailscaleRelease{}, err
	}
	var idx struct {
		Version, TarballsVersion, MSIsVersion string
	}
	if err := json.Unmarshal(body, &idx); err != nil {
		return TailscaleRelease{}, fmt.Errorf("Tailscale %s index: %w", track, err)
	}
	v := idx.TarballsVersion
	if goos, _ := m.platform(); goos == "windows" {
		v = idx.MSIsVersion
	}
	if v == "" {
		v = idx.Version
	}
	r, err := m.TailscaleReleaseOf(v)
	if err != nil {
		return TailscaleRelease{}, err
	}
	r.Track, r.URL = track, m.tailscalePkgs()+"/"+track+"/"+r.Asset
	return r, nil
}

// fetch GETs a URL into memory, refusing anything but 200 and more than
// limit bytes.
func (m *Manager) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", path.Base(req.URL.Path), resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: larger than %d bytes", path.Base(req.URL.Path), limit)
	}
	return data, nil
}

// tailscaleRoots are the trusted root keys (Manager.TailscaleRoots, or
// the ones pinned in third_party/tailscale.json).
func (m *Manager) tailscaleRoots() ([]ed25519.PublicKey, error) {
	if m.TailscaleRoots != nil {
		return m.TailscaleRoots, nil
	}
	man, err := third_party.Tailscale()
	if err != nil {
		return nil, err
	}
	return ParseKeys([]byte(strings.Join(man.Roots, "")), "ROOT PUBLIC KEY")
}

// ParseKeys reads a bundle of PEM blocks of one type holding raw ed25519
// public keys (Tailscale's distsign format).
func ParseKeys(bundle []byte, pemType string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for {
		bundle = bytes.TrimSpace(bundle)
		if len(bundle) == 0 {
			break
		}
		b, rest := pem.Decode(bundle)
		if b == nil {
			return nil, errors.New("malformed key bundle")
		}
		if b.Type != pemType || len(b.Bytes) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("unexpected %q block in key bundle", b.Type)
		}
		keys = append(keys, ed25519.PublicKey(b.Bytes))
		bundle = rest
	}
	if len(keys) == 0 {
		return nil, errors.New("empty key bundle")
	}
	return keys, nil
}

func verifyAny(keys []ed25519.PublicKey, msg, sig []byte) bool {
	for _, k := range keys {
		if len(sig) == ed25519.SignatureSize && ed25519.Verify(k, msg, sig) {
			return true
		}
	}
	return false
}

// VerifyTailscalePackage checks a package against Tailscale's distribution
// signatures: the signing-key bundle must be signed by one of roots, and
// the package by one of those signing keys, over blake2s-256(data) followed
// by its length (little-endian uint64).
// Returns: nil only when both signatures hold.
func VerifyTailscalePackage(roots []ed25519.PublicKey, keyBundle, keyBundleSig, data, sig []byte) error {
	if !verifyAny(roots, keyBundle, keyBundleSig) {
		return errors.New("Tailscale's signing keys are not signed by a trusted root key")
	}
	keys, err := ParseKeys(keyBundle, "SIGNING PUBLIC KEY")
	if err != nil {
		return fmt.Errorf("Tailscale signing keys: %w", err)
	}
	sum := blake2s.Sum256(data)
	msg := binary.LittleEndian.AppendUint64(sum[:], uint64(len(data)))
	if !verifyAny(keys, msg, sig) {
		return errors.New("the package signature does not match Tailscale's signing keys")
	}
	return nil
}

// InstallTailscale downloads a Tailscale package, verifies its published
// SHA-256 and its distribution signature, and unpacks tailscaled and
// tailscale (and wintun.dll) into <Dir>/tailscale/<version>/. Other
// installed versions stay, so a version can be rolled back to.
// Side effects: network downloads (tens of MB); on Windows it runs
// `msiexec /a`, which extracts the MSI's files without installing anything.
func (m *Manager) InstallTailscale(ctx context.Context, r TailscaleRelease) (TailscaleCore, error) {
	if !validVersion(r.Version) || r.Asset == "" || strings.ContainsAny(r.Asset, `/\`) {
		return TailscaleCore{}, fmt.Errorf("invalid Tailscale release %q", r.Version)
	}
	roots, err := m.tailscaleRoots()
	if err != nil {
		return TailscaleCore{}, err
	}
	base := m.tailscalePkgs()
	keyBundle, err := m.fetch(ctx, base+"/distsign.pub", 1<<20)
	if err != nil {
		return TailscaleCore{}, err
	}
	keySig, err := m.fetch(ctx, base+"/distsign.pub.sig", 1024)
	if err != nil {
		return TailscaleCore{}, err
	}
	data, err := m.fetch(ctx, r.URL, 512<<20)
	if err != nil {
		return TailscaleCore{}, err
	}
	published, err := m.fetch(ctx, r.URL+".sha256", 1024)
	if err != nil {
		return TailscaleCore{}, err
	}
	if want, got := strings.TrimSpace(string(published)), SHA256(data); want != got {
		return TailscaleCore{}, fmt.Errorf("%s: SHA-256 %s does not match the published %s", r.Asset, got, want)
	}
	sig, err := m.fetch(ctx, r.URL+".sig", 1024)
	if err != nil {
		return TailscaleCore{}, err
	}
	if err := VerifyTailscalePackage(roots, keyBundle, keySig, data, sig); err != nil {
		return TailscaleCore{}, fmt.Errorf("%s: %w", r.Asset, err)
	}
	c := TailscaleCore{Version: r.Version, Track: r.Track, Package: r.Asset, SHA256: SHA256(data), Installed: time.Now().UTC()}
	root := filepath.Join(m.Dir, TailscaleDir)
	err = placeIn(root, r.Version, c, func(dir string) error {
		if strings.HasSuffix(r.Asset, ".msi") {
			return unpackMSI(data, dir)
		}
		return unpackTarball(data, dir)
	})
	if err != nil {
		return TailscaleCore{}, err
	}
	c.Dir = filepath.Join(root, r.Version)
	c.Tested = isTestedTailscale(r.Version)
	return c, nil
}

// unpackTarball extracts tailscaled and tailscale from a Linux tarball
// (tailscale_<v>_<arch>/<name>).
func unpackTarball(data []byte, dest string) error {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	want := map[string]bool{"tailscaled": true, "tailscale": true}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := path.Base(h.Name)
		if h.Typeflag != tar.TypeReg || !want[name] || strings.Count(path.Clean(h.Name), "/") != 1 {
			continue
		}
		if err := writeFrom(tr, filepath.Join(dest, name), 0o755); err != nil {
			return err
		}
		delete(want, name)
	}
	if len(want) > 0 {
		return fmt.Errorf("Tailscale package lacks %v", keys(want))
	}
	return nil
}

// tailscaleWindowsFiles are the files taken from an MSI.
var tailscaleWindowsFiles = []string{"tailscaled.exe", "tailscale.exe", "wintun.dll"}

// unpackMSI writes the MSI next to dest, extracts it with an
// administrative installation (`msiexec /a`, which installs nothing) into
// a scratch directory, and keeps only tailscaleWindowsFiles.
func unpackMSI(data []byte, dest string) error {
	work, err := os.MkdirTemp(filepath.Dir(dest), ".msi-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	msi := filepath.Join(work, "tailscale.msi")
	if err := os.WriteFile(msi, data, 0o600); err != nil {
		return err
	}
	out := filepath.Join(work, "x")
	if err := extractMSI(msi, out); err != nil {
		return err
	}
	found := map[string]string{}
	_ = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && slices.Contains(tailscaleWindowsFiles, strings.ToLower(d.Name())) {
			found[strings.ToLower(d.Name())] = p
		}
		return nil
	})
	for _, name := range tailscaleWindowsFiles {
		src, ok := found[name]
		if !ok {
			return fmt.Errorf("Tailscale MSI lacks %s", name)
		}
		if err := copyFile(src, filepath.Join(dest, name)); err != nil {
			return err
		}
	}
	return nil
}

func writeFrom(r io.Reader, target string, mode os.FileMode) error {
	w, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func isTestedTailscale(version string) bool {
	man, _ := third_party.Tailscale()
	return slices.Contains(man.Tested, version)
}

// TailscaleCores lists the installed Tailscale cores, newest first.
func (m *Manager) TailscaleCores() []TailscaleCore {
	root := filepath.Join(m.Dir, TailscaleDir)
	entries, _ := os.ReadDir(root)
	var out []TailscaleCore
	for _, e := range entries {
		if !e.IsDir() || !validVersion(e.Name()) {
			continue
		}
		var c TailscaleCore
		if ok, err := fsutil.ReadJSON(filepath.Join(root, e.Name(), "core.json"), &c); !ok || err != nil || c.Version != e.Name() {
			continue
		}
		c.Dir = filepath.Join(root, e.Name())
		c.Tested = isTestedTailscale(c.Version)
		if d, cli := c.Binaries(); !exists(d) || !exists(cli) {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b TailscaleCore) int { return compareVersions(b.Version, a.Version) })
	return out
}

// FindTailscale returns an installed Tailscale core by version.
func (m *Manager) FindTailscale(version string) (TailscaleCore, bool) {
	version = strings.TrimPrefix(version, "v")
	for _, c := range m.TailscaleCores() {
		if c.Version == version {
			return c, true
		}
	}
	return TailscaleCore{}, false
}

// RemoveTailscale deletes an installed Tailscale core.
// Notes: the caller makes sure no network runs on it.
func (m *Manager) RemoveTailscale(version string) error {
	version = strings.TrimPrefix(version, "v")
	if !validVersion(version) {
		return fmt.Errorf("cannot remove Tailscale core %q", version)
	}
	return os.RemoveAll(filepath.Join(m.Dir, TailscaleDir, version))
}
