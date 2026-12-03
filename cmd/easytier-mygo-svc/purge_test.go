package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A purge never deletes a Tailscale identity unasked: it names the
// networks and goes on only with --yes or a typed "yes"; without a
// terminal it refuses. Empty identities (never signed in) need no answer.
func TestConfirmPurge(t *testing.T) {
	state := t.TempDir()
	put := func(rel, data string) {
		t.Helper()
		p := filepath.Join(state, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("profiles.json", `{"profiles":[{"id":"n1","name":"Work tailnet"},{"id":"n2","name":"Fresh"}]}`)
	put("identities/n2/data/tailscaled.state", `{}`) // never signed in

	var out strings.Builder
	if err := confirmPurge(state, false, false, strings.NewReader(""), &out); err != nil || out.Len() != 0 {
		t.Fatalf("no identity held: %v, %q", err, out.String())
	}

	put("identities/n1/data/tailscaled.state", `{"_machinekey":"YQ=="}`)
	put("identities/n3/backups/20261203T000000Z-signed-in.state", `{"_machinekey":"Yg=="}`) // only a backup
	cases := []struct {
		name        string
		yes, term   bool
		input       string
		wantErr     bool
		wantInWarns string
	}{
		{"--yes", true, false, "", false, "2 network(s): Work tailnet, n3"},
		{"typed yes", false, true, "yes\n", false, "Type yes"},
		{"typed no", false, true, "no\n", true, "Type yes"},
		{"no terminal", false, false, "yes\n", true, "--yes"},
	}
	for _, c := range cases {
		out.Reset()
		err := confirmPurge(state, c.yes, c.term, strings.NewReader(c.input), &out)
		if (err != nil) != c.wantErr || c.wantErr && !errors.Is(err, errPurgeDeclined) || !strings.Contains(out.String(), c.wantInWarns) {
			t.Errorf("%s: %v\n%s", c.name, err, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(state, "identities", "n1", "data", "tailscaled.state")); err != nil {
		t.Fatal("confirmPurge removed something")
	}
}

// Input from /dev/null (NUL on Windows) or a file is not a terminal, so a
// purge run that way refuses instead of asking (found in a real run: the
// file-mode check took /dev/null for a terminal).
func TestNotATerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "in"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, f := range []*os.File{devnull, file} {
		if isTerminal(f.Fd()) {
			t.Errorf("%s: reported as a terminal", f.Name())
		}
	}
}
