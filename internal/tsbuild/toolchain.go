package tsbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// GoDownloads is the official list of Go releases.
const GoDownloads = "https://go.dev/dl/?mode=json"

// goFile is one file of a Go release in the go.dev list.
type goFile struct {
	Filename, OS, Arch, Version, SHA256, Kind string
	Size                                      int64
}

// goRelease is one Go release in the go.dev list.
type goRelease struct {
	Version string
	Stable  bool
	Files   []goFile
}

// pickGo chooses the newest stable release's archive for a platform
// from the go.dev list (newest first).
// Returns: false when no stable release has an archive for it.
func pickGo(list []goRelease, goos, goarch string) (goFile, bool) {
	for _, r := range list {
		if !r.Stable {
			continue
		}
		for _, f := range r.Files {
			if f.Kind == "archive" && f.OS == goos && f.Arch == goarch && strings.HasSuffix(f.Filename, ".tar.gz") &&
				len(f.SHA256) == 64 && !strings.ContainsAny(f.Filename, `/\`) {
				return f, true
			}
		}
	}
	return goFile{}, false
}

// FetchGo downloads the newest stable Go toolchain for this kind of
// computer from go.dev, checks the SHA-256 that go.dev lists for it and
// unpacks it under dir.
// Returns: the path of its go command.
// Side effects: about 70 MB downloaded and 250 MB written under dir,
// which the caller removes (Remove).
// Notes: macOS and Linux only (the archive is a .tar.gz).
func FetchGo(ctx context.Context, client *http.Client, dir, goos, goarch string) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	body, err := get(ctx, client, GoDownloads, 4<<20)
	if err != nil {
		return "", fmt.Errorf("the list of Go releases: %w", err)
	}
	var list []goRelease
	if err := json.Unmarshal(body, &list); err != nil {
		return "", fmt.Errorf("the list of Go releases: %w", err)
	}
	f, ok := pickGo(list, goos, goarch)
	if !ok {
		return "", ErrNoToolchain
	}
	data, err := get(ctx, client, "https://dl.google.com/go/"+f.Filename, 512<<20)
	if err != nil {
		return "", fmt.Errorf("%s: %w", f.Filename, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != strings.ToLower(f.SHA256) {
		return "", fmt.Errorf("%s: SHA-256 %s does not match go.dev's %s", f.Filename, got, f.SHA256)
	}
	if err := untar(data, dir); err != nil {
		return "", fmt.Errorf("%s: %w", f.Filename, err)
	}
	gocmd := filepath.Join(dir, "go", "bin", "go")
	if _, err := os.Stat(gocmd); err != nil {
		return "", fmt.Errorf("%s holds no go command", f.Filename)
	}
	return gocmd, nil
}

// get fetches a URL into memory, refusing anything but 200 and more than
// limit bytes.
func get(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}

// untar unpacks a .tar.gz of directories and regular files under dir,
// refusing names that leave it; links and other entries are skipped (Go's
// archives have none that matter).
func untar(data []byte, dir string) error {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("unsafe name %q", h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
}
