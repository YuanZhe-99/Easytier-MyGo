package daemon

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
)

func TestDocMetaCacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const cfg1 = "instance_name = \"a\"\n[network_identity]\nnetwork_name = \"alpha\"\n[flags]\nno_tun = true\n"
	const cfg2 = "instance_name = \"b\"\n[network_identity]\nnetwork_name = \"beta\"\n"
	p, err := st.Create("net1", cfg1)
	if err != nil {
		t.Fatal(err)
	}
	_, entry0, err := st.Config(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{store: st, docMeta: map[string]docSummary{}}
	sum, ok := d.cachedDoc(p)
	if !ok || sum.networkName != "alpha" || !sum.noTUN || sum.rev != entry0.Revision {
		t.Fatalf("first cachedDoc = %+v ok=%v", sum, ok)
	}
	entry, err := st.SaveConfig(p.ID, cfg2, entry0.Revision)
	if err != nil {
		t.Fatal(err)
	}
	d.invalidateDoc(p.ID)
	sum2, ok := d.cachedDoc(p)
	if !ok || sum2.networkName != "beta" || sum2.noTUN || sum2.rev != entry.Revision {
		t.Fatalf("invalidated cachedDoc = %+v ok=%v", sum2, ok)
	}
}

func TestHiddenSessionSuppressesPeriodicPush(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := newEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &Daemon{
		opts:     Options{Host: localapi.HostAndroid, StateDir: dir, Logf: t.Logf},
		store:    st,
		events:   ev,
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
		ports:    map[int]string{},
		docMeta:  map[string]docSummary{},
	}
	d.openDNS()

	frames := make(chan *localapi.Push, 16)
	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	go d.Stream(sctx, localapi.Request{Type: localapi.RequestSessionAttach, Hidden: true}, localapi.AccessWrite, func(resp localapi.Response) error {
		if resp.Push != nil {
			frames <- resp.Push
		}
		return nil
	})

	// Initial frame arrives with Session ID even when starting hidden.
	var sessID string
	select {
	case f := <-frames:
		sessID = f.Session
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial push")
	}

	// While hidden, neither ticker nor d.notify() should produce periodic frames.
	d.notify()
	select {
	case extra := <-frames:
		t.Fatalf("unexpected frame while session hidden: %+v", extra)
	case <-time.After(750 * time.Millisecond):
	}

	// Becoming visible delivers an immediate fresh frame.
	d.setWatch(sessID, nil, false)
	select {
	case <-frames:
	case <-time.After(2 * time.Second):
		t.Fatal("expected immediate push when becoming visible")
	}
}

type fakeWorkerEngine struct {
	supervisor.Engine
}

func (fakeWorkerEngine) Kind() string                            { return "easytier" }
func (fakeWorkerEngine) Binary() string                          { return "" }
func (fakeWorkerEngine) SetBinaries(string, string) error        { return nil }
func (fakeWorkerEngine) Preflight(context.Context, string) error { return nil }
func (fakeWorkerEngine) Args(p string) []string                  { return []string{p} }
func (fakeWorkerEngine) Prepare(string) error                    { return nil }
func (fakeWorkerEngine) Started(string)                          {}
func (fakeWorkerEngine) Stopped()                                {}
func (fakeWorkerEngine) Withdraw()                               {}
func (fakeWorkerEngine) Observe(context.Context, bool) supervisor.Round {
	return supervisor.Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning, Level: health.LevelHealthy},
		Answered: true,
		Counted:  true,
		Facts:    supervisor.Facts{VirtualIPv4: "10.144.9.10/24", PeerCount: 1},
	}
}
func (fakeWorkerEngine) Finish(*supervisor.Round, bool, bool) {}

func TestDaemonSleepWakeAndReconcile(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Create("n1", "instance_name = \"x\"\n[network_identity]\nnetwork_name = \"n1\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRun(p.ID, true); err != nil {
		t.Fatal(err)
	}
	ev, err := newEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &Daemon{
		opts:     Options{Host: localapi.HostAndroid, StateDir: dir, Logf: t.Logf},
		store:    st,
		events:   ev,
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
		ports:    map[int]string{},
		docMeta:  map[string]docSummary{},
	}
	d.openDNS()
	cfg := supervisor.Config{
		ID:   p.ID,
		Dir:  filepath.Join(dir, "run", p.ID),
		Logf: t.Logf,
	}
	// NewEasyTierLib with a nil lib only fails when Run/Preflight runs, wait: use fake lib that implements Sleep!
	cfg.Engine = supervisor.NewEasyTierLib(cfg, fakeDaemonEasyTierLib{}, nil)
	w := supervisor.New(cfg)
	wctx, wcancel := context.WithCancel(ctx)
	defer stopTestWorker(w, wcancel)
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel, running: true}
	go w.Run(wctx)

	// Reconcile preserves sleeping flag once put to Sleep (even with p.Run == true).
	d.mu.Lock()
	d.workers[p.ID].sleeping = true
	d.workers[p.ID].running = false
	d.mu.Unlock()
	d.reconcile()
	d.mu.Lock()
	sleeping := d.workers[p.ID].sleeping
	running := d.workers[p.ID].running
	d.mu.Unlock()
	if !sleeping || running {
		t.Fatalf("reconcile modified sleeping network: sleeping=%v running=%v", sleeping, running)
	}

	// Wake clears sleeping and starts worker.
	if err := d.Wake(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	sleeping = d.workers[p.ID].sleeping
	running = d.workers[p.ID].running
	d.mu.Unlock()
	if sleeping || !running {
		t.Fatalf("Wake did not resume network: sleeping=%v running=%v", sleeping, running)
	}
}

type fakeDaemonEasyTierLib struct{}

func (fakeDaemonEasyTierLib) Parse(string) error                  { return nil }
func (fakeDaemonEasyTierLib) Run(string) error                    { return nil }
func (fakeDaemonEasyTierLib) Retain(...string) error              { return nil }
func (fakeDaemonEasyTierLib) SetTunFD(string, int) error          { return nil }
func (fakeDaemonEasyTierLib) Collect() (map[string]string, error) { return map[string]string{}, nil }

type fakeStandbyTunDNS struct {
	zones map[string][]string
	ready map[string]int
}

func (f *fakeStandbyTunDNS) Attach(string, int)                               {}
func (f *fakeStandbyTunDNS) SetRanges(string, []netip.Prefix, []netip.Prefix) {}
func (f *fakeStandbyTunDNS) Detach(string)                                    {}
func (f *fakeStandbyTunDNS) SetDNSOff(bool)                                   {}
func (f *fakeStandbyTunDNS) SetZones(id string, z []string)                   { f.zones[id] = z }
func (f *fakeStandbyTunDNS) NotifyDNSReady(id string)                         { f.ready[id]++ }

func TestDNSFeedStartingZoneRetentionAndReadyGate(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Create("n1", "instance_name = \"x\"\n[network_identity]\nnetwork_name = \"n1\"\n")
	if err != nil {
		t.Fatal(err)
	}
	tun := &fakeStandbyTunDNS{zones: map[string][]string{}, ready: map[string]int{}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &Daemon{
		opts:    Options{Host: localapi.HostAndroid, StateDir: dir, Logf: t.Logf, Tun: tun},
		store:   st,
		workers: map[string]*workerEntry{},
		changed: make(chan struct{}, 1),
		ctx:     ctx,
		cancel:  cancel,
		docMeta: map[string]docSummary{},
	}
	d.openDNS()

	lib := &fakeStatefulLib{}
	cfg := supervisor.Config{ID: p.ID, Dir: filepath.Join(dir, "run", p.ID), FastInterval: 50 * time.Millisecond, StartPollInterval: 20 * time.Millisecond, Logf: t.Logf}
	cfg.Engine = supervisor.NewEasyTierLib(cfg, lib, tun)
	w := supervisor.New(cfg)
	wctx, wcancel := context.WithCancel(ctx)
	defer stopTestWorker(w, wcancel)
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel}
	go w.Run(wctx)

	rev := filepath.Join(dir, "r1.toml")
	if err := os.WriteFile(rev, []byte("instance_name = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-populate standby zone before starting (simulating wake from Standby).
	tun.SetZones(p.ID, []string{"n1.mygo.internal"})
	// 1. StateStarting: dnsFeed preserves existing zones without calling NotifyDNSReady.
	if err := w.Connect(ctx, rev, "r1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Status().State != localapi.StateStarting {
		time.Sleep(5 * time.Millisecond)
	}
	if got := w.Status().State; got != localapi.StateStarting {
		t.Fatalf("expected StateStarting, got %s", got)
	}
	d.dnsFeed(p.ID)
	if len(tun.zones[p.ID]) == 0 || tun.ready[p.ID] != 0 {
		t.Fatalf("starting dnsFeed: zones=%v ready=%d", tun.zones[p.ID], tun.ready[p.ID])
	}

	// 2. StateConnecting (self node up, 0 peers): sets zones, still does NOT call NotifyDNSReady.
	lib.set(map[string]string{"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[]}`})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Status().State != localapi.StateConnecting {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	if len(tun.zones[p.ID]) == 0 || tun.ready[p.ID] != 0 {
		t.Fatalf("connecting dnsFeed: state=%s zones=%v ready=%d", w.Status().State, tun.zones[p.ID], tun.ready[p.ID])
	}

	// 2b. StateConnected with PublicServer only: sets zones, still does NOT call NotifyDNSReady.
	lib.set(map[string]string{"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":99},"route":{"peer_id":99,"ipv4_addr":{"address":{"addr":177211747},"network_length":24},"hostname":"public-relay","feature_flag":{"is_public_server":true}}}]}`})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Status().State != localapi.StateConnected {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	if len(tun.zones[p.ID]) == 0 || tun.ready[p.ID] != 0 {
		t.Fatalf("public-server-only dnsFeed: state=%s zones=%v ready=%d", w.Status().State, tun.zones[p.ID], tun.ready[p.ID])
	}

	// 3. StateConnected (real mesh peer discovered): sets zones AND calls NotifyDNSReady.
	lib.set(map[string]string{"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":177211658},"network_length":24},"hostname":"peer"}}]}`})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !hasPeerNamed(w.Detail().Peers, "peer") {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	if len(tun.zones[p.ID]) == 0 || tun.ready[p.ID] != 1 {
		t.Fatalf("connected dnsFeed: state=%s zones=%v ready=%d", w.Status().State, tun.zones[p.ID], tun.ready[p.ID])
	}

	for range 5 {
		d.dnsFeed(p.ID)
	}
	if tun.ready[p.ID] != 1 {
		t.Fatalf("unchanged DNS repeated readiness %d times", tun.ready[p.ID])
	}

	// 3b. Additional OSPF peer discovered: subsequent dnsFeed notifies DNS again.
	lib.set(map[string]string{"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":177211658},"network_length":24},"hostname":"peer"}},{"peer":{"peer_id":3},"route":{"peer_id":3,"ipv4_addr":{"address":{"addr":177211659},"network_length":24},"hostname":"nas"}}]}`})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Status().PeerCount < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	if tun.ready[p.ID] < 2 {
		t.Fatalf("second-peer dnsFeed did not notify DNS: ready=%d", tun.ready[p.ID])
	}

	// 4. Disconnect -> StateStopped clears zones.
	_ = w.Disconnect(ctx)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && w.Status().State != localapi.StateStopped {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	if tun.zones[p.ID] != nil {
		t.Fatalf("stopped dnsFeed did not clear zones: %v", tun.zones[p.ID])
	}
}

type fakeStatefulLib struct {
	fakeDaemonEasyTierLib
	mu   sync.Mutex
	data map[string]string
}

func (f *fakeStatefulLib) set(m map[string]string) {
	f.mu.Lock()
	f.data = m
	f.mu.Unlock()
}

func (f *fakeStatefulLib) Collect() (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data == nil {
		return map[string]string{}, nil
	}
	return f.data, nil
}

type fakePreflightLib struct {
	fakeStatefulLib
	parseMu    sync.Mutex
	parseCalls int
	parseErr   error
}

func (f *fakePreflightLib) Parse(toml string) error {
	f.parseMu.Lock()
	f.parseCalls++
	err := f.parseErr
	f.parseMu.Unlock()
	if err != nil {
		return err
	}
	if strings.Contains(toml, "bad_peer_uri") {
		return errors.New("invalid peer uri")
	}
	return nil
}

func TestApplyUsesEasyTierLibPreflight(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const cfg1 = "instance_name = \"a\"\nhostname = \"phone\"\n[network_identity]\nnetwork_name = \"alpha\"\n"
	const cfg2 = "instance_name = \"a\"\nhostname = \"phone2\"\n[network_identity]\nnetwork_name = \"alpha\"\n"
	const cfgBad = "instance_name = \"a\"\nhostname = \"bad\"\n[network_identity]\nnetwork_name = \"bad_peer_uri\"\n"
	p, err := st.Create("net1", cfg1)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := newEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	lib := &fakePreflightLib{}
	lib.set(map[string]string{"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[]}`})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &Daemon{
		opts:     Options{Host: localapi.HostAndroid, StateDir: dir, EasyTierLib: lib, Logf: t.Logf},
		store:    st,
		events:   ev,
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
		ports:    map[int]string{},
		docMeta:  map[string]docSummary{},
	}
	d.openDNS()
	d.addWorker(p.ID)

	// 1. Stopped / standby: Save + Apply uses EasyTierLib.Parse (never exec: no command) and updates Applied.
	_, entry0, err := st.Config(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry1, err := st.SaveConfig(p.ID, cfg2, entry0.Revision)
	if err != nil {
		t.Fatal(err)
	}
	resp := d.Handle(ctx, localapi.Request{Type: localapi.RequestApply, Network: p.ID}, localapi.AccessWrite)
	if !resp.OK {
		t.Fatalf("stopped Apply failed: code=%s err=%s", resp.Code, resp.Error)
	}
	gotP, _ := st.Get(p.ID)
	if gotP.Applied != entry1.Revision {
		t.Fatalf("stopped Apply revision = %q, want %q", gotP.Applied, entry1.Revision)
	}

	// 2. Running: Save + Apply succeeds and restarts worker with the new revision.
	if resp := d.Handle(ctx, localapi.Request{Type: localapi.RequestConnect, Network: p.ID}, localapi.AccessWrite); !resp.OK {
		t.Fatalf("Connect failed: %+v", resp)
	}
	entry2, err := st.SaveConfig(p.ID, cfg1, entry1.Revision)
	if err != nil {
		t.Fatal(err)
	}
	resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestApply, Network: p.ID}, localapi.AccessWrite)
	if !resp.OK {
		t.Fatalf("running Apply failed: code=%s err=%s", resp.Code, resp.Error)
	}
	dl := time.Now().Add(2 * time.Second)
	for time.Now().Before(dl) && d.workers[p.ID].w.Status().Applied != entry2.Revision {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.workers[p.ID].w.Status().Applied; got != entry2.Revision {
		t.Fatalf("running Apply revision = %q, want %q", got, entry2.Revision)
	}

	// 3. Invalid config rejected by EasyTierLib.Parse returns CodeInvalidConfig with lib error.
	if _, err := st.SaveConfig(p.ID, cfgBad, entry2.Revision); err != nil {
		t.Fatal(err)
	}
	resp = d.Handle(ctx, localapi.Request{Type: localapi.RequestApply, Network: p.ID}, localapi.AccessWrite)
	if resp.OK || resp.Code != localapi.CodeInvalidConfig || !strings.Contains(resp.Error, "invalid peer uri") {
		t.Fatalf("bad config Apply = %+v, want invalid_config with lib parse error", resp)
	}
	lib.parseMu.Lock()
	calls := lib.parseCalls
	lib.parseMu.Unlock()
	if calls < 3 {
		t.Fatalf("expected EasyTierLib.Parse to be called at least 3 times, got %d", calls)
	}
}

func hasPeerNamed(peers []localapi.PeerInfo, name string) bool {
	for _, p := range peers {
		if p.Hostname == name {
			return true
		}
	}
	return false
}

func TestProjectRelayOnAndroid(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const cfgUnset = "instance_name = \"a\"\n[network_identity]\nnetwork_name = \"alpha\"\n[flags]\nno_tun = false\n"
	const cfgAllow = "instance_name = \"a\"\n[network_identity]\nnetwork_name = \"alpha\"\n[flags]\ndisable_relay_data = false\n"
	pUnset, err := st.Create("unset", cfgUnset)
	if err != nil {
		t.Fatal(err)
	}
	pAllow, err := st.Create("allow", cfgAllow)
	if err != nil {
		t.Fatal(err)
	}

	dAndroid := &Daemon{opts: Options{Host: localapi.HostAndroid, StateDir: dir}, store: st, docMeta: map[string]docSummary{}}
	out, changed, err := dAndroid.project(pUnset.ID, cfgUnset)
	if err != nil || !changed {
		t.Fatalf("unset Android project = (%v, %v)", changed, err)
	}
	sum, err := configdoc.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if sum.DisableRelayData == nil || !*sum.DisableRelayData || !sum.HasRelayWhitelist || !strings.Contains(out, `relay_network_whitelist = ""`) {
		t.Fatalf("unexpected projected config:\n%s", out)
	}
	// Decorate reports RelayDisabled=true when unset on Android.
	var stUnset localapi.NetworkStatus
	dAndroid.decorate(&stUnset, pUnset)
	if !stUnset.RelayDisabled {
		t.Fatal("expected RelayDisabled=true for unset Android profile")
	}

	// Explicit disable_relay_data = false is preserved and RelayDisabled is false.
	out2, changed2, err := dAndroid.project(pAllow.ID, cfgAllow)
	if err != nil || changed2 || out2 != cfgAllow {
		t.Fatalf("allow Android project = (%v, %v)\n%s", changed2, err, out2)
	}
	var stAllow localapi.NetworkStatus
	dAndroid.decorate(&stAllow, pAllow)
	if stAllow.RelayDisabled {
		t.Fatal("expected RelayDisabled=false when disable_relay_data=false")
	}

	// Desktop does not rewrite unset documents.
	dDesktop := &Daemon{opts: Options{Host: localapi.HostHelper, StateDir: dir}, store: st, docMeta: map[string]docSummary{}}
	out3, changed3, err := dDesktop.project(pUnset.ID, cfgUnset)
	if err != nil || changed3 || out3 != cfgUnset {
		t.Fatalf("desktop project modified config: changed=%v err=%v", changed3, err)
	}
}

func TestAndroidEasyTierDNSOmitsUnroutedIPv6(t *testing.T) {
	dir := t.TempDir()
	st, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Create("et", "instance_name = \"x\"\n[network_identity]\nnetwork_name = \"et\"\n")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &Daemon{
		opts:    Options{Host: localapi.HostAndroid, StateDir: dir, Logf: t.Logf},
		store:   st,
		workers: map[string]*workerEntry{},
		changed: make(chan struct{}, 1),
		ctx:     ctx,
		cancel:  cancel,
		docMeta: map[string]docSummary{},
	}
	d.openDNS()
	lib := &fakeStatefulLib{}
	lib.set(map[string]string{
		"mygo-" + p.ID: `{"running":true,"my_node_info":{"peer_id":1,"hostname":"phone","version":"2.6.4","virtual_ipv4":{"address":{"addr":177211668},"network_length":24},"stun_info":{}},"peer_route_pairs":[{"peer":{"peer_id":2},"route":{"peer_id":2,"ipv4_addr":{"address":{"addr":177211658},"network_length":24},"ipv6_addr":{"part1":4244635648,"part2":0,"part3":0,"part4":2},"hostname":"nas"}}]}`,
	})
	cfg := supervisor.Config{ID: p.ID, Dir: filepath.Join(dir, "run", p.ID), FastInterval: 50 * time.Millisecond, StartPollInterval: 20 * time.Millisecond, Logf: t.Logf}
	cfg.Engine = supervisor.NewEasyTierLib(cfg, lib, nil)
	w := supervisor.New(cfg)
	wctx, wcancel := context.WithCancel(ctx)
	defer stopTestWorker(w, wcancel)
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel}
	go w.Run(wctx)

	rev := filepath.Join(dir, "r1.toml")
	if err := os.WriteFile(rev, []byte("instance_name = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Connect(ctx, rev, "r1"); err != nil {
		t.Fatal(err)
	}
	dl := time.Now().Add(2 * time.Second)
	for time.Now().Before(dl) && !hasPeerNamed(w.Detail().Peers, "nas") {
		time.Sleep(10 * time.Millisecond)
	}
	d.dnsFeed(p.ID)
	q, err := d.dns.Query(ctx, "nas.et.mygo.internal", "AAAA")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Answers) != 0 {
		t.Fatalf("expected unrouted EasyTier IPv6 AAAA to be omitted on Android, got %v", q.Answers)
	}
	q4, err := d.dns.Query(ctx, "nas.et.mygo.internal", "A")
	if err != nil || len(q4.Answers) != 1 || q4.Answers[0] != "10.144.9.10" {
		t.Fatalf("expected EasyTier A answer 10.144.9.10, got %+v err=%v", q4, err)
	}
}
