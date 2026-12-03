package tsbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickGo(t *testing.T) {
	sum := strings.Repeat("a", 64)
	list := []goRelease{
		{Version: "go1.28rc1", Stable: false, Files: []goFile{{Filename: "go1.28rc1.darwin-arm64.tar.gz", OS: "darwin", Arch: "arm64", Kind: "archive", SHA256: sum}}},
		{Version: "go1.27.4", Stable: true, Files: []goFile{
			{Filename: "go1.27.4.darwin-arm64.pkg", OS: "darwin", Arch: "arm64", Kind: "installer", SHA256: sum},
			{Filename: "go1.27.4.darwin-arm64.tar.gz", OS: "darwin", Arch: "arm64", Kind: "archive", SHA256: sum},
		}},
	}
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"darwin", "arm64", "go1.27.4.darwin-arm64.tar.gz"}, // the stable archive, not the release candidate or installer
		{"darwin", "amd64", ""},
	} {
		f, ok := pickGo(list, tc.goos, tc.goarch)
		if f.Filename != tc.want || ok != (tc.want != "") {
			t.Errorf("%s/%s: got %q %v", tc.goos, tc.goarch, f.Filename, ok)
		}
	}
}

func TestLDFlags(t *testing.T) {
	commit := strings.Repeat("0123456789", 4)
	f := LDFlags("1.106.3", commit)
	for _, want := range []string{"version.shortStamp=1.106.3", "version.longStamp=1.106.3-mygo", "gitCommitStamp=" + commit} {
		if !strings.Contains(f, want) {
			t.Errorf("%q lacks %q", f, want)
		}
	}
	if strings.Contains(LDFlags("1.106.3", "not a commit"), "gitCommitStamp") {
		t.Error("a malformed commit was stamped")
	}
}

// TestEnvIsolated: a build reads none of the user's Go settings and
// writes only under its work directory.
func TestEnvIsolated(t *testing.T) {
	work := filepath.Join(t.TempDir(), "w")
	t.Setenv("GOFLAGS", "-mod=vendor")
	t.Setenv("GOPROXY", "https://proxy.example")
	for _, kv := range Env(work) {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "TMPDIR", "TMP", "TEMP",
			"GOPATH", "GOMODCACHE", "GOCACHE":
			if !strings.HasPrefix(v, work) {
				t.Errorf("%s=%s is outside the work directory", k, v)
			}
		case "GOFLAGS":
			if v != "-modcacherw" {
				t.Errorf("GOFLAGS=%s", v)
			}
		case "GOPROXY":
			if v != "https://proxy.golang.org" {
				t.Errorf("GOPROXY=%s", v)
			}
		case "GOENV", "GOTELEMETRY":
			if v != "off" {
				t.Errorf("%s=%s", k, v)
			}
		}
	}
}

func TestUntarRefusesEscape(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	zw.Close()
	if err := untar(buf.Bytes(), t.TempDir()); err == nil {
		t.Fatal("a name outside the directory was unpacked")
	}
}
