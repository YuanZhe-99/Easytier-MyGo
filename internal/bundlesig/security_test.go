package bundlesig

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestReadRejectsDisallowedFilesAndSymlinks guards against manifest abuse
// (writing arbitrary files outside the allowlist) and symlink/FIFO attacks.
func TestReadRejectsDisallowedFilesAndSymlinks(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)

	t.Run("disallowed filename in validly signed manifest", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "evil.dll"), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		h, _ := fileHash(filepath.Join(dir, "evil.dll"))
		m := Manifest{Version: "0.7.0", Files: map[string]string{"evil.dll": h}}
		data, _ := json.Marshal(m)
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data))
		_ = os.WriteFile(filepath.Join(dir, "bundle.json"), data, 0o644)
		_ = os.WriteFile(filepath.Join(dir, "bundle.sig"), []byte(sig), 0o644)
		if _, err := Read(dir, pub); err == nil {
			t.Fatal("Read accepted disallowed file name evil.dll")
		}
	})

	t.Run("Windows DLLs in allowlist are signed and verified", func(t *testing.T) {
		dir := t.TempDir()
		for _, f := range []string{"easytier-mygo-svc.exe", "easytier-core.exe", "easytier-cli.exe", "wintun.dll", "Packet.dll", "WinDivert64.sys"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("signed "+f), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := Sign(dir, "0.7.0", priv); err != nil {
			t.Fatal(err)
		}
		b, err := Read(dir, pub)
		if err != nil {
			t.Fatalf("Read with Windows DLLs: %v", err)
		}
		for _, dll := range []string{"wintun.dll", "Packet.dll", "WinDivert64.sys"} {
			if string(b.Data[dll]) != "signed "+dll {
				t.Errorf("%s not covered by signed bundle", dll)
			}
		}
		// Tampering with wintun.dll must fail Read.
		_ = os.WriteFile(filepath.Join(dir, "wintun.dll"), []byte("trojan"), 0o755)
		if _, err := Read(dir, pub); err == nil {
			t.Fatal("Read accepted tampered wintun.dll")
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("symlink binary in bundle directory refused", func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "real")
			_ = os.WriteFile(outside, []byte("signed"), 0o755)
			h, _ := fileHash(outside)
			_ = os.Symlink(outside, filepath.Join(dir, "easytier-mygo-svc"))
			m := Manifest{Version: "0.7.0", Files: map[string]string{"easytier-mygo-svc": h}}
			data, _ := json.Marshal(m)
			sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data))
			_ = os.WriteFile(filepath.Join(dir, "bundle.json"), data, 0o644)
			_ = os.WriteFile(filepath.Join(dir, "bundle.sig"), []byte(sig), 0o644)
			if _, err := Read(dir, pub); err == nil {
				t.Fatal("Read followed a symlink in bundle directory")
			}
		})
	}
}

// TestVerifyExecutablePlatform checks ELF, PE, and Mach-O header verification
// so cross-OS and cross-architecture bundle replays are rejected.
func TestVerifyExecutablePlatform(t *testing.T) {
	elfBin := func(machine uint16) []byte {
		b := make([]byte, 64)
		copy(b[0:4], "\x7fELF")
		b[4] = 2                                         // 64-bit
		b[5] = 1                                         // little-endian
		b[6] = 1                                         // version
		binary.LittleEndian.PutUint16(b[16:18], 2)       // ET_EXEC
		binary.LittleEndian.PutUint16(b[18:20], machine) // e_machine
		binary.LittleEndian.PutUint32(b[20:24], 1)       // e_version
		return b
	}
	peBin := func(machine uint16) []byte {
		b := make([]byte, 128)
		b[0], b[1] = 'M', 'Z'
		binary.LittleEndian.PutUint32(b[60:64], 64) // e_lfanew
		copy(b[64:68], "PE\x00\x00")
		binary.LittleEndian.PutUint16(b[68:70], machine)
		return b
	}
	machoBin := func(cpu uint32) []byte {
		b := make([]byte, 64)
		binary.LittleEndian.PutUint32(b[0:4], 0xfeedfacf) // Magic64
		binary.LittleEndian.PutUint32(b[4:8], cpu)
		binary.LittleEndian.PutUint32(b[12:16], 2) // MH_EXECUTE
		return b
	}

	const (
		elfAMD64   = 62
		elfARM64   = 183
		peAMD64    = 0x8664
		peARM64    = 0xaa64
		machoAMD64 = 0x01000007
		machoARM64 = 0x0100000c
	)

	cases := []struct {
		name    string
		data    []byte
		goos    string
		goarch  string
		wantErr bool
	}{
		{"linux amd64 matches", elfBin(elfAMD64), "linux", "amd64", false},
		{"linux arm64 matches", elfBin(elfARM64), "linux", "arm64", false},
		{"linux amd64 on arm64 refused", elfBin(elfAMD64), "linux", "arm64", true},
		{"windows amd64 matches", peBin(peAMD64), "windows", "amd64", false},
		{"windows arm64 matches", peBin(peARM64), "windows", "arm64", false},
		{"windows amd64 on arm64 refused", peBin(peAMD64), "windows", "arm64", true},
		{"darwin amd64 matches", machoBin(machoAMD64), "darwin", "amd64", false},
		{"darwin arm64 matches", machoBin(machoARM64), "darwin", "arm64", false},
		{"darwin amd64 on arm64 refused", machoBin(machoAMD64), "darwin", "arm64", true},
		{"linux ELF on windows refused", elfBin(elfAMD64), "windows", "amd64", true},
		{"windows PE on linux refused", peBin(peAMD64), "linux", "amd64", true},
		{"garbage bytes refused", []byte("not a binary"), "linux", "amd64", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifyExecutablePlatform(tc.data, tc.goos, tc.goarch)
			if (err != nil) != tc.wantErr {
				t.Errorf("VerifyExecutablePlatform = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// fileHash returns the hex SHA-256 of the file at p for a manually assembled test manifest.
func fileHash(p string) (string, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
