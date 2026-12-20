package certmanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTailscale stands in for a tailscaled with Let's Encrypt: it serves
// one certificate until told to renew, and records every request.
type fakeTailscale struct {
	t  *testing.T
	le *CA // Let's Encrypt's stand-in

	mu     sync.Mutex
	domain string // the name it issues for
	leaf   *Leaf
	err    error
	calls  []time.Duration // the minValidity of each request
}

// TestRetiredRenewal keeps the network fetch in flight while a user changes or removes a job.
func TestRetiredRenewal(t *testing.T) {
	for _, mode := range []string{"remove", "replace", "cancel", "queued"} {
		t.Run(mode, func(t *testing.T) {
			const domain = "laptop.tail1234.ts.net"
			ts := &fakeTailscale{t: t, le: mustCA(t, CAOptions{CommonName: "E7", Organization: "Let's Encrypt"}, t0.Add(-time.Hour)), domain: domain}
			ts.issue(t0, 90)
			names := &fakeNames{names: map[string]NetworkNames{"ts1": {TLSDomain: domain}}}
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			fetch := func(ctx context.Context, network, name string, minValidity time.Duration) ([]byte, []byte, error) {
				once.Do(func() { close(entered); <-release })
				return ts.fetch(ctx, network, name, minValidity)
			}
			dir := t.TempDir()
			m, err := New(Options{Dir: dir, Names: names.get, Fetch: fetch, Now: func() time.Time { return t0 }})
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "old")
			job, err := m.SetJob(Job{Issuer: IssuerTailscale, Network: "ts1", OutDir: out})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- m.Check(ctx, job.ID, false) }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatal("no fetch", err)
			}
			switch mode {
			case "remove":
				err = m.RemoveJob(job.ID)
			case "replace":
				job.OutDir = filepath.Join(dir, "new")
				_, err = m.SetJob(job)
			case "cancel":
				cancel()
			case "queued":
				expired, stop := context.WithCancel(t.Context())
				stop()
				queued := make(chan error, 1)
				go func() { queued <- m.Check(expired, job.ID, true) }()
				select {
				case e := <-queued:
					if !errors.Is(e, context.Canceled) {
						t.Error("cancelled check", e)
					}
				case <-time.After(time.Second):
					t.Error("cancelled check blocked behind renewal")
				}
			}
			close(release)
			<-done
			if err != nil {
				t.Fatal(err)
			}
			if mode == "queued" {
				return
			}
			if _, e := os.Stat(filepath.Join(out, "cert.pem")); !os.IsNotExist(e) {
				t.Fatal("obsolete certificate written", e)
			}
			if mode == "remove" {
				if len(m.Status().Jobs) != 0 {
					t.Fatal("removed job returned")
				}
				return
			}
			if e := m.Check(t.Context(), job.ID, false); e != nil || m.Status().Jobs[0].Phase != PhaseOK {
				t.Fatal("fresh check unavailable", e)
			}
		})
	}
}

// TestHookDurationRange covers seconds that would overflow time.Duration during conversion.
func TestHookDurationRange(t *testing.T) {
	for _, n := range []int{0, 600, 601, int(^uint(0) >> 1)} {
		h := Hook{Enabled: true, Command: "echo done", TimeoutSeconds: n}
		if (h.Validate() == nil) != (n <= 600) {
			t.Errorf("timeout %d accepted outside 0..600", n)
		}
	}
}

func (f *fakeTailscale) issue(now time.Time, days int) {
	f.t.Helper()
	leaf, err := Issue(f.le, LeafRequest{SANs: SANs{DNS: []string{f.domain}}, Days: days}, now)
	if err != nil {
		f.t.Fatal(err)
	}
	f.leaf = leaf
}

func (f *fakeTailscale) fetch(_ context.Context, network, domain string, minValidity time.Duration) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, minValidity)
	if f.err != nil {
		return nil, nil, f.err
	}
	return append(append([]byte{}, f.leaf.CertPEM...), f.le.CertPEM...), f.leaf.KeyPEM, nil
}

func (f *fakeTailscale) requests() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.calls...)
}

// A Let's Encrypt job writes tailscaled's certificate with its own chain
// (never this computer's CA, which it does not need), rewrites only a
// changed certificate, refuses another name, backs off after failures and
// asks for a fresh certificate only when tailscaled is late renewing.
func TestTailscaleCertificates(t *testing.T) {
	dir := t.TempDir()
	now := t0
	names := &fakeNames{names: map[string]NetworkNames{}}
	const domain = "laptop.tail1234.ts.net"
	ts := &fakeTailscale{t: t, le: mustCA(t, CAOptions{CommonName: "E7", Organization: "Let's Encrypt"}, t0.Add(-time.Hour)), domain: domain}
	ts.issue(now, 90)
	m, err := New(Options{Dir: dir, Names: names.get, Fetch: ts.fetch, Now: func() time.Time { return now }, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "srv")
	job, err := m.SetJob(Job{Issuer: IssuerTailscale, Network: "ts1", OutDir: out,
		Hook: Hook{Enabled: true, Command: sh(`echo run >> "{{OUT_DIR}}/hook.log"`, `echo run>> "{{OUT_DIR}}\hook.log"`)}})
	if err != nil {
		t.Fatal(err)
	}
	hookRuns := func() int {
		data, _ := os.ReadFile(filepath.Join(out, "hook.log"))
		return strings.Count(string(data), "run")
	}
	ctx := context.Background()
	// check is the automatic check (the background loop's); Check is
	// someone's request.
	check := func(force bool) JobStatus {
		t.Helper()
		if err := m.check(ctx, job.ID, force, false); err != nil {
			t.Fatal(err)
		}
		return m.Status().Jobs[0]
	}

	// Not running yet: it waits and asks tailscaled nothing.
	if js := check(false); js.Phase != PhaseWaiting || len(ts.requests()) != 0 {
		t.Fatalf("before the network runs: %s, %d requests", js.Phase, len(ts.requests()))
	}
	// Running in a tailnet without HTTPS certificates: a clear failure.
	names.set("ts1", &NetworkNames{DNS: []string{"laptop"}, IPs: []string{"100.64.0.5"}})
	if js := check(false); js.Phase != PhaseFailed || !strings.Contains(js.LastError, "HTTPS certificates turned off") || len(ts.requests()) != 0 {
		t.Fatalf("HTTPS off: %s %q", js.Phase, js.LastError)
	}

	// HTTPS on: tailscaled's certificate is written with its chain.
	names.set("ts1", &NetworkNames{DNS: []string{"laptop"}, IPs: []string{"100.64.0.5"}, TLSDomain: domain})
	js := check(false)
	if js.Phase != PhaseOK || js.LastReason != ReasonMissing || hookRuns() != 1 || js.Cert.Issuer != "Let's Encrypt" ||
		!js.Cert.SANs.Equal(SANs{DNS: []string{domain}}) {
		t.Fatalf("first certificate: %+v", js)
	}
	full, _ := os.ReadFile(js.Files.Fullchain)
	if !bytes.Equal(full, append(append([]byte{}, ts.leaf.CertPEM...), ts.le.CertPEM...)) {
		t.Fatal("the full chain is not the leaf and Let's Encrypt's intermediate")
	}
	if m.Status().CA != nil {
		t.Fatal("a Let's Encrypt job created a private CA")
	}

	// The same certificate again: nothing written, no hook; forcing
	// rewrites it but orders nothing new.
	now = now.Add(6 * time.Hour)
	if js := check(false); js.LastReason != ReasonMissing || hookRuns() != 1 {
		t.Fatalf("unchanged: %s, hook runs %d", js.LastReason, hookRuns())
	}
	if js := check(true); js.LastReason != ReasonForced || hookRuns() != 2 {
		t.Fatalf("forced: %s, hook runs %d", js.LastReason, hookRuns())
	}
	for _, mv := range ts.requests() {
		if mv != 0 {
			t.Fatalf("asked for a fresh certificate while the cached one was current: %v", ts.requests())
		}
	}

	// The network stops: no request, no failure, the files stay. Still
	// starting (tailscaled not answering yet): no failure either.
	names.set("ts1", nil)
	n0 := len(ts.requests())
	if js := check(false); js.Phase != PhaseOK || js.Failures != 0 || len(ts.requests()) != n0 {
		t.Fatalf("stopped network: %+v, %d requests", js, len(ts.requests())-n0)
	}
	names.set("ts1", &NetworkNames{DNS: []string{"laptop"}, IPs: []string{"100.64.0.5"}, TLSDomain: domain})
	ts.mu.Lock()
	ts.err = fmt.Errorf("busy: %w", ErrNotRunning)
	ts.mu.Unlock()
	if js := check(false); js.Phase != PhaseOK || js.Failures != 0 || js.LastError != "" {
		t.Fatalf("starting network: %+v", js)
	}
	ts.mu.Lock()
	ts.err = nil
	ts.mu.Unlock()

	// tailscaled renewed in the background: the new one is written.
	ts.issue(now, 90)
	if js := check(false); js.LastReason != ReasonRenewed || hookRuns() != 3 || js.Cert.Serial != ts.leaf.Cert.SerialNumber.Text(16) {
		t.Fatalf("renewed: %+v", js)
	}

	// Another node's certificate is refused; the files stay; checks back
	// off until the wait is over, Renew now does not.
	before, _ := os.ReadFile(js.Files.Key)
	good := ts.leaf
	ts.domain = "other.tail1234.ts.net"
	ts.issue(now, 90)
	n := len(ts.requests())
	js = check(false)
	if js.Phase != PhaseFailed || !strings.Contains(js.LastError, "not this node's certificate") || js.Failures != 1 ||
		!js.RetryAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("wrong name: %+v", js)
	}
	if after, _ := os.ReadFile(js.Files.Key); !bytes.Equal(before, after) {
		t.Fatal("a refused certificate replaced the files")
	}
	now = now.Add(30 * time.Minute)
	if check(false); len(ts.requests()) != n+1 {
		t.Fatal("asked again during the backoff")
	}
	if err := m.Check(ctx, job.ID, false); err != nil || len(ts.requests()) != n+2 {
		t.Fatalf("a requested check waited for the backoff: %v", err)
	}
	n++
	ts.mu.Lock()
	ts.err = &RetryError{After: 5 * time.Hour, Err: errors.New("rate limited")}
	ts.mu.Unlock()
	if js := check(true); js.Failures != 3 || !js.RetryAt.Equal(now.Add(5*time.Hour)) || len(ts.requests()) != n+2 {
		t.Fatalf("rate limit: failures %d retry %v (now %v)", js.Failures, js.RetryAt, now)
	}

	// tailscaled is late: with less than a sixth of the lifetime left the
	// manager asks for a third of it, and a success clears the backoff.
	ts.mu.Lock()
	ts.err, ts.domain, ts.leaf = nil, domain, good
	ts.mu.Unlock()
	now = good.Cert.NotAfter.Add(-10 * 24 * time.Hour)
	ts.mu.Lock()
	ts.calls = nil
	ts.mu.Unlock()
	js = check(false)
	if req := ts.requests(); len(req) != 2 || req[0] != 0 || req[1] != good.Cert.NotAfter.Sub(good.Cert.NotBefore)/3 {
		t.Fatalf("late renewal requests: %v", req)
	}
	if js.Phase != PhaseOK || js.Failures != 0 || !js.RetryAt.IsZero() {
		t.Fatalf("after success: %+v", js)
	}
}

// A Let's Encrypt job takes nothing Let's Encrypt and Tailscale decide.
func TestTailscaleJobValidation(t *testing.T) {
	cases := []struct {
		job Job
		bad string
	}{
		{Job{Issuer: IssuerTailscale, Network: "n"}, ""},
		{Job{Issuer: IssuerTailscale}, "Tailscale network"},
		{Job{Issuer: IssuerTailscale, Network: "n", DNSNames: []string{"a.example"}}, "own ts.net name"},
		{Job{Issuer: IssuerTailscale, Network: "n", IPs: []string{"100.64.0.1"}}, "own ts.net name"},
		{Job{Issuer: IssuerTailscale, Network: "n", ValidityDays: 30}, "leave them unset"},
		{Job{Issuer: IssuerTailscale, Network: "n", KeyType: KeyRSA2048}, "leave them unset"},
		{Job{Issuer: "acme", Network: "n"}, "unknown issuer"},
	}
	for _, c := range cases {
		j := c.job
		err := j.validate()
		if c.bad == "" && err != nil || c.bad != "" && (err == nil || !strings.Contains(err.Error(), c.bad)) {
			t.Errorf("%+v: %v, want %q", c.job, err, c.bad)
		}
	}
}
