package tsstate

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Keys of a tailscaled state on Windows, where tailscaled keeps a profile
// for a Windows account: the profiles' LocalUserID is that account's SID
// (empty for LocalSystem, the privileged helper), the account's current
// profile is "_current/<SID>" ("_current-profile" for LocalSystem), and
// serverModeStartKey names the profile tailscaled starts unattended.
const (
	profilesKey        = "_profiles"
	currentSystemKey   = "_current-profile"
	currentUserPrefix  = "_current/"
	serverModeStartKey = "server-mode-start-key"
)

// Adopt makes a Windows identity start for the account this daemon runs as
// (PLAN.md D3: the identity follows its network across run modes).
// Inputs: owner is the daemon account's SID, "" for LocalSystem.
// Returns: whether the file changed.
// Side effects: backs the file up ("before-adopt") and rewrites it when the
// node's profile belonged to another account or was not the one started.
// Notes: tailscaled on Windows shows a profile only to its owner and
// otherwise starts an empty one, which reads as signed out; a state that
// moved between the helper and the user daemon kept its keys but not this.
// A state without a signed-in profile is left alone.
func (i Identity) Adopt(owner string, now time.Time) (bool, error) {
	data, err := os.ReadFile(i.StateFile())
	if err != nil || !Valid(data) {
		return false, nil // Check restores or refuses; nothing to adopt
	}
	out, changed, err := adopt(data, owner)
	if err != nil || !changed {
		return false, err
	}
	if _, err := i.Backup("before-adopt", now); err != nil {
		return false, err
	}
	return true, fsutil.WriteFileAtomic(i.StateFile(), out, 0o600)
}

// adopt rewrites a state's profile ownership for owner.
// Returns: the new file and whether anything changed.
// Notes: the node's profile is the first signed-in one (with a NodeID)
// named by the unattended-start key, owner's current key, the system's
// current key or another account's; else the only signed-in profile.
func adopt(data []byte, owner string) ([]byte, bool, error) {
	var st map[string][]byte
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, false, err
	}
	var ps map[string]map[string]json.RawMessage
	if raw, ok := st[profilesKey]; !ok || json.Unmarshal(raw, &ps) != nil || len(ps) == 0 {
		return data, false, nil
	}
	byKey := map[string]string{} // state key → profile ID
	var signedIn []string
	for id, p := range ps {
		var key, node string
		_ = json.Unmarshal(p["Key"], &key)
		_ = json.Unmarshal(p["NodeID"], &node)
		if key == "" {
			continue
		}
		byKey[key] = id
		if node != "" {
			signedIn = append(signedIn, key)
		}
	}
	sort.Strings(signedIn)
	currentKey := currentSystemKey
	if owner != "" {
		currentKey = currentUserPrefix + owner
	}
	candidates := []string{string(st[serverModeStartKey]), string(st[currentKey]), string(st[currentSystemKey])}
	var others []string
	for k, v := range st {
		if strings.HasPrefix(k, currentUserPrefix) {
			others = append(others, string(v))
		}
	}
	sort.Strings(others)
	candidates = append(candidates, others...)
	node := ""
	for _, c := range candidates {
		if c != "" && slices.Contains(signedIn, c) {
			node = c
			break
		}
	}
	if node == "" && len(signedIn) == 1 {
		node = signedIn[0]
	}
	if node == "" {
		return data, false, nil
	}

	changed := false
	ownerJSON, _ := json.Marshal(owner)
	p := ps[byKey[node]]
	if !bytes.Equal(p["LocalUserID"], ownerJSON) {
		p["LocalUserID"] = ownerJSON
		raw, err := json.Marshal(ps)
		if err != nil {
			return nil, false, err
		}
		st[profilesKey] = raw
		changed = true
	}
	for k := range st {
		if (k == currentSystemKey || strings.HasPrefix(k, currentUserPrefix)) && k != currentKey {
			delete(st, k) // another account's choice: tailscaled would start that
			changed = true
		}
	}
	for _, k := range []string{currentKey, serverModeStartKey} {
		if string(st[k]) != node {
			st[k] = []byte(node)
			changed = true
		}
	}
	if !changed {
		return data, false, nil
	}
	out, err := json.MarshalIndent(st, "", "  ")
	return out, true, err
}
