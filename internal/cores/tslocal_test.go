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
// version not built yet is ErrNotBuilt, not a failure, and keeps its
// version number (macOS Build here offers it).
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
	// Not built yet, it is still named: Build here can offer it.
	if r, err := m.TailscaleLatest(ctx, TrackStable); !errors.Is(err, ErrNotBuilt) || r.Version != "1.106.0" {
		t.Fatalf("1.106.0 is not built: %+v, %v", r, err)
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
	if _, err := m.BuildTailscale(t.Context(), "1.107.55", false, nil); err == nil {
		t.Fatal("an unstable version was built")
	}
	win := &Manager{Dir: m.Dir, GOOS: "windows", GOARCH: "amd64", GoCommand: "go"}
	if _, err := win.BuildTailscale(t.Context(), "1.106.3", false, nil); err == nil {
		t.Fatal("a Windows build was attempted")
	}
	if entries, _ := os.ReadDir(m.Dir); len(entries) != 0 {
		t.Fatalf("a refusal left %d entries", len(entries))
	}
}

// fakeGo writes a go command that "builds" Tailscale without a network:
// it puts a module with a LICENSE into GOMODCACHE, an entry into GOCACHE
// and a file for each binary asked for.
func fakeGo(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake go command is a shell script")
	}
	p := filepath.Join(t.TempDir(), "go")
	script := `#!/bin/sh
case "$1" in
mod) d="$GOMODCACHE/tailscale.com@fake"; mkdir -p "$d" && echo license > "$d/LICENSE" && mkdir -p "$TMPDIR" && echo t > "$TMPDIR/scratch"
     printf '{"Dir":"%s","Origin":{"Hash":"0123456789abcdef0123456789abcdef01234567"}}\n' "$d" ;;
env) echo go1.27.4 ;;
build) while [ $# -gt 0 ]; do [ "$1" = -o ] && out="$2"; shift; done
     echo bin > "$out" && mkdir -p "$GOCACHE" && echo c > "$GOCACHE/entry" ;;
esac
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestBuildTailscaleKeep: a kept build leaves its modules and build cache
// (never its output or temporary files) for the next build; without keep,
// or once the tools are removed, nothing of a build stays.
func TestBuildTailscaleKeep(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), GOOS: "linux", GOARCH: runtime.GOARCH, GoCommand: fakeGo(t)}
	work := m.buildWork()
	kept := []string{
		filepath.Join(work, "w", "gopath", "pkg", "mod", "tailscale.com@fake", "LICENSE"),
		filepath.Join(work, "w", "cache", "go-build", "entry"),
	}
	gone := []string{filepath.Join(work, "out"), filepath.Join(work, "w", "tmp", "scratch")}

	c, err := m.BuildTailscale(t.Context(), "1.106.3", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Origin() != SourceBuiltHere {
		t.Fatalf("source %q", c.Origin())
	}
	for _, p := range kept {
		if !exists(p) {
			t.Errorf("kept build: %s is gone", p)
		}
	}
	for _, p := range gone {
		if exists(p) {
			t.Errorf("kept build: %s stayed", p)
		}
	}
	if m.BuildToolsSize() == 0 {
		t.Error("kept tools have no size")
	}
	if _, ok := m.FindTailscale("1.106.3"); !ok {
		t.Fatal("the build was not installed")
	}

	// Switched off: the next build removes everything, the old tools too.
	if _, err := m.BuildTailscale(t.Context(), "1.106.4", false, nil); err != nil {
		t.Fatal(err)
	}
	if exists(work) {
		t.Error("a build without keep left its directory")
	}

	if _, err := m.BuildTailscale(t.Context(), "1.106.5", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveBuildTools(); err != nil {
		t.Fatal(err)
	}
	if exists(work) || m.BuildToolsSize() != 0 {
		t.Error("RemoveBuildTools left the tools")
	}
	if _, ok := m.FindTailscale("1.106.5"); !ok {
		t.Error("removing the tools removed a core")
	}
}
