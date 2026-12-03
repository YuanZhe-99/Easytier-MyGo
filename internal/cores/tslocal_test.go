package cores

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
)

// macPackage builds a MyGo macOS package the way release CI lays it out.
func macPackage(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dir := fmt.Sprintf("tailscale-mygo_%s_darwin_arm64/", version)
	for _, f := range []struct{ name, body string }{
		{dir + "tailscaled", "daemon " + version}, {dir + "tailscale", "cli " + version}, {dir + "LICENSE", "BSD-3-Clause"},
	} {
		tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(f.body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// TestMyGoBuildInstall: on macOS the newest stable version comes from
// MyGo's builds and installs only with the release key's signature; a
// version not built yet is ErrNotBuilt, not a failure.
func TestMyGoBuildInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the package's executables have no .exe name on Windows")
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	data := macPackage(t, "1.104.8")
	files := map[string][]byte{
		"/stable/": []byte(`{"TarballsVersion":"1.106.0"}`),
		"/b/tailscale-v1.104.8/tailscale-mygo_1.104.8_darwin_arm64.tgz":        data,
		"/b/tailscale-v1.104.8/tailscale-mygo_1.104.8_darwin_arm64.tgz.sha256": []byte(SHA256(data)),
		"/b/tailscale-v1.104.8/tailscale-mygo_1.104.8_darwin_arm64.tgz.sig":    bundlesig.SignPackage(data, priv),
		"/b/tailscale-v1.104.6/tailscale-mygo_1.104.6_darwin_arm64.tgz":        data,
		"/b/tailscale-v1.104.6/tailscale-mygo_1.104.6_darwin_arm64.tgz.sha256": []byte(SHA256(data)),
		"/b/tailscale-v1.104.6/tailscale-mygo_1.104.6_darwin_arm64.tgz.sig":    bundlesig.SignPackage(data, otherPriv),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	m := &Manager{Dir: t.TempDir(), GOOS: "darwin", GOARCH: "arm64", TailscalePkgs: srv.URL, TailscaleBuilds: srv.URL + "/b", BuildKey: pub}
	ctx := t.Context()
	if _, err := m.TailscaleLatest(ctx, TrackStable); !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("1.106.0 is not built: %v", err)
	}
	if _, err := m.TailscaleLatest(ctx, TrackUnstable); !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("pre-releases are never built: %v", err)
	}
	r, _ := m.TailscaleReleaseOf("1.106.0")
	if _, err := m.InstallTailscale(ctx, r); !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("installing an unbuilt version: %v", err)
	}
	bad, _ := m.TailscaleReleaseOf("1.104.6")
	if _, err := m.InstallTailscale(ctx, bad); err == nil {
		t.Fatal("a package signed with another key was installed")
	}
	files["/stable/"] = []byte(`{"TarballsVersion":"1.104.8"}`)
	latest, err := m.TailscaleLatest(ctx, TrackStable)
	if err != nil || latest.Version != "1.104.8" || !latest.MyGoBuild {
		t.Fatalf("latest: %+v, %v", latest, err)
	}
	c, err := m.InstallTailscale(ctx, latest)
	if err != nil || c.Origin() != SourceMyGoBuild {
		t.Fatalf("install: %+v, %v", c, err)
	}
	if got := m.TailscaleCores(); len(got) != 1 || got[0].Origin() != SourceMyGoBuild {
		t.Fatalf("installed: %+v", got)
	}
}

// TestAddTailscaleCopies: a core copied in (Homebrew's, or one built
// here) keeps its own copy and its source; the original may go away.
func TestAddTailscaleCopies(t *testing.T) {
	src := t.TempDir()
	for _, n := range []string{exe("tailscaled"), exe("tailscale")} {
		os.WriteFile(filepath.Join(src, n), []byte(n), 0o755)
	}
	m := &Manager{Dir: t.TempDir()}
	c, err := m.addTailscale(src, "1.106.3", TrackStable, src, SourceHomebrew)
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(src) // Homebrew upgraded or removed its own
	got, ok := m.FindTailscale("1.106.3")
	if !ok || got.Origin() != SourceHomebrew || got.SHA256 != c.SHA256 {
		t.Fatalf("found %+v %v", got, ok)
	}
	if _, err := m.addTailscale(t.TempDir(), "1.106.4", TrackStable, "", SourceHomebrew); err == nil {
		t.Fatal("an empty directory was added")
	}
}

// TestBuildTailscaleRefuses: only stable versions are built, and only on
// macOS and Linux; a refusal leaves nothing behind.
func TestBuildTailscaleRefuses(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), GOOS: "linux", GOARCH: "amd64", GoCommand: "go"}
	if _, err := m.BuildTailscale(t.Context(), "1.107.55", nil); err == nil {
		t.Fatal("an unstable version was built")
	}
	win := &Manager{Dir: m.Dir, GOOS: "windows", GOARCH: "amd64", GoCommand: "go"}
	if _, err := win.BuildTailscale(t.Context(), "1.106.3", nil); err == nil {
		t.Fatal("a Windows build was attempted")
	}
	if entries, _ := os.ReadDir(m.Dir); len(entries) != 0 {
		t.Fatalf("a refusal left %d entries", len(entries))
	}
}
