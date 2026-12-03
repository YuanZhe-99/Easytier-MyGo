package gui

import (
	"slices"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

func TestOrderPeers(t *testing.T) {
	self := localapi.PeerInfo{Hostname: "zz-self", IPv4: "100.64.0.9/32", Local: true}
	peers := []localapi.PeerInfo{
		{Hostname: "mac", IPv4: "100.64.0.20/32", Offline: true},
		self,
		{Hostname: "Box", IPv4: "100.64.0.3/32", Tunnel: "derp-ord", LatencyMS: 40},
		{Hostname: "alpha", IPv4: "100.64.0.100/32", Direct: true, LatencyMS: 12},
		{Hostname: "nas", IPv4: "", Direct: true},
	}
	names := func(ps []localapi.PeerInfo) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Hostname)
		}
		return out
	}
	for _, tc := range []struct {
		name      string
		by        string
		hide, ts  bool
		want      []string
		wantHides int
	}{
		{"name, this device first", peerSortName, false, false, []string{"zz-self", "alpha", "Box", "mac", "nas"}, 0},
		{"status", peerSortStatus, false, false, []string{"zz-self", "alpha", "nas", "Box", "mac"}, 0},
		{"address numeric, none last", peerSortAddress, false, false, []string{"zz-self", "Box", "mac", "alpha", "nas"}, 0},
		{"latency, unknown last", peerSortLatency, false, false, []string{"zz-self", "alpha", "Box", "mac", "nas"}, 0},
		{"latency on Tailscale sorts by name", peerSortLatency, false, true, []string{"zz-self", "alpha", "Box", "mac", "nas"}, 0},
		{"hide offline", peerSortName, true, true, []string{"zz-self", "alpha", "Box", "nas"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := slices.Clone(peers)
			got, hidden := orderPeers(in, tc.by, tc.hide, tc.ts)
			if !slices.Equal(names(got), tc.want) || hidden != tc.wantHides {
				t.Fatalf("got %v hidden %d, want %v hidden %d", names(got), hidden, tc.want, tc.wantHides)
			}
			if !slices.EqualFunc(in, peers, func(a, b localapi.PeerInfo) bool { return a.Hostname == b.Hostname }) {
				t.Fatal("input reordered")
			}
		})
	}
}
