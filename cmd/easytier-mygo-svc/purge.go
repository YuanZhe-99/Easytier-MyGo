package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// errPurgeDeclined stops a purge that was not confirmed; nothing was
// removed.
var errPurgeDeclined = errors.New("not purged: the helper and its networks are unchanged")

// confirmPurge warns that `helper uninstall --purge` deletes the Tailscale
// identities the helper holds, and asks for "yes" before it does (PLAN.md
// D3: a purge removes identities, never silently).
// Inputs: stateDir is the helper's state; yes is --yes; interactive
// reports a terminal on in, which is read for the answer.
// Returns: nil to go on (no identities, --yes, or "yes" typed);
// errPurgeDeclined otherwise, also without a terminal and without --yes.
// Side effects: writes the warning to out; reads only.
func confirmPurge(stateDir string, yes, interactive bool, in io.Reader, out io.Writer) error {
	ids, err := tsstate.Held(filepath.Join(stateDir, "identities"))
	if err != nil {
		return fmt.Errorf("read the Tailscale identities: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	names := networkNames(stateDir)
	var list []string
	for _, id := range ids {
		if n := names[id]; n != "" {
			list = append(list, n)
		} else {
			list = append(list, id)
		}
	}
	fmt.Fprintf(out, "--purge deletes the Tailscale identity of %d network(s): %s.\n", len(ids), strings.Join(list, ", "))
	fmt.Fprintln(out, "Each of these devices leaves its tailnet for good; signing in again adds a new device.")
	fmt.Fprintln(out, "To keep them, uninstall without --purge (the networks stay in the helper's folder), or")
	fmt.Fprintln(out, "first switch the app to No privileges (Settings > Run mode), which moves them to your account.")
	switch {
	case yes:
		return nil
	case !interactive:
		fmt.Fprintln(out, "Run again with --yes to delete them.")
		return errPurgeDeclined
	}
	fmt.Fprint(out, "Type yes to delete them: ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	if strings.EqualFold(strings.TrimSpace(line), "yes") {
		return nil
	}
	return errPurgeDeclined
}

// networkNames maps network IDs to their names from the helper's
// profiles.json (empty when it cannot be read: IDs are shown instead).
func networkNames(stateDir string) map[string]string {
	var mf struct {
		Profiles []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"profiles"`
	}
	out := map[string]string{}
	if _, err := fsutil.ReadJSON(filepath.Join(stateDir, "profiles.json"), &mf); err != nil {
		return out
	}
	for _, p := range mf.Profiles {
		out[p.ID] = p.Name
	}
	return out
}

// stdinIsTerminal reports whether standard input is a terminal (a console
// on Windows), where the purge can ask. /dev/null is a character device
// too, so the check asks the terminal driver rather than the file mode.
func stdinIsTerminal() bool {
	return isTerminal(os.Stdin.Fd())
}
