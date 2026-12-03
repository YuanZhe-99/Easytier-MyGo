package tsstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const userSID = "S-1-5-21-1-2-3-1001"

// state builds a tailscaled state: profiles (key → NodeID, owner) and the
// other keys as given.
func state(t *testing.T, profiles map[string][2]string, keys map[string]string) []byte {
	t.Helper()
	ps := map[string]map[string]any{}
	for key, v := range profiles {
		ps[key[len("profile-"):]] = map[string]any{"ID": key[len("profile-"):], "Key": key, "NodeID": v[0], "LocalUserID": v[1], "Name": "someone"}
	}
	raw, _ := json.Marshal(ps)
	st := map[string][]byte{"_machinekey": []byte("privkey:aa"), profilesKey: raw}
	for key := range profiles {
		st[key] = []byte(`{"WantRunning":true}`)
	}
	for k, v := range keys {
		st[k] = []byte(v)
	}
	b, _ := json.Marshal(st)
	return b
}

// summary is what adoption decides: owner of the node's profile and the
// current and unattended-start keys.
func summary(t *testing.T, data []byte, node string) map[string]string {
	t.Helper()
	var st map[string][]byte
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	var ps map[string]map[string]any
	json.Unmarshal(st[profilesKey], &ps)
	out := map[string]string{"owner": ps[node[len("profile-"):]]["LocalUserID"].(string)}
	for k, v := range st {
		if k == currentSystemKey || k == serverModeStartKey || len(k) > len(currentUserPrefix) && k[:len(currentUserPrefix)] == currentUserPrefix {
			out[k] = string(v)
		}
	}
	if string(st["_machinekey"]) != "privkey:aa" || string(st[node]) != `{"WantRunning":true}` {
		t.Fatalf("keys or prefs changed")
	}
	return out
}

// On Windows the identity follows its network between the helper
// (LocalSystem) and the user daemon (the user's SID): the signed-in
// profile becomes the account's own, its current profile and the one
// started unattended. Regression: a moved identity read as signed out in
// both directions, and a user-mode start removed the unattended key.
func TestAdopt(t *testing.T) {
	helperState := map[string]string{currentSystemKey: "profile-10a6", serverModeStartKey: "profile-10a6"}
	userState := map[string]string{currentUserPrefix + userSID: "profile-10a6", serverModeStartKey: "profile-10a6"}
	cases := []struct {
		name     string
		profiles map[string][2]string
		keys     map[string]string
		owner    string
		want     map[string]string // nil: unchanged
	}{
		{"helper to user", map[string][2]string{"profile-10a6": {"n1", ""}}, helperState, userSID,
			map[string]string{"owner": userSID, currentUserPrefix + userSID: "profile-10a6", serverModeStartKey: "profile-10a6"}},
		{"user to helper", map[string][2]string{"profile-10a6": {"n1", userSID}}, userState, "",
			map[string]string{"owner": "", currentSystemKey: "profile-10a6", serverModeStartKey: "profile-10a6"}},
		{"back in the helper after a user-mode start", map[string][2]string{"profile-10a6": {"n1", ""}},
			map[string]string{currentSystemKey: "profile-10a6"}, "",
			map[string]string{"owner": "", currentSystemKey: "profile-10a6", serverModeStartKey: "profile-10a6"}},
		{"an empty profile was made current", map[string][2]string{"profile-10a6": {"n1", ""}, "profile-beef": {"", userSID}},
			map[string]string{currentUserPrefix + userSID: "profile-beef"}, userSID,
			map[string]string{"owner": userSID, currentUserPrefix + userSID: "profile-10a6", serverModeStartKey: "profile-10a6"}},
		{"already right", map[string][2]string{"profile-10a6": {"n1", userSID}}, userState, userSID, nil},
		{"never signed in", map[string][2]string{"profile-10a6": {"", ""}}, helperState, userSID, nil},
	}
	for _, c := range cases {
		in := state(t, c.profiles, c.keys)
		out, changed, err := adopt(in, c.owner)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.want == nil {
			if changed || string(out) != string(in) {
				t.Errorf("%s: changed", c.name)
			}
			continue
		}
		got := summary(t, out, "profile-10a6")
		if !changed || len(got) != len(c.want) {
			t.Errorf("%s: %v", c.name, got)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: %s = %q, want %q (%v)", c.name, k, got[k], v, got)
			}
		}
		if again, ch, _ := adopt(out, c.owner); ch || string(again) != string(out) {
			t.Errorf("%s: not stable", c.name)
		}
	}
}

// Adopt backs the file up before it rewrites it.
func TestAdoptBacksUp(t *testing.T) {
	id := Identity{Root: t.TempDir()}
	if err := id.Ensure(); err != nil {
		t.Fatal(err)
	}
	orig := state(t, map[string][2]string{"profile-10a6": {"n1", ""}}, map[string]string{currentSystemKey: "profile-10a6", serverModeStartKey: "profile-10a6"})
	if err := os.WriteFile(id.StateFile(), orig, 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := id.Adopt(userSID, time.Now())
	if err != nil || !changed {
		t.Fatalf("adopt: %v %v", changed, err)
	}
	names, _ := id.Backups()
	if len(names) != 1 {
		t.Fatalf("backups %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(id.Root, "backups", names[0])); string(b) != string(orig) {
		t.Fatal("backup is not the original")
	}
}
