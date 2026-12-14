// Command deps keeps the upstream pins current: the MyGo module, the
// bundled EasyTier release (third_party/easytier.json) and the Tailscale
// version installed by default (third_party/tailscale.json).
//
//	go run ./tools/deps check [-strict]          compare pins with the latest releases
//	go run ./tools/deps update [-easytier TAG] [-tailscale VER]
//	                                             move the pins (latest stable unless given)
//	go run ./tools/deps fetch [-platform P]      download, verify and unpack the bundled core
//
// fetch unpacks into resources/<goos>-<goarch>/bin, where `mygo build`
// picks the files up. Run from the repository root.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

const (
	manifestPath = "third_party/easytier.json"
	mygoModule   = "github.com/egoist/mygo"
)

// platforms lists the asset keys this project ships.
var platforms = []struct{ goos, goarch string }{
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
	{"darwin", "amd64"}, {"darwin", "arm64"},
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "check":
		err = check(os.Args[2:])
	case "update":
		err = update(os.Args[2:])
	case "fetch":
		err = fetch(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: go run ./tools/deps check [-strict] | update [-easytier TAG] [-tailscale VER] | fetch [-platform goos-goarch] [-out dir]")
	os.Exit(2)
}

// check prints the pinned and latest versions.
// Side effects: network requests to the Go proxy, the GitHub API and
// pkgs.tailscale.com.
// Notes: with -strict a newer upstream version is an error (CI uses it).
func check(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	strict := fs.Bool("strict", false, "fail when an upstream pin is outdated")
	fs.Parse(args)

	curMyGo, latestMyGo, err := mygoVersions()
	if err != nil {
		return err
	}
	m, err := third_party.EasyTier()
	if err != nil {
		return err
	}
	rel, err := githubRelease("latest")
	if err != nil {
		return err
	}
	outdated := false
	report := func(name, cur, latest string) {
		state := "current"
		switch {
		case newerTag(latest, cur):
			state = "UPDATE AVAILABLE"
			outdated = true
		case newerTag(cur, latest):
			state = "ahead of latest"
		}
		fmt.Printf("%-9s pinned %-10s latest %-10s %s\n", name, cur, latest, state)
	}
	report("MyGo", curMyGo, latestMyGo)
	report("EasyTier", m.Bundled, rel.TagName)
	if tailscaleCheck() {
		outdated = true
	}
	if outdated && *strict {
		return errors.New("upstream pins are outdated")
	}
	return nil
}

// newerTag reports whether semver tag a ("v2.7.2", "v1.0.0-beta.5") is newer
// than b ("v2.7.1", "v1.0.0-beta.4").
// Inputs: a and b, version tags with an optional leading "v" and pre-release.
// Returns: true if a is strictly newer than b per SemVer 2.0.0 precedence.
func newerTag(a, b string) bool {
	pa, preA := parseSemver(a)
	pb, preB := parseSemver(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return comparePrerelease(preA, preB) > 0
}

// parseSemver extracts numeric major/minor/patch components and any pre-release
// suffix from a version tag (ignoring build metadata).
func parseSemver(tag string) ([3]int, string) {
	s := strings.TrimPrefix(tag, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	var out [3]int
	for i, part := range strings.SplitN(s, ".", 3) {
		n, _ := strconv.Atoi(part)
		out[i] = n
	}
	return out, pre
}

// comparePrerelease compares two SemVer 2.0.0 pre-release strings ("" means final).
func comparePrerelease(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		switch {
		case errA == nil && errB == nil:
			if na < nb {
				return -1
			}
			return 1
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		case pa[i] < pb[i]:
			return -1
		default:
			return 1
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	return 1
}

// update moves MyGo to its latest version, rewrites the EasyTier manifest
// for the latest stable release (or -easytier TAG) and pins the latest
// stable Tailscale (or -tailscale VER).
// Side effects: runs `go get`/`go mod tidy`, rewrites third_party/easytier.json
// and third_party/tailscale.json.
// Notes: "tested" is kept as is; add a version only after the live checks pass.
func update(args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	tag := fs.String("easytier", "", "EasyTier tag (default: latest stable)")
	skipMyGo := fs.Bool("skip-mygo", false, "leave the MyGo pin alone")
	tsVersion := fs.String("tailscale", "", "Tailscale version (default: latest stable)")
	fs.Parse(args)

	if err := tailscaleUpdate(*tsVersion); err != nil {
		return err
	}

	if !*skipMyGo {
		cur, latest, err := mygoVersions()
		if err != nil {
			return err
		}
		target := mygoUpdateTarget(cur, latest)
		for _, cmd := range [][]string{{"go", "get", mygoModule + "@" + target}, {"go", "mod", "tidy"}} {
			c := exec.Command(cmd[0], cmd[1:]...)
			c.Stdout, c.Stderr = os.Stdout, os.Stderr
			if err := c.Run(); err != nil {
				return fmt.Errorf("%s: %w", strings.Join(cmd, " "), err)
			}
		}
	}

	which := "latest"
	if *tag != "" {
		which = "tags/" + *tag
	}
	rel, err := githubRelease(which)
	if err != nil {
		return err
	}
	old, err := third_party.EasyTier()
	if err != nil {
		return err
	}
	sums, err := releaseSums(rel)
	if err != nil {
		return err
	}
	m := third_party.Manifest{
		Repository:     "EasyTier/EasyTier",
		License:        "LGPL-3.0",
		Source:         "https://github.com/EasyTier/EasyTier/tree/" + rel.TagName,
		Bundled:        rel.TagName,
		AndroidBundled: old.AndroidBundled,
		AndroidSource:  old.AndroidSource,
		Published:      rel.PublishedAt.Format("2006-01-02"),
		Tested:         old.Tested,
		TestedByOS:     old.TestedByOS,
		// EasyTier mini is not bundled; its pins stay as they are.
		MiniRepository: old.MiniRepository,
		MiniTested:     old.MiniTested,
		Assets:         map[string]third_party.Asset{},
	}
	for _, p := range platforms {
		up, _ := third_party.EasyTierPlatformName(p.goos, p.goarch)
		name := fmt.Sprintf("easytier-%s-%s.zip", up, rel.TagName)
		a, ok := rel.asset(name)
		if !ok {
			return fmt.Errorf("release %s has no asset %s", rel.TagName, name)
		}
		sum := sums[name]
		if sum == "" {
			return fmt.Errorf("no SHA-256 published for %s", name)
		}
		m.Assets[third_party.Platform(p.goos, p.goarch)] = third_party.Asset{
			Name: name, URL: a.URL, SHA256: sum, Size: a.Size, Dir: "easytier-" + up,
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, append(data, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("EasyTier pinned to %s (tested: %s)\n", rel.TagName, strings.Join(m.Tested, ", "))
	return updateUPX()
}

// fetch downloads the bundled archive for one platform, verifies it and
// unpacks the binaries into <out>/<goos>-<goarch>/bin.
// Side effects: network download; replaces the target bin directory.
func fetch(args []string) error {
	fs := flag.NewFlagSet("fetch", flag.ExitOnError)
	platform := fs.String("platform", third_party.Platform(runtime.GOOS, runtime.GOARCH), "goos-goarch")
	out := fs.String("out", "resources", "resources directory")
	upx := fs.String("upx", "", "upx used to unpack the core (default: the fetched one when it runs here, else PATH; \"none\" keeps it packed)")
	fs.Parse(args)

	m, err := third_party.EasyTier()
	if err != nil {
		return err
	}
	a, ok := m.Assets[*platform]
	if !ok {
		return fmt.Errorf("no EasyTier asset for %s", *platform)
	}
	data, err := download(a.URL)
	if err != nil {
		return err
	}
	if got := cores.SHA256(data); got != a.SHA256 {
		return fmt.Errorf("%s: SHA-256 %s, manifest says %s", a.Name, got, a.SHA256)
	}
	dest := filepath.Join(*out, *platform, "bin")
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := cores.Unpack(data, a.Dir, dest); err != nil {
		return err
	}
	upxBin, err := fetchUPX(*platform, dest)
	if err != nil {
		return err
	}
	// Unpack the core with an upx that runs here: the one just fetched
	// when the target is this machine, else one from PATH.
	runner := *upx
	if runner == "" {
		if *platform == third_party.Platform(runtime.GOOS, runtime.GOARCH) && upxBin != "" {
			runner = upxBin
		} else if found, err := exec.LookPath("upx"); err == nil {
			runner = found
		} else if tmp, err := os.MkdirTemp("", "upx-host-*"); err == nil {
			// Cross-building: fetch the upx that runs on this machine.
			defer os.RemoveAll(tmp)
			if host, err := fetchUPX(third_party.Platform(runtime.GOOS, runtime.GOARCH), tmp); err == nil {
				runner = host
			}
		}
	}
	if runner == "none" {
		runner = ""
	}
	if runner == "" && anyUPX(dest) {
		fmt.Fprintln(os.Stderr, "deps: warning: no upx to run here; the core stays UPX-packed (slow to start)")
	}
	if err := cores.UnpackUPX(dest, runner); err != nil {
		return err
	}
	fmt.Printf("EasyTier %s for %s → %s\n", m.Bundled, *platform, dest)
	return nil
}

// mygoUpdateTarget picks the MyGo version argument for `go get` so that a
// pre-release pin (such as v1.0.0-beta.4) advances to a newer pre-release or
// final release reported by `go list -m -u` instead of being downgraded by
// `@latest` to an older stable tag.
// Inputs: cur is the currently pinned version; latest is the update candidate.
// Returns: the tag to pass to `go get` (or "latest" if neither is set).
func mygoUpdateTarget(cur, latest string) string {
	if latest != "" && newerTag(latest, cur) {
		return latest
	}
	if cur != "" {
		return cur
	}
	return "latest"
}

// mygoVersions returns the pinned and the latest MyGo versions.
func mygoVersions() (current, latest string, err error) {
	outp, err := exec.Command("go", "list", "-m", "-u", "-json", mygoModule).Output()
	if err != nil {
		return "", "", fmt.Errorf("go list %s: %w", mygoModule, err)
	}
	var mod struct {
		Version string
		Update  *struct{ Version string }
	}
	if err := json.Unmarshal(outp, &mod); err != nil {
		return "", "", err
	}
	latest = mod.Version
	if mod.Update != nil {
		latest = mod.Update.Version
	}
	return mod.Version, latest, nil
}

type release struct {
	TagName     string    `json:"tag_name"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

type releaseAsset struct {
	URL  string
	Size int64
}

func (r release) asset(name string) (releaseAsset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return releaseAsset{URL: a.URL, Size: a.Size}, true
		}
	}
	return releaseAsset{}, false
}

// releaseSums collects SHA-256 values: the API's per-asset digest, else a
// SHA256SUMS asset (published since v2.7.0).
func releaseSums(r release) (map[string]string, error) {
	sums := map[string]string{}
	for _, a := range r.Assets {
		if v, ok := strings.CutPrefix(a.Digest, "sha256:"); ok {
			sums[a.Name] = v
		}
	}
	for _, a := range r.Assets {
		if a.Name != "SHA256SUMS" {
			continue
		}
		data, err := download(a.URL)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 {
				name := strings.TrimPrefix(fields[1], "*")
				if sums[name] == "" {
					sums[name] = fields[0]
				}
			}
		}
	}
	return sums, nil
}

// githubRelease reads /releases/<which> of EasyTier ("latest" is the
// newest stable release; pre-releases are never "latest").
func githubRelease(which string) (release, error) { return githubReleaseOf("EasyTier/EasyTier", which) }

// githubReleaseOf reads /releases/<which> of a GitHub repository.
func githubReleaseOf(repo, which string) (release, error) {
	var r release
	req, err := http.NewRequest("GET", "https://api.github.com/repos/"+repo+"/releases/"+which, nil)
	if err != nil {
		return r, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return r, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return r, fmt.Errorf("GitHub %s releases/%s: %s", repo, which, resp.Status)
	}
	return r, json.NewDecoder(resp.Body).Decode(&r)
}

var httpClient = &http.Client{Timeout: 5 * time.Minute}

func download(url string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 256<<20))
}
