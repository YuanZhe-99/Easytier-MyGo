package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// TestCheckHelperSafetyComprehensive verifies that helper config safety checks
// fail closed on malformed TOML and reject path-valued, namespace, unix-portal,
// traversal DNS-zone, and unsafe device-name options anywhere in the document.
func TestCheckHelperSafetyComprehensive(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr bool
	}{
		{
			name: "safe normal EasyTier config",
			toml: "hostname = \"box\"\n[flags]\nno_tun = false\naccept_dns = true\ntld_dns_zone = \"et.net\"\ndev_name = \"etm0\"\n",
		},
		{
			name:    "top-level credential_file refused",
			toml:    "credential_file = \"/etc/shadow\"\n",
			wantErr: true,
		},
		{
			name:    "file_logger table refused",
			toml:    "[file_logger]\ndir = \"/etc/cron.d\"\nlevel = \"info\"\n",
			wantErr: true,
		},
		{
			name:    "inline file_logger refused",
			toml:    "file_logger = { dir = \"/tmp\" }\n",
			wantErr: true,
		},
		{
			name:    "netns refused",
			toml:    "netns = \"../host\"\n",
			wantErr: true,
		},
		{
			name:    "nested file_logger refused",
			toml:    "[flags]\nfile_logger = \"/etc/evil\"\n",
			wantErr: true,
		},
		{
			name:    "unix rpc_portal path refused",
			toml:    "rpc_portal = \"unix:///var/run/evil.sock\"\n",
			wantErr: true,
		},
		{
			name:    "traversal tld_dns_zone refused (prevents macOS /etc/resolver escape)",
			toml:    "[flags]\naccept_dns = true\ntld_dns_zone = \"../../etc/cron.d/pwn\"\n",
			wantErr: true,
		},
		{
			name:    "flag-like tld_dns_zone refused",
			toml:    "[flags]\naccept_dns = true\ntld_dns_zone = \"--evil\"\n",
			wantErr: true,
		},
		{
			name:    "traversal dev_name refused",
			toml:    "[flags]\ndev_name = \"../tun0\"\n",
			wantErr: true,
		},
		{
			name:    "malformed TOML fails closed",
			toml:    "this is = [unclosed\n",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkHelperSafety(tc.toml)
			if (err != nil) != tc.wantErr {
				t.Errorf("checkHelperSafety = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// TestHelperDaemonSecurityPolicies exercises privileged-helper IPC enforcement
// directly against Daemon.Handle across all platforms (Windows, Linux, macOS):
// - Non-admin RequestShutdown refused; admin RequestShutdown accepted.
// - Non-admin RequestCoreAdd (EasyTier & Tailscale) refused with CodeNeedsAdmin.
// - Non-admin RequestCertRenew with Force=true on a hooked job refused with CodeNeedsAdmin.
// - Cross-account RequestSessionWatch refused with CodeForbidden.
// - State directory lock rejects concurrent second owner.
func TestHelperDaemonSecurityPolicies(t *testing.T) {
	dir := t.TempDir()
	store, err := profiles.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	certsDir := filepath.Join(dir, "certs")
	cm, err := certmanager.New(certmanager.Options{Dir: certsDir, Restricted: true, HookCooldown: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := cm.GenerateCA(certmanager.CAOptions{}, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &Daemon{
		opts: Options{
			Host:     localapi.HostHelper,
			StateDir: dir,
			Cores:    &cores.Manager{Dir: filepath.Join(dir, "cores")},
			Logf:     t.Logf,
		},
		store:    store,
		events:   &eventStore{},
		certs:    cm,
		workers:  map[string]*workerEntry{},
		sessions: map[string]*session{},
		changed:  make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
		ports:    map[int]string{},
		lastUse:  time.Now(),
	}

	opPeer := localapi.Peer{UID: 1000, GID: 1000, SID: "S-1-5-21-1-1000", IntegrityLevel: localapi.IntegrityMedium, ElevationChecked: true, Known: true}
	otherPeer := localapi.Peer{UID: 1001, GID: 1001, SID: "S-1-5-21-1-1001", IntegrityLevel: localapi.IntegrityMedium, ElevationChecked: true, Known: true}
	adminPeer := localapi.Peer{UID: 0, SID: "S-1-5-18", Elevated: true, ElevationChecked: true, IntegrityLevel: 0x4000, Known: true}
	opCtx := localapi.WithPeer(ctx, opPeer)
	otherCtx := localapi.WithPeer(ctx, otherPeer)
	adminCtx := localapi.WithPeer(ctx, adminPeer)

	// 1. Non-admin RequestShutdown must be rejected on HostHelper.
	resp := d.Handle(opCtx, localapi.Request{Type: localapi.RequestShutdown}, localapi.AccessWrite)
	if resp.OK || resp.Code != localapi.CodeForbidden {
		t.Fatalf("non-admin shutdown: %+v, want CodeForbidden", resp)
	}
	if ctx.Err() != nil {
		t.Fatal("non-admin shutdown cancelled daemon context")
	}

	// 2. Non-admin RequestCoreAdd (EasyTier and Tailscale) refused with CodeNeedsAdmin.
	for _, eng := range []string{"", "tailscale"} {
		r := d.Handle(opCtx, localapi.Request{Type: localapi.RequestCoreAdd, Engine: eng, Name: "evil", Text: t.TempDir()}, localapi.AccessWrite)
		if r.OK || r.Code != localapi.CodeNeedsAdmin {
			t.Fatalf("RequestCoreAdd(engine=%q): %+v, want CodeNeedsAdmin", eng, r)
		}
	}

	// 3. Approved hooked cert job: unprivileged forced renewal refused with CodeNeedsAdmin.
	job := certmanager.Job{
		ID:       "h1",
		DNSNames: []string{"box.et.net"},
		Hook:     certmanager.Hook{Enabled: true, Command: "echo ok"},
	}
	if _, err := certmanager.Approve(certsDir, job, "admin", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r := d.Handle(opCtx, localapi.Request{Type: localapi.RequestCertJobSet, Cert: &localapi.CertRequest{Job: &job}}, localapi.AccessWrite); !r.OK {
		t.Fatalf("CertJobSet approved: %+v", r)
	}
	if r := d.Handle(opCtx, localapi.Request{Type: localapi.RequestCertRenew, Cert: &localapi.CertRequest{JobID: "h1", Force: true}}, localapi.AccessWrite); r.OK || r.Code != localapi.CodeNeedsAdmin {
		t.Fatalf("unprivileged force renew hooked job: %+v, want CodeNeedsAdmin", r)
	}
	if r := d.Handle(opCtx, localapi.Request{Type: localapi.RequestCertRenew, Cert: &localapi.CertRequest{Force: true}}, localapi.AccessWrite); r.OK || r.Code != localapi.CodeNeedsAdmin {
		t.Fatalf("unprivileged force renew all with hooked job: %+v, want CodeNeedsAdmin", r)
	}
	if r := d.Handle(adminCtx, localapi.Request{Type: localapi.RequestCertRenew, Cert: &localapi.CertRequest{JobID: "h1", Force: true}}, localapi.AccessWrite); !r.OK {
		t.Fatalf("admin force renew hooked job: %+v", r)
	}

	// 4. Cross-account RequestSessionWatch must be rejected with CodeForbidden.
	d.sessions["sess-1"] = &session{id: "sess-1", owner: opPeer.CallerKey(), wake: make(chan struct{}, 1)}
	if r := d.Handle(otherCtx, localapi.Request{Type: localapi.RequestSessionWatch, Session: "sess-1", Hidden: true}, localapi.AccessWrite); r.OK || r.Code != localapi.CodeForbidden {
		t.Fatalf("cross-account SessionWatch: %+v, want CodeForbidden", r)
	}
	if r := d.Handle(opCtx, localapi.Request{Type: localapi.RequestSessionWatch, Session: "sess-1", Hidden: true}, localapi.AccessWrite); !r.OK {
		t.Fatalf("owner SessionWatch: %+v", r)
	}

	// 5. Admin RequestShutdown succeeds.
	if r := d.Handle(adminCtx, localapi.Request{Type: localapi.RequestShutdown}, localapi.AccessWrite); !r.OK {
		t.Fatalf("admin shutdown: %+v", r)
	}
}

// TestLockStateExclusivity verifies lockState prevents two daemons from
// concurrently owning the same state directory on Windows, Linux, and macOS.
func TestLockStateExclusivity(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockState(dir)
	if err != nil {
		t.Fatalf("first lockState: %v", err)
	}
	defer unlock()
	if unlock2, err := lockState(dir); err == nil {
		unlock2()
		t.Fatal("second concurrent lockState succeeded")
	}
}
