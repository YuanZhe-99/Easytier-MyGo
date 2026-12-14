package certmanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Hook limits.
const (
	DefaultHookTimeout = 30 * time.Second
	MaxHookTimeout     = 10 * time.Minute
	maxHookOutput      = 16 << 10
)

// Shell names how a hook's Command runs.
type Shell string

const (
	ShellDefault    Shell = ""           // sh -c on Unix, cmd /C on Windows
	ShellSh         Shell = "sh"         // sh -c
	ShellCmd        Shell = "cmd"        // cmd /C (Windows)
	ShellPowerShell Shell = "powershell" // powershell -NoProfile -NonInteractive -Command (Windows)
)

// Hook is the command a job runs after it wrote a new certificate.
type Hook struct {
	// Enabled switches the hook on; a configured but disabled hook is kept.
	Enabled bool `json:"enabled"`
	// Command is a shell command line; Args, when set, is run directly
	// instead (Args[0] is the program) and Command/Script are ignored.
	Command string `json:"command,omitempty"`
	// Script is an inline PowerShell script (Windows) or POSIX shell script
	// (macOS/Linux), run from a verified file when set (ignored if Args is set).
	Script string   `json:"script,omitempty"`
	Args   []string `json:"args,omitempty"`
	Shell  Shell    `json:"shell,omitempty"`
	// TimeoutSeconds bounds the run (0: 30 s; at most 600).
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// HookResult is the outcome of one hook run. Reported in Status.
type HookResult struct {
	Time       time.Time `json:"time"`
	DurationMS int64     `json:"duration_ms"`
	ExitCode   int       `json:"exit_code"` // -1 when it did not exit by itself
	OK         bool      `json:"ok"`
	TimedOut   bool      `json:"timed_out,omitempty"`
	// PermissionDenied marks a failure that looks like missing rights
	// (exit code 126, "permission denied", the Docker socket, …).
	PermissionDenied bool   `json:"permission_denied,omitempty"`
	Error            string `json:"error,omitempty"`
	// Output is stdout and stderr combined, cut to its last 16 KiB.
	Output string `json:"output,omitempty"`
}

// HookVars are the values of the placeholders a hook may use:
// {{CERT_PATH}}, {{KEY_PATH}}, {{FULLCHAIN_PATH}}, {{OUT_DIR}}.
type HookVars struct {
	CertPath, KeyPath, FullchainPath, OutDir string
}

func (v HookVars) replacer() *strings.Replacer {
	return strings.NewReplacer(
		"{{CERT_PATH}}", v.CertPath, "{{KEY_PATH}}", v.KeyPath,
		"{{FULLCHAIN_PATH}}", v.FullchainPath, "{{OUT_DIR}}", v.OutDir)
}

func (v HookVars) env() []string {
	return []string{
		"EASYTIER_MYGO_CERT_PATH=" + v.CertPath, "EASYTIER_MYGO_KEY_PATH=" + v.KeyPath,
		"EASYTIER_MYGO_FULLCHAIN_PATH=" + v.FullchainPath, "EASYTIER_MYGO_OUT_DIR=" + v.OutDir,
	}
}

// Validate checks a hook's shape (not whether its program exists).
func (h Hook) Validate() error {
	if !h.Enabled && h.Command == "" && h.Script == "" && len(h.Args) == 0 {
		return nil
	}
	if strings.TrimSpace(h.Command) == "" && strings.TrimSpace(h.Script) == "" && len(h.Args) == 0 {
		return errors.New("the hook has no command")
	}
	if len(h.Script) > 64<<10 {
		return errors.New("the hook script exceeds the 64 KiB limit")
	}
	if len(h.Args) > 0 && strings.TrimSpace(h.Args[0]) == "" {
		return errors.New("the hook's program is empty")
	}
	if h.TimeoutSeconds < 0 || time.Duration(h.TimeoutSeconds)*time.Second > MaxHookTimeout {
		return fmt.Errorf("the hook timeout must be 0 to %d seconds", int(MaxHookTimeout/time.Second))
	}
	switch h.Shell {
	case ShellDefault, ShellSh, ShellCmd, ShellPowerShell:
	default:
		return fmt.Errorf("unknown shell %q (use sh, cmd or powershell)", h.Shell)
	}
	return nil
}

// HookRunOptions configures security restrictions for RunHookWithOptions.
type HookRunOptions struct {
	// Restricted applies privileged-helper protections: sanitized system PATH,
	// stripped dynamic-linker/shell-injection environment variables, absolute
	// system shell binaries, and never using a user-writable OutDir as CWD.
	Restricted bool
	// SafeWorkDir is the administrator-owned fallback working directory used
	// in Restricted mode when OutDir is not verified admin-only writable.
	SafeWorkDir string
	// OrigScriptDir, when non-empty, is passed as EASYTIER_MYGO_HOOK_ORIG_DIR
	// when a user-owned hook script executes from its admin-locked snapshot.
	OrigScriptDir string
}

// inlineScriptInterpreter returns the fixed OS interpreter binary and
// filename extension for inline hook scripts (PowerShell on Windows, sh on Unix).
func inlineScriptInterpreter() (bin, ext string, err error) {
	if runtime.GOOS == "windows" {
		if p, e := fsutil.SystemBin("powershell"); e == nil {
			return p, ".ps1", nil
		}
		return "powershell.exe", ".ps1", nil
	}
	if p, e := fsutil.SystemBin("sh"); e == nil {
		return p, ".sh", nil
	}
	return "sh", ".sh", nil
}

// inlineScriptArgs builds the direct exec argument vector to run scriptPath
// using the OS script interpreter without extra shell quoting.
func inlineScriptArgs(scriptPath string) []string {
	bin, _, _ := inlineScriptInterpreter()
	if runtime.GOOS == "windows" {
		return []string{bin, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
	}
	return []string{bin, scriptPath}
}

// command builds the process for a hook with its placeholders replaced,
// returning an optional cleanup function for any temporary inline script file.
func (h Hook) command(ctx context.Context, vars HookVars, restricted bool) (*exec.Cmd, func(), error) {
	r := vars.replacer()
	if len(h.Args) > 0 {
		args := make([]string, len(h.Args))
		for i, a := range h.Args {
			args[i] = r.Replace(a)
		}
		prog := args[0]
		if restricted && !filepath.IsAbs(prog) {
			if p, err := fsutil.SystemBin(prog); err == nil {
				prog = p
			}
		}
		return exec.CommandContext(ctx, prog, args[1:]...), nil, nil
	}
	if strings.TrimSpace(h.Script) != "" {
		_, ext, _ := inlineScriptInterpreter()
		f, err := os.CreateTemp("", "etm-hook-*"+ext)
		if err != nil {
			return nil, nil, err
		}
		path := f.Name()
		body := r.Replace(h.Script)
		if _, err := f.WriteString(body); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return nil, nil, err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(path)
			return nil, nil, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(path, 0o700)
		}
		args := inlineScriptArgs(path)
		return exec.CommandContext(ctx, args[0], args[1:]...), func() { _ = os.Remove(path) }, nil
	}
	line := r.Replace(h.Command)
	shell := h.Shell
	if shell == ShellDefault {
		shell = ShellSh
		if runtime.GOOS == "windows" {
			shell = ShellCmd
		}
	}
	switch shell {
	case ShellSh:
		shBin := "sh"
		if p, err := fsutil.SystemBin("sh"); err == nil {
			shBin = p
		}
		return exec.CommandContext(ctx, shBin, "-c", line), nil, nil
	case ShellCmd:
		if runtime.GOOS != "windows" {
			return nil, nil, errors.New("the cmd shell exists only on Windows")
		}
		cmdBin := "cmd"
		if p, err := fsutil.SystemBin("cmd"); err == nil {
			cmdBin = p
		}
		cmd := exec.CommandContext(ctx, cmdBin)
		rawCmdLine(cmd, line)
		return cmd, nil, nil
	case ShellPowerShell:
		ps := "powershell"
		if runtime.GOOS != "windows" {
			ps = "pwsh"
		} else if p, err := fsutil.SystemBin("powershell"); err == nil {
			ps = p
		}
		return exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", line), nil, nil
	}
	return nil, nil, fmt.Errorf("unknown shell %q", shell)
}

// restrictedHookEnv builds a minimal, sanitized environment for hooks running
// under the privileged helper: fixed trusted system PATH, essential OS keys
// only, and no user-controlled loader/interpreter/shell-startup variables.
func restrictedHookEnv(vars HookVars, safeDir string) []string {
	var env []string
	if runtime.GOOS == "windows" {
		sys := fsutil.TrustedPATH()
		first, _, _ := strings.Cut(sys, ";")
		sysRoot := filepath.Dir(first)
		comSpec := filepath.Join(first, "cmd.exe")
		env = append(env,
			"PATH="+sys,
			"SystemRoot="+sysRoot,
			"WINDIR="+sysRoot,
			"COMSPEC="+comSpec,
			"PATHEXT=.COM;.EXE;.BAT;.CMD",
		)
		if safeDir != "" {
			env = append(env, "TEMP="+safeDir, "TMP="+safeDir)
		}
	} else {
		env = append(env, "PATH="+fsutil.TrustedPATH())
		if safeDir != "" {
			env = append(env, "TMPDIR="+safeDir)
		}
		for _, k := range []string{"LANG", "LC_ALL", "TZ"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	return append(env, vars.env()...)
}

// RunHook runs a hook to completion or until its timeout.
// Inputs: vars fill the placeholders and EASYTIER_MYGO_* environment
// variables; ctx cancellation stops the hook like a timeout.
// Returns: the result; it never panics or blocks past timeout + 3 s.
// Side effects: starts a process (on Unix in its own process group, which
// is killed as a whole when the hook runs too long).
func RunHook(ctx context.Context, h Hook, vars HookVars) HookResult {
	return RunHookWithOptions(ctx, h, vars, HookRunOptions{})
}

// RunHookWithOptions runs a hook with optional privileged-helper hardening.
func RunHookWithOptions(ctx context.Context, h Hook, vars HookVars, opts HookRunOptions) HookResult {
	start := time.Now()
	res := HookResult{Time: start, ExitCode: -1}
	timeout := time.Duration(h.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultHookTimeout
	}
	timeout = min(timeout, MaxHookTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, cleanup, err := h.command(ctx, vars, opts.Restricted)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if cleanup != nil {
		defer cleanup()
	}
	out := &tailBuffer{max: maxHookOutput}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Stdin = nil
	if opts.Restricted {
		cmd.Env = restrictedHookEnv(vars, opts.SafeWorkDir)
		if opts.OrigScriptDir != "" {
			cmd.Env = append(cmd.Env, "EASYTIER_MYGO_HOOK_ORIG_DIR="+opts.OrigScriptDir)
		}
		// Never run a privileged hook with CWD in a user-writable folder
		// (prevents Windows cmd.exe CWD command/DLL hijacking).
		if vars.OutDir != "" && fsutil.VerifyAdminOnlyPath(vars.OutDir, true) == nil {
			cmd.Dir = vars.OutDir
		} else if opts.SafeWorkDir != "" {
			cmd.Dir = opts.SafeWorkDir
		}
	} else {
		cmd.Env = append(os.Environ(), vars.env()...)
		cmd.Dir = vars.OutDir
	}
	if cmd.Dir != "" {
		if _, err := os.Stat(cmd.Dir); err != nil {
			cmd.Dir = ""
		}
	}
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)
	err = cmd.Run()
	res.DurationMS = time.Since(start).Milliseconds()
	res.Output = out.String()
	if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case err == nil:
		res.OK = true
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
		res.Error = fmt.Sprintf("the hook did not finish within %s and was stopped", timeout)
	case ctx.Err() != nil:
		res.Error = "the hook was stopped"
	default:
		res.Error = err.Error()
	}
	if !res.OK {
		res.PermissionDenied = looksLikePermission(err, res.ExitCode, res.Output)
	}
	return res
}

// looksLikePermission recognizes the usual signs of missing rights.
func looksLikePermission(err error, code int, output string) bool {
	if errors.Is(err, os.ErrPermission) || code == 126 {
		return true
	}
	o := strings.ToLower(output)
	for _, s := range []string{"permission denied", "access is denied", "operation not permitted",
		"docker.sock", "interactive authentication required", "must be run as root", "are you root"} {
		if strings.Contains(o, s) {
			return true
		}
	}
	return false
}

// tailBuffer keeps the last max bytes written to it. Safe for the two
// writers exec uses for stdout and stderr.
type tailBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.buf.Next(over)
		t.truncated = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.ToValidUTF8(t.buf.String(), "�")
	if t.truncated {
		s = "…" + s
	}
	return s
}
