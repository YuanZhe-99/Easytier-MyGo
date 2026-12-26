package daemon

import (
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"testing"
)

// TestScopedPeerAddresses checks strict name ownership without upstream DNS.
func TestScopedPeerAddresses(t *testing.T) {
	peers := []localapi.PeerInfo{{DNSName: "peer.invalid", IPv4: "10.1.2.3"}}
	if len(scopedPeerAddresses(peers, "Peer.Invalid.")) != 1 {
		t.Fatal("missing local answer")
	}
	peers = append(peers, localapi.PeerInfo{DNSName: "peer.invalid", IPv4: "10.2.3.4"})
	if len(scopedPeerAddresses(peers, "peer.invalid")) != 0 {
		t.Fatal("ambiguous answer")
	}
	peers[0].Offline = true
	peers[1].Local = true
	if len(scopedPeerAddresses(peers, "peer.invalid")) != 0 {
		t.Fatal("unusable peer")
	}
}
