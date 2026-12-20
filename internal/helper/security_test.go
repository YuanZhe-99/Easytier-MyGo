package helper

import (
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"github.com/YuanZhe-99/MyGo-Helper/service"
)

// verifyExecPlatform substitutes a native format check for synthetic bundles only in tests.
var verifyExecPlatform = bundlesig.VerifyExecutablePlatform

// readInstallBundleWithKey exercises the common install policy with a temporary test key.
func readInstallBundleWithKey(dir string, allow, require bool, key ed25519.PublicKey, keyErr error) (bundlesig.Bundle, bool, error) {
	s := helperSpec()
	s.Verifier.Key = key
	b, signed, err := s.Verifier.ReadInstall(dir, allow, require, keyErr)
	if err == nil && signed {
		err = s.ValidateWith(b, verifyExecPlatform)
	}
	return b, signed, err
}

// verifiedBundleWithKey checks the shared version and host policies with a temporary test key.
func verifiedBundleWithKey(dir, running string, key ed25519.PublicKey) (bundlesig.Bundle, error) {
	b, err := bundlesig.Read(dir, key)
	if err != nil {
		return b, err
	}
	if err := service.CheckVersion(b.Version, running, false, "", ""); err != nil {
		return b, err
	}
	return b, helperSpec().ValidateWith(b, verifyExecPlatform)
}

// TestReadInstallBundleSecurity verifies signed install and explicit development policies.
func TestReadInstallBundleSecurity(t *testing.T) {
	origVerify := verifyExecPlatform
	verifyExecPlatform = func([]byte, string, string) error { return nil }
	t.Cleanup(func() { verifyExecPlatform = origVerify })

	pub, priv, _ := ed25519.GenerateKey(nil)
	makeSigned := func(ver string) string {
		dir := t.TempDir()
		for _, n := range requiredBundleFiles() {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("signed-"+n), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if runtime.GOOS == "windows" {
			_ = os.WriteFile(filepath.Join(dir, "wintun.dll"), []byte("signed-wintun"), 0o755)
		}
		if err := bundlesig.Sign(dir, ver, priv); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// 1. Valid signed bundle succeeds without allowUnsigned.
	signedDir := makeSigned("0.7.0")
	b, signed, err := readInstallBundleWithKey(signedDir, false, true, pub, nil)
	if err != nil || !signed || b.Version != "0.7.0" {
		t.Fatalf("valid signed install: b=%+v signed=%v err=%v", b.Manifest, signed, err)
	}

	// 2. Tampered file in signed bundle fails EVEN when allowUnsigned=true.
	tampered := makeSigned("0.7.0")
	_ = os.WriteFile(filepath.Join(tampered, exeName("easytier-core")), []byte("trojan"), 0o755)
	if _, _, err := readInstallBundleWithKey(tampered, true, false, pub, nil); err == nil {
		t.Fatal("tampered signed bundle accepted")
	}

	// 3. Stripped bundle.sig (leaving bundle.json) fails EVEN when allowUnsigned=true.
	strippedSig := makeSigned("0.7.0")
	_ = os.Remove(filepath.Join(strippedSig, "bundle.sig"))
	if _, _, err := readInstallBundleWithKey(strippedSig, true, false, pub, nil); err == nil {
		t.Fatal("bundle with stripped bundle.sig accepted")
	}

	// 4. Completely unsigned dir fails on signed release build EVEN with allowUnsigned=true.
	unsignedDir := t.TempDir()
	for _, n := range requiredBundleFiles() {
		_ = os.WriteFile(filepath.Join(unsignedDir, n), []byte("unsigned-"+n), 0o755)
	}
	if _, _, err := readInstallBundleWithKey(unsignedDir, true, true, pub, nil); err == nil {
		t.Fatal("unsigned bundle accepted on requireSigned release build")
	}

	// 5. Unsigned dir fails on dev build when allowUnsigned=false.
	if _, _, err := readInstallBundleWithKey(unsignedDir, false, false, pub, nil); err == nil {
		t.Fatal("unsigned bundle accepted without --allow-unsigned")
	}

	// 6. Unsigned dir allowed ONLY on dev build with allowUnsigned=true.
	if _, signed, err := readInstallBundleWithKey(unsignedDir, true, false, pub, nil); err != nil || signed {
		t.Fatalf("dev unsigned install: signed=%v err=%v", signed, err)
	}
}

// TestVerifiedBundleRejectsReplayDowngradeAndMissingBinaries verifies
// SelfUpdate refuses same-version replays, older versions, pre-release
// downgrades, missing required binaries, and wrong platform executables.
func TestVerifiedBundleRejectsReplayDowngradeAndMissingBinaries(t *testing.T) {
	origVerify := verifyExecPlatform
	verifyExecPlatform = func([]byte, string, string) error { return nil }
	t.Cleanup(func() { verifyExecPlatform = origVerify })

	pub, priv, _ := ed25519.GenerateKey(nil)
	makeBundle := func(ver string, files []string) string {
		dir := t.TempDir()
		for _, n := range files {
			_ = os.WriteFile(filepath.Join(dir, n), []byte("bin-"+n), 0o755)
		}
		if err := bundlesig.Sign(dir, ver, priv); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	req := requiredBundleFiles()

	if _, err := verifiedBundleWithKey(makeBundle("0.7.0", req), "0.6.3", pub); err != nil {
		t.Fatalf("valid upgrade 0.6.3 -> 0.7.0 rejected: %v", err)
	}
	// Same-version replay refused (prevents infinite restart DoS).
	if _, err := verifiedBundleWithKey(makeBundle("0.6.3", req), "0.6.3", pub); err == nil {
		t.Error("same-version replay accepted")
	}
	// Older version refused.
	if _, err := verifiedBundleWithKey(makeBundle("0.6.2", req), "0.6.3", pub); err == nil {
		t.Error("older version accepted")
	}
	// Pre-release downgrade refused.
	if _, err := verifiedBundleWithKey(makeBundle("0.6.3-rc.1", req), "0.6.3", pub); err == nil {
		t.Error("pre-release downgrade accepted")
	}
	// Invalid version string refused.
	if _, err := verifiedBundleWithKey(makeBundle("garbage", req), "0.6.3", pub); err == nil {
		t.Error("garbage version accepted")
	}
	// Partial bundle missing easytier-core refused.
	if _, err := verifiedBundleWithKey(makeBundle("0.7.0", []string{exeName("easytier-mygo-svc")}), "0.6.3", pub); err == nil {
		t.Error("partial bundle missing easytier-core accepted")
	}
	// Real executable platform check rejects wrong-architecture bytes.
	verifyExecPlatform = bundlesig.VerifyExecutablePlatform
	if _, err := verifiedBundleWithKey(makeBundle("0.7.0", req), "0.6.3", pub); err == nil {
		t.Error("non-native executable bytes passed platform verification")
	}
}

// TestRemoveWithParentDoesNotTraverseLinkOrJunction ensures uninstalling never
// follows an attacker-planted symlink or Windows NTFS junction into another dir.
func TestRemoveWithParentDoesNotTraverseLinkOrJunction(t *testing.T) {
	victim := t.TempDir()
	precious := filepath.Join(victim, "precious.txt")
	if err := os.WriteFile(precious, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "EasyTier MyGo")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(parent, "state")
	if runtime.GOOS == "windows" {
		cmdBin, err := fsutil.SystemBin("cmd")
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cmdBin, "/C", "mklink", "/J", linkDir, victim).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
	} else {
		if err := os.Symlink(victim, linkDir); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeWithParent(linkDir); err != nil {
		t.Fatalf("removeWithParent: %v", err)
	}
	if data, err := os.ReadFile(precious); err != nil || string(data) != "keep" {
		t.Fatalf("removeWithParent deleted victim file through junction/symlink: %q %v", data, err)
	}
}

// TestInstallBundleRefusesJunctionBinDir verifies installBundle refuses to
// write into a symlink or Windows NTFS junction BinDir.
func TestInstallBundleRefusesJunctionBinDir(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	app := t.TempDir()
	for _, n := range requiredBundleFiles() {
		_ = os.WriteFile(filepath.Join(app, n), []byte("x"), 0o755)
	}
	if err := bundlesig.Sign(app, "0.7.0", priv); err != nil {
		t.Fatal(err)
	}
	b, err := bundlesig.Read(app, pub)
	if err != nil {
		t.Fatal(err)
	}
	victim := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "helper")
	if runtime.GOOS == "windows" {
		cmdBin, _ := fsutil.SystemBin("cmd")
		if out, err := exec.Command(cmdBin, "/C", "mklink", "/J", linkDir, victim).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
	} else {
		if err := os.Symlink(victim, linkDir); err != nil {
			t.Fatal(err)
		}
	}
	if err := installBundle(linkDir, b); err == nil {
		t.Fatal("installBundle wrote through a symlink/junction BinDir")
	}
}
