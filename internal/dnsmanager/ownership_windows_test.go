package dnsmanager

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestNRPTRegistryDelta uses a disposable HKCU subtree and never reloads machine policy.
func TestNRPTRegistryDelta(t *testing.T) {
	path := `Software\NRPT-Test-` + rand.Text()
	root, exists, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		root.Close()
		t.Fatal("test key already exists")
	}
	n := &nrpt{root: root}
	defer func() {
		for _, branch := range []string{nrptLocal, nrptGP} {
			ids, err := n.rules(branch)
			if err != nil {
				t.Error(err)
				continue
			}
			for _, id := range ids {
				if err := registry.DeleteKey(root, branch+`\`+id); err != nil {
					t.Error(err)
				}
			}
			for p := branch; p != ""; {
				if err := registry.DeleteKey(root, p); err != nil && !errors.Is(err, registry.ErrNotExist) {
					t.Error(err)
				}
				i := strings.LastIndexByte(p, '\\')
				if i < 0 {
					break
				}
				p = p[:i]
			}
		}
		root.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	}()
	for _, branch := range []string{nrptLocal, nrptGP} {
		key, _, err := registry.CreateKey(root, branch+`\external`, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		err = key.SetStringValue("Comment", "preserve")
		key.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if n.Supported() == nil {
		t.Fatal("external group policy not detected")
	}
	refreshes := 0
	apply := func(server string, zones ...string) error {
		return n.applyWithRefresh(server, zones, false, func(string) bool { return true }, func() error {
			refreshes++
			if refreshes == 2 {
				return errors.New("injected reload failure")
			}
			return nil
		})
	}
	for _, zones := range [][]string{{"a.example", "b.example"}, {"B.EXAMPLE.", "a.example", "a.example"}} {
		if err := apply(winAddr, zones...); err != nil || refreshes != 1 {
			t.Fatalf("unchanged registry delta: %d %v", refreshes, err)
		}
	}
	if err := apply("127.0.0.2", "a.example", "b.example"); err == nil || refreshes != 3 {
		t.Fatal("missing rollback reload")
	}
	ids, err := n.rules(nrptLocal)
	if err != nil || len(ids) != 3 {
		t.Fatalf("unexpected local keys %d: %v", len(ids), err)
	}
	for _, id := range ids {
		if id == "external" {
			continue
		}
		r, err := n.readRule(id)
		if err != nil || r.Server != winAddr || len(r.Missing) != 0 {
			t.Fatal("incomplete registry rollback", err)
		}
	}
	for range 2 {
		if err := apply(""); err != nil || refreshes != 4 {
			t.Fatal("unexpected cleanup reload", err)
		}
	}
	if r, err := n.readRule("external"); err != nil || r.Comment != "preserve" {
		t.Fatal("external rule changed", err)
	}
}

// TestNRPTReadFailure distinguishes an absent policy tree from a failure to inspect it.
func TestNRPTReadFailure(t *testing.T) {
	n := &nrpt{root: registry.Key(0)}
	if err := n.Supported(); err == nil {
		t.Error("unreadable group policy accepted")
	}
	if err := n.deleteRules(func(string) bool { return false }); err == nil {
		t.Error("unreadable local policy reported clean")
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software`, registry.READ)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	n.root = k
	if err := n.Supported(); err != nil {
		t.Error(err)
	}
	if err := n.deleteRules(func(string) bool { return false }); err != nil {
		t.Error(err)
	}
}
