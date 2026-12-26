package coreadapter

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveCore queries a running dev core through the real easytier-cli. It
// runs only when EASYTIER_CLI (the CLI's path) and EASYTIER_RPC (an isolated
// core's portal, "host:port") are set, and guards the decoders against the
// bundled version's actual output.
func TestLiveCore(t *testing.T) {
	bin, rpc := os.Getenv("EASYTIER_CLI"), os.Getenv("EASYTIER_RPC")
	if bin == "" || rpc == "" {
		t.Skip("set EASYTIER_CLI and EASYTIER_RPC to query a live core")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := CLI{Bin: bin, RPC: rpc}

	if v, err := c.CLIVersion(ctx); err != nil || v == "" {
		t.Fatalf("CLIVersion = %q, %v", v, err)
	}
	node, err := c.Node(ctx)
	if err != nil {
		t.Fatalf("Node: %v", err)
	}
	if node.Hostname == "" || node.Version == "" {
		t.Fatal("node missing fields")
	}
	if os.Getenv("EASYTIER_REQUIRE_RPC") == "1" && !rpcVersion.MatchString(node.Version) {
		t.Fatal("required pinned RPC unavailable")
	}
	if rpcVersion.MatchString(node.Version) {
		observer := NewObserver(rpc, "v2.7.2", false)
		if observer == nil {
			t.Fatal("expected a numeric loopback portal")
		}
		defer observer.Close()
		rounds := 0
		for range 2 {
			previous := observer.conn
			got, pairs, nodeErr, peerErr := observer.Observe(ctx)
			if nodeErr != nil || peerErr != nil || got == nil || got.PeerID != node.PeerID || got.InstID != node.InstID || got.Version != node.Version || got.Config != "" {
				t.Fatal("live node observation differed from CLI", KindOf(nodeErr), KindOf(peerErr))
			}
			if previous != nil && previous != observer.conn {
				t.Fatal("live connection was not reused")
			}
			want, err := c.PeersVerbose(ctx)
			if err != nil || len(want) != len(pairs) {
				t.Fatal("live route count differed from CLI")
			}
			for i, pair := range pairs {
				if pair.Route.PeerID != want[i].Route.PeerID || pair.Peer.PeerID != want[i].Peer.PeerID || pair.Route.Hostname != want[i].Route.Hostname {
					t.Fatal("live peer projection differed from CLI")
				}
			}
			rounds++
		}
		for range 20 {
			previous := observer.conn
			got, _, nodeErr, peerErr := observer.Observe(ctx)
			if nodeErr != nil || peerErr != nil || got == nil || got.PeerID != node.PeerID || got.Config != "" || previous == nil || previous != observer.conn {
				t.Fatal("pinned observer lost its connection or node")
			}
			rounds++
		}
		t.Logf("pinned RPC observed %d rounds on one connection", rounds)
	}
	for name, query := range map[string]func() error{
		"Peers":        func() error { _, err := c.Peers(ctx); return err },
		"PeersVerbose": func() error { _, err := c.PeersVerbose(ctx); return err },
		"Routes":       func() error { _, err := c.Routes(ctx); return err },
		"Connectors":   func() error { _, err := c.Connectors(ctx); return err },
	} {
		if err := query(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
