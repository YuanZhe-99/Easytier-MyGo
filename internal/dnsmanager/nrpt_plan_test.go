package dnsmanager

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
)

// TestNRPTRefreshRecovery models a reload that fails after consuming the new rules.
func TestNRPTRefreshRecovery(t *testing.T) {
	var policy nrptPolicy
	current := map[string]nrptRule{"external": {Version: 1}}
	var live map[string]nrptRule
	writes, reloads, failures := 0, 0, 0
	failed := errors.New("reload failed")
	apply := func(server string) error {
		return policy.applyRules(maps.Clone(current), server, []string{"zone.example"}, false, func(id string, r *nrptRule) error {
			if !isOwnedNRPTKey(id) {
				t.Fatal("foreign write")
			}
			writes++
			if r == nil {
				delete(current, id)
			} else {
				current[id] = *r
			}
			return nil
		}, func() error {
			reloads++
			if failures > 0 {
				failures--
				if failures == 1 {
					live = maps.Clone(current)
				}
				return failed
			}
			live = maps.Clone(current)
			return nil
		})
	}
	if err := apply("first"); err != nil {
		t.Fatal(err)
	}
	before := maps.Clone(current)
	failures = 2
	if err := apply("next"); !errors.Is(err, failed) || reloads != 3 || !reflect.DeepEqual(current, before) || reflect.DeepEqual(live, before) {
		t.Fatal("reload failure did not roll back and retry", err, reloads)
	}
	w := writes
	for range 2 {
		if err := apply("first"); err != nil {
			t.Fatal(err)
		}
	}
	if reloads != 4 || writes != w || !reflect.DeepEqual(live, before) {
		t.Fatal("pending reload lost or repeated", writes, reloads)
	}
	if err := apply("next"); err != nil || reloads != 5 || !reflect.DeepEqual(live, current) {
		t.Fatal("migration retry", err)
	}
}

// TestNRPTIncompleteRollback never reloads a partial restoration and retains
// both errors. The next reconciliation must reload even on a matching snapshot.
func TestNRPTIncompleteRollback(t *testing.T) {
	var policy nrptPolicy
	current := map[string]nrptRule{}
	reloadErr, undoErr := errors.New("reload"), errors.New("undo")
	loads, writes := 0, 0
	apply := func() error {
		return policy.applyRules(maps.Clone(current), "server", nil, true, func(id string, r *nrptRule) error {
			writes++
			if r == nil {
				return undoErr
			}
			current[id] = *r
			return nil
		}, func() error {
			loads++
			if loads == 1 {
				return reloadErr
			}
			return nil
		})
	}
	if err := apply(); !errors.Is(err, undoErr) || !errors.Is(err, reloadErr) || loads != 1 {
		t.Fatal("partial rollback", err, loads)
	}
	if err := apply(); err != nil || loads != 2 || writes != 2 {
		t.Fatal("unconfirmed policy", err, loads, writes)
	}
}

// TestNRPTDelta counts policy writes, including a partial failure and a retry.
func TestNRPTDelta(t *testing.T) {
	current := map[string]nrptRule{"external": {Server: "192.0.2.53"}}
	writes, refreshes, failAt := 0, 0, 0
	apply := func(server string, zones []string, all bool) error {
		return reconcileNRPT(maps.Clone(current), server, zones, all, func(id string, r *nrptRule) error {
			writes++
			if r == nil {
				delete(current, id)
			} else {
				current[id] = *r
			}
			if writes == failAt {
				return errors.New("partial write")
			}
			return nil
		}, func() error { refreshes++; return nil })
	}
	if err := apply("", nil, false); err != nil || writes != 0 || refreshes != 0 {
		t.Fatal("empty cleanup", err)
	}
	for _, z := range [][]string{{"a.example", "b.example"}, {"B.EXAMPLE.", "a.example", "a.example"}} {
		if err := apply("127.0.0.1", z, false); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 2 || refreshes != 1 {
		t.Fatal(writes, refreshes)
	}
	before := maps.Clone(current)
	failAt = writes + 2
	if err := apply("127.0.0.2", []string{"a.example", "b.example"}, true); err == nil || !reflect.DeepEqual(before, current) || refreshes != 1 {
		t.Fatal("rollback", err)
	}
	writes, failAt = 0, 0
	if err := apply("127.0.0.1", []string{"a.example", "b.example"}, true); err != nil || writes != 1 || refreshes != 2 {
		t.Fatal("catch-all delta", err, writes, refreshes)
	}
	for id, r := range current {
		if r.Server == "127.0.0.1" && slices.Equal(r.Names, []string{"."}) {
			r.Options = 0
			current[id] = r
		}
	}
	if err := apply("127.0.0.1", []string{"b.example", "a.example"}, true); err != nil || writes != 2 || refreshes != 3 {
		t.Fatal("option repair", err, writes, refreshes)
	}
	if err := apply("127.0.0.2", []string{"b.example", "a.example"}, true); err != nil || writes != 5 || refreshes != 4 {
		t.Fatal("server migration", err, writes, refreshes)
	}
	if err := apply("", nil, false); err != nil || len(current) != 1 || current["external"].Server != "192.0.2.53" {
		t.Fatal("ownership", err)
	}
}

func TestNRPTRuleSets(t *testing.T) {
	cases := []struct {
		name  string
		zones []string
		all   bool
		want  [][]string
	}{
		{
			name:  "isolates mygo.internal, legacy zone, and reverse zones",
			zones: []string{"mygo.internal", "et.net", "128.156.168.192.in-addr.arpa", "129.156.168.192.in-addr.arpa"},
			want: [][]string{
				{".mygo.internal"},
				{".et.net"},
				{".128.156.168.192.in-addr.arpa", ".129.156.168.192.in-addr.arpa"},
			},
		},
		{
			name:  "isolates forwarding suffixes and catch-all dot",
			zones: []string{"mygo.internal", "corp.example", "0.e.1.ip6.arpa"},
			all:   true,
			want: [][]string{
				{".mygo.internal"},
				{".corp.example"},
				{"."},
				{".0.e.1.ip6.arpa"},
			},
		},
		{
			name:  "ignores empty zones",
			zones: []string{"", "mygo.internal"},
			want:  [][]string{{".mygo.internal"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nrptRuleSets(tc.zones, tc.all)
			if len(got) != len(tc.want) {
				t.Fatalf("nrptRuleSets(%v, %v) = %v, want %v", tc.zones, tc.all, got, tc.want)
			}
			for i := range tc.want {
				if !slices.Equal(got[i], tc.want[i]) {
					t.Errorf("rule %d = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestNRPTRuleSetsReverseChunking(t *testing.T) {
	zones := []string{"mygo.internal", "et.net"}
	for i := range nrptMax + 1 {
		zones = append(zones, fmt.Sprintf("%d.156.168.192.in-addr.arpa", i))
	}
	got := nrptRuleSets(zones, false)
	if len(got) != 4 {
		t.Fatalf("got %d rules, want 4 (mygo.internal, et.net, 50 rev, 1 rev)", len(got))
	}
	if !slices.Equal(got[0], []string{".mygo.internal"}) || !slices.Equal(got[1], []string{".et.net"}) {
		t.Fatalf("forward rules = %v, %v", got[0], got[1])
	}
	if len(got[2]) != nrptMax || len(got[3]) != 1 {
		t.Fatalf("reverse chunk sizes = %d, %d; want %d, 1", len(got[2]), len(got[3]), nrptMax)
	}
}

func TestIsOwnedNRPTKey(t *testing.T) {
	current := fmt.Sprintf("%s%08x}", nrptPrefix, 0)
	if len(current) != 38 {
		t.Fatalf("current key %q has length %d, want 38-char GUID", current, len(current))
	}
	if !(current < "{05f735e6-e716-4d48-9d03-86ce5ef9740d}") {
		t.Fatalf("current key %q should sort ahead of EasyTier random GUID", current)
	}
	cases := []struct {
		id   string
		want bool
	}{
		{current, true},
		{"{00000000-5B7F-4E2A-9C1D-E7A500000001}", true},
		{"{6d3c8e1a-5b7f-4e2a-9c1d-e7a500000000}", true},
		{"{6D3C8E1A-5B7F-4E2A-9C1D-E7A500000002}", true},
		{"{05f735e6-e716-4d48-9d03-86ce5ef9740d}", false},
		{"{5abe529b-675b-4486-8459-25a634dacc23}", false},
	}
	for _, tc := range cases {
		if got := isOwnedNRPTKey(tc.id); got != tc.want {
			t.Errorf("isOwnedNRPTKey(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}
