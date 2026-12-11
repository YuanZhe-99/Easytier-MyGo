package helper

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestReplaceSigned checks that a self-update installs the app's binaries
// only when their code signature satisfies the installed copies'
// designated requirement and the reported version is valid and strictly newer,
// leaving nothing staged either way.
func TestReplaceSigned(t *testing.T) {
	chownRoot = func(string) error { return nil } // tests run unprivileged

	// Build two tiny native Mach-O binaries: one reporting "0.2.0" (the valid
	// signed update candidate) and a distinct binary reporting "0.2.0" with a
	// different hash (simulating another signing identity under ad hoc signing).
	stubDir := t.TempDir()
	buildStub := func(name, tag string) string {
		src := filepath.Join(stubDir, name+".go")
		code := `package main
import "fmt"
func main() { fmt.Println("` + tag + `") }
`
		if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(stubDir, name)
		if msg, err := exec.Command("go", "build", "-o", out, src).CombinedOutput(); err != nil {
			t.Fatalf("go build stub: %v: %s", err, msg)
		}
		return out
	}
	goodBin := buildStub("good", "0.2.0")
	otherBin := buildStub("other", "0.2.0-other")
	badVerBin := buildStub("badver", "not-a-version")

	adhoc := func(dir, tool string) {
		for _, n := range Binaries {
			p := filepath.Join(dir, n)
			data, err := os.ReadFile(tool)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("/usr/bin/codesign", "-f", "-s", "-", p).CombinedOutput(); err != nil {
				t.Fatalf("codesign: %v: %s", err, out)
			}
		}
	}
	cases := []struct {
		name    string
		base    string
		app     string
		running string
		wantErr bool
	}{
		{"newer version same signature", goodBin, goodBin, "0.1.0", false},
		{"same version replay refused", goodBin, goodBin, "0.2.0", true},
		{"older version refused", goodBin, goodBin, "0.3.0", true},
		{"other signature refused", goodBin, otherBin, "0.1.0", true},
		{"invalid version refused", badVerBin, badVerBin, "0.1.0", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin, app := t.TempDir(), t.TempDir()
			adhoc(bin, c.base)
			adhoc(app, c.app)
			before, _ := os.ReadFile(filepath.Join(bin, Binaries[0]))
			err := replaceSigned(bin, app, c.running)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error %v", err, c.wantErr)
			}
			if after, _ := os.ReadFile(filepath.Join(bin, Binaries[0])); c.wantErr && string(after) != string(before) {
				t.Error("a rejected update changed the installed binary")
			}
			if left, _ := filepath.Glob(filepath.Join(bin, "*.new")); len(left) > 0 {
				t.Errorf("staged copies left behind: %v", left)
			}
		})
	}
}
