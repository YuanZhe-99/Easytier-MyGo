package tsstate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	keysA = `{"_machinekey": "YQ==", "profile-1": "Yg=="}`
	keysB = `{"_machinekey": "Yw==", "profile-1": "ZA=="}`
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The identity is never replaced by a new node behind the user's back: a
// missing, empty or damaged file comes back from the newest good backup,
// a damaged file with no good backup blocks the start, and a damaged file
// is set aside, never deleted.
func TestCheckRestores(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		current *string // nil: no file
		backups []string
		want    string // the state after Check ("" with err)
		err     error
		aside   bool
	}{
		{"new network", nil, nil, "", nil, false},
		{"good file", ptr(keysA), []string{keysB}, keysA, nil, false},
		{"missing with backup", nil, []string{keysA}, keysA, nil, false},
		{"empty with backup", ptr(""), []string{keysA}, keysA, nil, false},
		{"damaged with backups", ptr(`{"_machine`), []string{keysB, "garbage"}, keysB, nil, true},
		{"damaged without backup", ptr(`{"_machine`), nil, "", ErrUnreadable, false},
		{"damaged with only bad backups", ptr(`[1]`), []string{"nope"}, "", ErrUnreadable, false},
	}
	for _, tc := range cases {
		id := Identity{Root: t.TempDir()}
		if err := id.Ensure(); err != nil {
			t.Fatal(err)
		}
		if tc.current != nil {
			write(t, id.StateFile(), *tc.current)
		}
		// Older backups first; the last one is the newest.
		for i, b := range tc.backups {
			write(t, filepath.Join(id.backupDir(), stamp(now.Add(-time.Duration(len(tc.backups)-i)*time.Hour))+"-x.state"), b)
		}
		_, err := id.Check(now)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.err)
			continue
		}
		if tc.want != "" && read(t, id.StateFile()) != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, read(t, id.StateFile()), tc.want)
		}
		if tc.err != nil && read(t, id.StateFile()) != *tc.current {
			t.Errorf("%s: a refused start must leave the file alone", tc.name)
		}
		matches, _ := filepath.Glob(filepath.Join(id.Root, "unreadable-*.state"))
		if (len(matches) == 1) != tc.aside {
			t.Errorf("%s: set aside %d files", tc.name, len(matches))
		}
	}
}

func ptr(s string) *string { return &s }

func TestBackupKeepsNewest(t *testing.T) {
	id := Identity{Root: t.TempDir()}
	if err := id.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	if name, err := id.Backup("signed-in", now); err != nil || name != "" {
		t.Fatalf("no state yet: %q, %v", name, err)
	}
	write(t, id.StateFile(), "{broken")
	if name, _ := id.Backup("signed-in", now); name != "" {
		t.Fatal("a damaged file must never become a backup")
	}
	for i := range MaxBackups + 2 {
		write(t, id.StateFile(), `{"k": "`+string(rune('A'+i))+`A=="}`)
		if _, err := id.Backup("key-changed", now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if name, _ := id.Backup("again", now.Add(time.Hour)); name != "" {
		t.Fatal("an unchanged identity is not backed up twice")
	}
	names, _ := id.Backups()
	if len(names) != MaxBackups || read(t, filepath.Join(id.backupDir(), names[0])) != read(t, id.StateFile()) {
		t.Fatalf("backups: %v", names)
	}
}

// TestBackupRepeatedTime keeps the order and contents after a clock correction.
func TestBackupRepeatedTime(t *testing.T) {
	id := Identity{Root: t.TempDir()}
	if err := id.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1234, 0)
	for _, state := range []string{keysA, keysB} {
		write(t, id.StateFile(), state)
		if _, err := id.Backup("before-upgrade", now); err != nil {
			t.Fatal(err)
		}
	}
	names, err := id.Backups()
	if err != nil || len(names) != 2 || read(t, filepath.Join(id.backupDir(), names[1])) != keysA {
		t.Errorf("backup overwritten: %v %v", names, err)
	}
}

// TestRestorePreservesPriorFiles checks two restores under a repeated clock reading.
func TestRestorePreservesPriorFiles(t *testing.T) {
	now := time.Unix(1234, 0)
	id := Identity{Root: t.TempDir()}
	if err := id.Ensure(); err != nil {
		t.Fatal(err)
	}
	write(t, id.StateFile(), keysA)
	name, err := id.Backup("signed-in", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{keysB, `{"new":"eA=="}`} {
		write(t, id.StateFile(), state)
		if err := id.Restore(name, now); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(id.Root, "replaced-*.state"))
	if err != nil || len(files) != 2 {
		t.Fatalf("replaced files lost: %v %v", files, err)
	}
}

// A rollback puts the chosen backup back and keeps the file it replaces;
// it never restores something that is not an identity, nor a path outside
// the backups.
func TestRestore(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	id := Identity{Root: t.TempDir()}
	if err := id.Ensure(); err != nil {
		t.Fatal(err)
	}
	write(t, id.StateFile(), keysA)
	name, err := id.Backup("before-upgrade", now)
	if err != nil || name == "" {
		t.Fatalf("backup: %q, %v", name, err)
	}
	write(t, id.StateFile(), keysB)
	if err := id.Restore(name, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if read(t, id.StateFile()) != keysA {
		t.Fatal("the backup was not restored")
	}
	aside, _ := filepath.Glob(filepath.Join(id.Root, "replaced-*.state"))
	if len(aside) != 1 || read(t, aside[0]) != keysB {
		t.Fatalf("the replaced file must be kept: %v", aside)
	}
	write(t, filepath.Join(id.backupDir(), "bad.state"), "nope")
	for _, bad := range []string{"", "bad.state", "../data/tailscaled.state", "missing.state"} {
		if err := id.Restore(bad, now); err == nil {
			t.Errorf("Restore(%q) succeeded", bad)
		}
	}
	if read(t, id.StateFile()) != keysA {
		t.Fatal("a refused restore changed the identity")
	}
}

func TestExportImport(t *testing.T) {
	now := time.Now()
	src, dst := Identity{Root: t.TempDir()}, Identity{Root: filepath.Join(t.TempDir(), "id")}
	if _, err := src.Export(); !errors.Is(err, ErrNone) {
		t.Fatalf("export without identity: %v", err)
	}
	_ = src.Ensure()
	write(t, src.StateFile(), keysA)
	data, err := src.Export()
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.Import([]byte("{nope"), now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("import of garbage: %v", err)
	}
	if err := dst.Import(data, now); err != nil {
		t.Fatal(err)
	}
	if read(t, dst.StateFile()) != keysA {
		t.Fatal("imported identity differs")
	}
	if names, _ := dst.Backups(); len(names) != 1 {
		t.Fatalf("an imported identity is backed up at once: %v", names)
	}
	if err := dst.Import([]byte(keysB), now); !errors.Is(err, ErrExists) {
		t.Fatalf("import over an identity: %v", err)
	}
	if fi, err := os.Stat(dst.Root); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("identity directory mode: %v %v", fi.Mode(), err)
	}
}
