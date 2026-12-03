package cores

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/systs"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsbuild"
)

// buildDir is the scratch directory of a build on this computer, under
// <Dir>/tailscale/ (never listed as a core: not a version).
const buildDir = ".build"

// buildMu allows one build at a time in this process, so a build never
// removes another's scratch directory.
var buildMu sync.Mutex

// BuildTailscale compiles a stable Tailscale version on this computer from
// Tailscale's tagged source (internal/tsbuild) and installs it like a
// downloaded core, recorded as SourceBuiltHere.
// Inputs: logf receives progress (optional).
// Side effects: downloads the newest Go toolchain (SHA-256 checked against
// go.dev; Manager.GoCommand skips this) and the source (checked by
// sum.golang.org) into <Dir>/tailscale/.build, which is removed afterwards
// whatever happens, as is one left by an interrupted build. Nothing is
// written anywhere else: not the user's Go settings, caches or home.
// Notes: macOS and Linux; takes minutes and about 1 GB of disk while it
// runs.
func (m *Manager) BuildTailscale(ctx context.Context, version string, logf func(string, ...any)) (TailscaleCore, error) {
	version = strings.TrimPrefix(version, "v")
	if !validVersion(version) {
		return TailscaleCore{}, fmt.Errorf("invalid Tailscale version %q", version)
	}
	if TrackOf(version) != TrackStable {
		return TailscaleCore{}, fmt.Errorf("Tailscale %s is a pre-release: only stable versions have tagged source to build", version)
	}
	goos, goarch := m.platform()
	if goos != "darwin" && goos != "linux" {
		return TailscaleCore{}, errors.New("building Tailscale on this computer works on macOS and Linux")
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	buildMu.Lock()
	defer buildMu.Unlock()
	root := filepath.Join(m.Dir, TailscaleDir)
	work := filepath.Join(root, buildDir)
	if err := tsbuild.Remove(work); err != nil {
		return TailscaleCore{}, fmt.Errorf("removing an earlier build: %w", err)
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		return TailscaleCore{}, err
	}
	defer func() {
		if err := tsbuild.Remove(work); err != nil {
			logf("could not remove %s: %v", work, err)
		}
	}()
	gocmd := m.GoCommand
	if gocmd == "" {
		logf("downloading the Go toolchain")
		var err error
		if gocmd, err = tsbuild.FetchGo(ctx, m.client(), filepath.Join(work, "toolchain"), runtime.GOOS, runtime.GOARCH); err != nil {
			return TailscaleCore{}, err
		}
	}
	out := filepath.Join(work, "out")
	res, err := tsbuild.Build(ctx, tsbuild.Options{Go: gocmd, Version: version, GOOS: goos, GOARCH: goarch,
		Work: filepath.Join(work, "w"), Out: out, Logf: logf})
	if err != nil {
		return TailscaleCore{}, err
	}
	pkg := tsbuild.Module + "@v" + version + " (" + res.GoVersion + ")"
	return m.addTailscale(out, version, TrackStable, pkg, SourceBuiltHere)
}

// AddHomebrewTailscale copies Homebrew's tailscaled and tailscale (the
// open-source build, `brew install tailscale`) in as a core of the version
// Homebrew installed, recorded as SourceHomebrew. A copy keeps networks
// running when Homebrew upgrades or removes its own.
// Notes: nothing verifies these files (Homebrew did); the privileged
// helper therefore takes them only with an administrator's approval
// (`easytier-mygo-svc helper add-tailscale`), never through the API.
func (m *Manager) AddHomebrewTailscale() (TailscaleCore, error) {
	dir, version, ok := systs.Homebrew()
	if !ok {
		return TailscaleCore{}, errors.New("Homebrew's tailscale is not installed (brew install tailscale)")
	}
	if !validVersion(version) {
		return TailscaleCore{}, fmt.Errorf("cannot tell the version of Homebrew's tailscale in %s", dir)
	}
	return m.addTailscale(dir, version, TrackOf(version), dir, SourceHomebrew)
}

// addTailscale copies tailscaled and tailscale from dir into a core of
// version, replacing an installed copy of that version.
func (m *Manager) addTailscale(dir, version, track, pkg string, source Source) (TailscaleCore, error) {
	srcD, srcC := filepath.Join(dir, exe("tailscaled")), filepath.Join(dir, exe("tailscale"))
	data, err := os.ReadFile(srcD)
	if err != nil {
		return TailscaleCore{}, err
	}
	if !exists(srcC) {
		return TailscaleCore{}, fmt.Errorf("%s not found", srcC)
	}
	c := TailscaleCore{Version: version, Track: track, Package: pkg, SHA256: SHA256(data), Installed: time.Now().UTC(), Source: source}
	root := filepath.Join(m.Dir, TailscaleDir)
	err = placeIn(root, version, c, func(to string) error {
		for _, p := range [][2]string{{srcD, filepath.Join(to, exe("tailscaled"))}, {srcC, filepath.Join(to, exe("tailscale"))}} {
			if err := copyFile(p[0], p[1]); err != nil {
				return err
			}
			if err := os.Chmod(p[1], 0o755); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return TailscaleCore{}, err
	}
	c.Dir = filepath.Join(root, version)
	c.Tested = isTestedTailscale(version)
	return c, nil
}
