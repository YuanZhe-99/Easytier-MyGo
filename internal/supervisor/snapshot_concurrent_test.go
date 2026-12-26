package supervisor

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// TestConcurrentDetailPublication keeps a slow observer's snapshot through DNS and peer withdrawal.
func TestConcurrentDetailPublication(t *testing.T) {
	w := New(Config{ID: "test", Dir: t.TempDir()})
	w.run = true
	service := localapi.PeerService{Service: "stream", Protos: []string{"tcp"}, Meta: map[string]string{"role": "source"}}
	peer := localapi.PeerInfo{Hostname: "peer", Computer: &localapi.PeerComputer{Others: []string{"other"}, Services: []localapi.PeerService{service}}}
	r := Round{Answered: true, Facts: Facts{PeerCount: 1}, Detail: localapi.NetworkDetail{
		Peers: []localapi.PeerInfo{peer}, Tailnet: &localapi.TailnetDNS{Routes: []localapi.TailnetRoute{{Servers: []string{"server"}}}},
	}}
	w.publishWith(&r, time.Now())
	slow := w.Detail()
	original, err := json.Marshal(slow)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var attached sync.WaitGroup
	attached.Add(3)
	var readers sync.WaitGroup
	for _, label := range []string{"detail", "watch-a", "watch-b"} {
		readers.Go(func() {
			d := w.Detail()
			attached.Done()
			<-start
			for i := range 500 {
				if i > 0 {
					d = w.Detail()
				}
				if d.Status.PeerCount != len(d.Peers) {
					t.Error("partial publication")
					return
				}
				if len(d.Peers) == 0 {
					continue
				}
				p := &d.Peers[0]
				s := &p.Computer.Services[0]
				if p.DNSName != "" || p.Computer.Others[0] != "other" || s.Protos[0] != "tcp" || s.Meta["role"] != "source" {
					t.Error("observer annotations escaped")
					return
				}
				p.DNSName = label
				p.Computer.Others[0] = label
				s.Protos[0] = label
				s.Meta["role"] = label
				if d.Tailnet != nil {
					d.Tailnet.Routes[0].Servers[0] = label
				}
				if _, err := json.Marshal(d); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	attached.Wait()
	close(start)
	for range 100 {
		w.publishWith(&r, time.Now())
		withoutDNS := r
		withoutDNS.Detail.Tailnet = nil
		w.publishWith(&withoutDNS, time.Now())
		w.publishWith(&Round{Answered: true}, time.Now())
	}
	readers.Wait()
	after, err := json.Marshal(slow)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("withdrawal changed a retained snapshot")
	}
	if final := w.Detail(); len(final.Peers) != 0 || final.Tailnet != nil {
		t.Fatal("last peer survived withdrawal")
	}
}
