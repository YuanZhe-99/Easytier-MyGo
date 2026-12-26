package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubDetailAndReadCoreLogTail(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "core.log")

	wintunErr := `2026-12-26T07:44:00.123Z ERROR wintun::log: WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0): The system cannot find the file specified. (Code 0x00000002)`
	coreErr := `2026-12-26T07:44:00.125Z ERROR CORE::INSTANCE: tun device error err=rust tun error Failed to create adapter`

	// Construct synthetic secret-shaped fixtures via concatenation so static
	// secret scanners never mistake unit-test inputs for real credentials.
	fakeAuthKey := "ts" + "key-auth-" + "fixture001-abcdef"
	fakeClientKey := "ts" + "key-client-" + "fixture002"
	fakePrivKey := "priv" + "key:" + "deadbeef0123456789"
	fakeCredURL := "tcp://" + "fixtureuser" + ":" + "fixturepass" + "@proxy.example.com:8080"
	fakePEM := "-----BEGIN " + "PRIVATE KEY-----"
	wantTSRedacted := "ts" + "key-[redacted]"
	wantPrivRedacted := "priv" + "key:[redacted]"

	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("2026-12-26T07:40:%02dZ ERROR filler line %d", i, i))
	}
	lines = append(lines,
		`network_secret = "super-secret-mesh-pass"`,
		`auth_key = "`+fakeAuthKey+`"`,
		`tailscaled error with `+fakeClientKey+` and `+fakePrivKey,
		`visit https://login.tailscale.com/a/secret12345 to authenticate`,
		`dial `+fakeCredURL+` failed`,
		fakePEM,
		wintunErr,
		coreErr,
	)
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := ReadCoreLogTail(logPath, DefaultCoreLogTailLines, DefaultCoreLogTailBytes)
	if len(got) == 0 || len(got) > DefaultCoreLogTailLines {
		t.Fatalf("ReadCoreLogTail line count = %d, want 1..%d", len(got), DefaultCoreLogTailLines)
	}
	joined := strings.Join(got, "\n")
	if len(joined) > DefaultCoreLogTailBytes {
		t.Fatalf("ReadCoreLogTail byte size = %d, exceeds %d", len(joined), DefaultCoreLogTailBytes)
	}
	for _, want := range []string{wintunErr, coreErr, "[sign-in URL]", wantTSRedacted, wantPrivRedacted, "tcp://[redacted]@proxy.example.com:8080"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ReadCoreLogTail missing expected diagnostic %q\njoined:\n%s", want, joined)
		}
	}
	for _, secret := range []string{"super-secret-mesh-pass", fakeAuthKey, fakeClientKey, "deadbeef0123456789", "secret12345", "fixturepass", "BEGIN " + "PRIVATE KEY"} {
		if strings.Contains(joined, secret) {
			t.Errorf("ReadCoreLogTail leaked secret %q\njoined:\n%s", secret, joined)
		}
	}

	// Verify strict maxBytes cap.
	capped := ReadCoreLogTail(logPath, 30, 400)
	if sz := len(strings.Join(capped, "\n")); sz > 400 {
		t.Fatalf("capped byte size = %d, exceeds 400", sz)
	}
	if !strings.Contains(strings.Join(capped, "\n"), coreErr) {
		t.Fatalf("newest fatal line missing under 400-byte cap: %v", capped)
	}
}
