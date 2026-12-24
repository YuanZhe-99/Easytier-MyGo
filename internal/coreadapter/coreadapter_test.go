package coreadapter

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fixture reads real easytier-cli output captured from the bundled core
// (testdata; re-capture when the bundled EasyTier version moves).
func fixture(t *testing.T, name string) []byte { return fixtureIn(t, "", name) }

func fixtureIn(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestDecodeRealOutput runs against the bundled version's output (v2.7.2:
// counters as strings and NAT types as names) and earlier formats (v2.6.4
// numeric counters and NAT types; v2.7.0 and v2.7.1).
func TestDecodeRealOutput(t *testing.T) {
	for name, dir := range map[string]string{"bundled": "", "v2.6.4": "v2.6.4", "v2.7.0": "v2.7.0", "v2.7.1": "v2.7.1"} {
		t.Run(name, func(t *testing.T) { decodeVersion(t, dir) })
	}
}

func decodeVersion(t *testing.T, dir string) {
	fixture := func(t *testing.T, name string) []byte { return fixtureIn(t, dir, name) }
	node, err := decodeNode(fixture(t, "node.json"))
	if err != nil {
		t.Fatal(err)
	}
	if node.IPv4Addr == "" || node.Hostname == "" || node.Version == "" || node.STUNInfo.UDPNATType == NatUnknown {
		t.Fatalf("node missing fields: %+v", node)
	}

	pairs, err := decodePeerVerbose(fixture(t, "peer-verbose.json"))
	if err != nil {
		t.Fatal(err)
	}
	var counted bool
	for _, p := range pairs {
		for _, c := range p.Peer.Conns {
			if c.Stats.RxBytes > 0 || c.Stats.TxBytes > 0 {
				counted = true
			}
		}
	}
	if !counted {
		t.Fatal("verbose peers carry no traffic counters; charts depend on them")
	}

	for name, decode := range map[string]func([]byte) error{
		"peer.json":      func(b []byte) error { _, err := decodePeers(b); return err },
		"route.json":     func(b []byte) error { _, err := decodeRoutes(b); return err },
		"connector.json": func(b []byte) error { _, err := decodeConnectors(b); return err },
	} {
		if err := decode(fixture(t, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestMultiInstance: one wrapped instance is unwrapped, several are an
// error rather than a silent misparse.
func TestMultiInstance(t *testing.T) {
	one := `[{"instance_id":"a","instance_name":"n1","result":{"hostname":"h"}}]`
	node, err := decodeNode([]byte(one))
	if err != nil || node.Hostname != "h" {
		t.Fatalf("single wrapped instance: %+v, %v", node, err)
	}
	two := `[{"instance_id":"a","result":{}},{"instance_id":"b","result":{}}]`
	if _, err := decodeNode([]byte(two)); KindOf(err) != ErrMultiInstance {
		t.Fatalf("two instances: %v, want multi-instance", err)
	}
	if _, err := decodePeers([]byte(`[]`)); err != nil {
		t.Fatalf("empty peer list: %v", err)
	}
}

// TestErrorClassification decides between core evidence (refused,
// timeout) and adapter problems (missing binary, bad output).
func TestErrorClassification(t *testing.T) {
	cases := []struct {
		stderr string
		want   ErrorKind
	}{
		{string(fixture(t, "error-conn-refused.txt")), ErrRPCUnreachable},
		{"Error: no running instances found", ErrNoInstances},
		{"Error: connect timeout", ErrTimeout},
		{"Error: something else", ErrCommand},
	}
	for _, tc := range cases {
		if got := classifyStderr(tc.stderr); got != tc.want {
			t.Errorf("classifyStderr(%.40q) = %v, want %v", tc.stderr, got, tc.want)
		}
	}
	if got := classifyExecErr(&os.PathError{Op: "exec", Err: errors.New("executable file not found in $PATH")}); got != ErrUnavailable {
		t.Errorf("missing binary = %v, want unavailable", got)
	}
	if _, err := decodeNode([]byte("not json")); KindOf(err) != ErrParse {
		t.Errorf("garbage output = %v, want parse", KindOf(err))
	}
}

func TestServiceStatus(t *testing.T) {
	installed, running, ok := InterpretServiceStatus(string(fixture(t, "service-status-not-installed.txt")))
	if !ok || installed || running {
		t.Fatalf("not installed: installed=%v running=%v ok=%v", installed, running, ok)
	}
}

// TestRouteIPv6: a peer's virtual IPv6 decodes (MyGo DNS answers AAAA from
// it); 2.6 writes null and 2.7 omits it when there is none.
func TestRouteIPv6(t *testing.T) {
	pairs, err := decodePeerVerbose([]byte(`[{"route":{"peer_id":1,"hostname":"nas","ipv6_addr":{"address":{"part1":4253089792,"part2":0,"part3":0,"part4":2},"network_length":64}},"peer":null},
		{"route":{"peer_id":2,"hostname":"pc","ipv6_addr":null},"peer":null},{"route":{"peer_id":3,"hostname":"tv"},"peer":null}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := pairs[0].Route.IPv6Addr; got == nil || got.IPv6().String() != "fd81::2" || got.NetworkLength != 64 {
		t.Errorf("ipv6_addr = %+v", got)
	}
	if pairs[1].Route.IPv6Addr != nil || pairs[2].Route.IPv6Addr != nil {
		t.Errorf("absent ipv6_addr decoded as an address")
	}
}

// TestSecureAuthLevelDecodesBothFormats verifies that v2.6 numeric and v2.7+
// string enum representations of secure_auth_level both unmarshal cleanly.
func TestSecureAuthLevelDecodesBothFormats(t *testing.T) {
	pairs, err := decodePeerVerbose([]byte(`[
		{"route":{"peer_id":1},"peer":{"peer_id":1,"conns":[{"conn_id":"a","secure_auth_level":2}]}},
		{"route":{"peer_id":2},"peer":{"peer_id":2,"conns":[{"conn_id":"b","secure_auth_level":"NetworkSecretConfirmed"}]}},
		{"route":{"peer_id":3},"peer":{"peer_id":3,"conns":[{"conn_id":"c","secure_auth_level":"FutureLevel"}]}}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := pairs[0].Peer.Conns[0].SecureAuthLvl; got != 2 {
		t.Errorf("numeric secure_auth_level = %d, want 2", got)
	}
	if got := pairs[1].Peer.Conns[0].SecureAuthLvl; got != 3 {
		t.Errorf("string secure_auth_level = %d, want 3", got)
	}
	if got := pairs[2].Peer.Conns[0].SecureAuthLvl; got != 0 {
		t.Errorf("unknown secure_auth_level = %d, want 0", got)
	}
}

// TestFeatureFlagsDecodesOverlayOwnerAndUnknownFields verifies that v2.7.2's
// uint32 overlay_owner_peer_id and any future non-boolean fields in
// feature_flag decode without breaking node or verbose peer queries.
func TestFeatureFlagsDecodesOverlayOwnerAndUnknownFields(t *testing.T) {
	pairs, err := decodePeerVerbose([]byte(`[
		{"route":{"peer_id":10,"hostname":"nas","feature_flag":{"is_public_server":true,"disable_relay_data":true,"future_tag":"v3"}},"peer":{"peer_id":10}},
		{"route":{"peer_id":20,"hostname":"","feature_flag":{"avoid_relay_data":true,"overlay_owner_peer_id":10}},"peer":{"peer_id":20}},
		{"route":{"peer_id":30,"hostname":"","feature_flag":{"overlay_owner_peer_id":"10"}},"peer":{"peer_id":30}},
		{"route":{"peer_id":40,"hostname":"plain","feature_flag":null},"peer":{"peer_id":40}}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if !pairs[0].Route.FeatureFlag.Bool("is_public_server") || !pairs[0].Route.FeatureFlag.Bool("disable_relay_data") || pairs[0].Route.FeatureFlag.IsOverlay() {
		t.Fatalf("normal peer flags = %+v", pairs[0].Route.FeatureFlag)
	}
	for _, idx := range []int{1, 2} {
		owner, ok := pairs[idx].Route.FeatureFlag.OverlayOwner()
		if !ok || owner != 10 || !pairs[idx].Route.FeatureFlag.IsOverlay() {
			t.Fatalf("overlay peer[%d] flags = %+v", idx, pairs[idx].Route.FeatureFlag)
		}
	}
	if pairs[3].Route.FeatureFlag.IsOverlay() || pairs[3].Route.FeatureFlag.Bool("is_public_server") {
		t.Fatalf("null flags = %+v", pairs[3].Route.FeatureFlag)
	}
}
