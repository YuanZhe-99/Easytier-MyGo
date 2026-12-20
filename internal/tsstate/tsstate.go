// Package tsstate keeps a Tailscale network's device identity: the
// tailscaled.state file that holds the machine and node keys and keeps a
// headless computer in its tailnet (PLAN.md D3). The identity is never
// silently lost or replaced: it is backed up, a missing or unreadable file
// is restored from the newest good backup before tailscaled starts (an
// empty or missing file would make tailscaled create a new node), and it
// is removed only when the network is deleted.
//
// Layout of one identity (Identity.Root, 0700):
//
//	data/                   tailscaled's --statedir (caches, its own logs)
//	data/tailscaled.state   the identity (--state), 0600
//	backups/<stamp>-<why>.state   copies, newest MaxBackups kept, 0600
//	unreadable-<stamp>.state      a damaged file set aside, never deleted
//	replaced-<stamp>.state        a file a rollback replaced, never deleted
//
// The state holds private keys: it is never logged, sent in diagnostics or
// put into API snapshots. Export exists only to move the identity between
// this application's two daemons (a run-mode change).
package tsstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

// MaxBackups is how many backups of one identity are kept.
const MaxBackups = 5

// stateFile is tailscaled's state file name inside data/.
const stateFile = "tailscaled.state"

var (
	// ErrUnreadable refuses to start a network whose identity is damaged
	// and has no good backup: starting would create a new node.
	ErrUnreadable = errors.New("this network's Tailscale identity file is damaged and no backup can be read; it was left as it is")
	// ErrExists refuses to import over an identity that is already there.
	ErrExists = errors.New("this network already has a Tailscale identity")
	// ErrInvalid refuses data that is not a tailscaled state file.
	ErrInvalid = errors.New("not a Tailscale identity file")
	// ErrNone reports that there is no identity to export.
	ErrNone = errors.New("this network has no Tailscale identity yet")
)

// Identity is one network's identity directory.
type Identity struct{ Root string }

// DataDir is tailscaled's --statedir.
func (i Identity) DataDir() string { return filepath.Join(i.Root, "data") }

// StateFile is tailscaled's --state.
func (i Identity) StateFile() string { return filepath.Join(i.DataDir(), stateFile) }

func (i Identity) backupDir() string { return filepath.Join(i.Root, "backups") }

// Ensure creates the directories (0700).
func (i Identity) Ensure() error {
	for _, d := range []string{i.Root, i.DataDir(), i.backupDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Valid reports whether data is a readable tailscaled state file: a JSON
// object of keys to base64 values (what tailscaled's file store writes).
// An empty object is valid (a node that never started fully).
func Valid(data []byte) bool {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return false
	}
	var m map[string][]byte
	return json.Unmarshal(data, &m) == nil && m != nil
}

// Check prepares the identity for a start.
// Returns: restored names the backup that replaced a missing, empty or
// unreadable file (""), or ErrUnreadable when the file is damaged and no
// backup is good.
// Side effects: creates the directories; sets a damaged file aside.
// Notes: a missing or empty file with no backup is a new network and is
// left for tailscaled to create.
func (i Identity) Check(now time.Time) (restored string, err error) {
	if err := i.Ensure(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(i.StateFile())
	switch {
	case err == nil && Valid(data):
		return "", nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	damaged := err == nil && len(bytes.TrimSpace(data)) > 0
	good, gerr := i.newestGood()
	if gerr != nil {
		return "", gerr
	}
	if good == "" {
		if damaged {
			return "", ErrUnreadable
		}
		return "", nil
	}
	if damaged {
		if err := i.keepAside("unreadable", now, data); err != nil {
			return "", err
		}
	}
	b, err := os.ReadFile(filepath.Join(i.backupDir(), good))
	if err != nil {
		return "", err
	}
	if err := fsutil.WriteFileAtomic(i.StateFile(), b, 0o600); err != nil {
		return "", err
	}
	return good, nil
}

// Backup copies a readable identity into backups/ unless the newest backup
// already holds the same bytes, then keeps the newest MaxBackups.
// Inputs: why is a short word for the file name ("signed-in",
// "key-changed", "before-upgrade").
// Returns: the backup's name ("" when nothing was written).
func (i Identity) Backup(why string, now time.Time) (string, error) {
	return i.backup(why, now, false)
}

// BackupForUpgrade captures the stopped daemon's identity, including its final writes.
// Returns: the exact snapshot name even on deduplication, or empty for a new network.
func (i Identity) BackupForUpgrade(now time.Time) (string, error) {
	return i.backup("before-upgrade", now, true)
}

// backup distinguishes optional periodic copies from mandatory upgrade snapshots.
func (i Identity) backup(why string, now time.Time, upgrade bool) (string, error) {
	data, err := os.ReadFile(i.StateFile())
	if errors.Is(err, os.ErrNotExist) {
		if upgrade {
			return i.newestGood()
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !Valid(data) {
		if upgrade {
			return "", ErrInvalid
		}
		return "", nil
	}
	if err := i.Ensure(); err != nil {
		return "", err
	}
	names, err := i.backups()
	if err != nil {
		return "", err
	}
	if len(names) > 0 {
		if last, err := os.ReadFile(filepath.Join(i.backupDir(), names[0])); err == nil && bytes.Equal(last, data) {
			if upgrade {
				return names[0], nil
			}
			return "", nil
		}
		// A clock correction must not overwrite a copy or put it behind older backups.
		if prefix, _, ok := strings.Cut(names[0], "-"); ok {
			if latest, err := time.Parse(stampLayout, prefix); err == nil && !now.After(latest) {
				now = latest.Add(time.Nanosecond)
			}
		}
	}
	name := stamp(now) + "-" + sanitize(why) + ".state"
	if err := fsutil.WriteFileAtomic(filepath.Join(i.backupDir(), name), data, 0o600); err != nil {
		return "", err
	}
	names = append([]string{name}, names...)
	for _, old := range names[min(len(names), MaxBackups):] {
		_ = os.Remove(filepath.Join(i.backupDir(), old))
	}
	return name, nil
}

// Restore puts a backup back as the identity: what a failed core upgrade
// rolls back to (PLAN.md D6).
// Inputs: name is a backup from Backups.
// Side effects: sets the current file aside as replaced-<stamp>.state
// (never deleted, like a damaged one) and writes the backup in its place.
// Notes: refuses a backup that does not read as a state file.
func (i Identity) Restore(name string, now time.Time) error {
	if name == "" || name != filepath.Base(name) {
		return ErrInvalid
	}
	b, err := os.ReadFile(filepath.Join(i.backupDir(), name))
	if err != nil {
		return err
	}
	if !Valid(b) {
		return ErrInvalid
	}
	cur, err := os.ReadFile(i.StateFile())
	switch {
	case err == nil && bytes.Equal(cur, b):
		return nil
	case err == nil:
		if err := i.keepAside("replaced", now, cur); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return fsutil.WriteFileAtomic(i.StateFile(), b, 0o600)
}

// keepAside writes a unique private copy before atomic replacement, leaving the live path intact on failure.
func (i Identity) keepAside(kind string, now time.Time, data []byte) error {
	f, err := os.CreateTemp(i.Root, kind+"-"+stamp(now)+"-*.state")
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Backups lists the backups, newest first.
func (i Identity) Backups() ([]string, error) { return i.backups() }

func (i Identity) backups() ([]string, error) {
	entries, err := os.ReadDir(i.backupDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".state") {
			names = append(names, e.Name())
		}
	}
	// Stamps sort by time; newest first.
	slices.Sort(names)
	slices.Reverse(names)
	return names, nil
}

// newestGood is the newest backup that reads as a state file ("": none).
func (i Identity) newestGood() (string, error) {
	names, err := i.backups()
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if b, err := os.ReadFile(filepath.Join(i.backupDir(), n)); err == nil && Valid(b) {
			return n, nil
		}
	}
	return "", nil
}

// Export returns the identity for a move to the other daemon.
// Returns: ErrNone when there is none yet.
// Notes: the bytes hold private keys; the caller sends them only over the
// authorized local API and never stores them elsewhere.
func (i Identity) Export() ([]byte, error) {
	data, err := os.ReadFile(i.StateFile())
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(data)) == 0) {
		return nil, ErrNone
	}
	if err != nil {
		return nil, err
	}
	if !Valid(data) {
		return nil, ErrUnreadable
	}
	return data, nil
}

// Import installs an identity moved from the other daemon into a network
// that has none, and backs it up at once.
func (i Identity) Import(data []byte, now time.Time) error {
	if !Valid(data) {
		return ErrInvalid
	}
	if err := i.Ensure(); err != nil {
		return err
	}
	if cur, err := os.ReadFile(i.StateFile()); err == nil && len(bytes.TrimSpace(cur)) > 0 {
		return ErrExists
	}
	if err := fsutil.WriteFileAtomic(i.StateFile(), data, 0o600); err != nil {
		return err
	}
	_, err := i.Backup("moved-in", now)
	return err
}

// ClearBackups deletes the backups after the node signed out: they hold a
// node the control server no longer accepts, and restoring one must never
// look like a working identity.
func (i Identity) ClearBackups() error {
	names, err := i.backups()
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := os.Remove(filepath.Join(i.backupDir(), n)); err != nil {
			return err
		}
	}
	return nil
}

// Remove deletes the identity, its backups and any damaged copies. Only
// deleting the network (or a purge) calls it.
func (i Identity) Remove() error { return os.RemoveAll(i.Root) }

// stampLayout orders backup file names by UTC creation time.
const stampLayout = "20060102T150405.000000000Z"

// stamp returns a sortable UTC timestamp for identity snapshots.
func stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

func sanitize(why string) string {
	out := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(why))
	if out == "" {
		return "backup"
	}
	return out
}

// Held lists the networks whose identity under dir (a daemon's
// <state>/identities) still holds a node: a state file with more than an
// empty object, or a backup that could restore one. Sorted by network ID.
// Returns: nil, nil when dir does not exist.
// Notes: reads only; used to warn before a purge deletes identities.
func Held(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		i := Identity{Root: filepath.Join(dir, e.Name())}
		data, _ := os.ReadFile(i.StateFile())
		backups, _ := i.backups()
		if len(backups) > 0 || len(bytes.TrimSpace(data)) > 0 && !isEmptyState(data) {
			ids = append(ids, e.Name())
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// isEmptyState reports a state file that is an empty JSON object (a node
// that never started fully).
func isEmptyState(data []byte) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(data, &m) == nil && len(m) == 0
}
