package supervisor

import (
	"context"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
)

// A worker without an explicit engine runs EasyTier and says so in the
// local API, so clients can tell engines apart from the first status.
func TestDefaultEngineIsEasyTier(t *testing.T) {
	w := New(Config{ID: "net1", Dir: t.TempDir()})
	if got := w.Status().Engine; got != "easytier" {
		t.Fatalf("Status().Engine = %q, want easytier", got)
	}
}

// Refresh checks at once instead of at the slow cadence, so a sign-out
// takes a network's names away immediately (regression: they stayed until
// the next 10 s check).
func TestRefreshChecksNow(t *testing.T) {
	w := New(Config{ID: "net1", Dir: t.TempDir(), Engine: &fakeStandbyEngine{online: true}, SlowInterval: time.Hour, FastInterval: time.Hour})
	w.setRun(true)
	w.proc = &fakeStandbyRunner{running: true, started: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	wait := func(after time.Time) bool {
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if w.Status().CheckedAt.After(after) {
				return true
			}
		}
		return false
	}
	if !wait(time.Time{}) {
		t.Fatal("no first check")
	}
	first := w.Status().CheckedAt
	w.Refresh()
	if !wait(first) {
		t.Fatal("Refresh did not check before the cadence")
	}
}

// TestIndependentDetails checks ownership on both sides of publication.
func TestIndependentDetails(t *testing.T) {
	w := New(Config{Dir: t.TempDir()})
	w.run = true
	r := Round{Answered: true, Facts: Facts{Exit: &localapi.ExitNodeStatus{Configured: []string{"exit"}}}, Detail: localapi.NetworkDetail{
		Peers:   []localapi.PeerInfo{{Hostname: "peer", Subnets: []string{"route"}, Conns: []localapi.ConnInfo{{Remote: "remote"}}}},
		Tailnet: &localapi.TailnetDNS{Routes: []localapi.TailnetRoute{{Servers: []string{"server"}}}},
	}}
	w.publishWith(&r, time.Now())
	r.Detail.Peers[0].Hostname = "changed"
	d := w.Detail()
	d.Peers[0].DNSName = "decorated"
	d.Peers[0].Computer = &localapi.PeerComputer{}
	d.Peers[0].Subnets[0] = "changed"
	d.Peers[0].Conns[0].Remote = "changed"
	d.Tailnet.Routes[0].Servers[0] = "changed"
	d.Status.ExitNode.Configured[0] = "changed"
	got := w.Detail()
	p := got.Peers[0]
	if p.Hostname != "peer" || p.DNSName != "" || p.Computer != nil || p.Subnets[0] != "route" || p.Conns[0].Remote != "remote" || got.Tailnet.Routes[0].Servers[0] != "server" || w.Status().ExitNode.Configured[0] != "exit" {
		t.Fatal("snapshot shared mutable data")
	}
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for range 50 {
				view := w.Detail()
				if view.Peers[0].DNSName != "" || view.Peers[0].Computer != nil {
					t.Error("decoration escaped a reader")
					return
				}
				view.Peers[0].DNSName = "local"
				view.Peers[0].Computer = &localapi.PeerComputer{}
			}
		})
	}
	readers.Wait()
}

// TestPeerOrderChange ignores enumeration order but preserves duplicate paths.
func TestPeerOrderChange(t *testing.T) {
	changes := 0
	w := New(Config{Dir: t.TempDir(), OnChange: func() { changes++ }})
	w.run = true
	r := Round{Answered: true, Detail: localapi.NetworkDetail{Peers: []localapi.PeerInfo{{Hostname: "a", Conns: []localapi.ConnInfo{{Remote: "x"}, {Remote: "y"}}}, {Hostname: "b"}}}}
	w.publishWith(&r, time.Now())
	p := r.Detail.Peers
	p[0], p[1] = p[1], p[0]
	c := p[1].Conns
	c[0], c[1] = c[1], c[0]
	w.publishWith(&r, time.Now())
	if changes != 1 {
		t.Fatal("enumeration order invalidated topology")
	}
	c[0] = c[1]
	w.publishWith(&r, time.Now())
	if changes != 2 {
		t.Fatal("lost path change")
	}
}

// TestDesktopCLIThrottle checks that refreshes cannot bypass the process budget.
func TestDesktopCLIThrottle(t *testing.T) {
	now := time.Now()
	w := New(Config{Dir: t.TempDir(), Now: func() time.Time { return now }})
	w.run, w.isIdle, w.isFast = true, false, true
	w.rawCore.Level = health.LevelHealthy
	w.lastCLI = now
	if w.nextWake() != 2*time.Second || w.refreshDelay() != 2*time.Second {
		t.Fatal("unlimited CLI polling")
	}
	now = now.Add(time.Second)
	if w.refreshDelay() != time.Second {
		t.Fatal("refresh lost trailing deadline")
	}
	w.pending = &candidate{deadline: now.Add(100 * time.Millisecond)}
	if w.nextWake() != 100*time.Millisecond || w.refreshDelay() > 100*time.Millisecond {
		t.Fatal("confirmation delayed")
	}
}

// TestWorkerChangeNotifications keeps polling and reporting independent.
func TestWorkerChangeNotifications(t *testing.T) {
	n := 0
	w := New(Config{Dir: t.TempDir(), OnChange: func() { n++ }})
	w.run = true
	r := Round{Answered: true, Detail: localapi.NetworkDetail{Peers: []localapi.PeerInfo{{Conns: []localapi.ConnInfo{{}}}}}}
	now := time.Now()
	w.publishWith(&r, now)
	for i := 1; i <= 1000; i++ {
		p := &r.Detail.Peers[0]
		p.LatencyMS, p.RxBytes = float64(i), uint64(i)
		p.Conns[0].LatencyMS, p.Conns[0].TxBytes = float64(i), uint64(i)
		w.ring.Add(telemetry.Point{RxBytesPS: float64(i)})
		w.publishWith(&r, now.Add(time.Duration(i)*time.Second))
	}
	if n != 1 || w.Detail().Peers[0].RxBytes != 1000 || w.Status().LastSeq != 1000 {
		t.Fatalf("telemetry caused %d notifications or stopped updating", n)
	}
	for i, change := range []func(){
		func() { r.Detail.Peers[0].Conns[0].Remote = "new" },
		func() { r.Detail.Tailnet = &localapi.TailnetDNS{Suffix: "example"} },
		func() { r.Detail.Peers[0].Subnets = []string{"new"} },
		func() { r.Detail.Peers = nil },
		func() { w.rawCore.Level = health.LevelFailed },
		func() { w.setError("failed") },
	} {
		change()
		w.publishWith(&r, now)
		w.publishWith(&r, now)
		if n != i+2 {
			t.Fatalf("change %d produced %d total callbacks", i, n)
		}
	}
}

// demandEngine supplies cumulative counters only when requested by the worker.
type demandEngine struct {
	*fakeStandbyEngine
	bytes uint64
}

// observe keeps health checks active across changes in traffic demand.
func (e *demandEngine) observe(ctx context.Context, starting, traffic bool) Round {
	r := e.Observe(ctx, starting)
	r.Counted = traffic
	if traffic {
		r.Conns = []telemetry.ConnSample{{ConnID: "sample", RxBytes: e.bytes, TxBytes: 2 * e.bytes}}
	}
	return r
}

// TestTrafficDemand verifies hidden checks do not advance or bridge chart samples.
func TestTrafficDemand(t *testing.T) {
	now := time.Now()
	eng := &demandEngine{fakeStandbyEngine: &fakeStandbyEngine{online: true}}
	w := New(Config{Dir: t.TempDir(), Engine: eng, Now: func() time.Time { return now }})
	w.setRun(true)
	w.proc = &fakeStandbyRunner{running: true, started: now.Add(-time.Minute)}
	for i, step := range []struct {
		idle, fast bool
		bytes      uint64
		points     int
		rate       float64
	}{
		{true, false, 1, 0, 0},
		{true, false, 5, 0, 0},
		{false, true, 10, 0, 0},
		{false, true, 30, 1, 20},
		{true, true, 500, 1, 0}, // hidden with stale chart demand
		{true, true, 900, 1, 0},
		{false, true, 1000, 1, 0},
		{false, true, 1007, 2, 7},
		{false, false, 2000, 2, 0}, // visible without a chart
		{false, true, 3000, 2, 0},
		{false, true, 3003, 3, 3},
	} {
		w.isIdle, w.isFast, eng.bytes = step.idle, step.fast, step.bytes
		now = now.Add(time.Second)
		w.check(t.Context())
		s := w.Status()
		if got := len(w.Traffic(0)); got != step.points || !s.CheckedAt.Equal(now) || s.RxRate != step.rate || s.TxRate != 2*step.rate {
			t.Fatalf("round %d: %d points, rates %v/%v, checked at %v", i, got, s.RxRate, s.TxRate, s.CheckedAt)
		}
	}
}

// TestIPNInterruptedStream caps retries on repeated read failures and stops on rejection.
func TestIPNInterruptedStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		want := []time.Duration{0, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 15 * time.Second}
		last := time.Now()
		attempts := 0
		runIPNWatch(t.Context(), func(push func()) error {
			if attempts >= len(want) {
				t.Fatal("watch retried after explicit rejection")
			}
			if got := time.Since(last); got != want[attempts] {
				t.Fatalf("attempt %d waited %v, want %v", attempts, got, want[attempts])
			}
			attempts++
			if attempts == len(want) {
				return &ts.Error{Kind: ts.ErrRejected}
			}
			push()
			last = time.Now()
			return &ts.Error{Kind: ts.ErrUnreachable, Err: io.ErrUnexpectedEOF}
		}, func() {})
		if attempts != len(want) {
			t.Fatalf("watch stopped early after %d attempts", attempts)
		}
	})
}

// TestIPNStreamStability measures retry delays from each read failure, including
// a long wait before the first event and a stable stream ending in silence.
func TestIPNStreamStability(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var ended time.Time
		var delays []time.Duration
		runIPNWatch(ctx, func(push func()) error {
			if !ended.IsZero() {
				delays = append(delays, time.Since(ended))
			}
			switch len(delays) {
			case 0:
				ended = time.Now()
				return &ts.Error{Kind: ts.ErrUnavailable}
			case 1:
				time.Sleep(time.Minute)
				push()
			case 2:
				push()
				time.Sleep(30*time.Second - time.Millisecond)
			case 3:
				push()
				time.Sleep(30 * time.Second)
			case 4:
				push()
			default:
				cancel()
			}
			ended = time.Now()
			return io.ErrUnexpectedEOF
		}, func() {})
		want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 500 * time.Millisecond, time.Second}
		if !slices.Equal(delays, want) {
			t.Fatalf("retry delays %v, want %v", delays, want)
		}
	})
}

// TestIPNRetryAndTrailingPush exercises immediate EOF and a burst ending in silence.
func TestIPNRetryAndTrailingPush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var attempts int
		var pushes []time.Duration
		start := time.Now()
		go runIPNWatch(ctx, func(push func()) error {
			attempts++
			push()
			push()
			push()
			if attempts == 2 {
				<-ctx.Done()
			}
			return io.EOF
		}, func() { pushes = append(pushes, time.Since(start)) })
		time.Sleep(time.Second)
		synctest.Wait()
		want := []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, 750 * time.Millisecond}
		if attempts != 2 || !slices.Equal(pushes, want) {
			t.Fatalf("attempts=%d pushes=%v, want two bursts at %v", attempts, pushes, want)
		}
	})
}
