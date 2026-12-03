package daemon

import (
	"strings"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

func storeDaemon(t *testing.T) *Daemon {
	t.Helper()
	dir := t.TempDir()
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Daemon{opts: Options{StateDir: dir, Logf: t.Logf}, store: store}
}

const withExits = "instance_name = \"a\"\nexit_nodes = [\"10.0.0.1\", \"10.0.0.2\"]\n\n[network_identity]\nnetwork_name = \"a\"\n"
const withoutExits = "instance_name = \"b\"\n\n[network_identity]\nnetwork_name = \"b\"\n"

// The exit nodes documents named before 0.4.0 become the computer's
// choice only when exactly one network named them with automatic routing;
// several leave the choice to the user, with a notice.
func TestExitMigration(t *testing.T) {
	d := storeDaemon(t)
	a, _ := d.store.Create("a", withExits)
	d.store.Create("b", withoutExits)
	off, _ := d.store.Create("manual", withExits)
	d.store.SetExitAutoRoute(off.ID, false)
	d.loadExit()
	if ch := d.exitChoice(); ch.Network != a.ID || ch.Node != "" {
		t.Fatalf("one network: %+v", ch)
	}

	d2 := storeDaemon(t)
	d2.store.Create("a", withExits)
	d2.store.Create("c", withExits)
	d2.loadExit()
	if ch := d2.exitChoice(); ch.Network != "" || !strings.Contains(d2.exit.notice, "a, c") {
		t.Fatalf("two networks: %+v %q", ch, d2.exit.notice)
	}
	// exit.json exists now: the documents are not read again.
	d2.store.Delete(d2.store.List()[1].ID)
	d2.loadExit()
	if d2.exitChoice().Network != "" {
		t.Fatal("migration ran twice")
	}
}

// Only the chosen network's started copy has exit_nodes: its document's
// list, or the chosen peer; every other network runs without them. The
// lease follows the choice.
func TestExitProjection(t *testing.T) {
	d := storeDaemon(t)
	a, _ := d.store.Create("a", withExits)
	b, _ := d.store.Create("b", withExits)
	d.loadExit() // two networks: no choice
	exits := func(id, text string) []string {
		t.Helper()
		out, _, err := d.projectExit(id, text)
		if err != nil {
			t.Fatal(err)
		}
		sum, err := configdoc.Parse(out)
		if err != nil {
			t.Fatal(err)
		}
		return sum.ExitNodes
	}
	if got := exits(a.ID, withExits); len(got) != 0 {
		t.Fatalf("no choice: %v", got)
	}
	d.exit.choice = localapi.ExitChoice{Network: a.ID}
	if got := exits(a.ID, withExits); len(got) != 2 {
		t.Fatalf("the document's list: %v", got)
	}
	if got := exits(b.ID, withExits); len(got) != 0 {
		t.Fatalf("another network: %v", got)
	}
	d.exit.choice = localapi.ExitChoice{Network: b.ID, Node: "10.0.0.9"}
	if got := exits(b.ID, withoutExits); len(got) != 1 || got[0] != "10.0.0.9" {
		t.Fatalf("a chosen peer: %v", got)
	}
	if out, changed, _ := d.projectExit(a.ID, withoutExits); changed || out != withoutExits {
		t.Fatal("a document without exit_nodes is left as it is")
	}
	if d.exitLease.Acquire(a.ID) || !d.exitLease.Acquire(b.ID) {
		t.Fatal("only the chosen network may own the exit routes")
	}
	d.exit.choice = localapi.ExitChoice{Network: a.ID}
	if d.exitLease.Acquire(b.ID) || d.exitLease.Owner() == b.ID {
		t.Fatal("a network that is no longer chosen loses the lease")
	}
}
