package daemon

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/supervisor"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsstate"
)

// storeDaemon opens a profile store in a short temporary directory and returns
// a minimal Daemon wired to it.
//
// Notes: On Unix platforms, the directory lives under /tmp rather than
// t.TempDir() so long test names and macOS's deep $TMPDIR do not push
// tailscaled's LocalAPI socket past sun_path (maxSocketPath).
func storeDaemon(t *testing.T) *Daemon {
	t.Helper()
	var dir string
	if runtime.GOOS == "windows" {
		dir = t.TempDir()
	} else {
		var err error
		dir, err = os.MkdirTemp("/tmp", "etm")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Daemon{opts: Options{StateDir: dir, Logf: t.Logf}, store: store}
}

const withExits = "instance_name = \"a\"\nexit_nodes = [\"10.0.0.1\", \"10.0.0.2\"]\n\n[network_identity]\nnetwork_name = \"a\"\n"
const withoutExits = "instance_name = \"b\"\n\n[network_identity]\nnetwork_name = \"b\"\n"

// The exit nodes documents named before 0.4.0 become the computer's
// choice only when exactly one network named them with automatic routing;
// several leave the choice to the user, with a notice.
func TestExitMigration(t *testing.T) {
	d := storeDaemon(t)
	a, _ := d.store.Create("a", withExits)
	d.store.Create("b", withoutExits)
	off, _ := d.store.Create("manual", withExits)
	d.store.SetExitAutoRoute(off.ID, false)
	d.loadExit()
	if ch := d.exitChoice(); ch.Network != a.ID || ch.Node != "" {
		t.Fatalf("one network: %+v", ch)
	}

	d2 := storeDaemon(t)
	d2.store.Create("a", withExits)
	d2.store.Create("c", withExits)
	d2.loadExit()
	if ch := d2.exitChoice(); ch.Network != "" || !strings.Contains(d2.exit.notice, "a, c") {
		t.Fatalf("two networks: %+v %q", ch, d2.exit.notice)
	}
	// exit.json exists now: the documents are not read again.
	d2.store.Delete(d2.store.List()[1].ID)
	d2.loadExit()
	if d2.exitChoice().Network != "" {
		t.Fatal("migration ran twice")
	}
}

// Only the chosen network's started copy has exit_nodes: its document's
// list, or the chosen peer; every other network runs without them. The
// lease follows the choice.
func TestExitProjection(t *testing.T) {
	d := storeDaemon(t)
	a, _ := d.store.Create("a", withExits)
	b, _ := d.store.Create("b", withExits)
	d.loadExit() // two networks: no choice
	exits := func(id, text string) []string {
		t.Helper()
		out, _, err := d.projectExit(id, text)
		if err != nil {
			t.Fatal(err)
		}
		sum, err := configdoc.Parse(out)
		if err != nil {
			t.Fatal(err)
		}
		return sum.ExitNodes
	}
	if got := exits(a.ID, withExits); len(got) != 0 {
		t.Fatalf("no choice: %v", got)
	}
	d.exit.choice = localapi.ExitChoice{Network: a.ID}
	if got := exits(a.ID, withExits); len(got) != 2 {
		t.Fatalf("the document's list: %v", got)
	}
	if got := exits(b.ID, withExits); len(got) != 0 {
		t.Fatalf("another network: %v", got)
	}
	d.exit.choice = localapi.ExitChoice{Network: b.ID, Node: "10.0.0.9"}
	if got := exits(b.ID, withoutExits); len(got) != 1 || got[0] != "10.0.0.9" {
		t.Fatalf("a chosen peer: %v", got)
	}
	if out, changed, _ := d.projectExit(a.ID, withoutExits); changed || out != withoutExits {
		t.Fatal("a document without exit_nodes is left as it is")
	}
	if d.exitLease.Acquire(a.ID) || !d.exitLease.Acquire(b.ID) {
		t.Fatal("only the chosen network may own the exit routes")
	}
	d.exit.choice = localapi.ExitChoice{Network: a.ID}
	if d.exitLease.Acquire(b.ID) || d.exitLease.Owner() == b.ID {
		t.Fatal("a network that is no longer chosen loses the lease")
	}
}

type fakeExitTSHost struct {
	addr string
}

func (f *fakeExitTSHost) Start(_, _, _ string, _ tsdoc.Settings) (func(context.Context) (net.Conn, error), int, error) {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", f.addr)
	}, -1, nil
}
func (f *fakeExitTSHost) Stop(string) {}

// TestExitMacOSGuard verifies that in Independent mode on macOS, Tailscale TUN
// exit candidates are marked unselectable with macos-fusion-required, rejected
// by setExit, and suppressed by tailscaleExit.
func TestExitMacOSGuard(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"BackendState":"Running","Self":{"ID":"self","HostName":"me","Online":true,"TailscaleIPs":["100.64.0.1"]},"Peer":{"nodekey:2":{"ID":"nExit","HostName":"exit-box","Online":true,"ExitNodeOption":true,"TailscaleIPs":["100.64.0.9"]}}}`))
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"WantRunning":true,"CorpDNS":false,"AutoUpdate":{"Check":false,"Apply":false}}`))
	})
	mux.HandleFunc("/localapi/v0/dns-config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	d := storeDaemon(t)
	d.targetOS = "darwin"
	d.opts.Host = localapi.HostHelper
	d.opts.Privileged = true
	d.workers = map[string]*workerEntry{}
	d.changed = make(chan struct{}, 1)

	tunDoc := "mode = \"tun\"\n"
	p, err := d.store.CreateEngine("tailnet", tunDoc, profiles.EngineTailscale)
	if err != nil {
		t.Fatal(err)
	}
	d.store.SetRun(p.ID, true)
	revPath := filepath.Join(d.opts.StateDir, "rev.toml")
	if err := os.WriteFile(revPath, []byte(tunDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := supervisor.NewTailscale(supervisor.TailscaleConfig{
		ID:       p.ID,
		Identity: tsstate.Identity{Root: filepath.Join(d.opts.StateDir, "ts", p.ID)},
		Helper:   true,
		Host:     &fakeExitTSHost{addr: ln.Addr().String()},
		Logf:     t.Logf,
	})
	w := supervisor.New(supervisor.Config{
		ID:                p.ID,
		Dir:               filepath.Join(d.opts.StateDir, "run", p.ID),
		Engine:            eng,
		FastInterval:      20 * time.Millisecond,
		StartPollInterval: 10 * time.Millisecond,
		Logf:              t.Logf,
	})
	wctx, wcancel := context.WithCancel(context.Background())
	defer stopTestWorker(w, wcancel)
	go w.Run(wctx)
	if err := w.Connect(wctx, revPath, "r1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Status()
		if st.Tailscale != nil && st.Tailscale.State == "Running" && len(w.Detail().Peers) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.workers[p.ID] = &workerEntry{w: w, cancel: wcancel, engine: profiles.EngineTailscale, running: true}

	page := d.exitPage()
	if len(page.Candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %+v (status=%+v detail=%+v)", page.Candidates, w.Status(), w.Detail())
	}
	c := page.Candidates[0]
	if c.Selectable || c.Reason != "macos-fusion-required" {
		t.Fatalf("darwin independent TUN candidate = %+v, want unselectable macos-fusion-required", c)
	}
	if _, err := d.setExit(context.Background(), localapi.ExitChoice{Network: p.ID, Node: "nExit"}); err == nil || !strings.Contains(err.Error(), "macos-fusion-required") {
		t.Fatalf("setExit error = %v, want macos-fusion-required", err)
	}
	d.exit.choice = localapi.ExitChoice{Network: p.ID, Node: "nExit", AllowLAN: true}
	if node, lan := d.tailscaleExit(p.ID); node != "" || lan {
		t.Fatalf("tailscaleExit on darwin independent = (%q, %v), want empty", node, lan)
	}

	// Non-macOS Independent TUN remains selectable.
	d.targetOS = "linux"
	page = d.exitPage()
	if !page.Candidates[0].Selectable || page.Candidates[0].Reason != "" {
		t.Fatalf("linux independent TUN candidate = %+v, want selectable", page.Candidates[0])
	}
}
