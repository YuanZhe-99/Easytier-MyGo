package cores

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/blake2s"

	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

// distKeys is a root key and a signing key in Tailscale's distsign layout.
type distKeys struct {
	rootPub           ed25519.PublicKey
	signPriv          ed25519.PrivateKey
	bundle, bundleSig []byte
}

func newDistKeys(t *testing.T) distKeys {
	t.Helper()
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	signPub, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	bundle := pem.EncodeToMemory(&pem.Block{Type: "SIGNING PUBLIC KEY", Bytes: signPub})
	return distKeys{rootPub: rootPub, signPriv: signPriv, bundle: bundle, bundleSig: ed25519.Sign(rootPriv, bundle)}
}

func (k distKeys) sign(data []byte) []byte {
	sum := blake2s.Sum256(data)
	return ed25519.Sign(k.signPriv, binary.LittleEndian.AppendUint64(sum[:], uint64(len(data))))
}

// A package installs only when the key bundle chains to a trusted root
// and the package signature covers its exact bytes and length.
func TestVerifyTailscalePackage(t *testing.T) {
	k := newDistKeys(t)
	other := newDistKeys(t)
	data := []byte("tailscale package")
	sum := blake2s.Sum256(data)
	noLength := ed25519.Sign(k.signPriv, sum[:])
	roots := []ed25519.PublicKey{k.rootPub}
	cases := []struct {
		name              string
		bundle, bundleSig []byte
		data, sig         []byte
		ok                bool
	}{
		{"valid", k.bundle, k.bundleSig, data, k.sign(data), true},
		{"tampered package", k.bundle, k.bundleSig, append([]byte("x"), data...), k.sign(data), false},
		{"untrusted root", other.bundle, other.bundleSig, data, other.sign(data), false},
		{"bundle swapped under a valid signature", other.bundle, k.bundleSig, data, other.sign(data), false},
		{"signed without the length", k.bundle, k.bundleSig, data, noLength, false},
		{"truncated signature", k.bundle, k.bundleSig, data, k.sign(data)[:32], false},
	}
	for _, tc := range cases {
		err := VerifyTailscalePackage(roots, tc.bundle, tc.bundleSig, tc.data, tc.sig)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestPinnedRootsParse(t *testing.T) {
	roots, err := (&Manager{}).tailscaleRoots()
	if err != nil || len(roots) != 2 {
		t.Fatalf("pinned roots: %d, %v", len(roots), err)
	}
}

func TestTailscaleVersions(t *testing.T) {
	for _, tc := range []struct {
		v     string
		valid bool
		track string
	}{
		{"1.104.7", true, TrackStable}, {"1.107.55", true, TrackUnstable}, {"1.104", false, ""},
		{"1.104.7/../x", false, ""}, {"1.104.7-rc", false, ""}, {"", false, ""},
	} {
		if got := validVersion(tc.v); got != tc.valid {
			t.Errorf("validVersion(%q) = %v", tc.v, got)
		}
		if tc.valid && TrackOf(tc.v) != tc.track {
			t.Errorf("TrackOf(%q) = %s", tc.v, TrackOf(tc.v))
		}
	}
	m := &Manager{GOOS: "windows", GOARCH: "386", TailscalePkgs: "https://pkgs.example"}
	if r, err := m.TailscaleReleaseOf("v1.107.55"); err != nil || r.Asset != "tailscale-setup-1.107.55-x86.msi" ||
		r.URL != "https://pkgs.example/unstable/tailscale-setup-1.107.55-x86.msi" {
		t.Fatalf("release: %+v, %v", r, err)
	}
	mac := &Manager{GOOS: "darwin", GOARCH: "arm64", TailscaleBuilds: "https://builds.example/dl"}
	if r, err := mac.TailscaleReleaseOf("1.104.7"); err != nil || !r.MyGoBuild ||
		r.URL != "https://builds.example/dl/tailscale-v1.104.7/tailscale-mygo_1.104.7_darwin_arm64.tgz" {
		t.Fatalf("macOS release: %+v, %v", r, err)
	}
	if _, err := mac.TailscaleReleaseOf("1.107.55"); !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("an unstable version has no MyGo build: %v", err)
	}
}

// tarball builds a Linux package the way Tailscale lays it out.
func tarball(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dir := fmt.Sprintf("tailscale_%s_amd64/", version)
	for _, f := range []struct{ name, body string }{
		{dir + "tailscaled", "daemon " + version}, {dir + "tailscale", "cli " + version},
		{dir + "systemd/tailscaled.service", "[Unit]"},
	} {
		tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(f.body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// pkgsServer serves a distribution server for linux/amd64 packages.
func pkgsServer(t *testing.T, k distKeys, latest string, packages map[string][]byte, badSum bool) *httptest.Server {
	t.Helper()
	files := map[string][]byte{"/distsign.pub": k.bundle, "/distsign.pub.sig": k.bundleSig,
		"/stable/": []byte(fmt.Sprintf(`{"TarballsVersion":%q,"Version":%q}`, latest, latest))}
	for v, data := range packages {
		p := fmt.Sprintf("/%s/tailscale_%s_amd64.tgz", TrackOf(v), v)
		sum := SHA256(data)
		if badSum {
			sum = strings.Repeat("0", 64)
		}
		files[p], files[p+".sha256"], files[p+".sig"] = data, []byte(sum), k.sign(data)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallTailscaleKeepsVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux package's executables have no .exe name on Windows")
	}
	k := newDistKeys(t)
	srv := pkgsServer(t, k, "1.104.8", map[string][]byte{"1.104.7": tarball(t, "1.104.7"), "1.104.8": tarball(t, "1.104.8")}, false)
	m := &Manager{Dir: t.TempDir(), GOOS: "linux", GOARCH: "amd64", TailscalePkgs: srv.URL, TailscaleRoots: []ed25519.PublicKey{k.rootPub}}
	ctx := t.Context()
	latest, err := m.TailscaleLatest(ctx, TrackStable)
	if err != nil || latest.Version != "1.104.8" {
		t.Fatalf("latest: %+v, %v", latest, err)
	}
	old, _ := m.TailscaleReleaseOf("1.104.7")
	for _, r := range []TailscaleRelease{old, latest} {
		if _, err := m.InstallTailscale(ctx, r); err != nil {
			t.Fatalf("install %s: %v", r.Version, err)
		}
	}
	got := m.TailscaleCores()
	if len(got) != 2 || got[0].Version != "1.104.8" || got[1].Version != "1.104.7" || got[1].Origin() != SourceOfficial {
		t.Fatalf("installed: %+v", got)
	}
	daemon, _ := got[1].Binaries()
	if b, _ := os.ReadFile(daemon); string(b) != "daemon 1.104.7" {
		t.Fatalf("tailscaled holds %q", b)
	}
	if _, err := os.Stat(filepath.Join(got[0].Dir, "tailscaled.service")); err == nil {
		t.Fatal("only tailscaled and tailscale are kept")
	}
	if len(m.List()) != 0 || m.Remove(TailscaleDir) == nil {
		t.Fatal("Tailscale cores must stay out of the EasyTier core list")
	}
	if err := m.RemoveTailscale("1.104.8"); err != nil || len(m.TailscaleCores()) != 1 {
		t.Fatalf("remove: %v, left %+v", err, m.TailscaleCores())
	}
}

func TestInstallTailscaleRefusesWrongSum(t *testing.T) {
	k := newDistKeys(t)
	srv := pkgsServer(t, k, "1.104.7", map[string][]byte{"1.104.7": tarball(t, "1.104.7")}, true)
	m := &Manager{Dir: t.TempDir(), GOOS: "linux", GOARCH: "amd64", TailscalePkgs: srv.URL, TailscaleRoots: []ed25519.PublicKey{k.rootPub}}
	r, _ := m.TailscaleReleaseOf("1.104.7")
	if _, err := m.InstallTailscale(t.Context(), r); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected a SHA-256 refusal, got %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Dir, TailscaleDir)); len(entries) != 0 {
		t.Fatalf("a refused package left %d entries", len(entries))
	}
}

// TestLiveTailscaleInstall downloads the pinned version from
// pkgs.tailscale.com (TAILSCALE_PKGS_LIVE=1): the tarball on Linux, the MSI
// (unpacked with msiexec /a) on Windows.
func TestLiveTailscaleInstall(t *testing.T) {
	if os.Getenv("TAILSCALE_PKGS_LIVE") == "" {
		t.Skip("TAILSCALE_PKGS_LIVE not set")
	}
	m := &Manager{Dir: t.TempDir()}
	latest, err := m.TailscaleLatest(t.Context(), TrackStable)
	if err != nil {
		t.Fatal(err)
	}
	man, err := third_party.Tailscale()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("latest stable: %s, pinned: %s", latest.Version, man.Pinned)
	r, err := m.TailscaleReleaseOf(man.Pinned)
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.InstallTailscale(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	daemon, _ := c.Binaries()
	out, err := exec.Command(daemon, "--version").Output()
	if err != nil || !strings.HasPrefix(string(out), man.Pinned) {
		t.Fatalf("tailscaled --version: %q, %v", out, err)
	}
	t.Logf("installed %s from %s (sha256 %s) into %s", c.Version, c.Package, c.SHA256[:12], c.Dir)
}
