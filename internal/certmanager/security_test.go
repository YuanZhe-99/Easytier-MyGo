package certmanager

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// TestHookScriptTamperingBlocked verifies that modifying an approved script
// after `helper approve-cert` prevents execution (both on SetJob and Check),
// closing privilege escalation via script modification.
func TestHookScriptTamperingBlocked(t *testing.T) {
	// Exercise SHA-256 tamper detection on a temporary script inside t.TempDir()
	// regardless of whether the test process runs elevated (e.g. Windows CI
	// runners run elevated as runneradmin, where t.TempDir() is not admin-only).
	// Strict admin-only path ownership is verified separately in
	// TestApproveRefusesRelativeMissingAndUserWritableScripts.
	origCheck := checkHookFileSecurity
	checkHookFileSecurity = fsutil.VerifyNonWorldOrGroupWritable
	t.Cleanup(func() { checkHookFileSecurity = origCheck })

	dir := t.TempDir()
	scriptDir := t.TempDir()
	outDir := filepath.Join(t.TempDir(), "certs")
	marker := filepath.Join(t.TempDir(), "ran.txt")

	var scriptPath string
	var hook Hook
	if runtime.GOOS == "windows" {
		scriptPath = filepath.Join(scriptDir, "reload.cmd")
		content := "@echo v1 > \"" + marker + "\"\r\n"
		if err := os.WriteFile(scriptPath, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		hook = Hook{Enabled: true, Command: `"` + scriptPath + `"`}
	} else {
		scriptPath = filepath.Join(scriptDir, "reload.sh")
		content := "#!/bin/sh\necho v1 > \"" + marker + "\"\n"
		if err := os.WriteFile(scriptPath, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		hook = Hook{Enabled: true, Args: []string{scriptPath}}
	}

	now := t0
	m, err := New(Options{Dir: dir, Restricted: true, Now: func() time.Time { return now }, HookCooldown: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.GenerateCA(CAOptions{}, false); err != nil {
		t.Fatal(err)
	}

	job := Job{ID: "hooked", DNSNames: []string{"svc.et.net"}, OutDir: outDir, Hook: hook}
	a, err := Approve(dir, job, "admin", now)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if len(a.Files) == 0 {
		t.Fatalf("expected script %s to be SHA-256 pinned in Approval.Files, got empty", scriptPath)
	}
	if _, err := m.SetJob(job); err != nil {
		t.Fatalf("SetJob approved: %v", err)
	}
	if err := m.Check(context.Background(), "hooked", false); err != nil {
		t.Fatalf("initial Check: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || !strings.Contains(string(got), "v1") {
		t.Fatalf("approved script did not run: %q %v (status: %+v)", got, err, m.Status().Jobs)
	}

	// Tamper with the script after approval!
	_ = os.Remove(marker)
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(scriptPath, []byte("@echo PWNED > \""+marker+"\"\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho PWNED > \""+marker+"\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Re-saving must fail with ErrNeedsApproval.
	if _, err := m.SetJob(job); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("SetJob after script tamper = %v, want ErrNeedsApproval", err)
	}
	// Even an admin-triggered check must refuse to run the tampered script!
	if err := m.CheckAs(context.Background(), "hooked", true, true); err != nil {
		t.Fatalf("CheckAs returned unexpected error: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("TAMPERED SCRIPT EXECUTED despite SHA-256 pinning!")
	}
	if js := m.Status().Jobs[0]; !strings.Contains(js.LastError, "modified since approval") {
		t.Fatalf("expected tamper reason in LastError, got %q", js.LastError)
	}
}

// TestApproveRefusesRelativeMissingAndUserWritableScripts checks that
// Approve rejects relative script paths, non-existent scripts, and scripts
// failing strict admin-only ownership checks.
func TestApproveRefusesRelativeMissingAndUserWritableScripts(t *testing.T) {
	dir := t.TempDir()
	// Relative executable path refused.
	relJob := Job{ID: "rel", DNSNames: []string{"a.et.net"}, Hook: Hook{Enabled: true, Args: []string{"./reload.sh"}}}
	if _, err := Approve(dir, relJob, "admin", t0); err == nil {
		t.Error("Approve accepted relative executable path")
	}
	// Non-existent absolute script path refused.
	missing := filepath.Join(t.TempDir(), "does-not-exist.sh")
	missJob := Job{ID: "miss", DNSNames: []string{"a.et.net"}, Hook: Hook{Enabled: true, Args: []string{missing}}}
	if _, err := Approve(dir, missJob, "admin", t0); err == nil {
		t.Error("Approve accepted non-existent script path")
	}
	// Strict admin-only path check rejects user-owned script.
	script := filepath.Join(t.TempDir(), "user.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	origCheck := checkHookFileSecurity
	checkHookFileSecurity = func(p string) error { return fsutil.VerifyAdminOnlyPath(p, false) }
	t.Cleanup(func() { checkHookFileSecurity = origCheck })

	if os.Geteuid() != 0 {
		userJob := Job{ID: "userowned", DNSNames: []string{"a.et.net"}, Hook: Hook{Enabled: true, Args: []string{script}}}
		if _, err := Approve(dir, userJob, "admin", t0); err == nil {
			t.Error("Approve accepted user-owned script under strict admin check")
		}
	}
}

// TestPersistentApprovalAbuseAndForcedRenewalGuards tests:
// 1. Unclaimed approvals expire after PendingApprovalTTL.
// 2. Downgrading a job (removing hook/out_dir) immediately revokes its approval.
// 3. Explicit RevokeApproval blocks subsequent runs.
// 4. Unprivileged forced renewal on a hooked job is refused (ErrNeedsApproval).
// 5. Rapid non-admin hook triggers are rate-limited by HookCooldown.
func TestPersistentApprovalAbuseAndForcedRenewalGuards(t *testing.T) {
	dir := t.TempDir()
	now := t0
	m, err := New(Options{
		Dir:          dir,
		Restricted:   true,
		Now:          func() time.Time { return now },
		HookCooldown: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.GenerateCA(CAOptions{}, false); err != nil {
		t.Fatal(err)
	}

	// 1. Pending approval TTL expiration.
	out := filepath.Join(t.TempDir(), "out")
	marker := filepath.Join(t.TempDir(), "count.log")
	job := Job{
		ID:       "web",
		DNSNames: []string{"web.et.net"},
		OutDir:   out,
		Hook:     Hook{Enabled: true, Command: sh(`echo x >> "`+marker+`"`, `echo x>> "`+marker+`"`)},
	}
	if _, err := Approve(dir, job, "admin", now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(PendingApprovalTTL + time.Second)
	if _, err := m.SetJob(job); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("expired pending approval succeeded: %v", err)
	}

	// 2. Fresh approval claimed within TTL works, then unprivileged forced renewal is refused.
	if _, err := Approve(dir, job, "admin", now); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetJob(job); err != nil {
		t.Fatalf("claim fresh approval: %v", err)
	}
	if err := m.Check(context.Background(), "web", false); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(context.Background(), "web", true); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("unprivileged force renew = %v, want ErrNeedsApproval", err)
	}
	// Admin forced renewal succeeds!
	if err := m.CheckAs(context.Background(), "web", true, true); err != nil {
		t.Fatalf("admin force renew: %v", err)
	}

	// 3. Rapid non-admin trigger (via SAN mutation) within HookCooldown is rate-limited.
	beforeBytes, _ := os.ReadFile(marker)
	now = now.Add(5 * time.Second)
	job.DNSNames = []string{"web.et.net", "spam.et.net"}
	if _, err := m.SetJob(job); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(context.Background(), "web", false); err != nil {
		t.Fatal(err)
	}
	afterBytes, _ := os.ReadFile(marker)
	if len(afterBytes) != len(beforeBytes) {
		t.Fatalf("hook ran inside cooldown window: before=%d after=%d", len(beforeBytes), len(afterBytes))
	}
	if js := m.Status().Jobs[0]; js.Hook == nil || !strings.Contains(js.Hook.Error, "minimum interval") {
		t.Fatalf("expected cooldown hook error, got %+v", js.Hook)
	}

	// 4. Downgrading the job (disabling hook & OutDir) immediately revokes the approval.
	plain := Job{ID: "web", DNSNames: []string{"web.et.net"}}
	if _, err := m.SetJob(plain); err != nil {
		t.Fatalf("downgrade job: %v", err)
	}
	// Malicious attempt to silently re-enable the old hook must be refused!
	if _, err := m.SetJob(job); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("re-enabling hook after downgrade = %v, want ErrNeedsApproval", err)
	}

	// 5. Explicit RevokeApproval removes stored approval.
	if _, err := Approve(dir, job, "admin", now); err != nil {
		t.Fatal(err)
	}
	removed, err := RevokeApproval(dir, "web")
	if err != nil || !removed {
		t.Fatalf("RevokeApproval = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := m.SetJob(job); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("SetJob after RevokeApproval = %v, want ErrNeedsApproval", err)
	}
}

// TestCertRejectsExecutableModesAndJunctionRedirect verifies that execute bits
// on cert/key permissions are rejected and that Windows NTFS junction
// redirection of OutDir is caught before writing files.
func TestCertRejectsExecutableModesAndJunctionRedirect(t *testing.T) {
	for _, bad := range []string{"0755", "0777", "0700", "4600"} {
		j := Job{ID: "badmode", DNSNames: []string{"a.et.net"}, KeyMode: bad}
		if err := j.validate(); err == nil {
			t.Errorf("KeyMode %q unexpectedly accepted", bad)
		}
		j2 := Job{ID: "badmode", DNSNames: []string{"a.et.net"}, CertMode: bad}
		if err := j2.validate(); err == nil {
			t.Errorf("CertMode %q unexpectedly accepted", bad)
		}
	}

	// Restricted hook must never run with CWD inside a user-writable OutDir or
	// with a poisoned PATH.
	safeDir := t.TempDir()
	outDir := t.TempDir()
	var cmd string
	if runtime.GOOS == "windows" {
		cmd = "cd"
	} else {
		cmd = "pwd"
	}
	res := RunHookWithOptions(context.Background(), Hook{Enabled: true, Command: cmd},
		HookVars{OutDir: outDir}, HookRunOptions{Restricted: true, SafeWorkDir: safeDir})
	if !res.OK {
		t.Fatalf("restricted pwd/cd failed: %+v", res)
	}
	if os.Geteuid() != 0 && strings.EqualFold(strings.TrimSpace(res.Output), outDir) {
		t.Fatalf("restricted hook ran in user-writable OutDir %q instead of SafeWorkDir %q", outDir, safeDir)
	}

	// Windows NTFS junction redirect test (unprivileged via mklink /J).
	if runtime.GOOS == "windows" {
		base := t.TempDir()
		realA := filepath.Join(base, "realA")
		realB := filepath.Join(base, "realB")
		_ = os.MkdirAll(realA, 0o700)
		_ = os.MkdirAll(realB, 0o700)
		junc := filepath.Join(base, "link")
		cmdBin, err := fsutil.SystemBin("cmd")
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cmdBin, "/C", "mklink", "/J", junc, realA).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
		dir := t.TempDir()
		job := Job{ID: "junc", DNSNames: []string{"j.et.net"}, OutDir: filepath.Join(junc, "certs")}
		if _, err := Approve(dir, job, "admin", t0); err != nil {
			t.Fatalf("Approve junction path: %v", err)
		}
		m, err := New(Options{Dir: dir, Restricted: true, Now: func() time.Time { return t0 }})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.SetJob(job); err != nil {
			t.Fatalf("SetJob before redirect: %v", err)
		}
		// Redirect the Windows NTFS junction to realB after approval!
		if err := os.Remove(junc); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cmdBin, "/C", "mklink", "/J", junc, realB).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J redirect: %v: %s", err, out)
		}
		if _, err := m.SetJob(job); !errors.Is(err, ErrNeedsApproval) {
			t.Fatalf("SetJob after Windows junction redirect = %v, want ErrNeedsApproval", err)
		}
	}
}
