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

// FetchGo provides the newest stable Go toolchain for this kind of
// computer under dir: a toolchain already there that is that release
// (kept from an earlier build) is used as it is; otherwise it is
// downloaded from go.dev, checked against the SHA-256 go.dev lists for it
// and unpacked, replacing an older one.
// Returns: the path of its go command.
// Side effects: about 70 MB downloaded and 250 MB written under dir when
// it is not there yet; the caller removes dir (Remove) unless it keeps it.
// Notes: macOS and Linux only (the archive is a .tar.gz). When go.dev
// cannot be reached, a kept toolchain is used.
func FetchGo(ctx context.Context, client *http.Client, dir, goos, goarch string) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	kept, keptVersion := keptGo(dir)
	body, err := get(ctx, client, GoDownloads, 4<<20)
	if err != nil {
		if kept != "" {
			return kept, nil
		}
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
	if kept != "" && keptVersion == f.Version {
		return kept, nil
	}
	data, err := get(ctx, client, "https://dl.google.com/go/"+f.Filename, 512<<20)
	if err != nil {
		return "", fmt.Errorf("%s: %w", f.Filename, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != strings.ToLower(f.SHA256) {
		return "", fmt.Errorf("%s: SHA-256 %s does not match go.dev's %s", f.Filename, got, f.SHA256)
	}
	if err := Remove(filepath.Join(dir, "go")); err != nil {
		return "", fmt.Errorf("removing the older Go toolchain: %w", err)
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

// keptGo finds a toolchain unpacked under dir by an earlier FetchGo.
// Returns: its go command and release ("go1.27.4", the first line of its
// VERSION file), or empty strings when there is none.
func keptGo(dir string) (gocmd, version string) {
	gocmd = filepath.Join(dir, "go", "bin", "go")
	data, err := os.ReadFile(filepath.Join(dir, "go", "VERSION"))
	if err != nil {
		return "", ""
	}
	if _, err := os.Stat(gocmd); err != nil {
		return "", ""
	}
	version, _, _ = strings.Cut(string(data), "\n")
	return gocmd, strings.TrimSpace(version)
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
	const (
		maxFileBytes  = 256 << 20
		maxTotalBytes = 1 << 30
	)
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if strings.Contains(h.Name, `\`) {
			return fmt.Errorf("unsafe name %q", h.Name)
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
			n, err := io.Copy(f, io.LimitReader(tr, maxFileBytes+1))
			if err != nil {
				f.Close()
				return err
			}
			if n > maxFileBytes {
				f.Close()
				_ = os.Remove(target)
				return fmt.Errorf("archive entry %q exceeds file size limit", h.Name)
			}
			total += n
			if total > maxTotalBytes {
				f.Close()
				return fmt.Errorf("archive exceeds total size limit")
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
}
