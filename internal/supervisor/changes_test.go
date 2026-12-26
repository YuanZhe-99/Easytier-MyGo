package supervisor

import (
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestPublicationConsumers separates UI, name, route and recognition consumers after one atomic publication.
func TestPublicationConsumers(t *testing.T) {
	var got []Changes
	w := New(Config{Dir: t.TempDir(), OnPublished: func(c Changes) { got = append(got, c) }})
	w.run = true
	r := Round{Answered: true, Detail: localapi.NetworkDetail{Peers: []localapi.PeerInfo{{IPv4: "10.1.2.3"}}}}
	now := time.Now()
	w.publishWith(&r, now)
	got = nil
	for i := range 1000 {
		r.Detail.Peers[0].LatencyMS = float64(i)
		w.publishWith(&r, now)
	}
	if len(got) != 0 {
		t.Fatal("telemetry publication", len(got))
	}
	check := func(expected Changes) {
		t.Helper()
		w.publishWith(&r, now)
		if len(got) != 1 || got[0] != expected {
			t.Fatalf("got %+v, want %+v", got, expected)
		}
		got = nil
	}
	r.Detail.Peers[0].Version = "new"
	check(Changes{})
	r.Detail.Peers[0].Direct = true
	check(Changes{Recognition: true, Bridge: true})
	r.Detail.Tailnet = &localapi.TailnetDNS{Suffix: "test"}
	check(Changes{DNS: true, Bridge: true})
	r.Detail.Peers[0].Subnets = []string{"10.8.0.0/16"}
	check(Changes{Routes: true, Bridge: true})
	r.Detail.Peers[0].IPv4 = "10.1.2.4"
	check(Changes{DNS: true, Routes: true, Recognition: true, Bridge: true})
}
