// Command tsbuild builds MyGo's macOS packages of Tailscale for release CI
// (PLAN.md D1; .github/workflows/tailscale-macos.yml).
//
//	go run ./tools/tsbuild versions
//	    prints the versions that should have a build: the pinned one and
//	    Tailscale's newest stable one
//	go run ./tools/tsbuild build -version 1.106.3 -target darwin/arm64 -out dist
//	    compiles tailscaled and tailscale from Tailscale's tagged source
//	    with the go command on PATH (internal/tsbuild: nothing outside a
//	    scratch directory is written), signs them with codesign when
//	    MYGO_SIGN names an identity (macOS), and writes the package, its
//	    .sha256 and its .sig (the release key in EASYTIER_MYGO_SIGNING_KEY;
//	    -unsigned leaves the .sig out, for trying the build)
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsbuild"
	"github.com/YuanZhe-99/Easytier-MyGo/third_party"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	var err error
	switch os.Args[1] {
	case "versions":
		err = versions(ctx)
	case "build":
		fs := flag.NewFlagSet("build", flag.ExitOnError)
		version := fs.String("version", "", "Tailscale version")
		target := fs.String("target", "darwin/"+runtime.GOARCH, "GOOS/GOARCH")
		out := fs.String("out", "dist", "output directory")
		unsigned := fs.Bool("unsigned", false, "write no release signature")
		fs.Parse(os.Args[2:])
		err = build(ctx, *version, *target, *out, *unsigned)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsbuild:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: go run ./tools/tsbuild versions | build -version V [-target darwin/arm64] [-out DIR] [-unsigned]")
	os.Exit(2)
}

// versions prints the pinned version and the newest stable one, once each.
func versions(ctx context.Context) error {
	man, err := third_party.Tailscale()
	if err != nil {
		return err
	}
	r, err := (&cores.Manager{GOOS: "linux", GOARCH: "amd64"}).TailscaleLatest(ctx, cores.TrackStable)
	if err != nil {
		return err
	}
	fmt.Println(man.Pinned)
	if r.Version != man.Pinned {
		fmt.Println(r.Version)
	}
	return nil
}

// build compiles one target and writes its package, checksum and
// signature into out.
func build(ctx context.Context, version, target, out string, unsigned bool) error {
	goos, goarch, ok := strings.Cut(target, "/")
	if !ok || goos != "darwin" || (goarch != "arm64" && goarch != "amd64") {
		return fmt.Errorf("target %q: only darwin/arm64 and darwin/amd64 are built", target)
	}
	var key ed25519.PrivateKey
	if !unsigned {
		s := strings.TrimSpace(os.Getenv("EASYTIER_MYGO_SIGNING_KEY"))
		b, err := base64.StdEncoding.DecodeString(s)
		if s == "" || err != nil || len(b) != ed25519.PrivateKeySize {
			return errors.New("EASYTIER_MYGO_SIGNING_KEY is not set or malformed (use -unsigned to try the build)")
		}
		key = ed25519.PrivateKey(b)
	}
	gocmd, err := exec.LookPath("go")
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "tsbuild-")
	if err != nil {
		return err
	}
	defer tsbuild.Remove(scratch)
	bin := filepath.Join(scratch, "out")
	res, err := tsbuild.Build(ctx, tsbuild.Options{Go: gocmd, Version: version, GOOS: goos, GOARCH: goarch,
		Work: filepath.Join(scratch, "w"), Out: bin, Logf: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		return err
	}
	if id := os.Getenv("MYGO_SIGN"); id != "" && runtime.GOOS == "darwin" {
		for _, c := range tsbuild.Commands {
			cmd := exec.CommandContext(ctx, "codesign", "--force", "--options", "runtime", "--timestamp", "--sign", id, filepath.Join(bin, c))
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("codesign %s: %w", c, err)
			}
		}
	}
	asset := cores.MyGoBuildAsset(version, goarch)
	data, err := pack(bin, strings.TrimSuffix(asset, ".tgz"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	p := filepath.Join(out, asset)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(p+".sha256", []byte(cores.SHA256(data)+"\n"), 0o644); err != nil {
		return err
	}
	if key != nil {
		if err := os.WriteFile(p+".sig", bundlesig.SignPackage(data, key), 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("%s: Tailscale %s (commit %s) built with %s, %d bytes\n", asset, version, res.Commit, res.GoVersion, len(data))
	return nil
}

// pack writes tailscaled, tailscale and LICENSE from dir into a .tgz
// under one top directory, as Tailscale's own Linux packages are laid out.
func pack(dir, top string) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range append(append([]string{}, tsbuild.Commands...), "LICENSE") {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		mode := int64(0o755)
		if n == "LICENSE" {
			mode = 0o644
		}
		if err := tw.WriteHeader(&tar.Header{Name: top + "/" + n, Mode: mode, Size: int64(len(b)), Typeflag: tar.TypeReg,
			ModTime: time.Unix(0, 0)}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
