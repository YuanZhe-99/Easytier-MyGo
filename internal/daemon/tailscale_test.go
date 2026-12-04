//go:build linux || darwin

package daemon

import (
	"bytes"
	"context"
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
