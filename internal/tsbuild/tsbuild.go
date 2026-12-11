// Package tsbuild compiles Tailscale's tailscaled and tailscale CLI from
// the source of a tagged release (PLAN.md D1), for macOS, where Tailscale
// publishes no standalone tailscaled. Release CI uses it to publish MyGo's
// builds; a daemon uses it to build one on this computer.
//
// The source comes from the Go module proxy and is checked against the Go
// checksum database (sum.golang.org), so it is byte for byte Tailscale's
// tagged release. Everything a build writes (module cache, build cache,
// Go's own settings and telemetry, temporary files) stays under one work
// directory that the caller removes: nothing of the user's environment is
// read or changed.
package tsbuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Module is Tailscale's Go module.
const Module = "tailscale.com"

// Commands are the programs built, in their output names (plus ".exe" on
// Windows).
var Commands = []string{"tailscaled", "tailscale"}

// Options describe one build.
type Options struct {
	// Go is the go command to build with.
	Go string
	// Version is Tailscale's release, "1.106.3".
	Version string
	// GOOS and GOARCH are the target (default: this computer).
	GOOS, GOARCH string
	// Work holds everything the build writes besides Out; the caller
	// removes it (Remove).
	Work string
	// Out receives the programs and Tailscale's LICENSE.
	Out string
	// Logf reports progress (optional).
	Logf func(format string, args ...any)
}

// Result describes a finished build.
type Result struct {
	// Commit is the git commit of the tagged source, when the proxy tells.
	Commit string
	// GoVersion is the toolchain that built it ("go1.27.4").
	GoVersion string
}

var versionRE = regexp.MustCompile(`^\d{1,6}\.\d{1,6}\.\d{1,6}$`)

// Build downloads Tailscale's source of o.Version and compiles
// tailscaled and tailscale into o.Out, without cgo, stamped with the
// version the way Tailscale's own builds are.
// Returns: the source commit and toolchain, or the step that failed.
// Side effects: network access to the Go module proxy and checksum
// database; writes only under o.Work and o.Out.
// Notes: only tagged releases exist as module versions, so Tailscale's
// unstable versions cannot be built.
func Build(ctx context.Context, o Options) (Result, error) {
	var res Result
	if !versionRE.MatchString(o.Version) {
		return res, fmt.Errorf("invalid Tailscale version %q", o.Version)
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	for _, d := range []string{o.Work, o.Out} {
		if d == "" || !filepath.IsAbs(d) {
			return res, fmt.Errorf("build directories must be absolute paths")
		}
	}
	for _, d := range []string{"home", "tmp", "gopath", "cache", "config"} {
		if err := os.MkdirAll(filepath.Join(o.Work, d), 0o700); err != nil {
			return res, err
		}
	}
	if err := os.MkdirAll(o.Out, 0o755); err != nil {
		return res, err
	}
	env := Env(o.Work)
	o.Logf("downloading %s@v%s", Module, o.Version)
	out, err := run(ctx, o, env, filepath.Join(o.Work, "tmp"), "mod", "download", "-json", Module+"@v"+o.Version)
	var mod struct {
		Dir, Error string
		Origin     struct{ Hash string }
	}
	if jerr := json.Unmarshal([]byte(out), &mod); jerr == nil && mod.Error != "" {
		return res, fmt.Errorf("Tailscale %s source: %s", o.Version, mod.Error)
	}
	if err != nil {
		return res, fmt.Errorf("Tailscale %s source: %w", o.Version, err)
	}
	if mod.Dir == "" {
		return res, fmt.Errorf("Tailscale %s source: no directory reported", o.Version)
	}
	res.Commit = mod.Origin.Hash
	// Asked inside the source: GOTOOLCHAIN=auto may switch to the toolchain
	// its go.mod asks for.
	gv, err := run(ctx, o, env, mod.Dir, "env", "GOVERSION")
	if err != nil {
		return res, fmt.Errorf("the Go toolchain does not run: %w", err)
	}
	res.GoVersion = strings.TrimSpace(gv)

	benv := append(env, "GOOS="+o.GOOS, "GOARCH="+o.GOARCH)
	for _, c := range Commands {
		name := c
		if o.GOOS == "windows" {
			name += ".exe"
		}
		o.Logf("building %s for %s/%s with %s", c, o.GOOS, o.GOARCH, res.GoVersion)
		if _, err := run(ctx, o, benv, mod.Dir, "build", "-buildvcs=false", "-trimpath", "-ldflags", LDFlags(o.Version, res.Commit),
			"-o", filepath.Join(o.Out, name), "./cmd/"+c); err != nil {
			return res, fmt.Errorf("building %s: %w", c, err)
		}
	}
	if err := copyFile(filepath.Join(mod.Dir, "LICENSE"), filepath.Join(o.Out, "LICENSE")); err != nil {
		return res, fmt.Errorf("Tailscale's license: %w", err)
	}
	return res, nil
}

// LDFlags are the linker flags of a build: symbols stripped and the
// version stamped where tailscale.com/version reads it (as Homebrew's
// build does), with "-mygo" marking the long version.
func LDFlags(version, commit string) string {
	f := fmt.Sprintf("-s -w -X tailscale.com/version.shortStamp=%s -X tailscale.com/version.longStamp=%s-mygo", version, version)
	if regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commit) {
		f += " -X tailscale.com/version.gitCommitStamp=" + commit
	}
	return f
}

// Env is the whole environment of the go commands: the toolchain sees
// none of the user's Go settings, and every directory it may write to
// (GOPATH, caches, its settings file, telemetry, HOME and temporary
// files) is under work. Module downloads are verified by sum.golang.org;
// GOTOOLCHAIN=auto lets a newer toolchain that the source asks for be
// fetched, verified the same way, into work too.
func Env(work string) []string {
	home := filepath.Join(work, "home")
	tmp := filepath.Join(work, "tmp")
	gopath := filepath.Join(work, "gopath")
	env := []string{
		"PATH=" + fsutil.TrustedPATH(),
		"HOME=" + home, "USERPROFILE=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(work, "config"), "XDG_CACHE_HOME=" + filepath.Join(work, "cache"),
		"APPDATA=" + filepath.Join(work, "config"), "LOCALAPPDATA=" + filepath.Join(work, "cache"),
		"TMPDIR=" + tmp, "TMP=" + tmp, "TEMP=" + tmp,
		"GOPATH=" + gopath, "GOMODCACHE=" + filepath.Join(gopath, "pkg", "mod"),
		"GOCACHE=" + filepath.Join(work, "cache", "go-build"),
		"GOENV=off", "GOTELEMETRY=off", "GOWORK=off", "GO111MODULE=on",
		"GOFLAGS=-modcacherw", // so the work directory can be removed
		"GOTOOLCHAIN=auto",
		"GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org",
		"GONOSUMDB=", "GONOSUMCHECK=", "GONOPROXY=", "GOPRIVATE=", "GOINSECURE=",
		"CGO_ENABLED=0",
	}
	if runtime.GOOS == "windows" {
		if sys := filepath.Dir(fsutil.TrustedPATH()); sys != "" {
			// fsutil.TrustedPATH starts with System32; SystemRoot is its parent.
			first, _, _ := strings.Cut(fsutil.TrustedPATH(), ";")
			env = append(env, "SystemRoot="+filepath.Dir(first))
		}
	}
	return env
}

// run runs one go command and returns its standard output.
func run(ctx context.Context, o Options, env []string, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, o.Go, args...)
	cmd.Env, cmd.Dir = env, dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 2000 {
			msg = "…" + msg[len(msg)-2000:]
		}
		if msg == "" {
			return stdout.String(), err
		}
		return stdout.String(), fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.String(), nil
}

// Remove deletes a work directory, making read-only files (a module
// cache) writable first where the plain removal fails.
func Remove(dir string) error {
	if err := os.RemoveAll(dir); err == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else if err == nil {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ErrNoToolchain reports a platform without a Go download.
var ErrNoToolchain = errors.New("no Go toolchain is published for this computer")
