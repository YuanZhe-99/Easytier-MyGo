package configdoc

import (
	"errors"
	"strings"
	"testing"
)

const sampleDoc = `# my network — comments must survive
instance_name = "home"
ipv4 = "10.144.144.1"   # trailing comment
listeners = ["tcp://0.0.0.0:21110"]
unknown_future_key = { nested = true }

[network_identity]
network_name = "net"
network_secret = "s3cret"

[flags]
no_tun = true
`

// TestFormEditsAreLossless: the form projection rewrites only the changed
// spans; comments, unknown fields and formatting survive, and the result
// still parses.
func TestFormEditsAreLossless(t *testing.T) {
	base, err := Extract(sampleDoc)
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := Extract(sampleDoc)
	host := "laptop"
	ip := "10.144.144.7"
	cur.Hostname = &host
	cur.IPv4 = &ip
	cur.Flags["no_tun"] = false

	out, err := ApplyValues(sampleDoc, Changes(base, cur))
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"# my network — comments must survive", "# trailing comment", "unknown_future_key = { nested = true }", `network_secret = "s3cret"`} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
	got, err := Extract(out)
	if err != nil {
		t.Fatalf("result does not parse: %v\n%s", err, out)
	}
	if *got.Hostname != host || *got.IPv4 != ip || got.Flags["no_tun"] {
		t.Fatalf("edits not applied:\n%s", out)
	}
	if Changes(base, base).Hostname != nil {
		t.Fatal("unchanged values must not be rewritten")
	}
}

func TestInvalidDocumentIsReported(t *testing.T) {
	_, err := Parse("ipv4 = \n[flags")
	if !IsInvalid(err) {
		t.Fatalf("Parse(broken) = %v, want an invalid-document error", err)
	}
}

// TestStoreConflictAndBackup: saves are conflict-checked against the
// revision the editor started from, and the previous text is backed up.
func TestStoreConflictAndBackup(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	e, err := s.Create("home", sampleDoc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save("home", sampleDoc+"\n# edit 1\n", e.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save("home", sampleDoc+"\n# stale edit\n", e.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save = %v, want ErrConflict", err)
	}
	text, _, err := s.Read("home")
	if err != nil || !strings.Contains(text, "# edit 1") {
		t.Fatalf("read after conflict: %q, %v", text, err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Revision != Revision(text) {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

// TestInstanceIDMustBeUUID: the core exits without a reason on an
// instance_id that is not a UUID (exported configs carry an empty one).
func TestInstanceIDMustBeUUID(t *testing.T) {
	for _, tc := range []struct {
		line string
		ok   bool
	}{
		{``, true},
		{`instance_id = "0f8fad5b-d9cb-469f-a165-70867728950e"`, true},
		{`instance_id = "0F8FAD5BD9CB469FA16570867728950E"`, true},
		{`instance_id = "{0f8fad5b-d9cb-469f-a165-70867728950e}"`, true},
		{`instance_id = "urn:uuid:0f8fad5b-d9cb-469f-a165-70867728950e"`, true},
		{`instance_id = ""`, false},
		{`instance_id = "not-a-uuid"`, false},
		{`instance_id = "0f8fad5b-d9cb-469f-a165-70867728950"`, false},
	} {
		_, err := Parse(tc.line + "\n[network_identity]\nnetwork_name = \"n\"\n")
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v, want ok=%v", tc.line, err, tc.ok)
		}
		if err != nil && !IsInvalid(err) {
			t.Errorf("%q: %v is not a validation error", tc.line, err)
		}
	}
}

// TestInstanceIDFormFill: the form fills an empty or missing instance_id
// with a fresh UUID the core accepts, rewriting only that key.
func TestInstanceIDFormFill(t *testing.T) {
	for _, doc := range []string{sampleDoc, "instance_id = \"\"\n" + sampleDoc} {
		base, err := Extract(doc)
		if err != nil {
			t.Fatal(err)
		}
		cur := base
		id := NewUUID()
		cur.InstanceID = &id
		out, err := ApplyValues(doc, Changes(base, cur))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(out); err != nil {
			t.Fatalf("result does not parse: %v\n%s", err, out)
		}
		got, _ := Extract(out)
		if got.InstanceID == nil || *got.InstanceID != id {
			t.Fatalf("instance_id = %v, want %s", got.InstanceID, id)
		}
		if !strings.Contains(out, "# my network — comments must survive") || !strings.Contains(out, "unknown_future_key") {
			t.Fatalf("unrelated content lost:\n%s", out)
		}
	}
	if a, b := NewUUID(), NewUUID(); a == b || !IsUUID(a) {
		t.Fatalf("NewUUID: %q %q", a, b)
	}
}

// TestMagicDNSZone: the summary carries the MagicDNS zone only when
// accept_dns is on, with the core's default and a custom tld_dns_zone.
func TestMagicDNSZone(t *testing.T) {
	for _, tc := range []struct{ flags, want string }{
		{"", ""},
		{"accept_dns = false\ntld_dns_zone = \"lan.\"", ""},
		{"accept_dns = true", "et.net"},
		{"accept_dns = true\ntld_dns_zone = \"Home.Lan.\"", "home.lan"},
	} {
		s, err := Parse("instance_name = \"x\"\n[flags]\n" + tc.flags + "\n")
		if err != nil {
			t.Fatal(err)
		}
		if s.MagicDNSZone != tc.want {
			t.Errorf("flags %q: zone %q, want %q", tc.flags, s.MagicDNSZone, tc.want)
		}
	}
}

func TestExitNodesParseAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		ok   bool
		want []string
		exit bool
	}{
		{
			name: "valid ipv4 and ipv6",
			doc:  "exit_nodes = [\"10.144.144.2\", \"fd00::1\"]\n[flags]\nenable_exit_node = true\n",
			ok:   true,
			want: []string{"10.144.144.2", "fd00::1"},
			exit: true,
		},
		{
			name: "empty strings ignored",
			doc:  "exit_nodes = [\"\", \" 10.0.0.2 \"]\n",
			ok:   true,
			want: []string{"10.0.0.2"},
		},
		{
			name: "cidr prefix rejected",
			doc:  "exit_nodes = [\"10.144.144.2/24\"]\n",
			ok:   false,
		},
		{
			name: "non-ip rejected",
			doc:  "exit_nodes = [\"nas.et.net\"]\n",
			ok:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.doc)
			if (err == nil) != tc.ok {
				t.Fatalf("Parse() err = %v, want ok=%v", err, tc.ok)
			}
			if !tc.ok {
				if !IsInvalid(err) {
					t.Fatalf("err = %v, want ValidateError", err)
				}
				return
			}
			if s.EnableExitNode != tc.exit {
				t.Fatalf("EnableExitNode = %v, want %v", s.EnableExitNode, tc.exit)
			}
			if len(s.ExitNodes) != len(tc.want) {
				t.Fatalf("ExitNodes = %v, want %v", s.ExitNodes, tc.want)
			}
			for i := range tc.want {
				if s.ExitNodes[i] != tc.want[i] {
					t.Fatalf("ExitNodes[%d] = %q, want %q", i, s.ExitNodes[i], tc.want[i])
				}
			}
		})
	}
}

func TestTemplateAndParseRelayFlags(t *testing.T) {
	tmpl, err := Parse(Template())
	if err != nil {
		t.Fatal(err)
	}
	if tmpl.DisableRelayData == nil || !*tmpl.DisableRelayData {
		t.Fatalf("Template() DisableRelayData = %v, want true", tmpl.DisableRelayData)
	}

	unset, err := Parse("instance_name = \"x\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if unset.DisableRelayData != nil || unset.HasRelayWhitelist {
		t.Fatalf("unset summary = %+v", unset)
	}

	explicit, err := Parse("[flags]\ndisable_relay_data = false\nrelay_network_whitelist = \"net1\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if explicit.DisableRelayData == nil || *explicit.DisableRelayData || !explicit.HasRelayWhitelist {
		t.Fatalf("explicit summary = %+v", explicit)
	}
}
