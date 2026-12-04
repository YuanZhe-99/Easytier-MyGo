package tsbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDist serves go.dev's release list and the archives in it, and
// counts the archives downloaded.
type fakeDist struct {
	version   string // the newest stable release listed
	archives  map[string][]byte
	downloads int
	offline   bool
}

func (f *fakeDist) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.offline {
		return nil, errors.New("offline")
	}
	body := []byte{}
	switch {
	case r.URL.String() == GoDownloads:
		data := f.archives[f.version]
		sum := sha256.Sum256(data)
		list := []goRelease{{Version: f.version, Stable: true, Files: []goFile{{
			Filename: f.version + ".linux-amd64.tar.gz", OS: "linux", Arch: "amd64", Kind: "archive",
			Version: f.version, SHA256: hex.EncodeToString(sum[:])}}}}
		body, _ = json.Marshal(list)
	case strings.HasPrefix(r.URL.String(), "https://dl.google.com/go/"):
		f.downloads++
		body = f.archives[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/go/"), ".linux-amd64.tar.gz")]
	default:
		return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewReader(nil)), Request: r}, nil
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

// goArchive is a Go release archive holding only go/VERSION and go/bin/go.
func goArchive(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"go/VERSION": version + "\ntime 2026-12-01\n", "go/bin/go": "#!/bin/sh\n"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// A kept toolchain that is go.dev's newest stable release is used without
// a download; a newer release replaces it; offline, the kept one serves.
func TestFetchGoKeeps(t *testing.T) {
	dist := &fakeDist{version: "go1.27.4", archives: map[string][]byte{
		"go1.27.4": goArchive(t, "go1.27.4"), "go1.27.5": goArchive(t, "go1.27.5"),
	}}
	client := &http.Client{Transport: dist}
	dir := t.TempDir()
	version := func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "go", "VERSION"))
		v, _, _ := strings.Cut(string(data), "\n")
		return v
	}
	steps := []struct {
		name      string
		newest    string
		offline   bool
		downloads int
		want      string
	}{
		{"first build", "go1.27.4", false, 1, "go1.27.4"},
		{"kept, still the newest", "go1.27.4", false, 1, "go1.27.4"},
		{"a newer release", "go1.27.5", false, 2, "go1.27.5"},
		{"go.dev unreachable", "go1.27.5", true, 2, "go1.27.5"},
	}
	for _, s := range steps {
		dist.version, dist.offline = s.newest, s.offline
		gocmd, err := FetchGo(t.Context(), client, dir, "linux", "amd64")
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if gocmd != filepath.Join(dir, "go", "bin", "go") || dist.downloads != s.downloads || version() != s.want {
			t.Fatalf("%s: go %s, %d downloads, version %s", s.name, gocmd, dist.downloads, version())
		}
	}
	// Offline without a kept toolchain there is nothing to build with.
	if _, err := FetchGo(t.Context(), client, t.TempDir(), "linux", "amd64"); err == nil {
		t.Fatal("offline without a toolchain succeeded")
	}
}
