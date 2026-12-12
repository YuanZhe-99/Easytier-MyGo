//go:build linux || darwin

package daemon

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

const testIdentity = `{"_machinekey": "YQ==", "profile-1": "Yg=="}`

// A Tailscale network is created from its own template, runs only in
// userspace mode without the helper, cannot start without a core, and
// cannot be copied for EasyTier mini.
func TestTailscaleNetwork(t *testing.T) {
	h := start(t, nil)
	defer h.attach()() // networks run while a session is attached
	ctx := context.Background()
	r := h.do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: "tailnet", Engine: "tailscale"})
	id := r.Networks[len(r.Networks)-1].ID
	st := h.status(id)
	if st.Engine != "tailscale" || !st.NoTUN || st.CoreRelease != "" {
		t.Fatalf("status: %+v", st)
	}
	if doc := h.do(localapi.Request{Type: localapi.RequestConfigGet, Network: id}).Config.Text; doc != tsdoc.Template() {
		t.Fatalf("document: %q", doc)
	}
	_, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestConnect, Network: id})
	if err == nil || !strings.Contains(err.Error(), "no Tailscale core") {
		t.Fatalf("connect without a core: %v", err)
	}
	h.do(localapi.Request{Type: localapi.RequestDisconnect, Network: id})
	h.do(localapi.Request{Type: localapi.RequestConfigSave, Network: id, Text: "mode = \"tun\"\n"})
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestConnect, Network: id}); localapi.CodeOf(err) != localapi.CodeNeedsHelper {
		t.Fatalf("TUN mode without the helper: %v", err)
	}
	h.do(localapi.Request{Type: localapi.RequestDisconnect, Network: id})
	h.do(localapi.Request{Type: localapi.RequestConfigSave, Network: id, Text: "network_secret = \"x\"\n"})
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestApply, Network: id}); localapi.CodeOf(err) != localapi.CodeInvalidConfig {
		t.Fatalf("apply of an EasyTier key: %v", err)
	}
	// Signing in needs a running tailscaled.
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestTSLogin, Network: id}); localapi.CodeOf(err) != localapi.CodeBusy {
		t.Fatalf("sign-in of a stopped network: %v", err)
	}
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestTSLogout, Network: id}); localapi.CodeOf(err) != localapi.CodeBusy {
		t.Fatalf("sign-out of a stopped network: %v", err)
	}
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestMiniCopy, Network: id}); err == nil {
		t.Fatal("a Tailscale network has no mini copy")
	}
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestNetworkCreate, Name: "x", Engine: "wireguard"}); err == nil {
		t.Fatal("unknown engine accepted")
	}
}

// An identity moves between the daemons: exported from a stopped network,
// brought into a new one (and backed up there), never into an EasyTier
// network, and deleted with its network.
func TestTailscaleIdentityMove(t *testing.T) {
	h := start(t, nil)
	ctx := context.Background()
	empty := h.do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: "a", Engine: "tailscale"})
	if got := h.do(localapi.Request{Type: localapi.RequestIdentity, Network: empty.Networks[0].ID}); len(got.Identity) != 0 {
		t.Fatal("a new network has no identity yet")
	}
	r := h.do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: "b", Engine: "tailscale", Identity: []byte(testIdentity)})
	id := r.Networks[len(r.Networks)-1].ID
	got := h.do(localapi.Request{Type: localapi.RequestIdentity, Network: id})
	if !bytes.Equal(got.Identity, []byte(testIdentity)) {
		t.Fatalf("exported %q", got.Identity)
	}
	backups, err := os.ReadDir(h.identityDir(id) + "/backups")
	if err != nil || len(backups) != 1 {
		t.Fatalf("a moved identity is backed up at once: %v %v", backups, err)
	}
	before := len(h.do(localapi.Request{Type: localapi.RequestNetworks}).Networks)
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestNetworkCreate, Name: "c", Engine: "tailscale", Identity: []byte("{broken")}); err == nil {
		t.Fatal("a damaged identity was accepted")
	}
	if _, err := h.client.Do(ctx, localapi.Request{Type: localapi.RequestNetworkCreate, Name: "d", Text: "", Identity: []byte(testIdentity)}); err == nil {
		t.Fatal("an EasyTier network took an identity")
	}
	if n := len(h.do(localapi.Request{Type: localapi.RequestNetworks}).Networks); n != before {
		t.Fatalf("a refused create left a network behind: %d → %d", before, n)
	}
	h.do(localapi.Request{Type: localapi.RequestNetworkDelete, Network: id})
	if _, err := os.Stat(h.identityDir(id)); !os.IsNotExist(err) {
		t.Fatalf("the identity outlived its network: %v", err)
	}
}

func (h *harness) identityDir(id string) string {
	return h.dir + "/state/identities/" + id
}

// Build here's kept tools: the setting is accepted on macOS and Linux, the
// cores list reports their size, and switching it off deletes them; only
// Tailscale updates can be built here.
func TestKeepTailscaleBuild(t *testing.T) {
	coresDir := t.TempDir()
	h := start(t, func(o *Options) { o.Cores = &cores.Manager{Dir: coresDir} })
	tools := filepath.Join(coresDir, cores.TailscaleDir, ".build")
	if err := os.MkdirAll(filepath.Join(tools, "toolchain", "go"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "toolchain", "go", "VERSION"), []byte("go1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &localapi.Settings{
		KeepTailscaleBuild: true, TailscaleUpdates: localapi.CoreUpdatePolicy{Auto: false, Build: true}}})
	if r := h.do(localapi.Request{Type: localapi.RequestCores, Engine: "tailscale"}); r.BuildTools == 0 {
		t.Fatal("the kept tools' size is not reported")
	}
	_, err := h.client.Do(context.Background(), localapi.Request{Type: localapi.RequestSettingsSet, Settings: &localapi.Settings{
		EasyTierUpdates: localapi.CoreUpdatePolicy{Build: true}}})
	if err == nil {
		t.Fatal("EasyTier updates were set to build here")
	}
	h.do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &localapi.Settings{}})
	h.eventually("kept tools removed", func() bool {
		_, err := os.Stat(tools)
		return os.IsNotExist(err)
	})
}

// inProcTS is a TailscaleHost whose node answers its LocalAPI only through
// the dialer Start returns, as Android's tsnet does: there is no socket at
// the network's socket path.
type inProcTS struct{ sock string }

func (h inProcTS) Start(string, string, string, tsdoc.Settings) (func(context.Context) (net.Conn, error), int, error) {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", h.sock)
	}, -1, nil
}

func (inProcTS) Stop(string) {}

// A node running inside the daemon (Android) signs in through its engine's
// dialer: the sign-in reached for a tailscaled socket, found none, and the
// phone's Sign in spun until it failed.
func TestTailscaleSignInInProcess(t *testing.T) {
	sock := filepath.Join(shortDir(t), "node.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"BackendState":"NeedsLogin","AuthURL":"https://login.example/a/1"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	h := start(t, func(o *Options) { o.TailscaleHost = inProcTS{sock: sock} })
	defer h.attach()()
	r := h.do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: "tailnet", Engine: "tailscale"})
	id := r.Networks[len(r.Networks)-1].ID
	h.do(localapi.Request{Type: localapi.RequestConnect, Network: id})
	var login *localapi.LoginResult
	h.eventually("signs in", func() bool {
		res, err := h.client.Do(context.Background(), localapi.Request{Type: localapi.RequestTSLogin, Network: id})
		if err != nil {
			return false
		}
		login = res.Login
		return true
	})
	if login == nil || login.AuthURL != "https://login.example/a/1" {
		t.Fatalf("sign-in: %+v", login)
	}
}

// On macOS Tailscale's newest stable version is listed before EasyTier
// MyGo has built it, marked NotBuilt (Build here compiles it; Install has
// nothing to download yet); a version with a build is not marked.
// Regression: it was left out of the list, so a new version never showed.
func TestTailscaleReleasesNotBuilt(t *testing.T) {
	built := "/b/tailscale-v1.104.8/" + cores.MyGoBuildAsset("1.104.8", "arm64") + ".sha256"
	newest := "1.106.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stable/":
			w.Write([]byte(`{"TarballsVersion":"` + newest + `"}`))
		case built:
			w.Write([]byte("0000"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	h := start(t, func(o *Options) {
		o.Cores = &cores.Manager{Dir: t.TempDir(), GOOS: "darwin", GOARCH: "arm64", TailscalePkgs: srv.URL, TailscaleBuilds: srv.URL + "/b"}
	})
	notBuilt := func() map[string]bool {
		out := map[string]bool{}
		for _, rel := range h.do(localapi.Request{Type: localapi.RequestReleases, Engine: "tailscale"}).Releases {
			out[rel.Tag] = rel.NotBuilt
		}
		return out
	}
	if got, ok := notBuilt()["1.106.0"]; !ok || !got {
		t.Fatalf("the unbuilt newest version: listed %v, not built %v", ok, got)
	}
	newest = "1.104.8"
	if got, ok := notBuilt()["1.104.8"]; !ok || got {
		t.Fatalf("the built newest version: listed %v, not built %v", ok, got)
	}
}
