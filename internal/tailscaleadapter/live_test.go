package tailscaleadapter

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveLocalAPI runs against a real tailscaled whose LocalAPI socket is
// in TAILSCALE_LOCALAPI (a throwaway instance: it turns CorpDNS and
// automatic updates off, as the daemon does for every managed instance).
func TestLiveLocalAPI(t *testing.T) {
	sock := os.Getenv("TAILSCALE_LOCALAPI")
	if sock == "" {
		t.Skip("TAILSCALE_LOCALAPI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := &Client{Socket: sock}
	st, err := c.Status(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tailscaled %s, state %s", st.Version, st.BackendState)
	off := false
	p, err := c.EditPrefs(ctx, &MaskedPrefs{
		Prefs:          Prefs{ForceDaemon: true, AutoUpdate: AutoUpdatePrefs{Apply: &off}},
		CorpDNSSet:     true,
		ForceDaemonSet: true,
		AutoUpdateSet:  AutoUpdatePrefsMask{CheckSet: true, ApplySet: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.CorpDNS || p.AutoUpdate.Check || p.AutoUpdate.Apply == nil || *p.AutoUpdate.Apply || !p.ForceDaemon {
		t.Fatalf("prefs after edit: %+v", p)
	}
	// Every request is its own connection: the edit must outlive the
	// client that made it (on Windows only unattended mode keeps it).
	again, err := c.Prefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.CorpDNS || again.AutoUpdate.Check || !again.ForceDaemon {
		t.Fatalf("prefs on a new connection: %+v", again)
	}
	if _, err := c.DNSConfig(ctx); err != nil && (st.BackendState == StateRunning || KindOf(err) != ErrNoNetmap) {
		t.Fatalf("dns-config in %s: %v", st.BackendState, err)
	}
	w, err := c.WatchIPNBus(ctx, WatchInitialState|WatchInitialPrefs)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	n, err := w.Next()
	if err != nil {
		t.Fatal(err)
	}
	if n.State == nil || n.State.String() != string(st.BackendState) {
		t.Fatalf("initial state %v, status said %s", n.State, st.BackendState)
	}
	if _, err := (&Client{Socket: sock + ".missing"}).Status(ctx, false); KindOf(err) != ErrUnavailable {
		t.Fatalf("missing socket: %v", err)
	}
}
