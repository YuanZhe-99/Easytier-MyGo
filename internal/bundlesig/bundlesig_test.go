package bundlesig

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

// TestSignVerify: a signed bundle verifies; a swapped file or another key
// does not.
func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	for _, f := range []string{"easytier-mygo-svc", "easytier-core", "easytier-cli"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("binary "+f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sign(dir, "0.1.0", priv); err != nil {
		t.Fatal(err)
	}
	m, err := Verify(dir, pub)
	if err != nil || m.Version != "0.1.0" || len(m.Files) != 3 {
		t.Fatalf("verify: %+v %v", m, err)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, err := Verify(dir, other); err == nil {
		t.Fatal("verified with another key")
	}
	os.WriteFile(filepath.Join(dir, "easytier-core"), []byte("evil"), 0o755)
	if _, err := Verify(dir, pub); err == nil {
		t.Fatal("verified a swapped file")
	}
}

// TestReadKeepsVerifiedBytes: Read returns the contents it hashed, so a file
// swapped on disk afterwards does not change what the caller installs.
func TestReadKeepsVerifiedBytes(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "easytier-mygo-svc"), []byte("signed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Sign(dir, "0.1.0", priv); err != nil {
		t.Fatal(err)
	}
	b, err := Read(dir, pub)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "easytier-mygo-svc"), []byte("evil"), 0o755)
	if got := string(b.Data["easytier-mygo-svc"]); got != "signed" {
		t.Fatalf("data = %q, want the verified contents", got)
	}
	if names := b.Names(); len(names) != 1 || names[0] != "easytier-mygo-svc" {
		t.Fatalf("names = %v", names)
	}
}

// TestPackageSignature: a package verifies only with its own bytes and
// key, and a bundle manifest's signature does not pass for a package's.
func TestPackageSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	data := []byte("tailscale-mygo_1.106.3_darwin_arm64.tgz")
	sig := SignPackage(data, priv)
	if err := VerifyPackage(data, sig, pub); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		data, sig []byte
		key       ed25519.PublicKey
	}{
		"changed":    {append([]byte("x"), data...), sig, pub},
		"other key":  {data, sig, other},
		"bundle sig": {data, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data))), pub},
		"garbage":    {data, []byte("not base64"), pub},
	} {
		if VerifyPackage(tc.data, tc.sig, tc.key) == nil {
			t.Errorf("%s: verified", name)
		}
	}
}
